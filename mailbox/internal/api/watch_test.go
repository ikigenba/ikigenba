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
		for _, tc := range []struct {
			watched []string
			address string
		}{
			{[]string{"alpha"}, "Alpha@LD01"},
			{[]string{"alpha@ld01"}, "Alpha@LD01"},
			{[]string{"worker"}, "Worker@LD01"},
			{[]string{"worker@ld01", "alpha", "worker"}, "Worker@LD01"},
			{[]string{"alpha", "worker", "alpha"}, "Alpha@LD01"},
		} {
			for _, renamed := range []bool{false, true} {
				t.Run(way+" "+tc.watched[0], func(t *testing.T) {
					f := newFixture(t)
					f.register(s, "Alpha")
					f.join(watcher)
					for _, to := range tc.watched {
						f.watch(watcher, to)
					}
					if renamed {
						f.register(s, "beta")
						f.watch(watcher, "beta")
						f.register(watcher, "observer")
						// The name is another's now, whose end is no matter.
						f.register(on("ld01", "other", "r"), "alpha")
						f.end(on("ld01", "other", "r"))
					}
					eq(t, f.peek(watcher, nil), []string{})
					f.ends(s)[way]()
					f.told(watcher, m{"address": tc.address, "session": "Worker"})
					// Nor does a later one of that id or name bring another.
					f.register(s, "Alpha")
					f.end(s)
					eq(t, f.peek(watcher, nil), []string{})
				})
			}
		}
	}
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
