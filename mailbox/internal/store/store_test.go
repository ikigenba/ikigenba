package store_test

import (
	"context"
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
	address, err := f.Register(f.t.Context(), s, name)
	ok(f.t, err)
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

func (f *fixture) listen(s store.Session, confirm int64) string {
	f.t.Helper()
	address, err := f.Listen(f.t.Context(), s, confirm)
	ok(f.t, err)
	return address
}

func (f *fixture) unconfirmed(s store.Session, address string, after int64) []store.Message {
	f.t.Helper()
	messages, err := f.Unconfirmed(f.t.Context(), s, address, after)
	ok(f.t, err)
	return messages
}

// at is the record of one address of ann.
func (f *fixture) at(address string) store.Address {
	f.t.Helper()
	name, host, _ := strings.Cut(address, "@")
	list, _, err := f.List(f.t.Context(), "ann", store.Filter{Name: name, Host: host}, store.Address{}, 1)
	ok(f.t, err)
	if len(list) != 1 {
		f.t.Fatalf("%s is not listed", address)
	}
	return list[0]
}

// loss is the error the session's sends, waits and reads give.
func (f *fixture) loss(s store.Session, address string, want error) {
	f.t.Helper()
	_, _, err := f.Send(f.t.Context(), s, address, "late")
	errIs(f.t, err, want)
	_, err = f.Listen(f.t.Context(), s, 0)
	errIs(f.t, err, want)
	_, err = f.Unconfirmed(f.t.Context(), s, address, 0)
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

const (
	_        = store.BatchSize
	_ string = store.Registered
	_ string = store.Listening
	_ string = store.Silent
	_ string = store.Ended
	_ string = store.Unreachable
)

// R-53X9-X3OF
func TestNames(t *testing.T) {
	eq(t, store.BatchSize, 4)
	eq(t, []string{store.Registered, store.Listening, store.Silent, store.Ended}, []string{"registered", "listening", "silent", "ended"})
	if store.Unreachable == "" || strings.Contains(store.Unreachable, "\n") {
		t.Errorf("Unreachable is %q", store.Unreachable)
	}
	all := []error{store.ErrNoName, store.ErrTaken, store.ErrNoAddress, store.ErrAmbiguous, store.ErrConfirm, store.ErrUnreachable}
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
}

// R-93DG-I2W1
func TestTypes(t *testing.T) {
	for _, tc := range []struct {
		typ  reflect.Type
		want []string
	}{
		{reflect.TypeFor[store.Config](), []string{"Now func() time.Time", "Silent time.Duration"}},
		{reflect.TypeFor[store.Session](), []string{"User string", "Host string", "ID string", "Process string"}},
		{reflect.TypeFor[store.Address](), []string{"Name string", "Host string", "State string", "LastHeard time.Time"}},
		{reflect.TypeFor[store.Message](), []string{"Number int64", "From string", "Sent time.Time", "Text string"}},
		{reflect.TypeFor[store.Filter](), []string{"State string", "Host string", "Name string"}},
	} {
		var got []string
		for i := range tc.typ.NumField() {
			got = append(got, tc.typ.Field(i).Name+" "+tc.typ.Field(i).Type.String())
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%v has the fields %v; want %v", tc.typ, got, tc.want)
		}
	}
	funcs := struct {
		build func(d *db.DB, cfg store.Config) *store.Store
		spell func(store.Address) string
	}{store.New, store.Address.String}
	if funcs.build(newFixture(t).d, store.Config{Now: time.Now, Silent: silent}) == nil {
		t.Error("New returned nil")
	}
	eq(t, funcs.spell(store.Address{Name: "reviewer", Host: "ld01", State: store.Ended}), "reviewer@ld01")
}

// R-5556-AVF4
func TestMethods(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	// The declared signatures, each given the method.
	api := struct {
		register    func(ctx context.Context, s store.Session, name string) (address string, err error)
		end         func(ctx context.Context, s store.Session) error
		send        func(ctx context.Context, s store.Session, to, text string) (address string, number int64, err error)
		list        func(ctx context.Context, user string, f store.Filter, after store.Address, limit int) (addresses []store.Address, more bool, err error)
		listen      func(ctx context.Context, s store.Session, confirm int64) (address string, err error)
		unconfirmed func(ctx context.Context, s store.Session, address string, after int64) ([]store.Message, error)
		watch       func(s store.Session) (changed <-chan struct{}, release func())
	}{f.Register, f.End, f.Send, f.List, f.Listen, f.Unconfirmed, f.Watch}
	s, other := on("ld01", "s1", "p1"), on("ld02", "s1", "p1")
	address, err := api.register(ctx, s, "reviewer")
	ok(t, err)
	eq(t, address, "reviewer@ld01")
	eq(t, f.register(other, "builder"), "builder@ld02")

	for _, to := range []string{"builder", "builder@ld02"} {
		address, number, err := api.send(ctx, s, to, "to "+to)
		ok(t, err)
		eq(t, address, "builder@ld02")
		messages, err := api.unconfirmed(ctx, other, "builder@ld02", number-1)
		ok(t, err)
		eq(t, messages, []store.Message{{Number: number, From: "reviewer@ld01", Sent: f.now, Text: "to " + to}})
	}
	address, err = api.listen(ctx, other, 0)
	ok(t, err)
	eq(t, address, "builder@ld02")
	eq(t, len(f.unconfirmed(other, address, 0)), 2)
	changed, release := api.watch(other)
	eq(t, closed(changed), false)
	release()
	addresses, more, err := api.list(ctx, "ann", store.Filter{}, store.Address{}, 2)
	ok(t, err)
	eq(t, more, false)
	eq(t, spelled(addresses), []string{"builder@ld02", "reviewer@ld01"})

	// An empty name is the last one, of that user, host and session id alone.
	abe := store.Session{User: "abe", Host: "ld01", ID: "s1", Process: "p2"}
	eq(t, f.register(abe, "editor"), "editor@ld01")
	resumed := on("ld01", "s1", "p2")
	eq(t, f.register(resumed, "planner"), "planner@ld01")
	eq(t, f.register(s, ""), "planner@ld01")
	eq(t, f.register(abe, ""), "editor@ld01")
	ok(t, api.end(ctx, s))
	eq(t, f.register(resumed, ""), "planner@ld01")
	eq(t, f.register(on("ld01", "s2", "p2"), "planner"), "planner@ld01")
	eq(t, f.register(resumed, ""), "planner@ld01")
	eq(t, f.register(on("ld02", "s1", "p9"), ""), "builder@ld02")

	// An empty ID ends every session of that user, host and process.
	f.register(on("ld01", "a", "many"), "a")
	f.register(on("ld01", "b", "many"), "b")
	f.register(on("ld01", "c", "one"), "c")
	f.register(on("ld02", "d", "many"), "d")
	bob := store.Session{User: "bob", Host: "ld01", ID: "a", Process: "many"}
	f.register(bob, "a")
	ok(t, api.end(ctx, on("ld01", "", "many")))
	var states []string
	for _, a := range []string{"a@ld01", "b@ld01", "c@ld01", "d@ld02"} {
		states = append(states, f.at(a).State)
	}
	eq(t, states, []string{store.Ended, store.Ended, store.Registered, store.Registered})
	eq(t, f.listen(bob, 0), "a@ld01")
}

// R-56D2-ON5T
func TestErrors(t *testing.T) {
	t.Run("taken", func(t *testing.T) {
		f := newFixture(t)
		first, second, resumed := on("ld01", "s1", "p1"), on("ld01", "s2", "p2"), on("ld01", "s2", "p3")
		f.register(first, "reviewer")
		f.register(second, "reviewer")
		f.loss(first, "reviewer@ld01", store.ErrTaken)
		f.register(resumed, "")
		f.loss(second, "reviewer@ld01", store.ErrTaken)
		// What happens to the name afterwards, or an end, takes nothing back.
		f.end(first)
		f.end(resumed)
		f.loss(first, "reviewer@ld01", store.ErrTaken)
		f.loss(second, "reviewer@ld01", store.ErrTaken)
		f.register(resumed, "planner")
		f.loss(second, "reviewer@ld01", store.ErrTaken)
		// Registering again does, and an end after it leaves none.
		f.register(first, "")
		eq(t, f.listen(first, 0), "reviewer@ld01")
		f.end(first)
		f.loss(first, "reviewer@ld01", store.ErrNoName)
	})
	t.Run("no name", func(t *testing.T) {
		f := newFixture(t)
		s, resumed := on("ld01", "s1", "p1"), on("ld01", "s1", "p2")
		f.loss(s, "reviewer@ld01", store.ErrNoName)
		_, err := f.Register(t.Context(), s, "")
		errIs(t, err, store.ErrNoName)
		f.register(s, "reviewer")
		for _, stranger := range []store.Session{resumed, on("ld02", "s1", "p1"), on("ld01", "s2", "p1"), {User: "bob", Host: "ld01", ID: "s1", Process: "p1"}} {
			f.loss(stranger, "reviewer@ld01", store.ErrNoName)
		}
		_, err = f.Register(t.Context(), on("ld02", "s1", "p1"), "")
		errIs(t, err, store.ErrNoName)
		// The session id goes on to another name, from this process and another.
		f.register(s, "planner")
		_, err = f.Unconfirmed(t.Context(), s, "reviewer@ld01", 0)
		errIs(t, err, store.ErrNoName)
		f.register(resumed, "builder")
		f.loss(s, "planner@ld01", store.ErrNoName)
		f.end(resumed)
		f.loss(resumed, "builder@ld01", store.ErrNoName)
	})
	t.Run("address", func(t *testing.T) {
		f := newFixture(t)
		s := on("ld01", "s1", "p1")
		f.register(s, "reviewer")
		f.register(store.Session{User: "bob", Host: "ld01", ID: "s1", Process: "p1"}, "secret")
		for _, to := range []string{"builder", "builder@ld01", "reviewer@ld02", "secret", "secret@ld01", "Reviewer"} {
			_, _, err := f.Send(t.Context(), s, to, "text")
			errIs(t, err, store.ErrNoAddress)
		}
		f.register(on("ld02", "s2", "p1"), "reviewer")
		f.end(on("ld02", "s2", "p1"))
		_, _, err := f.Send(t.Context(), s, "reviewer", "text")
		errIs(t, err, store.ErrAmbiguous)
	})
	t.Run("confirm", func(t *testing.T) {
		f := newFixture(t)
		s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p1")
		f.register(s, "reviewer")
		f.register(other, "builder")
		own, foreign := f.send(other, "reviewer", "one"), f.send(s, "builder", "two")
		f.send(other, "reviewer", "three")
		for _, confirm := range []int64{foreign, foreign + 2, -1} {
			_, err := f.Listen(t.Context(), s, confirm)
			errIs(t, err, store.ErrConfirm)
		}
		f.listen(s, own)
		f.register(s, "planner")
		_, err := f.Listen(t.Context(), s, own)
		errIs(t, err, store.ErrConfirm)
	})
	t.Run("unreachable", func(t *testing.T) {
		f := newFixture(t)
		s := on("ld01", "s1", "p1")
		f.register(s, "reviewer")
		ctx := t.Context()
		calls := map[string]func() error{
			"Register":    func() error { _, err := f.Register(ctx, s, "builder"); return err },
			"End":         func() error { return f.End(ctx, s) },
			"Send":        func() error { _, _, err := f.Send(ctx, s, "reviewer", "text"); return err },
			"List":        func() error { _, _, err := f.List(ctx, "ann", store.Filter{}, store.Address{}, 1); return err },
			"Listen":      func() error { _, err := f.Listen(ctx, s, 0); return err },
			"Unconfirmed": func() error { _, err := f.Unconfirmed(ctx, s, "reviewer@ld01", 0); return err },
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

// R-9715-NE44, R-NFAQ-LFS7
func TestList(t *testing.T) {
	f := newFixture(t)
	want := []string{"Ab@ld01", "a-b@ld01", "a.b@LD01", "a.b@ld01", "a.b@ld02", "a_b@ld01", "ab@ld01", "ab@ld010", "abc@ld01", "axb@ld02"}
	for i := range want {
		// Registered in another order than they are listed in.
		name, host, _ := strings.Cut(want[(i*7+3)%len(want)], "@")
		f.register(on(host, name, name), name)
	}
	f.register(store.Session{User: "bob", Host: "ld01", ID: "s", Process: "p"}, "ab")

	list := func(filter store.Filter, after store.Address, limit int) ([]string, bool) {
		t.Helper()
		got, more, err := f.List(t.Context(), "ann", filter, after, limit)
		ok(t, err)
		return spelled(got), more
	}
	for limit := 1; limit <= len(want)+1; limit++ {
		var after store.Address
		for from := 0; from < len(want); from += limit {
			to := min(from+limit, len(want))
			got, more := list(store.Filter{}, after, limit)
			eq(t, got, want[from:to])
			eq(t, more, to < len(want))
			after.Name, after.Host, _ = strings.Cut(got[len(got)-1], "@")
		}
	}
	got, more := list(store.Filter{}, store.Address{Name: "a.b", Host: "ld011"}, paging.MaxLimit)
	eq(t, got, want[4:])
	eq(t, more, false)
	got, more = list(store.Filter{}, store.Address{Name: "b"}, 1)
	eq(t, got, nil)
	eq(t, more, false)

	for pattern, want := range map[string][]string{
		"ab":     {"ab@ld01", "ab@ld010"},
		"a*b":    {"a-b@ld01", "a.b@LD01", "a.b@ld01", "a.b@ld02", "a_b@ld01", "ab@ld01", "ab@ld010", "axb@ld02"},
		"*b":     {"Ab@ld01", "a-b@ld01", "a.b@LD01", "a.b@ld01", "a.b@ld02", "a_b@ld01", "ab@ld01", "ab@ld010", "axb@ld02"},
		"*b*c*":  {"abc@ld01"},
		"a_b":    {"a_b@ld01"},
		"a.b":    {"a.b@LD01", "a.b@ld01", "a.b@ld02"},
		"A*":     {"Ab@ld01"},
		"a":      nil,
		"a?b":    nil,
		"a[a-z]": nil,
		"[a]b":   nil,
		"a%":     nil,
	} {
		got, more := list(store.Filter{Name: pattern}, store.Address{}, 20)
		if !slices.Equal(got, want) || more {
			t.Errorf("%s matches %v, more %v; want %v", pattern, got, more, want)
		}
	}
	got, _ = list(store.Filter{Host: "ld02"}, store.Address{}, 20)
	eq(t, got, []string{"a.b@ld02", "axb@ld02"})
	got, _ = list(store.Filter{Host: "ld0*"}, store.Address{}, 20)
	eq(t, got, nil)

	// A page is cut among the addresses that match, whatever lies between.
	f.end(on("ld01", "a-b", "a-b"))
	f.end(on("ld01", "abc", "abc"))
	got, more = list(store.Filter{State: store.Ended}, store.Address{}, 1)
	eq(t, got, []string{"a-b@ld01"})
	eq(t, more, true)
	got, more = list(store.Filter{State: store.Ended}, store.Address{Name: "a-b", Host: "ld01"}, 1)
	eq(t, got, []string{"abc@ld01"})
	eq(t, more, false)

	// Each state, by what the address counts as now.
	f.now = f.now.Add(silent)
	heard := on("ld01", "ab", "ab")
	f.listen(heard, 0)
	f.register(on("ld02", "axb", "axb"), "")
	waiting := on("ld02", "a.b", "a.b")
	f.listen(waiting, 0)
	_, release := f.Watch(waiting)
	defer release()
	f.now = f.now.Add(silent - time.Millisecond)
	states := map[string][]string{
		store.Registered: {"axb@ld02"},
		store.Listening:  {"a.b@ld02", "ab@ld01"},
		store.Silent:     {"Ab@ld01", "a.b@LD01", "a.b@ld01", "a_b@ld01", "ab@ld010"},
		store.Ended:      {"a-b@ld01", "abc@ld01"},
	}
	for state, want := range states {
		got, more, err := f.List(t.Context(), "ann", store.Filter{State: state}, store.Address{}, len(want))
		ok(t, err)
		eq(t, spelled(got), want)
		eq(t, more, false)
		for _, a := range got {
			eq(t, a.State, state)
		}
	}
	f.now = f.now.Add(time.Millisecond)
	got, more = list(store.Filter{State: store.Listening}, store.Address{}, 1)
	eq(t, got, []string{"a.b@ld02"})
	eq(t, more, false)
	got, _ = list(store.Filter{State: store.Silent, Host: "ld01", Name: "a*"}, store.Address{}, 20)
	eq(t, got, []string{"a.b@ld01", "a_b@ld01", "ab@ld01"})
	// The one with the open wait is not among them, old as its record is.
	got, _ = list(store.Filter{State: store.Silent, Name: "a*"}, store.Address{}, 20)
	eq(t, got, []string{"a.b@LD01", "a.b@ld01", "a_b@ld01", "ab@ld01", "ab@ld010", "axb@ld02"})
}

// The largest page is whole.
// R-9715-NE44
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

// R-57KZ-2EWI
func TestUnconfirmed(t *testing.T) {
	f := newFixture(t)
	s, other := on("ld01", "s1", "p1"), on("ld02", "s2", "p2")
	address := f.register(s, "reviewer")
	f.register(other, "builder")
	eq(t, len(f.unconfirmed(s, address, 0)), 0)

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
		batch := f.unconfirmed(s, address, after)
		eq(t, len(batch), size)
		got = append(got, batch...)
	}
	eq(t, got, want)

	// What is confirmed is not returned, whatever after says, and a lower
	// confirmation later brings nothing back.
	f.listen(s, want[2].Number)
	eq(t, f.unconfirmed(s, address, 0), want[3:3+store.BatchSize])
	eq(t, f.unconfirmed(s, address, want[0].Number), want[3:3+store.BatchSize])
	f.listen(s, want[0].Number)
	f.listen(s, 0)
	eq(t, f.unconfirmed(s, address, 0), want[3:3+store.BatchSize])

	// The next holder has the same ones.
	f.end(s)
	last := f.send(other, address, "to an ended one")
	s = on("ld01", "s3", "p3")
	f.register(s, "reviewer")
	eq(t, f.unconfirmed(s, address, 0), want[3:3+store.BatchSize])
	messages := f.unconfirmed(s, address, want[len(want)-1].Number)
	eq(t, len(messages), 1)
	eq(t, messages[0].Number, last)
	f.listen(s, last)
	eq(t, len(f.unconfirmed(s, address, 0)), 0)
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

// R-NE2U-7O1I
func TestWatchMessage(t *testing.T) {
	f := newFixture(t)
	s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	address := f.register(s, "reviewer")
	f.register(other, "builder")
	before := f.send(other, "reviewer", "before")
	first, releaseFirst := f.Watch(s)
	defer releaseFirst()
	second, releaseSecond := f.Watch(s)
	defer releaseSecond()

	// None of this changes anything for the session.
	f.listen(s, before)
	f.register(s, "reviewer")
	f.register(s, "")
	f.send(s, "builder", "from the session")
	f.end(on("ld01", "s1", "p9"))
	f.end(on("ld01", "", "p9"))
	f.register(store.Session{User: "bob", Host: "ld01", ID: "s1", Process: "p1"}, "reviewer")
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
			messages, err := f.Unconfirmed(context.Background(), s, address, before)
			read <- reading{messages, err}
		}()
	}
	ctx := &writing{Context: t.Context(), watches: []<-chan struct{}{first, second}, stored: func() bool {
		messages, err := f.Unconfirmed(context.Background(), s, address, before)
		return err == nil && len(messages) == 1
	}}
	_, number, err := f.Send(ctx, other, "reviewer", "after")
	ok(t, err)
	eq(t, ctx.early.Load(), false)
	for range 2 {
		select {
		case r := <-read:
			ok(t, r.err)
			eq(t, r.messages, []store.Message{{Number: number, From: "builder@ld01", Sent: f.now, Text: "after"}})
		case <-time.After(deadline):
			t.Fatal("a watch was not told of the message")
		}
	}

	// A later watch is told of later messages alone, and a closed one stays so.
	third, releaseThird := f.Watch(s)
	eq(t, closed(third), false)
	releaseFirst()
	f.send(other, "reviewer", "more")
	eq(t, closed(third) && closed(first) && closed(second), true)
	releaseThird()
}

// R-NE2U-7O1I
func TestWatchLoss(t *testing.T) {
	s := on("ld01", "s1", "p1")
	register := func(by store.Session, name string) func(context.Context, *fixture) error {
		return func(ctx context.Context, f *fixture) error {
			_, err := f.Register(ctx, by, name)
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
		"another session":                   {register(on("ld01", "s2", "p2"), "reviewer"), store.ErrTaken},
		"another process":                   {register(on("ld01", "s1", "p2"), ""), store.ErrTaken},
		"end":                               {end(s), store.ErrNoName},
		"end of a process":                  {end(on("ld01", "", "p1")), store.ErrNoName},
		"another name":                      {register(s, "planner"), store.ErrNoName},
		"another name from another process": {register(on("ld01", "s1", "p2"), "planner"), store.ErrNoName},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			address := f.register(s, "reviewer")
			first, releaseFirst := f.Watch(s)
			defer releaseFirst()
			second, releaseSecond := f.Watch(s)
			defer releaseSecond()
			failed := make(chan error, 2)
			for _, changed := range []<-chan struct{}{first, second} {
				go func() {
					<-changed
					_, err := f.Unconfirmed(context.Background(), s, address, 0)
					failed <- err
				}()
			}
			ctx := &writing{Context: t.Context(), watches: []<-chan struct{}{first, second}, stored: func() bool {
				_, err := f.Unconfirmed(context.Background(), s, address, 0)
				return errors.Is(err, tc.want)
			}}
			ok(t, tc.lose(ctx, f))
			eq(t, ctx.early.Load(), false)
			for range 2 {
				select {
				case err := <-failed:
					errIs(t, err, tc.want)
				case <-time.After(deadline):
					t.Fatal("a watch was not told of the loss")
				}
			}
		})
	}
}

// R-NFAQ-LFS7
func TestWatchIsContact(t *testing.T) {
	f := newFixture(t)
	s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	address := f.register(s, "reviewer")
	f.register(other, "builder")
	f.listen(s, 0)
	heard := func(state string, last time.Time) {
		t.Helper()
		got := f.at(address)
		eq(t, got.State, state)
		if !got.LastHeard.Equal(last) {
			t.Fatalf("last heard from at %v; want %v", got.LastHeard, last)
		}
	}
	_, releaseFirst := f.Watch(s)
	_, releaseSecond := f.Watch(s)
	for range 3 {
		f.now = f.now.Add(silent)
		heard(store.Listening, f.now)
	}
	eq(t, f.at("builder@ld01").State, store.Silent)
	releaseFirst()
	f.now = f.now.Add(10 * silent)
	heard(store.Listening, f.now)
	releaseSecond()
	closedAt := f.now
	f.now = f.now.Add(silent - time.Millisecond)
	heard(store.Listening, closedAt)
	f.now = f.now.Add(time.Millisecond)
	heard(store.Silent, closedAt)

	// A wait that ends after its session lost the address leaves it as it is.
	for _, lose := range []func(){
		func() { f.end(s) },
		func() { f.register(s, "planner") },
		func() { f.register(other, "reviewer") },
	} {
		f.register(s, "reviewer")
		_, release := f.Watch(s)
		f.now = f.now.Add(time.Minute)
		lose()
		left := f.at(address)
		f.now = f.now.Add(time.Minute)
		eq(t, f.at(address), left)
		release()
		eq(t, f.at(address), left)
	}
}
