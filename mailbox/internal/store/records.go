package store

import (
	"context"
	"database/sql"
	"errors"
)

// row is a row of addresses, a mailbox and the name it is listed under. One that
// no name belongs to has no user.
type row struct {
	id                                        int64
	user, name, host, session, process, state string
	heard, first, confirmed                   int64
	todo                                      int
}

const (
	rowColumns = "a.id, a.user, a.name, a.host, COALESCE(a.session, ''), COALESCE(a.process, ''), a.state, a.heard, a.first, a.confirmed, a.todo"
	selectRow  = "SELECT " + rowColumns + " FROM addresses a"
	selectLive = "SELECT " + rowColumns + ", s.number, s.user, s.host, s.id, s.process FROM sessions s JOIN addresses a ON a.id = s.mailbox"
)

func (r *row) fields() []any {
	return []any{&r.id, &r.user, &r.name, &r.host, &r.session, &r.process, &r.state, &r.heard, &r.first, &r.confirmed, &r.todo}
}

// findRow returns the first row of a query, or one without an id.
func findRow(ctx context.Context, tx *sql.Tx, query string, args ...any) (row, error) {
	found, err := collect(ctx, tx, func(rows *sql.Rows, to *row) error { return rows.Scan(to.fields()...) }, query+" LIMIT 1", args...)
	if err != nil || len(found) == 0 {
		return row{}, err
	}
	return found[0], nil
}

// named finds the row of a name on a host.
func named(ctx context.Context, tx *sql.Tx, user, host, name string) (row, error) {
	return findRow(ctx, tx, selectRow+" WHERE a.user = ? AND a.host = ? COLLATE NOCASE AND a.name = ? COLLATE NOCASE", user, host, name)
}

// live is a live session and its mailbox.
type live struct {
	Session
	number int64
	box    row
}

func (l live) address() string {
	a := Address{Host: l.Host, Session: l.ID}
	if l.box.user != "" {
		a.Name = l.box.name
	}
	return a.String()
}

func sessions(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]live, error) {
	return collect(ctx, tx, func(rows *sql.Rows, to *live) error {
		return rows.Scan(append(to.box.fields(), &to.number, &to.User, &to.Host, &to.ID, &to.Process)...)
	}, query, args...)
}

// ofID finds the session that has the id on the host, from whatever process.
func ofID(ctx context.Context, tx *sql.Tx, s Session) ([]live, error) {
	return sessions(ctx, tx, selectLive+" WHERE s.user = ? AND s.host = ? COLLATE NOCASE AND s.key = ?", s.User, s.Host, fold(s.ID))
}

// registered spells the host and the id as they were last registered. Without a
// live session that is how the id is noted with its last name, if it ever had one.
func registered(ctx context.Context, tx *sql.Tx, s Session) (Session, error) {
	found, err := ofID(ctx, tx, s)
	if err != nil {
		return s, err
	}
	if len(found) > 0 {
		return found[0].Session, nil
	}
	err = tx.QueryRowContext(ctx, "SELECT host, session FROM names INDEXED BY names_key WHERE user = ? AND host = ? COLLATE NOCASE AND key = ? ORDER BY session <> ? LIMIT 1",
		s.User, s.Host, fold(s.ID), s.ID).Scan(&s.Host, &s.ID)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return s, err
}

// caller finds the live session that calls, or says why it is not live.
func caller(ctx context.Context, tx *sql.Tx, s Session) (live, error) {
	found, err := ofID(ctx, tx, s)
	if err != nil {
		return live{}, err
	}
	for _, l := range found {
		if l.Process == s.Process {
			return l, nil
		}
	}
	var taken bool
	err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM taken WHERE user = ? AND host = ? COLLATE NOCASE AND key = ? AND process = ?)",
		s.User, s.Host, fold(s.ID), s.Process).Scan(&taken)
	switch {
	case err != nil:
		return live{}, err
	case taken:
		return live{}, ErrTaken
	default:
		return live{}, ErrNoSession
	}
}

// reach finds the live sessions at an address: those that hold the name or, when
// there are none, those that have the id. It stops at two.
func reach(ctx context.Context, tx *sql.Tx, user string, to address) ([]live, error) {
	byName, byID, args := selectLive+" WHERE a.user = ? AND a.name = ? COLLATE NOCASE AND a.session IS NOT NULL", selectLive+" WHERE s.user = ? AND s.key = ?", []any{user, fold(to.label)}
	if to.host != "" {
		byName, byID, args = byName+" AND a.host = ? COLLATE NOCASE", byID+" AND s.host = ? COLLATE NOCASE", append(args, to.host)
	}
	found, err := sessions(ctx, tx, byName+" LIMIT 2", args...)
	if err != nil || len(found) > 0 {
		return found, err
	}
	return sessions(ctx, tx, byID+" LIMIT 2", args...)
}

// heard notes that the session was heard from.
func heard(ctx context.Context, tx *sql.Tx, l live, now int64) error {
	return exec(ctx, tx, "UPDATE addresses SET heard = ? WHERE id = ?", now, l.box.id)
}

// hide takes the name from a row, which the release before then no longer sees.
func hide(ctx context.Context, tx *sql.Tx, id int64, todo int) error {
	if err := exec(ctx, tx, "UPDATE addresses SET user = '', name = id, host = '', session = NULL, process = NULL WHERE id = ?", id); err != nil {
		return err
	}
	return mark(ctx, tx, id, todo)
}

// hold lists the session's mailbox under the name, which no other row has.
func hold(ctx context.Context, tx *sql.Tx, id int64, s Session, name string, todo int) error {
	if err := exec(ctx, tx, "UPDATE addresses SET user = ?, name = ?, host = ?, session = ?, process = ? WHERE id = ?",
		s.User, name, s.Host, s.ID, s.Process, id); err != nil {
		return err
	}
	return mark(ctx, tx, id, todo)
}

// mark says what Settle has to do with a row, after every change of its session.
func mark(ctx context.Context, tx *sql.Tx, id int64, todo int) error {
	return exec(ctx, tx, "UPDATE addresses SET todo = ? WHERE id = ?", todo, id)
}

// take notes that another session took the place of this one.
func take(ctx context.Context, tx *sql.Tx, s Session) error {
	return exec(ctx, tx, "INSERT OR REPLACE INTO taken (user, host, session, process, key) VALUES (?, ?, ?, ?, ?)", s.User, s.Host, s.ID, s.Process, fold(s.ID))
}

// untake forgets that the session was taken, in every spelling, since it is live.
func untake(ctx context.Context, tx *sql.Tx, s Session) error {
	return exec(ctx, tx, "DELETE FROM taken WHERE user = ? AND host = ? COLLATE NOCASE AND key = ? AND process = ?", s.User, s.Host, fold(s.ID), s.Process)
}

// lose notes the session that lost a name or an id, whose id is nil when it is
// not known. The latest has the highest number.
func lose(ctx context.Context, tx *sql.Tx, user, label, host string, session any, holder int64) error {
	if err := exec(ctx, tx, "DELETE FROM lost WHERE user = ? AND label = ? COLLATE NOCASE AND host = ? COLLATE NOCASE", user, label, host); err != nil {
		return err
	}
	return exec(ctx, tx, "INSERT INTO lost (user, label, host, session, holder) VALUES (?, ?, ?, ?, ?)", user, label, host, session, holder)
}

// over takes the session out of the live ones, with the watches it set, and makes
// those set on it due.
func over(ctx context.Context, tx *sql.Tx, l live) error {
	if err := exec(ctx, tx, "DELETE FROM watches WHERE watcher = ?", l.number); err != nil {
		return err
	}
	// The address may have been registered in another spelling since it was watched.
	// Two names that differ in case only are there just while Settle runs.
	if err := exec(ctx, tx, `UPDATE watches SET session = ?, address = CASE WHEN named THEN COALESCE((SELECT a.name || '@' || a.host FROM addresses a WHERE a.user = ?
		AND a.host = substr(watches.address, instr(watches.address, '@') + 1) COLLATE NOCASE AND a.name = substr(watches.address, 1, instr(watches.address, '@') - 1) COLLATE NOCASE
		ORDER BY a.name || '@' || a.host <> watches.address LIMIT 1), address) ELSE ? END WHERE watched = ?`,
		l.ID, l.User, Address{Host: l.Host, Session: l.ID}.String(), l.number); err != nil {
		return err
	}
	if err := exec(ctx, tx, "DELETE FROM sessions WHERE number = ?", l.number); err != nil {
		return err
	}
	if !isName(l.ID) {
		return nil
	}
	return lose(ctx, tx, l.User, l.ID, l.Host, l.ID, l.number)
}

// drop ends the session and gives up its name. Its unread messages are still to
// be deleted.
func drop(ctx context.Context, tx *sql.Tx, l live) error {
	if err := over(ctx, tx, l); err != nil {
		return err
	}
	if l.box.user == "" {
		return mark(ctx, tx, l.box.id, unread)
	}
	if err := lose(ctx, tx, l.User, l.box.name, l.Host, l.ID, l.number); err != nil {
		return err
	}
	if err := exec(ctx, tx, "UPDATE addresses SET state = ?, session = NULL, process = NULL WHERE id = ?", Ended, l.box.id); err != nil {
		return err
	}
	// Who held the row before the release before changed it is still to be found.
	if l.box.todo == changed {
		return nil
	}
	return mark(ctx, tx, l.box.id, unread)
}
