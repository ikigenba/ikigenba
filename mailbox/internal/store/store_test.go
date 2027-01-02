package store_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

const silent = time.Hour

// deadline fails a test that waits for something it started.
const deadline = 10 * time.Second

// fixture is a store over a database of its own, with a clock the test sets.
type fixture struct {
	*store.Store
	t   *testing.T
	d   *db.DB
	now time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, now: time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return f.now }
	d, err := db.Open(t.Context(), db.Config{Path: filepath.Join(t.TempDir(), "mailbox.db"), Migrations: mailbox.Migrations(), Now: clock, Service: "mailbox", Stderr: io.Discard})
	ok(t, err)
	t.Cleanup(func() { ok(t, d.Close()) })
	f.d, f.Store = d, store.New(d, store.Config{Now: clock, Silent: silent})
	return f
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func eq[T any](t *testing.T, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v; want %+v", got, want)
	}
}

func errIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got error %v; want %v", err, want)
	}
}

// on is a session of the user ann.
func on(host, id, process string) store.Session {
	return store.Session{User: "ann", Host: host, ID: id, Process: process}
}

func (f *fixture) register(s store.Session, name string) string {
	f.t.Helper()
	address, held, err := f.Register(f.t.Context(), s, name)
	ok(f.t, err)
	eq(f.t, held, "")
	return address
}

func (f *fixture) end(s store.Session) {
	f.t.Helper()
	ok(f.t, f.End(f.t.Context(), s))
}

func (f *fixture) send(s store.Session, to, text string) int64 {
	f.t.Helper()
	_, number, err := f.Send(f.t.Context(), s, to, text)
	ok(f.t, err)
	return number
}

func (f *fixture) watch(s store.Session, to string) {
	f.t.Helper()
	ok(f.t, f.Watch(f.t.Context(), s, to))
}

func (f *fixture) listen(s store.Session, confirm int64) {
	f.t.Helper()
	ok(f.t, f.Listen(f.t.Context(), s, confirm))
}

func (f *fixture) unconfirmed(s store.Session, after int64) []store.Message {
	f.t.Helper()
	messages, err := f.Unconfirmed(f.t.Context(), s, after)
	ok(f.t, err)
	return messages
}

// at is the record of one address of ann.
func (f *fixture) at(address string) store.Address {
	f.t.Helper()
	label, host, _ := strings.Cut(address, "@")
	list, _, err := f.List(f.t.Context(), "ann", store.Filter{Name: label, Host: host, All: true}, store.Address{}, 1)
	ok(f.t, err)
	if len(list) != 1 {
		f.t.Fatalf("%s is not listed", address)
	}
	return list[0]
}

// loss is the error the calls of a session that is not live give.
func (f *fixture) loss(s store.Session, want error) {
	f.t.Helper()
	_, _, err := f.Send(f.t.Context(), s, "nobody", "late")
	errIs(f.t, err, want)
	errIs(f.t, f.Watch(f.t.Context(), s, "nobody"), want)
	errIs(f.t, f.Listen(f.t.Context(), s, 0), want)
	_, err = f.Unconfirmed(f.t.Context(), s, 0)
	errIs(f.t, err, want)
}

func closed(changed <-chan struct{}) bool {
	select {
	case <-changed:
		return true
	default:
		return false
	}
}

func spelled(addresses []store.Address) []string {
	var list []string
	for _, a := range addresses {
		list = append(list, a.String())
	}
	return list
}

func texts(messages []store.Message) []string {
	var list []string
	for _, m := range messages {
		list = append(list, m.Text)
	}
	return list
}

const (
	_        = store.BatchSize
	_ string = store.Registered
	_ string = store.Listening
	_ string = store.Silent
	_ string = store.Ended
	_ string = store.Service
	_ string = store.Unreachable
	_ string = store.ExitText
	_ string = store.ExitUnknown
)

// R-BJYM-PQWN
func TestNames(t *testing.T) {
	eq(t, store.BatchSize, 4)
	eq(t, []string{store.Registered, store.Listening, store.Silent, store.Ended, store.Service}, []string{"registered", "listening", "silent", "ended", "mailbox-service"})
	for text, verbs := range map[string]int{store.Unreachable: 0, store.ExitText: 2, store.ExitUnknown: 1} {
		if text == "" || strings.Contains(text, "\n") || strings.Count(text, "%s") != verbs {
			t.Errorf("%q does not hold %d verbs on one line", text, verbs)
		}
	}
	all := []error{store.ErrNoSession, store.ErrTaken, store.ErrNeedsName, store.ErrNoAddress, store.ErrAmbiguous, store.ErrConfirm, store.ErrUnreachable}
	for i, err := range all {
		if err == nil {
			t.Fatalf("error %d is nil", i)
		}
		for j, other := range all {
			if i != j && errors.Is(err, other) {
				t.Errorf("error %v is %v", err, other)
			}
		}
	}
	eq(t, fields(reflect.TypeFor[store.HeldError]()), []string{"Session string", "Process string"})
	var _ error = &store.HeldError{}
}

func fields(typ reflect.Type) []string {
	var list []string
	for i := range typ.NumField() {
		list = append(list, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	return list
}

// R-BL6J-3INC
func TestTypes(t *testing.T) {
	for typ, want := range map[reflect.Type][]string{
		reflect.TypeFor[store.Config]():  {"Now func() time.Time", "Silent time.Duration"},
		reflect.TypeFor[store.Session](): {"User string", "Host string", "ID string", "Process string"},
		reflect.TypeFor[store.Address](): {"Name string", "Host string", "Session string", "State string", "LastHeard time.Time"},
		reflect.TypeFor[store.Exit]():    {"Address string", "Session string"},
		reflect.TypeFor[store.Message](): {"Number int64", "From string", "Sent time.Time", "Text string", "Exit *store.Exit"},
		reflect.TypeFor[store.Filter]():  {"State string", "Host string", "Name string", "All bool"},
	} {
		eq(t, fields(typ), want)
	}
	funcs := struct {
		build func(d *db.DB, cfg store.Config) *store.Store
		spell func(store.Address) string
	}{store.New, store.Address.String}
	f := newFixture(t)
	if funcs.build(f.d, store.Config{Now: time.Now, Silent: silent}) == nil {
		t.Error("New returned nil")
	}
	eq(t, funcs.spell(store.Address{Name: "reviewer", Host: "ld01", Session: "s1"}), "reviewer@ld01")
	eq(t, funcs.spell(store.Address{Host: "ld01", Session: "s1"}), "s1@ld01")

	s, gone := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	f.register(s, "")
	f.register(gone, "reviewer")
	list, _, err := f.List(t.Context(), "ann", store.Filter{All: true}, store.Address{}, 2)
	ok(t, err)
	eq(t, list, []store.Address{
		{Name: "reviewer", Host: "ld01", Session: "s2", State: store.Registered, LastHeard: f.now},
		{Host: "ld01", Session: "s1", State: store.Registered, LastHeard: f.now},
	})
	f.watch(s, "reviewer")
	f.send(gone, "s1", "plain")
	f.end(gone)
	eq(t, f.at("reviewer@ld01"), store.Address{Name: "reviewer", Host: "ld01", State: store.Ended, LastHeard: f.now})
	messages := f.unconfirmed(s, 0)
	eq(t, len(messages), 2)
	eq(t, messages[0].Exit, nil)
	eq(t, messages[1].Exit, &store.Exit{Address: "reviewer@ld01", Session: "s2"})
}

// R-BMEF-HAE1
func TestMethods(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	// The declared signatures, each given the method.
	api := struct {
		settle      func(ctx context.Context) error
		register    func(ctx context.Context, s store.Session, name string) (address, held string, err error)
		end         func(ctx context.Context, s store.Session) error
		send        func(ctx context.Context, s store.Session, to, text string) (address string, number int64, err error)
		watch       func(ctx context.Context, s store.Session, to string) error
		list        func(ctx context.Context, user string, f store.Filter, after store.Address, limit int) (addresses []store.Address, more bool, err error)
		matches     func(ctx context.Context, user, to, after string, limit int) (addresses []store.Address, more bool, err error)
		listen      func(ctx context.Context, s store.Session, confirm int64) error
		unconfirmed func(ctx context.Context, s store.Session, after int64) ([]store.Message, error)
		await       func(s store.Session) (changed <-chan struct{}, release func())
	}{f.Settle, f.Register, f.End, f.Send, f.Watch, f.List, f.Matches, f.Listen, f.Unconfirmed, f.Await}
	s, other := on("ld01", "s1", "p1"), on("ld02", "s1", "p1")
	address, held, err := api.register(ctx, s, "reviewer")
	ok(t, err)
	eq(t, []string{address, held}, []string{"reviewer@ld01", ""})
	eq(t, f.register(other, ""), "s1@ld02")

	// A message goes to one session, whose own address the answer gives.
	address, number, err := api.send(ctx, s, "s1@ld02", "one")
	ok(t, err)
	eq(t, address, "s1@ld02")
	address, _, err = api.send(ctx, other, "s1@ld01", "two")
	ok(t, err)
	eq(t, address, "reviewer@ld01")
	messages, err := api.unconfirmed(ctx, other, number-1)
	ok(t, err)
	eq(t, messages, []store.Message{{Number: number, From: "reviewer@ld01", Sent: f.now, Text: "one"}})
	ok(t, api.listen(ctx, other, 0))
	eq(t, len(f.unconfirmed(other, 0)), 1)
	ok(t, api.listen(ctx, other, number))
	eq(t, len(f.unconfirmed(other, 0)), 0)
	ok(t, api.watch(ctx, other, "reviewer"))
	changed, release := api.await(other)
	eq(t, closed(changed), false)
	release()
	matches, more, err := api.matches(ctx, "ann", "s1", "", 1)
	ok(t, err)
	eq(t, spelled(matches), []string{"reviewer@ld01"})
	eq(t, more, true)

	// There is nothing to settle in what this store wrote.
	before, more, err := api.list(ctx, "ann", store.Filter{All: true}, store.Address{}, 3)
	ok(t, err)
	eq(t, more, false)
	eq(t, spelled(before), []string{"reviewer@ld01", "s1@ld02"})
	ok(t, api.settle(ctx))
	after, _, err := api.list(ctx, "ann", store.Filter{All: true}, store.Address{}, 3)
	ok(t, err)
	eq(t, after, before)
	eq(t, texts(f.unconfirmed(s, 0)), []string{"two"})
	eq(t, len(f.unconfirmed(other, 0)), 0)
	f.end(s)
	eq(t, len(f.unconfirmed(other, 0)), 1)

	// An empty name is the last one, of that user, host and session id alone.
	abe := store.Session{User: "abe", Host: "ld01", ID: "s1", Process: "p2"}
	eq(t, f.register(abe, "editor"), "editor@ld01")
	resumed := on("ld01", "s1", "p2")
	eq(t, f.register(resumed, ""), "reviewer@ld01")
	eq(t, f.register(resumed, "planner"), "planner@ld01")
	eq(t, f.register(s, ""), "planner@ld01")
	eq(t, f.register(abe, ""), "editor@ld01")
	f.end(s)
	eq(t, f.register(on("ld02", "s1", "p9"), ""), "s1@ld02")
	holder := on("ld01", "s2", "p2")
	f.register(holder, "Planner")
	for _, process := range []string{"p1", "p2"} {
		address, held, err = api.register(ctx, on("ld01", "s1", process), "")
		ok(t, err)
		eq(t, []string{address, held}, []string{"s1@ld01", "Planner@ld01"})
	}
	f.end(holder)
	eq(t, f.register(resumed, ""), "Planner@ld01")

	// An empty ID ends every session of that user, host and process.
	f.register(on("ld01", "a", "many"), "a")
	f.register(on("ld01", "b", "many"), "")
	f.register(on("ld01", "c", "one"), "c")
	f.register(on("ld02", "d", "many"), "d")
	bob := store.Session{User: "bob", Host: "ld01", ID: "a", Process: "many"}
	f.register(bob, "a")
	ok(t, api.end(ctx, on("ld01", "", "many")))
	f.loss(on("ld01", "a", "many"), store.ErrNoSession)
	f.loss(on("ld01", "b", "many"), store.ErrNoSession)
	f.listen(on("ld01", "c", "one"), 0)
	f.listen(on("ld02", "d", "many"), 0)
	f.listen(bob, 0)
}

// R-BNMB-V24Q
func TestErrors(t *testing.T) {
	t.Run("taken", func(t *testing.T) {
		f := newFixture(t)
		first, cleared, resumed := on("ld01", "s1", "p1"), on("ld01", "s2", "p1"), on("ld01", "S2", "p2")
		f.register(first, "reviewer")
		f.register(cleared, "Reviewer")
		f.loss(first, store.ErrTaken)
		f.register(resumed, "")
		f.loss(cleared, store.ErrTaken)
		// Nothing that happens to the name or the id afterwards takes it back.
		f.end(first)
		f.register(resumed, "planner")
		f.end(resumed)
		f.loss(resumed, store.ErrNoSession)
		f.Store = store.New(f.d, store.Config{Now: func() time.Time { return f.now }, Silent: silent})
		f.loss(first, store.ErrTaken)
		f.loss(cleared, store.ErrTaken)
		// Registering again does, and an end after it leaves none.
		f.register(on("LD01", "S1", "p1"), "")
		f.end(first)
		f.loss(first, store.ErrNoSession)
		f.loss(cleared, store.ErrTaken)
		// Without a name too the id is taken.
		f.register(on("ld03", "s3", "p1"), "")
		f.register(on("ld03", "s3", "p2"), "")
		f.loss(on("ld03", "s3", "p1"), store.ErrTaken)
	})
	t.Run("no session", func(t *testing.T) {
		f := newFixture(t)
		s := on("ld01", "s1", "p1")
		f.loss(s, store.ErrNoSession)
		f.register(s, "reviewer")
		for _, stranger := range []store.Session{on("ld01", "s1", "p2"), on("ld01", "s1", "P1"), on("ld02", "s1", "p1"), on("ld01", "s2", "p1"), {User: "bob", Host: "ld01", ID: "s1", Process: "p1"}} {
			f.loss(stranger, store.ErrNoSession)
		}
		f.end(s)
		f.loss(s, store.ErrNoSession)
	})
	t.Run("register", func(t *testing.T) {
		f := newFixture(t)
		nameless, long := on("ld01", "a b", "p1"), on("ld01", strings.Repeat("a", 65), "p1")
		for _, s := range []store.Session{nameless, long, on("ld01", "é", "p1"), on("ld01", "a@b", "p1")} {
			_, _, err := f.Register(t.Context(), s, "")
			errIs(t, err, store.ErrNeedsName)
			f.loss(s, store.ErrNoSession)
		}
		f.register(nameless, "reviewer")
		f.register(on("ld01", strings.Repeat("a", 64), "p2"), "")
		for _, s := range []store.Session{on("ld01", "s2", "p2"), on("ld01", "s2", "P1")} {
			_, _, err := f.Register(t.Context(), s, "REVIEWER")
			var held *store.HeldError
			if !errors.As(err, &held) {
				t.Fatalf("got error %v; want a HeldError", err)
			}
			eq(t, *held, store.HeldError{Session: "a b", Process: "p1"})
			f.loss(s, store.ErrNoSession)
		}
		// Its last name is held by another, so it has none to come back to.
		f.end(nameless)
		f.register(on("ld01", "s2", "p2"), "reviewer")
		_, _, err := f.Register(t.Context(), nameless, "")
		errIs(t, err, store.ErrNeedsName)
	})
	t.Run("address", func(t *testing.T) {
		f := newFixture(t)
		s := on("ld01", "s1", "p1")
		f.register(s, "reviewer")
		f.register(on("ld03", "s3", "p1"), "ended")
		f.end(on("ld03", "s3", "p1"))
		f.register(store.Session{User: "bob", Host: "ld01", ID: "s9", Process: "p1"}, "secret")
		for _, to := range []string{"builder", "builder@ld01", "reviewer@ld02", "secret", "s9@ld01", "ended", "s3@ld03"} {
			_, _, err := f.Send(t.Context(), s, to, "text")
			errIs(t, err, store.ErrNoAddress)
		}
		f.register(on("ld02", "s1", "p2"), "Reviewer")
		for _, to := range []string{"reviewer", "s1"} {
			_, _, err := f.Send(t.Context(), s, to, "text")
			errIs(t, err, store.ErrAmbiguous)
			errIs(t, f.Watch(t.Context(), s, to), store.ErrAmbiguous)
		}
	})
	t.Run("confirm", func(t *testing.T) {
		f := newFixture(t)
		s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p1")
		f.register(s, "reviewer")
		f.register(other, "builder")
		own, foreign := f.send(other, "reviewer", "one"), f.send(s, "builder", "two")
		f.send(other, "reviewer", "three")
		for _, confirm := range []int64{foreign, foreign + 2, -1} {
			errIs(t, f.Listen(t.Context(), s, confirm), store.ErrConfirm)
		}
		// Another name leaves the session its messages, and an end does not.
		f.listen(s, own)
		f.register(s, "planner")
		f.listen(s, own)
		f.end(s)
		f.register(s, "planner")
		errIs(t, f.Listen(t.Context(), s, own), store.ErrConfirm)
		f.end(s)
		f.register(on("ld01", "s3", "p3"), "planner")
		errIs(t, f.Listen(t.Context(), on("ld01", "s3", "p3"), own), store.ErrConfirm)
	})
	t.Run("unreachable", func(t *testing.T) {
		f := newFixture(t)
		s := on("ld01", "s1", "p1")
		f.register(s, "reviewer")
		ctx := t.Context()
		calls := map[string]func() error{
			"Settle":      func() error { return f.Settle(ctx) },
			"Register":    func() error { _, _, err := f.Register(ctx, s, "builder"); return err },
			"End":         func() error { return f.End(ctx, s) },
			"Send":        func() error { _, _, err := f.Send(ctx, s, "reviewer", "text"); return err },
			"Watch":       func() error { return f.Watch(ctx, s, "reviewer") },
			"List":        func() error { _, _, err := f.List(ctx, "ann", store.Filter{}, store.Address{}, 1); return err },
			"Matches":     func() error { _, _, err := f.Matches(ctx, "ann", "reviewer", "", 1); return err },
			"Listen":      func() error { return f.Listen(ctx, s, 0) },
			"Unconfirmed": func() error { _, err := f.Unconfirmed(ctx, s, 0); return err },
		}
		f.d.SetFailing(true)
		for name, call := range calls {
			if err := call(); !errors.Is(err, store.ErrUnreachable) {
				t.Errorf("%s: got error %v", name, err)
			}
		}
		f.d.SetFailing(false)
		f.listen(s, 0)
		ok(t, f.d.Close())
		for name, call := range calls {
			if err := call(); !errors.Is(err, store.ErrUnreachable) {
				t.Errorf("%s on a closed database: got error %v", name, err)
			}
		}
	})
}

// R-BOU8-8TVF
func TestList(t *testing.T) {
	f := newFixture(t)
	// The ones in want that begin with a + are sessions without a name. What stands
	// before the @ is ordered by itself, so a label comes before its continuations.
	want := []string{"1st@ld01", "+9c@ld01", "Ab@ld05", "a-b@ld01", "a.b@LD02", "a.b@ld01", "a.b@ld03", "+a5@ld01", "a_b@ld01", "ab@ld01", "ab@ld010", "+ab@ld02", "abc@ld01", "abc-d@ld01", "+axb@ld02"}
	var all, names []string
	for i := range want {
		// Registered in another order than they are listed in.
		address, unnamed := strings.CutPrefix(want[(i*7+3)%len(want)], "+")
		name, host, _ := strings.Cut(address, "@")
		if unnamed {
			f.register(on(host, name, name), "")
		} else {
			f.register(on(host, name+" ", name), name)
		}
	}
	for _, address := range want {
		address, unnamed := strings.CutPrefix(address, "+")
		all = append(all, address)
		if !unnamed {
			names = append(names, address)
		}
	}
	f.register(store.Session{User: "bob", Host: "ld01", ID: "s", Process: "p"}, "ab")
	f.register(store.Session{User: "bob", Host: "ld01", ID: "t", Process: "p"}, "")
	over := on("ld01", "over", "p")
	f.register(over, "")
	f.end(over)

	list := func(filter store.Filter, after store.Address, limit int) ([]string, bool) {
		t.Helper()
		got, more, err := f.List(t.Context(), "ann", filter, after, limit)
		ok(t, err)
		return spelled(got), more
	}
	for _, tc := range []struct {
		all  bool
		want []string
	}{{true, all}, {false, names}} {
		for limit := 1; limit <= len(tc.want)+1; limit++ {
			var after store.Address
			for from := 0; from < len(tc.want); from += limit {
				to := min(from+limit, len(tc.want))
				got, more, err := f.List(t.Context(), "ann", store.Filter{All: tc.all}, after, limit)
				ok(t, err)
				eq(t, spelled(got), tc.want[from:to])
				eq(t, more, to < len(tc.want))
				after = got[len(got)-1]
			}
		}
	}
	got, more := list(store.Filter{}, store.Address{Name: "a.b", Host: "ld011"}, paging.MaxLimit)
	eq(t, got, names[5:])
	eq(t, more, false)
	got, more = list(store.Filter{}, store.Address{Name: "b"}, 1)
	eq(t, got, nil)
	eq(t, more, false)

	for pattern, want := range map[string][]string{
		"abc":    {"abc@ld01"},
		"ab":     {"Ab@ld05", "ab@ld01", "ab@ld010", "ab@ld02"},
		"a*B":    {"Ab@ld05", "a-b@ld01", "a.b@LD02", "a.b@ld01", "a.b@ld03", "a_b@ld01", "ab@ld01", "ab@ld010", "ab@ld02", "axb@ld02"},
		"*b*c*":  {"abc@ld01", "abc-d@ld01"},
		"a_b":    {"a_b@ld01"},
		"a.b":    {"a.b@LD02", "a.b@ld01", "a.b@ld03"},
		"*5":     {"a5@ld01"},
		"a":      nil,
		"a?b":    nil,
		"a[a-z]": nil,
		"[a]b":   nil,
		"a%":     nil,
	} {
		got, more := list(store.Filter{Name: pattern, All: true}, store.Address{}, 20)
		if !slices.Equal(got, want) || more {
			t.Errorf("%s matches %v, more %v; want %v", pattern, got, more, want)
		}
	}
	got, _ = list(store.Filter{Host: "Ld02", All: true}, store.Address{}, 20)
	eq(t, got, []string{"a.b@LD02", "ab@ld02", "axb@ld02"})
	got, _ = list(store.Filter{Host: "ld0*"}, store.Address{}, 20)
	eq(t, got, nil)

	// A page is cut among the addresses that match, whatever lies between.
	f.end(on("ld01", "a-b ", "a-b"))
	f.end(on("ld01", "abc ", "abc"))
	got, more = list(store.Filter{State: store.Ended, All: true}, store.Address{}, 1)
	eq(t, got, []string{"a-b@ld01"})
	eq(t, more, true)
	got, more = list(store.Filter{State: store.Ended, All: true}, store.Address{Name: "a-b", Host: "ld01"}, 1)
	eq(t, got, []string{"abc@ld01"})
	eq(t, more, false)

	// An ended name and a session with that id are two addresses.
	f.register(on("ld01", "abc", "p"), "")
	same, _, err := f.List(t.Context(), "ann", store.Filter{Name: "abc", All: true}, store.Address{}, 20)
	ok(t, err)
	eq(t, same, []store.Address{
		{Name: "abc", Host: "ld01", State: store.Ended, LastHeard: f.now},
		{Host: "ld01", Session: "abc", State: store.Registered, LastHeard: f.now},
	})
	after, _, err := f.List(t.Context(), "ann", store.Filter{Name: "abc", All: true}, same[0], 20)
	ok(t, err)
	eq(t, after, same[1:])
	f.end(on("ld01", "abc", "p"))

	// So are a held name and a session with that id, by the ids of the two, and a
	// page may be cut between them.
	for _, tc := range []struct {
		holder string
		want   []string
	}{{"a", []string{"a", "twice"}}, {"z", []string{"twice", "z"}}} {
		holder, unnamed := on("ld06", tc.holder, "p"), on("ld06", "twice", "p")
		f.register(holder, "twice")
		f.register(unnamed, "")
		var after store.Address
		for i, id := range tc.want {
			got, more, err := f.List(t.Context(), "ann", store.Filter{Name: "twice", All: true}, after, 1)
			ok(t, err)
			eq(t, len(got), 1)
			eq(t, got[0].Session, id)
			eq(t, got[0].Name != "", id == tc.holder)
			eq(t, more, i == 0)
			after = got[0]
		}
		f.end(holder)
		f.end(unnamed)
	}

	// Each state, by what the address counts as now.
	f.now = f.now.Add(silent)
	f.listen(on("ld01", "ab ", "ab"), 0)
	f.listen(on("ld02", "ab", "ab"), 0)
	f.register(on("ld02", "axb", "axb"), "")
	waiting := on("ld03", "a.b ", "a.b")
	f.listen(waiting, 0)
	_, release := f.Await(waiting)
	defer release()
	f.now = f.now.Add(silent - time.Millisecond)
	states := map[string][]string{
		store.Registered: {"axb@ld02"},
		store.Listening:  {"a.b@ld03", "ab@ld01", "ab@ld02"},
		store.Silent:     {"1st@ld01", "9c@ld01", "Ab@ld05", "a.b@LD02", "a.b@ld01", "a5@ld01", "a_b@ld01", "ab@ld010", "abc-d@ld01"},
		store.Ended:      {"a-b@ld01", "abc@ld01", "twice@ld06"},
	}
	for state, want := range states {
		got, more, err := f.List(t.Context(), "ann", store.Filter{State: state, All: true}, store.Address{}, len(want))
		ok(t, err)
		eq(t, spelled(got), want)
		eq(t, more, false)
		for _, a := range got {
			eq(t, a.State, state)
		}
	}
	got, _ = list(store.Filter{State: strings.ToUpper(store.Ended)}, store.Address{}, 20)
	eq(t, got, nil)
	f.now = f.now.Add(time.Millisecond)
	got, more = list(store.Filter{State: store.Listening, All: true}, store.Address{}, 1)
	eq(t, got, []string{"a.b@ld03"})
	eq(t, more, false)
	// The one with the open wait is not among them, old as its record is.
	got, _ = list(store.Filter{State: store.Silent, Host: "ld03"}, store.Address{}, 20)
	eq(t, got, nil)
}

// The largest page is whole.
// R-BOU8-8TVF
func TestListLargestPage(t *testing.T) {
	f := newFixture(t)
	for i := range paging.MaxLimit + 1 {
		f.register(on("ld01", fmt.Sprint(i), "p"), fmt.Sprintf("n%03d", i))
	}
	got, more, err := f.List(t.Context(), "ann", store.Filter{}, store.Address{}, paging.MaxLimit)
	ok(t, err)
	eq(t, len(got), paging.MaxLimit)
	eq(t, more, true)
	got, more, err = f.List(t.Context(), "ann", store.Filter{}, got[len(got)-1], paging.MaxLimit)
	ok(t, err)
	eq(t, spelled(got), []string{"n500@ld01"})
	eq(t, more, false)
}

// R-BQ24-MLM4
func TestMatches(t *testing.T) {
	f := newFixture(t)
	matches := func(to, after string, limit int) ([]store.Address, bool) {
		t.Helper()
		got, more, err := f.Matches(t.Context(), "ann", to, after, limit)
		ok(t, err)
		return got, more
	}
	for _, host := range []string{"ld02", "LD03", "ld010", "ld01"} {
		f.register(on(host, "main", "p"), "")
		f.register(on(host, "s", "p"), "reviewer")
	}
	f.register(on("ld04", "MAIN", "p"), "Builder")
	f.register(on("ld05", "main", "p"), "")
	f.end(on("ld05", "main", "p"))
	f.register(store.Session{User: "bob", Host: "ld06", ID: "main", Process: "p"}, "reviewer")
	for to, want := range map[string][]string{
		"Reviewer": {"reviewer@LD03", "reviewer@ld01", "reviewer@ld010", "reviewer@ld02"},
		"Main":     {"main@LD03", "main@ld01", "main@ld010", "main@ld02", "Builder@ld04"},
		"builder":  {"Builder@ld04"},
		"nobody":   nil,
		"rev*":     nil,
	} {
		for limit := 1; limit <= len(want)+1; limit++ {
			after := ""
			for from := 0; from == 0 || from < len(want); from += limit {
				end := min(from+limit, len(want))
				got, more := matches(to, after, limit)
				if !slices.Equal(spelled(got), want[from:end]) || more != (end < len(want)) {
					t.Fatalf("%s after %q gives %v, more %v; want %v", to, after, spelled(got), more, want[from:end])
				}
				if len(got) > 0 {
					after = got[len(got)-1].Host
				}
			}
		}
	}
	got, _ := matches("s", "ld011", 5)
	eq(t, got, []store.Address{{Name: "reviewer", Host: "ld02", Session: "s", State: store.Registered, LastHeard: f.now}})

	// Who holds the name keeps those with the id out, on a later page too.
	f.register(on("ld01", "n", "p"), "main")
	got, more := matches("main", "", 1)
	eq(t, spelled(got), []string{"main@ld01"})
	eq(t, got[0].Session, "n")
	eq(t, more, false)
	got, _ = matches("main", "ld01", 5)
	eq(t, got, nil)
	f.end(on("ld01", "n", "p"))
	got, _ = matches("main", "ld010", 5)
	eq(t, spelled(got), []string{"main@ld02", "Builder@ld04"})
}

// R-BRA1-0DCT
func TestUnconfirmed(t *testing.T) {
	f := newFixture(t)
	s, other := on("ld01", "s1", "p1"), on("ld02", "s2", "p2")
	f.register(s, "reviewer")
	f.register(other, "builder")
	eq(t, len(f.unconfirmed(s, 0)), 0)

	var want []store.Message
	for i := range 2*store.BatchSize + 1 {
		f.now = f.now.Add(time.Minute)
		text := fmt.Sprintf(" %d\x00\n\"é\u2028 ", i)
		want = append(want, store.Message{Number: f.send(other, "reviewer", text), From: "builder@ld02", Sent: f.now, Text: text})
		f.send(s, "builder", "not for the reviewer")
	}
	var got []store.Message
	for _, size := range []int{store.BatchSize, store.BatchSize, 1, 0} {
		var after int64
		if len(got) > 0 {
			after = got[len(got)-1].Number
		}
		batch := f.unconfirmed(s, after)
		eq(t, len(batch), size)
		got = append(got, batch...)
	}
	eq(t, got, want)

	// What is confirmed is not returned, whatever after says, and a lower
	// confirmation later brings nothing back.
	f.listen(s, want[2].Number)
	eq(t, f.unconfirmed(s, 0), want[3:3+store.BatchSize])
	eq(t, f.unconfirmed(s, want[0].Number), want[3:3+store.BatchSize])
	f.listen(s, want[0].Number)
	f.listen(s, 0)
	eq(t, f.unconfirmed(s, 0), want[3:3+store.BatchSize])

	// They are the session's under every name, one that others had included.
	former := on("ld01", "s3", "p3")
	f.register(former, "planner")
	f.listen(former, f.send(other, "planner", "for the planner before"))
	f.end(former)
	f.register(s, "planner")
	eq(t, f.unconfirmed(s, 0), want[3:3+store.BatchSize])
	f.register(former, "reviewer")
	eq(t, len(f.unconfirmed(former, 0)), 0)
	f.listen(s, want[len(want)-1].Number)
	eq(t, len(f.unconfirmed(s, 0)), 0)
}

// writing is the context of a change to the records. A write asks for its Err
// just before it commits, and early notes that a watch was closed by then. The
// database package may also ask late, from a goroutine of its own, when the
// watches are rightly closed, so a closed one is early only while stored, which
// reads the records, does not find the change.
type writing struct {
	context.Context
	watches []<-chan struct{}
	stored  func() bool
	early   atomic.Bool
}

func (w *writing) Err() error {
	if slices.ContainsFunc(w.watches, closed) && !w.stored() {
		w.early.Store(true)
	}
	return w.Context.Err()
}

// R-BSHX-E53I
func TestAwaitMessage(t *testing.T) {
	f := newFixture(t)
	s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	f.register(s, "reviewer")
	f.register(other, "builder")
	before := f.send(other, "reviewer", "before")
	first, releaseFirst := f.Await(s)
	defer releaseFirst()
	second, releaseSecond := f.Await(on("LD01", "S1", "p1"))
	defer releaseSecond()

	// None of this brings the session a message or ends it.
	f.listen(s, before)
	f.register(s, "planner")
	f.register(s, "")
	f.send(s, "builder", "from the session")
	f.watch(s, "builder")
	f.end(on("ld01", "s1", "p9"))
	f.end(on("ld01", "", "p9"))
	f.register(store.Session{User: "bob", Host: "ld01", ID: "s1", Process: "p1"}, "planner")
	_, _, err := f.Send(t.Context(), other, "nobody", "refused")
	errIs(t, err, store.ErrNoAddress)
	eq(t, closed(first) || closed(second), false)

	// Each reads the message as soon as its channel closes.
	type reading struct {
		messages []store.Message
		err      error
	}
	read := make(chan reading, 2)
	for _, changed := range []<-chan struct{}{first, second} {
		go func() {
			<-changed
			messages, err := f.Unconfirmed(context.Background(), s, before)
			read <- reading{messages, err}
		}()
	}
	ctx := &writing{Context: t.Context(), watches: []<-chan struct{}{first, second}, stored: func() bool {
		messages, err := f.Unconfirmed(context.Background(), s, before)
		return err == nil && len(messages) == 1
	}}
	_, number, err := f.Send(ctx, other, "planner", "after")
	ok(t, err)
	eq(t, ctx.early.Load(), false)
	for range 2 {
		select {
		case r := <-read:
			ok(t, r.err)
			eq(t, r.messages, []store.Message{{Number: number, From: "builder@ld01", Sent: f.now, Text: "after"}})
		case <-time.After(deadline):
			t.Fatal("a wait was not told of the message")
		}
	}

	// A later wait is told of later messages alone, and a closed one stays so.
	third, releaseThird := f.Await(s)
	eq(t, closed(third), false)
	releaseFirst()
	f.listen(s, number)
	f.end(other)
	eq(t, closed(third) && closed(first) && closed(second), true)
	eq(t, len(f.unconfirmed(s, 0)), 1)
	releaseThird()

	// An exit signal that comes at once closes the watcher's own.
	fourth, releaseFourth := f.Await(s)
	defer releaseFourth()
	f.watch(s, "nobody")
	eq(t, closed(fourth), true)
	eq(t, len(f.unconfirmed(s, 0)), 2)
}

// R-BSHX-E53I
func TestAwaitEnd(t *testing.T) {
	s, watcher := on("ld01", "s1", "p1"), on("ld02", "w", "p3")
	register := func(by store.Session, name string) func(context.Context, *fixture) error {
		return func(ctx context.Context, f *fixture) error {
			_, _, err := f.Register(ctx, by, name)
			return err
		}
	}
	end := func(by store.Session) func(context.Context, *fixture) error {
		return func(ctx context.Context, f *fixture) error { return f.End(ctx, by) }
	}
	for name, tc := range map[string]struct {
		lose func(ctx context.Context, f *fixture) error
		want error
	}{
		"another session":                   {register(on("ld01", "s2", "p1"), "reviewer"), store.ErrTaken},
		"another process":                   {register(on("LD01", "S1", "p2"), ""), store.ErrTaken},
		"another name from another process": {register(on("ld01", "s1", "p2"), "planner"), store.ErrTaken},
		"end":                               {end(on("Ld01", "S1", "p1")), store.ErrNoSession},
		"end of a process":                  {end(on("ld01", "", "p1")), store.ErrNoSession},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.register(s, "reviewer")
			first, releaseFirst := f.Await(s)
			defer releaseFirst()
			second, releaseSecond := f.Await(s)
			defer releaseSecond()
			f.register(watcher, "")
			f.watch(watcher, "reviewer")
			told, releaseTold := f.Await(watcher)
			defer releaseTold()
			failed := make(chan error, 2)
			for _, changed := range []<-chan struct{}{first, second} {
				go func() {
					<-changed
					_, err := f.Unconfirmed(context.Background(), s, 0)
					failed <- err
				}()
			}
			ctx := &writing{Context: t.Context(), watches: []<-chan struct{}{first, second, told}, stored: func() bool {
				_, err := f.Unconfirmed(context.Background(), s, 0)
				return errors.Is(err, tc.want)
			}}
			ok(t, tc.lose(ctx, f))
			eq(t, ctx.early.Load(), false)
			for range 2 {
				select {
				case err := <-failed:
					errIs(t, err, tc.want)
				case <-time.After(deadline):
					t.Fatal("a wait was not told of the end")
				}
			}
			// So is the wait of a session that watched it, by the exit signal.
			eq(t, closed(told), true)
			signals := f.unconfirmed(watcher, 0)
			eq(t, len(signals), 1)
			eq(t, signals[0].Exit, &store.Exit{Address: "reviewer@ld01", Session: "s1"})
		})
	}
}

// R-BTPT-RWU7
func TestAwaitIsContact(t *testing.T) {
	f := newFixture(t)
	s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p1")
	f.register(s, "reviewer")
	f.register(other, "")
	f.listen(s, 0)
	heard := func(address, state string, last time.Time) {
		t.Helper()
		got := f.at(address)
		eq(t, got.State, state)
		if !got.LastHeard.Equal(last) {
			t.Fatalf("last heard from at %v; want %v", got.LastHeard, last)
		}
	}
	_, releaseFirst := f.Await(on("LD01", "S1", "p1"))
	_, releaseSecond := f.Await(s)
	for range 3 {
		f.now = f.now.Add(silent)
		heard("reviewer@ld01", store.Listening, f.now)
	}
	heard("s2@ld01", store.Silent, f.now.Add(-3*silent))
	releaseFirst()
	// Another name has the contact of the wait, and the first had it until now.
	f.register(s, "planner")
	renamed := f.now
	f.now = f.now.Add(10 * silent)
	heard("planner@ld01", store.Listening, f.now)
	heard("reviewer@ld01", store.Ended, renamed)
	releaseSecond()
	closedAt := f.now
	f.now = f.now.Add(silent - time.Millisecond)
	heard("planner@ld01", store.Listening, closedAt)
	f.now = f.now.Add(time.Millisecond)
	heard("planner@ld01", store.Silent, closedAt)
	_, release := f.Await(other)
	heard("s2@ld01", store.Registered, f.now)
	release()

	// A wait that closes after its session ended leaves the address as it is.
	for _, lose := range []func(){
		func() { f.end(s) },
		func() { f.register(on("ld01", "s3", "p1"), "reviewer") },
		func() { f.register(on("ld01", "s1", "p2"), "") },
	} {
		f.register(s, "reviewer")
		_, release := f.Await(s)
		f.now = f.now.Add(time.Minute)
		lose()
		left := f.at("reviewer@ld01")
		eq(t, left.LastHeard.Equal(f.now), true)
		f.now = f.now.Add(time.Minute)
		eq(t, f.at("reviewer@ld01"), left)
		release()
		eq(t, f.at("reviewer@ld01"), left)
	}
}

// R-BZTB-ORJO
func TestEndIsWhole(t *testing.T) {
	s, next, resumed := on("ld01", "s1", "p1"), on("ld01", "s2", "p1"), on("ld01", "s1", "p2")
	watchers := []store.Session{on("ld02", "w1", "p3"), on("ld02", "w2", "p3")}
	ends := map[string]func(f *fixture) error{
		"end":        func(f *fixture) error { return f.End(t.Context(), s) },
		"process":    func(f *fixture) error { return f.End(t.Context(), on("ld01", "", "p1")) },
		"handover":   func(f *fixture) error { _, _, err := f.Register(t.Context(), next, "reviewer"); return err },
		"resumption": func(f *fixture) error { _, _, err := f.Register(t.Context(), resumed, ""); return err },
	}
	// The signals are the two messages after the unread ones.
	failures := map[string]string{
		"flush":         "BEFORE DELETE ON messages",
		"first signal":  "AFTER INSERT ON messages WHEN NEW.number = 3",
		"second signal": "AFTER INSERT ON messages WHEN NEW.number = 4",
		"end":           "AFTER UPDATE OF state ON addresses WHEN NEW.state = 'ended'",
	}
	for name, end := range ends {
		for failure, event := range failures {
			t.Run(name+", failing at the "+failure, func(t *testing.T) {
				f := newFixture(t)
				f.register(s, "reviewer")
				for _, w := range watchers {
					f.register(w, "")
					f.watch(w, "reviewer")
				}
				f.send(watchers[0], "reviewer", "one")
				f.send(watchers[1], "reviewer", "two")
				before := f.at("reviewer@ld01")
				changed, release := f.Await(s)
				defer release()
				run := func(statement string) {
					t.Helper()
					ok(t, f.d.Write(t.Context(), func(tx *sql.Tx) error { _, err := tx.Exec(statement); return err }))
				}
				run("CREATE TRIGGER midway " + event + " BEGIN SELECT RAISE(ABORT, 'midway'); END")
				errIs(t, end(f), store.ErrUnreachable)
				eq(t, closed(changed), false)
				eq(t, f.at("reviewer@ld01"), before)
				eq(t, texts(f.unconfirmed(s, 0)), []string{"one", "two"})
				for _, w := range watchers {
					eq(t, len(f.unconfirmed(w, 0)), 0)
				}
				f.loss(next, store.ErrNoSession)
				f.loss(resumed, store.ErrNoSession)

				run("DROP TRIGGER midway")
				ok(t, end(f))
				eq(t, closed(changed), true)
				_, err := f.Unconfirmed(t.Context(), s, 0)
				eq(t, errors.Is(err, store.ErrNoSession) || errors.Is(err, store.ErrTaken), true)
				for _, w := range watchers {
					messages := f.unconfirmed(w, 0)
					eq(t, len(messages), 1)
					eq(t, messages[0].Exit, &store.Exit{Address: "reviewer@ld01", Session: "s1"})
				}
				f.register(s, "planner")
				eq(t, len(f.unconfirmed(s, 0)), 0)
			})
		}
	}
}
