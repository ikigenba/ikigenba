package store_test

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// upgrade is one database that this release and the one before take turns on. The
// old methods are the statements of that release.
type upgrade struct {
	*fixture
	path string
}

// newUpgrade begins with the release before.
func newUpgrade(t *testing.T) *upgrade {
	t.Helper()
	u := &upgrade{&fixture{t: t, now: time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC)}, filepath.Join(t.TempDir(), "mailbox.db")}
	t.Cleanup(func() { ok(t, u.d.Close()) })
	u.back()
	return u
}

func (u *upgrade) clock() time.Time { return u.now }

func (u *upgrade) open(migrations fs.FS) {
	u.t.Helper()
	if u.d != nil {
		ok(u.t, u.d.Close())
	}
	d, err := db.Open(u.t.Context(), db.Config{Path: u.path, Migrations: migrations, Now: u.clock, Service: "mailbox", Stderr: io.Discard})
	ok(u.t, err)
	u.d, u.Store = d, nil
}

// back has the release before run, with the migrations it has.
func (u *upgrade) back() {
	u.t.Helper()
	all := mailbox.Migrations()
	names, err := fs.Glob(all, "*.sql")
	ok(u.t, err)
	earlier := fstest.MapFS{}
	for _, name := range names[:len(names)-1] {
		data, err := fs.ReadFile(all, name)
		ok(u.t, err)
		earlier[name] = &fstest.MapFile{Data: data}
	}
	u.open(earlier)
}

// resume has this release run, with its records not settled yet.
func (u *upgrade) resume() {
	u.t.Helper()
	u.open(mailbox.Migrations())
	u.Store = store.New(u.d, store.Config{Now: u.clock, Silent: silent})
}

func (u *upgrade) forward() {
	u.t.Helper()
	u.resume()
	ok(u.t, u.Settle(u.t.Context()))
}

// write is one change of the release before, each later than the last.
func (u *upgrade) write(fn func(tx *sql.Tx, now int64) error) {
	u.t.Helper()
	u.now = u.now.Add(time.Second)
	ok(u.t, u.d.Write(u.t.Context(), func(tx *sql.Tx) error { return fn(tx, u.now.UnixMilli()) }))
}

func run(tx *sql.Tx, query string, args ...any) error {
	_, err := tx.Exec(query, args...)
	return err
}

// find scans one row and says whether there is one.
func find(tx *sql.Tx, to []any, query string, args ...any) (bool, error) {
	err := tx.QueryRow(query, args...).Scan(to...)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// oldRegister gives the session the name, or with none the one it last had.
func (u *upgrade) oldRegister(s store.Session, name string) {
	u.t.Helper()
	u.write(func(tx *sql.Tx, now int64) error {
		if name == "" {
			if found, err := find(tx, []any{&name}, "SELECT name FROM names WHERE user = ? AND host = ? AND session = ?", s.User, s.Host, s.ID); err != nil || !found {
				return errors.Join(err, errors.New("no name"))
			}
		}
		var id, process string
		isHeld, err := find(tx, []any{&id, &process}, "SELECT session, process FROM addresses WHERE user = ? AND name = ? AND host = ? AND session IS NOT NULL", s.User, name, s.Host)
		if err != nil {
			return err
		}
		if isHeld && id == s.ID && process == s.Process {
			return oldHeard(tx, s, now)
		}
		if isHeld {
			if err := run(tx, "INSERT OR IGNORE INTO taken (user, host, session, process) VALUES (?, ?, ?, ?)", s.User, s.Host, id, process); err != nil {
				return err
			}
		}
		former := s
		hasFormer, err := find(tx, []any{&former.Process}, "SELECT process FROM addresses WHERE user = ? AND host = ? AND session = ? AND name <> ?", s.User, s.Host, s.ID, name)
		if err != nil {
			return err
		}
		if hasFormer {
			if err := oldEnd(tx, former); err != nil {
				return err
			}
		}
		if err := run(tx, `INSERT INTO addresses (user, name, host, state, heard, session, process, confirmed) VALUES (?, ?, ?, ?, ?, ?, ?, 0)
			ON CONFLICT (user, name, host) DO UPDATE SET state = excluded.state, heard = excluded.heard, session = excluded.session, process = excluded.process`,
			s.User, name, s.Host, "registered", now, s.ID, s.Process); err != nil {
			return err
		}
		if err := run(tx, "INSERT OR REPLACE INTO names (user, host, session, name) VALUES (?, ?, ?, ?)", s.User, s.Host, s.ID, name); err != nil {
			return err
		}
		return run(tx, "DELETE FROM taken WHERE user = ? AND host = ? AND session = ? AND process = ?", s.User, s.Host, s.ID, s.Process)
	})
}

func oldHeard(tx *sql.Tx, s store.Session, now int64) error {
	return run(tx, "UPDATE addresses SET heard = ? WHERE user = ? AND host = ? AND session = ? AND process = ?", now, s.User, s.Host, s.ID, s.Process)
}

func oldEnd(tx *sql.Tx, s store.Session) error {
	return run(tx, "UPDATE addresses SET state = ?, session = NULL, process = NULL WHERE user = ? AND host = ? AND session = ? AND process = ?",
		"ended", s.User, s.Host, s.ID, s.Process)
}

// oldEnd ends the session, or without an id those of its process.
func (u *upgrade) oldEnd(s store.Session) {
	u.t.Helper()
	u.write(func(tx *sql.Tx, _ int64) error {
		if s.ID != "" {
			return oldEnd(tx, s)
		}
		ids, err := column(tx, "SELECT session FROM addresses WHERE user = ? AND host = ? AND process = ?", s.User, s.Host, s.Process)
		for _, id := range ids {
			s.ID = id
			err = errors.Join(err, oldEnd(tx, s))
		}
		return err
	})
}

// column reads the texts of a query's one column.
func column(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var all []string
	for rows.Next() {
		var one string
		if err := rows.Scan(&one); err != nil {
			return nil, err
		}
		all = append(all, one)
	}
	return all, rows.Err()
}

// oldHeld finds the name the session holds.
func oldHeld(tx *sql.Tx, s store.Session) (id, confirmed int64, name string, err error) {
	err = tx.QueryRow("SELECT id, confirmed, name FROM addresses WHERE user = ? AND host = ? AND session = ? AND process = ?",
		s.User, s.Host, s.ID, s.Process).Scan(&id, &confirmed, &name)
	return id, confirmed, name, err
}

// oldSend sends to a name with a host, whether or not a session holds it.
func (u *upgrade) oldSend(s store.Session, to, text string) (number int64) {
	u.t.Helper()
	u.write(func(tx *sql.Tx, now int64) error {
		_, _, name, err := oldHeld(tx, s)
		if err != nil {
			return err
		}
		label, host, _ := strings.Cut(to, "@")
		var id int64
		var holder [4]string
		if err := tx.QueryRow("SELECT id, name, host, COALESCE(session, ''), COALESCE(process, '') FROM addresses WHERE user = ? AND name = ? AND host = ?",
			s.User, label, host).Scan(&id, &holder[0], &holder[1], &holder[2], &holder[3]); err != nil {
			return err
		}
		if err := tx.QueryRow("INSERT INTO messages (address, sender, sent, text) VALUES (?, ?, ?, ?) RETURNING number",
			id, name+"@"+s.Host, now, text).Scan(&number); err != nil {
			return err
		}
		return oldHeard(tx, s, now)
	})
	return number
}

// oldListen waits, and confirms up to the number when it is not 0.
func (u *upgrade) oldListen(s store.Session, confirm int64) {
	u.t.Helper()
	u.write(func(tx *sql.Tx, now int64) error {
		id, confirmed, _, err := oldHeld(tx, s)
		if err != nil {
			return err
		}
		if confirm != 0 {
			var sent bool
			if err := tx.QueryRow("SELECT EXISTS (SELECT 1 FROM messages WHERE number = ? AND address = ?)", confirm, id).Scan(&sent); err != nil || !sent {
				return errors.Join(err, errors.New("no such message"))
			}
		}
		return run(tx, "UPDATE addresses SET state = ?, heard = ?, confirmed = ? WHERE id = ?", "listening", now, max(confirmed, confirm), id)
	})
}

// oldUnconfirmed gives the address the session holds and its unread messages.
func (u *upgrade) oldUnconfirmed(s store.Session) (address string, unread []string) {
	u.t.Helper()
	ok(u.t, u.d.Read(u.t.Context(), func(tx *sql.Tx) error {
		id, after, name, err := oldHeld(tx, s)
		if err != nil {
			return err
		}
		address = name + "@" + s.Host
		for size := store.BatchSize; size == store.BatchSize; {
			rows, err := tx.Query("SELECT number, sender, sent, text FROM messages WHERE address = ? AND number > ? ORDER BY number LIMIT ?", id, after, store.BatchSize)
			if err != nil {
				return err
			}
			for size = 0; rows.Next(); size++ {
				var sender, text string
				var sent int64
				if err := rows.Scan(&after, &sender, &sent, &text); err != nil {
					return errors.Join(err, rows.Close())
				}
				unread = append(unread, text)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
		}
		return nil
	}))
	return address, unread
}

// oldList gives the addresses of ann, each with its holder.
func (u *upgrade) oldList() (list []store.Address) {
	u.t.Helper()
	ok(u.t, u.d.Read(u.t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT name, host, state, heard, COALESCE(session, ''), COALESCE(process, '') FROM addresses
			WHERE user = @user AND (name, host) > (@name, @host)
			AND (@onHost = '' OR host = @onHost) AND (@pattern = '' OR name GLOB @pattern)
			AND (@state = '' OR state = @state OR (@state = @silent AND state <> @ended AND heard <= @silence))
			ORDER BY name, host`,
			sql.Named("user", "ann"), sql.Named("name", ""), sql.Named("host", ""), sql.Named("onHost", ""), sql.Named("pattern", ""),
			sql.Named("state", ""), sql.Named("silent", "silent"), sql.Named("ended", "ended"), sql.Named("silence", 0))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var a store.Address
			var heard int64
			var process string
			if err := rows.Scan(&a.Name, &a.Host, &a.State, &heard, &a.Session, &process); err != nil {
				return err
			}
			a.LastHeard = time.UnixMilli(heard).UTC()
			list = append(list, a)
		}
		return rows.Err()
	}))
	return list
}

// all lists every address of ann.
func (u *upgrade) all() []store.Address {
	u.t.Helper()
	list, more, err := u.List(u.t.Context(), "ann", store.Filter{All: true}, store.Address{}, paging.MaxLimit)
	ok(u.t, err)
	eq(u.t, more, false)
	return list
}

func (u *upgrade) messages(s store.Session) (messages []store.Message) {
	u.t.Helper()
	var after int64
	for {
		batch := u.unconfirmed(s, after)
		if len(batch) == 0 {
			return messages
		}
		messages = append(messages, batch...)
		after = batch[len(batch)-1].Number
	}
}

// unread gives the texts sent to the session by others, and signals the rest.
func (u *upgrade) unread(s store.Session) []string {
	u.t.Helper()
	return texts(slices.DeleteFunc(u.messages(s), func(m store.Message) bool { return m.Exit != nil }))
}

func (u *upgrade) signals(s store.Session) (signals []store.Exit) {
	u.t.Helper()
	for _, m := range u.messages(s) {
		if m.Exit != nil {
			signals = append(signals, *m.Exit)
		}
	}
	slices.SortFunc(signals, func(a, b store.Exit) int { return strings.Compare(a.Address, b.Address) })
	return signals
}

// lives has the session live at the address with these unread messages.
func (u *upgrade) lives(s store.Session, address string, unread ...string) {
	u.t.Helper()
	a := u.at(address)
	eq(u.t, []string{a.String(), a.Session}, []string{address, s.ID})
	eq(u.t, u.unread(s), unread)
}

// over has the session not live, for whatever reason.
func (u *upgrade) over(s store.Session) {
	u.t.Helper()
	_, err := u.Unconfirmed(u.t.Context(), s, 0)
	eq(u.t, errors.Is(err, store.ErrNoSession) || errors.Is(err, store.ErrTaken), true)
}

// flushed has nobody hold the addresses, and nothing left there for the next.
func (u *upgrade) flushed(addresses ...string) {
	u.t.Helper()
	for i, address := range addresses {
		a := u.at(address)
		eq(u.t, []string{a.String(), a.Session, a.State}, []string{address, "", store.Ended})
		next := on(a.Host, "next"+strconv.Itoa(i), "next")
		u.register(next, a.Name)
		eq(u.t, len(u.messages(next)), 0)
		u.end(next)
	}
}

// R-9RLE-TS9B
func TestSettleFirst(t *testing.T) {
	u := newUpgrade(t)
	reviewer, builder := on("ld01", "s1", "p1"), on("ld02", "s2", "p2")
	bob := store.Session{User: "bob", Host: "ld01", ID: "s1", Process: "p1"}
	u.oldRegister(builder, "builder")
	u.oldRegister(reviewer, "reviewer")
	u.oldRegister(bob, "reviewer")
	u.oldSend(bob, "reviewer@ld01", "for bob")
	confirmed := u.oldSend(builder, "reviewer@ld01", "one")
	rest := []string{"two", "three", "four", "five", "six"}
	for _, text := range rest {
		u.oldSend(builder, "reviewer@ld01", text)
	}
	u.oldListen(reviewer, confirmed)

	ended := on("ld01", "s3", "p1")
	u.oldRegister(ended, "gone")
	u.oldSend(builder, "gone@ld01", "before the end")
	u.oldEnd(ended)
	u.oldSend(builder, "gone@ld01", "after the end")
	for _, id := range []string{"s4", "s5"} {
		u.oldRegister(on("ld01", id, "many"), "of-"+id)
		u.oldSend(builder, "of-"+id+"@ld01", "for the process")
	}
	u.oldEnd(on("ld01", "", "many"))
	former, cleared := on("ld01", "s6", "p1"), on("ld01", "s7", "p1")
	u.oldRegister(former, "desk")
	u.oldSend(builder, "desk@ld01", "for who has the name")
	u.oldRegister(cleared, "desk")
	u.oldRegister(on("ld01", "a b", "p1"), "phone")
	resumed := on("ld01", "a b", "p2")
	u.oldRegister(resumed, "")
	u.oldRegister(on("ld01", "s8", "p1"), "first")
	u.oldSend(builder, "first@ld01", "for the first name")
	renamed := on("ld01", "s8", "p1")
	u.oldRegister(renamed, "second")
	u.oldSend(renamed, "second@ld01", "for the second name")

	want := u.oldList()
	u.forward()
	eq(t, u.all(), want)
	u.lives(reviewer, "reviewer@ld01", rest...)
	u.lives(builder, "builder@ld02")
	u.lives(cleared, "desk@ld01", "for who has the name")
	u.lives(resumed, "phone@ld01")
	u.lives(renamed, "second@ld01", "for the second name")
	eq(t, u.unread(bob), []string{"for bob"})
	u.loss(former, store.ErrTaken)
	u.loss(ended, store.ErrNoSession)
	u.over(on("ld01", "a b", "p1"))
	u.over(on("ld01", "s4", "many"))

	// What was confirmed stays so, and can be confirmed again.
	u.listen(reviewer, confirmed)
	eq(t, u.unread(reviewer), rest)
	eq(t, u.register(ended, ""), "gone@ld01")
	eq(t, len(u.messages(ended)), 0)
	u.end(ended)
	u.flushed("gone@ld01", "of-s4@ld01", "of-s5@ld01", "first@ld01")
}

// R-9RLE-TS9B
func TestSettleAgain(t *testing.T) {
	u := newUpgrade(t)
	u.forward()
	watcher, unnamed := on("ld02", "w1", "p9"), on("ld02", "w2", "p9")
	u.register(watcher, "watcher")
	u.register(unnamed, "")
	target := map[string]store.Session{}
	for _, name := range []string{"ended", "many", "taken", "resumed", "renamed", "twice", "stays"} {
		target[name] = on("ld01", "of-"+name, name)
		u.register(target[name], name)
		u.send(watcher, name, "for "+name)
		u.watch(watcher, name)
		u.watch(unnamed, name)
	}
	// Here it has had another name, which is the one that was watched.
	u.register(target["twice"], "another")
	kept := u.send(watcher, "w2", "for w2")
	u.listen(unnamed, kept)
	u.send(watcher, "w2", "more for w2")
	before := u.at("w2@ld02")

	u.back()
	u.oldRegister(on("ld03", "s1", "p1"), "new")
	u.oldEnd(target["ended"])
	u.oldEnd(on("ld01", "", "many"))
	u.oldRegister(on("ld01", "s2", "elsewhere"), "taken")
	u.oldRegister(on("ld01", "of-resumed", "elsewhere"), "")
	u.oldRegister(target["renamed"], "newname")
	u.oldSend(watcher, "newname@ld01", "for newname")
	u.oldSend(watcher, "ended@ld01", "late")
	u.oldRegister(target["twice"], "third")
	u.oldRegister(target["twice"], "another")
	number := u.oldSend(target["stays"], "stays@ld01", "more for stays")
	u.oldListen(target["stays"], number)
	want := slices.DeleteFunc(u.oldList(), func(a store.Address) bool { return a.Host == "ld02" })

	lost := []store.Exit{{Address: "ended@ld01", Session: "of-ended"}, {Address: "many@ld01", Session: "of-many"}, {Address: "resumed@ld01", Session: "of-resumed"}, {Address: "taken@ld01", Session: "of-taken"}}
	// Going back and forward once more changes none of it.
	for range 2 {
		u.forward()
		eq(t, slices.DeleteFunc(u.all(), func(a store.Address) bool { return a.Host == "ld02" }), want)
		u.lives(on("ld01", "s2", "elsewhere"), "taken@ld01", "for taken")
		u.lives(on("ld01", "of-resumed", "elsewhere"), "resumed@ld01", "for resumed")
		u.lives(target["renamed"], "newname@ld01", "for newname")
		u.lives(target["twice"], "another@ld01", "for twice")
		u.lives(target["stays"], "stays@ld01")
		u.listen(target["stays"], number)
		u.over(target["ended"])
		u.over(target["many"])
		u.loss(target["taken"], store.ErrTaken)
		u.over(target["resumed"])
		eq(t, u.at("w2@ld02"), before)
		eq(t, u.unread(unnamed), []string{"more for w2"})
		eq(t, u.signals(unnamed), lost)
		eq(t, u.signals(watcher), lost)
		want = slices.DeleteFunc(u.all(), func(a store.Address) bool { return a.Host == "ld02" })
		u.back()
	}

	// A watcher that ends there has no watch left, and the others keep theirs.
	u.oldEnd(watcher)
	u.oldEnd(target["renamed"])
	u.forward()
	u.register(watcher, "")
	eq(t, len(u.messages(watcher)), 0)
	u.end(target["twice"])
	u.end(target["stays"])
	lost = append(lost, store.Exit{Address: "renamed@ld01", Session: "of-renamed"}, store.Exit{Address: "stays@ld01", Session: "of-stays"}, store.Exit{Address: "twice@ld01", Session: "of-twice"})
	slices.SortFunc(lost, func(a, b store.Exit) int { return strings.Compare(a.Address, b.Address) })
	eq(t, u.signals(unnamed), lost)
	eq(t, len(u.messages(watcher)), 0)
	u.flushed("ended@ld01", "many@ld01", "renamed@ld01", "newname@ld01", "third@ld01")
}

// A session without a name is known to this release alone until its id registers.
// R-9RLE-TS9B
func TestSettleUnnamed(t *testing.T) {
	s, resumed, other := on("ld01", "s1", "p1"), on("ld01", "s1", "p2"), on("ld01", "s2", "p2")
	ended := []store.Exit{{Address: "s1@ld01", Session: "s1"}}
	// Of its messages one is confirmed and two is not; zero is an earlier one of other's.
	for name, tc := range map[string]struct {
		there func(u *upgrade)
		here  func(u *upgrade, one int64)
		want  []store.Exit
	}{
		"nothing": {
			func(u *upgrade) {
				u.oldRegister(on("ld02", "s1", "p1"), "reviewer")
				u.oldRegister(store.Session{User: "bob", Host: "ld01", ID: "s1", Process: "p1"}, "reviewer")
			},
			func(u *upgrade, one int64) {
				u.lives(s, "s1@ld01", "two")
				u.listen(s, one)
			}, nil,
		},
		"registers": {
			func(u *upgrade) {
				u.oldRegister(s, "reviewer")
				u.oldSend(other, "reviewer@ld01", "three")
			},
			func(u *upgrade, one int64) {
				u.lives(s, "reviewer@ld01", "two", "three")
				u.listen(s, one)
				eq(u.t, u.unread(s), []string{"two", "three"})
			}, nil,
		},
		"confirms": {
			func(u *upgrade) {
				u.oldRegister(s, "reviewer")
				u.oldListen(s, u.oldSend(other, "reviewer@ld01", "three"))
				u.oldSend(other, "reviewer@ld01", "four")
			},
			func(u *upgrade, one int64) {
				u.lives(s, "reviewer@ld01", "four")
				u.listen(s, one+2)
			}, nil,
		},
		"takes the name of one that confirmed": {
			func(u *upgrade) {
				u.oldListen(other, u.oldSend(other, "builder@ld01", "three"))
				u.oldRegister(s, "builder")
				u.oldListen(s, 0)
			},
			func(u *upgrade, one int64) {
				u.lives(s, "builder@ld01", "two")
				u.listen(s, one)
			}, nil,
		},
		"takes the name of one that did not": {
			func(u *upgrade) { u.oldRegister(s, "builder") },
			func(u *upgrade, _ int64) { u.lives(s, "builder@ld01", "zero", "two") }, nil,
		},
		"registers from another process": {
			func(u *upgrade) { u.oldRegister(resumed, "reviewer") },
			func(u *upgrade, _ int64) {
				u.lives(resumed, "reviewer@ld01")
				u.over(s)
			}, ended,
		},
		"registers and ends": {
			func(u *upgrade) {
				u.oldRegister(s, "reviewer")
				u.oldEnd(s)
			},
			func(u *upgrade, _ int64) {
				u.loss(s, store.ErrNoSession)
				u.flushed("reviewer@ld01")
			}, ended,
		},
		"registers and loses the name": {
			func(u *upgrade) {
				u.oldRegister(s, "reviewer")
				u.oldRegister(on("ld01", "s3", "p3"), "reviewer")
			},
			func(u *upgrade, _ int64) { u.loss(s, store.ErrTaken) }, ended,
		},
		"registers from another process and ends": {
			func(u *upgrade) {
				u.oldRegister(resumed, "reviewer")
				u.oldEnd(resumed)
			},
			func(u *upgrade, _ int64) { u.over(s) }, ended,
		},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpgrade(t)
			u.forward()
			watcher := on("ld02", "w", "p9")
			u.register(watcher, "")
			u.register(other, "builder")
			u.register(s, "")
			u.send(watcher, "builder", "zero")
			one := u.send(watcher, "s1", "one")
			u.send(watcher, "s1", "two")
			u.listen(s, one)
			u.watch(watcher, "s1")
			u.back()
			tc.there(u)
			u.forward()
			tc.here(u, one)
			eq(t, u.signals(watcher), tc.want)
			if tc.want == nil {
				u.end(s)
				eq(t, u.signals(watcher), ended)
			}
			u.register(s, "fresh")
			eq(t, len(u.messages(s)), 0)
		})
	}
}

// R-9RLE-TS9B
func TestSettleOwnRecords(t *testing.T) {
	u := newUpgrade(t)
	u.forward()
	s, other, unnamed := on("ld01", "s1", "p1"), on("LD02", "S2", "p2"), on("ld02", "s3", "p3")
	u.register(s, "first")
	u.register(other, "builder")
	u.register(unnamed, "")
	confirmed := u.send(other, "first", "one")
	u.send(other, "first", "two")
	u.send(other, "s3", "three")
	u.listen(s, confirmed)
	u.register(s, "Second")
	u.watch(unnamed, "second")
	u.watch(unnamed, "nobody")
	u.watch(other, "s3")
	gone := on("ld03", "s4", "p4")
	u.register(gone, "gone")
	u.watch(unnamed, "gone")
	u.send(s, "gone", "unread")
	u.end(gone)
	type records struct {
		list     []store.Address
		messages [][]store.Message
	}
	all := func() records {
		return records{u.all(), [][]store.Message{u.messages(s), u.messages(other), u.messages(unnamed)}}
	}
	before := all()
	eq(t, len(before.list), 5)
	for _, again := range []func(){func() { ok(t, u.Settle(t.Context())) }, u.forward, func() { u.back(); u.forward() }} {
		u.now = u.now.Add(time.Minute)
		again()
		eq(t, all(), before)
	}
	u.listen(s, confirmed)
	u.end(s)
	eq(t, u.signals(unnamed), []store.Exit{{Address: "Second@ld01", Session: "s1"}, {Address: "gone@ld03", Session: "s4"}, {Address: "nobody"}})
	// Who last had a name is known still to one that watches it only now.
	u.watch(unnamed, "first")
	u.watch(unnamed, "gone")
	eq(t, u.signals(unnamed), []store.Exit{{Address: "Second@ld01", Session: "s1"}, {Address: "first@ld01", Session: "s1"}, {Address: "gone@ld03", Session: "s4"}, {Address: "gone@ld03", Session: "s4"}, {Address: "nobody"}})
	u.end(unnamed)
	eq(t, u.signals(other), []store.Exit{{Address: "s3@ld02", Session: "s3"}})
	eq(t, u.register(gone, ""), "gone@ld03")
	eq(t, u.register(s, ""), "Second@ld01")
	u.flushed("first@ld01")
}

// The records are more than a page of any kind, and the last of a kind fails.
// R-9RLE-TS9B
func TestSettleCutShort(t *testing.T) {
	const names = 130
	for name, event := range map[string]string{
		"flush":  "BEFORE DELETE ON messages WHEN OLD.text = 'the last'",
		"signal": "BEFORE INSERT ON messages",
	} {
		for _, back := range []bool{false, true} {
			t.Run(name+", going back "+strconv.FormatBool(back), func(t *testing.T) {
				u := newUpgrade(t)
				u.forward()
				watcher, target, unnamed := on("ld02", "w", "p9"), on("ld02", "t", "p8"), on("ld02", "u", "p7")
				u.register(watcher, "")
				u.register(unnamed, "")
				u.send(watcher, "u", "for u")
				u.register(target, "target")
				u.watch(watcher, "target")
				u.back()
				u.oldEnd(target)
				s, ended := on("ld01", "s", "p"), on("ld01", "e", "p")
				u.oldRegister(s, "reviewer")
				u.oldSend(s, "reviewer@ld01", "kept")
				for i := range names {
					// Each name that ended takes over from the one before it.
					u.oldRegister(ended, fmt.Sprintf("name%03d", i))
					u.oldSend(s, fmt.Sprintf("name%03d@ld01", i), "unread")
				}
				for range names {
					u.oldSend(s, "name000@ld01", "unread")
				}
				u.oldSend(s, "name000@ld01", "the last")
				u.oldEnd(ended)
				want := u.oldList()

				u.resume()
				change := func(statement string) {
					t.Helper()
					ok(t, u.d.Write(t.Context(), func(tx *sql.Tx) error { return run(tx, statement) }))
				}
				change("CREATE TRIGGER cut " + event + " BEGIN SELECT RAISE(ABORT, 'cut short'); END")
				errIs(t, u.Settle(t.Context()), store.ErrUnreachable)
				change("DROP TRIGGER cut")
				if back {
					u.back()
					eq(t, u.oldList(), want)
					address, unread := u.oldUnconfirmed(s)
					eq(t, address, "reviewer@ld01")
					eq(t, unread, []string{"kept"})
					u.oldSend(s, "name001@ld01", "late")
					want = u.oldList()
				}
				u.forward()
				eq(t, slices.DeleteFunc(u.all(), func(a store.Address) bool { return a.Name == "" }), want)
				u.lives(s, "reviewer@ld01", "kept")
				u.lives(unnamed, "u@ld02", "for u")
				eq(t, u.signals(watcher), []store.Exit{{Address: "target@ld02", Session: "t"}})
				for i := range names {
					u.flushed(fmt.Sprintf("name%03d@ld01", i))
				}
			})
		}
	}
}

// exits gives the signals of the session in lower case, since of twins either
// spelling is one that was registered.
func (u *upgrade) exits(s store.Session) (exits []store.Exit) {
	u.t.Helper()
	for _, e := range u.signals(s) {
		exits = append(exits, store.Exit{Address: strings.ToLower(e.Address), Session: strings.ToLower(e.Session)})
	}
	return exits
}

// folded gives the addresses in lower case, those of ann's sessions by their ids.
func (u *upgrade) folded() (names, ids []string) {
	u.t.Helper()
	for _, a := range u.all() {
		if a.Name != "" {
			names = append(names, strings.ToLower(a.Name+"@"+a.Host))
		}
		if a.Session != "" {
			ids = append(ids, strings.ToLower(a.Session+"@"+a.Host))
		}
	}
	slices.Sort(names)
	slices.Sort(ids)
	return names, ids
}

// R-F8FS-MTZE
func TestSettleSessionTwins(t *testing.T) {
	sender := on("ld09", "sender", "p9")
	twins := []store.Session{on("ld01", "s1", "p1"), on("LD01", "s1", "p2"), on("ld01", "S1", "p3")}
	// Each in turn is the one last heard from.
	for last, s := range twins {
		t.Run(s.ID+"@"+s.Host, func(t *testing.T) {
			u := newUpgrade(t)
			u.oldRegister(sender, "sender")
			var confirmed int64
			for i, twin := range twins {
				name := "name" + strconv.Itoa(i)
				u.oldRegister(twin, name)
				number := u.oldSend(sender, name+"@"+twin.Host, "one")
				u.oldSend(sender, name+"@"+twin.Host, "two")
				u.oldListen(twin, number)
				if i == last {
					confirmed = number
				}
			}
			u.oldListen(s, 0)
			u.forward()
			for i, twin := range twins {
				address := "name" + strconv.Itoa(i) + "@" + twin.Host
				if i == last {
					u.lives(twin, address, "two")
					u.listen(twin, confirmed)
					continue
				}
				u.over(twin)
				u.flushed(address)
			}
			_, ids := u.folded()
			eq(t, ids, []string{"s1@ld01", "sender@ld09"})
		})
	}

	// One without a name is a twin too, and counts where its id has registered.
	unnamed, named := on("ld01", "s1", "p1"), on("LD01", "S1", "p2")
	for name, tc := range map[string]struct {
		there func(u *upgrade)
		here  func(u *upgrade)
		want  []store.Exit
	}{
		"ends": {
			func(u *upgrade) { u.oldRegister(named, "reviewer") },
			func(u *upgrade) {
				u.lives(named, "reviewer@LD01")
				u.over(unnamed)
			}, []store.Exit{{Address: "s1@ld01", Session: "s1"}},
		},
		"stays when it registers last": {
			func(u *upgrade) {
				u.oldRegister(named, "reviewer")
				u.oldRegister(unnamed, "builder")
			},
			func(u *upgrade) {
				u.lives(unnamed, "builder@ld01", "two")
				u.over(named)
				u.flushed("reviewer@LD01")
			}, nil,
		},
		"ends when it registers first": {
			func(u *upgrade) {
				u.oldRegister(unnamed, "builder")
				u.oldRegister(named, "reviewer")
			},
			func(u *upgrade) {
				u.lives(named, "reviewer@LD01")
				u.over(unnamed)
				u.flushed("builder@ld01")
			}, []store.Exit{{Address: "s1@ld01", Session: "s1"}},
		},
	} {
		t.Run("without a name, "+name, func(t *testing.T) {
			u := newUpgrade(t)
			u.forward()
			u.register(sender, "")
			u.register(unnamed, "")
			confirmed := u.send(sender, "s1", "one")
			u.send(sender, "s1", "two")
			u.listen(unnamed, confirmed)
			u.watch(sender, "s1")
			u.back()
			tc.there(u)
			u.forward()
			tc.here(u)
			eq(t, u.exits(sender), tc.want)
		})
	}
}

// R-F8FS-MTZE
func TestSettleNameTwins(t *testing.T) {
	u := newUpgrade(t)
	u.forward()
	sender, nameless := on("ld09", "sender", "p9"), on("ld01", "a b", "p4")
	u.register(sender, "sender")
	u.register(nameless, "lamp")
	u.send(sender, "lamp", "for lamp")
	u.watch(sender, "lamp")
	u.back()

	// A held name stays although the other was heard from later.
	s1 := on("ld01", "s1", "p1")
	u.oldRegister(s1, "reviewer")
	one := u.oldSend(sender, "reviewer@ld01", "one")
	u.oldSend(sender, "reviewer@ld01", "two")
	u.oldListen(s1, one)
	u.oldRegister(on("ld01", "x1", "x"), "Reviewer")
	u.oldEnd(on("ld01", "x1", "x"))
	u.oldSend(sender, "Reviewer@ld01", "for nobody")
	// Of two held ones that of the session last heard from does.
	s2, s3 := on("ld01", "s2", "p2"), on("LD01", "s3", "p3")
	u.oldRegister(s2, "desk")
	three := u.oldSend(sender, "desk@ld01", "three")
	u.oldSend(sender, "desk@ld01", "four")
	u.oldListen(s2, three)
	u.oldRegister(s3, "Desk")
	u.oldSend(sender, "Desk@LD01", "five")
	s5 := on("ld01", "s5", "p5")
	u.oldRegister(s5, "Lamp")
	// So does the one heard from first when it was heard from again.
	s6, s7 := on("ld01", "s6", "p6"), on("ld01", "s7", "p7")
	u.oldRegister(s6, "phone")
	u.oldRegister(s7, "PHONE")
	u.oldListen(s6, 0)
	// Of names nobody holds the last heard from stays.
	for _, name := range []string{"gone", "GONE", "Gone"} {
		u.oldRegister(on("ld01", "x2", "x"), name)
		u.oldSend(sender, name+"@ld01", "for nobody")
	}
	u.oldEnd(on("ld01", "x2", "x"))
	last := u.now.Add(-2 * time.Second)
	// The session that stays of two has a name that does not.
	s8, twin := on("ld01", "s8", "p8"), on("ld01", "S8", "p1")
	u.oldRegister(s8, "before")
	u.oldRegister(twin, "table")
	u.oldSend(sender, "table@ld01", "six")
	u.oldRegister(on("ld01", "s9", "p9"), "Table")
	// These are no twins.
	u.oldRegister(on("ld02", "s1", "p1"), "Reviewer")
	bob := store.Session{User: "bob", Host: "LD01", ID: "S1", Process: "p1"}
	u.oldRegister(bob, "REVIEWER")

	u.forward()
	u.lives(s1, "reviewer@ld01", "two")
	u.listen(s1, one)
	u.lives(s3, "Desk@LD01", "five")
	u.lives(s2, "s2@ld01", "four")
	u.listen(s2, three)
	eq(t, u.unread(s2), []string{"four"})
	u.lives(s5, "Lamp@ld01")
	u.over(nameless)
	eq(t, u.exits(sender), []store.Exit{{Address: "lamp@ld01", Session: "a b"}})
	u.lives(s6, "phone@ld01")
	u.lives(s7, "s7@ld01")
	u.lives(twin, "S8@ld01", "six")
	u.over(s8)
	u.lives(on("ld02", "s1", "p1"), "Reviewer@ld02")
	eq(t, u.register(bob, ""), "REVIEWER@LD01")
	gone := u.at("gone@ld01")
	eq(t, gone, store.Address{Name: "Gone", Host: "ld01", State: store.Ended, LastHeard: last})
	names, ids := u.folded()
	eq(t, names, []string{"before@ld01", "desk@ld01", "gone@ld01", "lamp@ld01", "phone@ld01", "reviewer@ld01", "reviewer@ld02", "sender@ld09", "table@ld01"})
	eq(t, ids, []string{"s1@ld01", "s1@ld02", "s2@ld01", "s3@ld01", "s5@ld01", "s6@ld01", "s7@ld01", "s8@ld01", "s9@ld01", "sender@ld09"})
	u.flushed("Gone@ld01", "before@ld01")
}

// R-F8FS-MTZE
func TestSettleManyTwins(t *testing.T) {
	const pairs = 130
	u := newUpgrade(t)
	for _, spelling := range []string{"Name%03d", "name%03d"} {
		for i := range pairs {
			name := fmt.Sprintf(spelling, i)
			s := on("ld01", "of-"+name, name)
			u.oldRegister(s, name)
			u.oldSend(s, name+"@ld01", name)
			if i%2 == 1 {
				// The sessions are no twins then, for the first has another id.
				s.ID = strings.ToUpper(s.ID) + "-again"
				u.oldRegister(s, name)
			}
		}
	}
	u.forward()
	names, ids := u.folded()
	eq(t, len(names), pairs)
	eq(t, len(slices.Compact(names)), pairs)
	eq(t, len(ids), pairs)
	eq(t, len(slices.Compact(ids)), pairs)
	for i := range pairs {
		name := fmt.Sprintf("name%03d", i)
		s := on("ld01", "of-"+name, name)
		if i%2 == 1 {
			s.ID = strings.ToUpper(s.ID) + "-again"
		}
		u.lives(s, name+"@ld01", name)
	}
}

// A session that ends as a twin no longer holds its name when names are compared.
// R-F8FS-MTZE
func TestSettleSessionsBeforeNames(t *testing.T) {
	u := newUpgrade(t)
	sender, holder, ended, twin := on("ld09", "sender", "p9"), on("ld01", "b1", "p3"), on("ld01", "s1", "p1"), on("ld01", "S1", "p2")
	u.oldRegister(sender, "sender")
	u.oldRegister(holder, "desk")
	one := u.oldSend(sender, "desk@ld01", "one")
	u.oldSend(sender, "desk@ld01", "two")
	u.oldListen(holder, one)
	u.oldRegister(ended, "Desk")
	u.oldSend(sender, "Desk@ld01", "for the one that ends")
	u.oldRegister(twin, "lamp")
	u.oldSend(sender, "lamp@ld01", "three")
	u.forward()
	u.lives(holder, "desk@ld01", "two")
	u.listen(holder, one)
	u.over(ended)
	u.lives(twin, "lamp@ld01", "three")
	names, ids := u.folded()
	eq(t, names, []string{"desk@ld01", "lamp@ld01", "sender@ld09"})
	eq(t, ids, []string{"b1@ld01", "s1@ld01", "sender@ld09"})
}

// The release before keeps the note that a session was taken when its id registers
// in another spelling. The two are one session here, and while it is live the note
// is out of date.
// R-BNMB-V24Q
// R-F8FS-MTZE
func TestSettleTakenTwin(t *testing.T) {
	s, twin := on("ld01", "s1", "p1"), on("ld01", "S1", "p1")
	// The id of the other is live too, but from another process.
	taken, resumed := on("ld01", "s3", "p3"), on("ld01", "S3", "p4")
	lose := func(u *upgrade) {
		u.oldRegister(s, "desk")
		u.oldRegister(on("ld01", "s2", "p1"), "desk")
		u.oldRegister(taken, "lamp")
		u.oldRegister(on("ld01", "s4", "p3"), "lamp")
	}
	register := func(u *upgrade) {
		u.oldRegister(twin, "phone")
		u.oldRegister(resumed, "table")
	}
	for name, steps := range map[string][]func(u *upgrade){
		"first upgrade":              {lose, register},
		"registers after going back": {lose, (*upgrade).forward, (*upgrade).back, register},
		"taken after going back":     {register, (*upgrade).forward, (*upgrade).back, lose},
	} {
		t.Run(name, func(t *testing.T) {
			u := newUpgrade(t)
			for _, step := range steps {
				step(u)
			}
			u.forward()
			u.lives(twin, "phone@ld01")
			u.lives(resumed, "table@ld01")
			u.loss(taken, store.ErrTaken)
			u.end(twin)
			u.loss(twin, store.ErrNoSession)
			u.loss(s, store.ErrNoSession)
		})
	}

	// When both spellings are live there, the one last heard from took the place of
	// the other, unless they are of one process.
	settle := func(u *upgrade) {
		u.forward()
		u.back()
	}
	next := on("ld01", "s1", "p2")
	for name, tc := range map[string]struct {
		steps []func(u *upgrade)
		other store.Session
		// The name the other spelling holds.
		label string
	}{
		"the name from another process": {[]func(u *upgrade){
			func(u *upgrade) { u.oldRegister(s, "desk") }, settle,
			func(u *upgrade) { u.oldRegister(twin, "phone") },
			func(u *upgrade) { u.oldRegister(next, "desk") },
		}, next, "desk"},
		"another name from another process": {[]func(u *upgrade){
			func(u *upgrade) { u.oldRegister(s, "desk") }, settle,
			func(u *upgrade) { u.oldRegister(twin, "phone") },
			func(u *upgrade) { u.oldRegister(next, "table") },
		}, next, "table"},
		"taken before": {[]func(u *upgrade){
			lose, settle,
			func(u *upgrade) { u.oldRegister(twin, "phone") },
			func(u *upgrade) { u.oldRegister(next, "table") },
		}, next, "table"},
		"settled before": {[]func(u *upgrade){
			func(u *upgrade) { u.oldRegister(twin, "phone") }, settle,
			func(u *upgrade) { u.oldRegister(next, "table") },
		}, next, "table"},
		"one process": {[]func(u *upgrade){
			func(u *upgrade) { u.oldRegister(twin, "phone") }, settle,
			func(u *upgrade) { u.oldRegister(s, "table") },
		}, s, "table"},
	} {
		for _, last := range []store.Session{twin, tc.other} {
			t.Run(name+", last "+last.ID, func(t *testing.T) {
				u := newUpgrade(t)
				for _, step := range tc.steps {
					step(u)
				}
				u.oldListen(last, 0)
				u.forward()
				gone, address := tc.other, "phone@ld01"
				if last == tc.other {
					gone, address = twin, tc.label+"@ld01"
				}
				u.lives(last, address)
				_, ids := u.folded()
				eq(t, len(slices.DeleteFunc(ids, func(id string) bool { return id != "s1@ld01" })), 1)
				want := store.ErrTaken
				if gone.Process == last.Process {
					// It is the live one until that ends.
					u.end(last)
					want = store.ErrNoSession
				}
				u.loss(gone, want)
				u.loss(on(gone.Host, last.ID, gone.Process), want)
			})
		}
	}
}

// R-BYLF-AZSZ
func TestGoingBack(t *testing.T) {
	u := newUpgrade(t)
	// One has been there from the release before on.
	veteran, sender := on("ld01", "s0", "p0"), on("ld09", "sender", "p9")
	u.oldRegister(veteran, "veteran")
	u.oldRegister(sender, "sender")
	confirmed := map[store.Session]int64{veteran: u.oldSend(sender, "veteran@ld01", "first")}
	u.oldListen(veteran, confirmed[veteran])
	u.oldSend(sender, "veteran@ld01", "second")
	u.forward()

	// A name whose earlier holders left both kinds of messages.
	for _, id := range []string{"e1", "e2"} {
		earlier := on("ld01", id, "p1")
		u.register(earlier, "reviewer")
		u.listen(earlier, u.send(sender, "reviewer", "confirmed by "+id))
		u.send(sender, "reviewer", "unread by "+id)
		u.end(earlier)
	}
	plain, renamed, late, swapped, respelled, resumed := on("ld01", "s1", "p1"), on("ld01", "s2", "p2"), on("ld01", "s3", "p3"), on("ld01", "s4", "p4"), on("LD02", "S5", "p5"), on("ld01", "s6", "p6")
	u.register(plain, "reviewer")
	u.register(renamed, "before")
	u.register(late, "")
	u.register(swapped, "other")
	u.register(on("ld02", "s5", "p5"), "Phone")
	u.register(on("ld01", "s6", "p0"), "desk")
	u.send(sender, "desk", "for the process before")
	u.register(resumed, "")
	sessions := []store.Session{plain, renamed, late, swapped, respelled, resumed}
	for _, s := range sessions {
		confirmed[s] = u.send(sender, s.ID+"@"+s.Host, "one")
		u.send(sender, s.ID+"@"+s.Host, "two")
		u.listen(s, confirmed[s])
	}
	u.register(renamed, "after")
	u.register(late, "late")
	// The name it takes was held, had messages and is the one another gave up.
	u.register(swapped, "before")
	u.register(respelled, "phone")
	for _, s := range sessions {
		u.send(sender, s.ID+"@"+s.Host, "three")
	}
	unnamed := on("ld01", "s7", "p7")
	u.register(unnamed, "")
	u.send(sender, "s7", "for s7")
	u.watch(plain, "s7")
	u.end(unnamed)
	u.register(unnamed, "")
	want := slices.DeleteFunc(u.all(), func(a store.Address) bool { return a.Name == "" })

	u.back()
	eq(t, u.oldList(), want)
	holds := func(s store.Session, address string, unread ...string) {
		t.Helper()
		// A confirmation repeated is taken, and changes nothing.
		for range 2 {
			got, messages := u.oldUnconfirmed(s)
			eq(t, got, address)
			eq(t, messages, unread)
			u.oldListen(s, confirmed[s])
		}
	}
	holds(veteran, "veteran@ld01", "second")
	holds(sender, "sender@ld09")
	holds(plain, "reviewer@ld01", "two", "three", fmt.Sprintf(store.ExitText, "s7@ld01", "s7"))
	holds(renamed, "after@ld01", "two", "three")
	holds(late, "late@ld01", "two", "three")
	holds(swapped, "before@ld01", "two", "three")
	holds(respelled, "phone@LD02", "two", "three")
	holds(resumed, "desk@ld01", "two", "three")

	// Every kind of write goes on there, on names of either release.
	next := on("ld01", "n1", "p1")
	u.oldRegister(next, "other")
	holds(next, "other@ld01")
	u.oldRegister(next, "new")
	holds(next, "new@ld01")
	u.oldSend(next, "other@ld01", "to a name that ended")
	u.oldEnd(resumed)
	u.oldRegister(on("ld01", "s6", "again"), "")
	address, _ := u.oldUnconfirmed(on("ld01", "s6", "again"))
	eq(t, address, "desk@ld01")
	u.oldRegister(unnamed, "late")
	u.oldRegister(late, "late")
	u.oldRegister(plain, "")
	u.oldSend(plain, "after@ld01", "four")
	holds(renamed, "after@ld01", "two", "three", "four")
	u.oldEnd(on("ld01", "", "p2"))
	u.oldRegister(unnamed, "of-s7")
	holds(unnamed, "of-s7@ld01")
}

// What Settle has made whole is found by the release before too.
// R-BYLF-AZSZ
func TestGoingBackSettled(t *testing.T) {
	u := newUpgrade(t)
	u.forward()
	sender, joined := on("ld09", "sender", "p9"), on("ld01", "s1", "p1")
	u.register(sender, "sender")
	u.register(joined, "")
	one := u.send(sender, "s1", "one")
	u.send(sender, "s1", "two")
	u.listen(joined, one)
	u.back()
	u.oldRegister(joined, "reviewer")
	u.oldSend(sender, "reviewer@ld01", "three")
	ended, loser, twin := on("ld01", "s2", "p2"), on("ld01", "s3", "p3"), on("ld01", "s4", "p4")
	u.oldRegister(ended, "gone")
	u.oldSend(sender, "gone@ld01", "for nobody")
	u.oldEnd(ended)
	u.oldRegister(loser, "Desk")
	u.oldSend(sender, "Desk@ld01", "for the one without a name")
	u.oldRegister(twin, "desk")
	u.oldSend(sender, "desk@ld01", "for the one with it")
	u.forward()
	want := slices.DeleteFunc(u.all(), func(a store.Address) bool { return a.Name == "" })

	u.back()
	eq(t, u.oldList(), want)
	holds := func(s store.Session, address string, unread ...string) {
		t.Helper()
		got, messages := u.oldUnconfirmed(s)
		eq(t, got, address)
		eq(t, messages, unread)
	}
	holds(joined, "reviewer@ld01", "two", "three")
	u.oldListen(joined, one)
	holds(twin, "desk@ld01", "for the one with it")
	u.oldRegister(ended, "")
	holds(ended, "gone@ld01")
	// The one that lost its name there gets it back, and now the other loses it.
	u.oldRegister(loser, "")
	u.forward()
	u.lives(loser, "Desk@ld01", "for the one without a name")
	u.lives(twin, "s4@ld01", "for the one with it")
}
