package api_test

import (
	"net/http"
	"testing"

	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// R-LSOM-RSWH, R-FD27-JRPZ, R-JTWK-S0PK
func TestWatch(t *testing.T) {
	s, watcher := on("LD01", "Worker", "p"), on("ld02", "watcher", "q")
	for way := range newFixture(t).ends(s) {
		cases := []struct {
			watched []string
			address string
		}{
			{[]string{"alpha"}, "Alpha@LD01"},
			{[]string{"alpha@ld01"}, "Alpha@LD01"},
			{[]string{"worker"}, "Worker@LD01"},
			{[]string{"worker@ld01", "alpha", "worker"}, "Worker@LD01"},
			{[]string{"alpha", "worker", "alpha"}, "Alpha@LD01"},
		}
		renames := []bool{true, false}
		if way != "reported over" {
			cases, renames = cases[:1], renames[:1]
		}
		for _, tc := range cases {
			for _, renamed := range renames {
				t.Run(way+" "+tc.watched[0], func(t *testing.T) {
					f, address := newFixture(t), tc.address
					f.register(s, "Alpha")
					f.join(watcher)
					for _, to := range tc.watched {
						f.watch(watcher, to)
					}
					if renamed {
						f.register(s, "beta")
						f.watch(watcher, "beta")
						f.register(watcher, "observer")
						// The name is another's now, whose end is no matter, but whose
						// spelling is the one shown.
						f.register(on("ld01", "other", "r"), "alpha")
						f.end(on("ld01", "other", "r"))
						if address == "Alpha@LD01" {
							address = "alpha@ld01"
						}
					}
					eq(t, f.peek(watcher, nil), []string{})
					f.ends(s)[way]()
					f.told(watcher, m{"address": address, "session": "Worker"})
					// Nor does a later one of that id or name bring another.
					f.register(s, "Alpha")
					f.end(s)
					eq(t, f.peek(watcher, nil), []string{})
				})
			}
		}
	}
}

// R-LSOM-RSWH
func TestWatchTwo(t *testing.T) {
	f := newFixture(t)
	watcher, second, one, two := on("ld01", "watcher", "p"), on("ld02", "second", "p"), on("ld01", "one", "q"), on("ld01", "two", "r")
	for _, s := range []session{watcher, second, one, two} {
		f.join(s)
	}
	for _, w := range []session{watcher, second} {
		f.watch(w, "one")
		f.watch(w, "two")
	}
	for _, s := range []session{one, two} {
		f.end(s)
		for _, w := range []session{watcher, second} {
			f.told(w, m{"address": s.id + "@ld01", "session": s.id})
		}
	}
}

// R-KZF1-LB3T, R-FD27-JRPZ, R-FEA3-XJGO
func TestExitSpelling(t *testing.T) {
	f := newFixture(t)
	byName, byID := on("ld09", "by-name", "q"), on("ld09", "by-id", "q")
	f.join(byName)
	f.join(byID)
	// Names of a session whose id was spelled otherwise when it had them.
	f.register(on("ld01", "s1", "p"), "reviewer")
	f.register(on("ld01", "s1", "p"), "planner")
	eq(t, object(t, f.post("register", on("ld01", "S1", "p"), nil)), m{"address": "planner@ld01"})
	f.end(on("ld01", "S1", "p"))
	for _, name := range []string{"reviewer", "planner"} {
		f.watch(byName, name)
		f.told(byName, m{"address": name + "@ld01", "session": "S1"})
	}

	// A session that is spelled otherwise after it was watched.
	f.register(on("ld02", "worker", "p"), "builder")
	f.watch(byName, "builder")
	f.watch(byID, "worker")
	f.register(on("LD02", "Worker", "p"), "Builder")
	f.end(on("ld02", "worker", "p"))
	f.told(byName, m{"address": "Builder@LD02", "session": "Worker"})
	f.told(byID, m{"address": "Worker@LD02", "session": "Worker"})
}

// R-LTWJ-5KN6, R-FEA3-XJGO, R-JTWK-S0PK
func TestWatchNobody(t *testing.T) {
	f := newFixture(t)
	watcher := on("ld09", "watcher", "q")
	f.join(watcher)
	told := func(to string, exit m) {
		t.Helper()
		f.watch(watcher, to)
		f.told(watcher, exit)
	}
	for _, to := range []string{"Nobody", "nobody@LD01", store.Service} {
		told(to, m{"address": to})
		told(to, m{"address": to})
	}

	first, second := on("ld01", "First", "p"), on("LD02", "second", "p")
	f.register(first, "Alpha")
	told("alpha@ld02", m{"address": "alpha@ld02"})
	f.end(first)
	for _, to := range []string{"alpha", "ALPHA@LD01"} {
		told(to, m{"address": "Alpha@ld01", "session": "First"})
	}
	told("first", m{"address": "First@ld01", "session": "First"})
	// Without a host it is the session that lost it last, here by taking another
	// name, and that is named once it has ended.
	f.advance(silent)
	f.register(second, "alpha")
	f.register(second, "beta")
	told("alpha", m{"address": "alpha@LD02"})
	told("alpha@ld01", m{"address": "Alpha@ld01", "session": "First"})
	f.end(second)
	told("alpha", m{"address": "alpha@LD02", "session": "second"})
	told("beta", m{"address": "beta@LD02", "session": "second"})
	// On one host too.
	f.advance(silent)
	f.register(on("ld01", "third", "p"), "alpha")
	f.end(on("ld01", "third", "p"))
	told("alpha", m{"address": "alpha@ld01", "session": "third"})
	told("alpha@ld01", m{"address": "alpha@ld01", "session": "third"})
	// The last to lose it is not the last that registered or was heard from, and has
	// ended also when its id is live again.
	early, late := on("ld03", "early", "p"), on("ld04", "late", "p")
	f.register(early, "gamma")
	f.advance(silent)
	f.register(late, "gamma")
	f.end(late)
	f.end(early)
	told("gamma", m{"address": "gamma@ld03", "session": "early"})
	f.register(on("ld03", "early", "another"), "delta")
	told("gamma", m{"address": "gamma@ld03", "session": "early"})
}

// R-LWCB-X44K
func TestWatchEndsWithWatcher(t *testing.T) {
	watcher, watched, last := on("ld01", "a", "p"), on("ld02", "watched", "q"), on("ld02", "last", "q")
	for way := range newFixture(t).ends(watcher) {
		t.Run(way, func(t *testing.T) {
			f := newFixture(t)
			f.join(watched)
			f.join(last)
			f.register(watcher, "alpha")
			f.watch(watcher, "watched")
			f.watch(watcher, "last")
			f.ends(watcher)[way]()
			f.end(watched)
			f.register(watcher, "alpha")
			f.end(last)
			eq(t, f.peek(watcher, nil), []string{})
			f.register(on("ld01", "a", "another"), "alpha")
			refused(t, f.post("wait", watcher, nil), http.StatusConflict, api.Taken)
			eq(t, f.peek(on("ld01", "a", "another"), nil), []string{})
		})
	}
}
