package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// R-LK5C-3EPM
func TestSend(t *testing.T) {
	f := newFixture(t)
	a, b, bare, bob := on("ld01", "a", "p"), on("ld02", "b", "p"), on("ld02", "bare", "p"), session{"bob", "ld01", "a", "p"}
	f.register(a, "alpha")
	f.register(b, "beta")
	f.join(bare)
	f.register(bob, "alpha")
	last := 0.0
	send := func(from session, to, text, address string) {
		t.Helper()
		sent := object(t, f.post("send", from, m{"to": to, "text": text}))
		number := sent["number"].(float64)
		if number <= last || number != float64(int64(number)) {
			t.Fatalf("number %v follows %v", number, last)
		}
		last = number
		eq(t, sent, m{"address": address, "number": number})
	}
	send(a, "beta", "one", "beta@ld02")
	send(a, "beta@ld02", "two", "beta@ld02")
	send(bob, "alpha", "three", "alpha@ld01")
	send(b, "alpha@ld01", "four", "alpha@ld01")
	send(a, "a", "five", "alpha@ld01")
	send(b, "bare", "six", "bare@ld02")
	eq(t, f.peek(b, nil), []string{"one", "two"})
	eq(t, f.peek(a, nil), []string{"four", "five"})
	eq(t, f.peek(bob, nil), []string{"three"})
	eq(t, f.peek(bare, nil), []string{"six"})
	// The newest is deleted, and its number is not given again.
	f.end(bare)
	send(b, "alpha", "seven", "alpha@ld01")
}

// R-LML4-UY70
func TestTo(t *testing.T) {
	f := newFixture(t)
	// What one session has as its name two others have as their id.
	sender := on("ld09", "sender", "p")
	named, called, far := on("ld01", "one", "p"), on("ld01", "desk", "p"), on("ld02", "desk", "p")
	f.join(sender)
	f.register(named, "desk")
	f.join(called)
	f.register(far, "lamp")
	f.register(session{"bob", "ld03", "desk", "p"}, "lamp")
	reached := func(to string, s session) {
		t.Helper()
		f.send(sender, to, "to "+to)
		handed := f.peek(s, nil)
		eq(t, handed[len(handed)-1], "to "+to)
		// A watch reaches the same one: its end is what brings the signal.
		watcher := on("ld09", "watcher", "p")
		f.join(watcher)
		f.watch(watcher, to)
		eq(t, f.peek(watcher, nil), []string{})
		name := f.nameOf(s)
		f.end(s)
		eq(t, messages(t, f.post("wait", watcher, nil))[0]["exit"].(map[string]any)["session"], any(s.id))
		f.end(watcher)
		if name == s.id {
			f.post("register", s, nil)
		} else {
			f.register(s, name)
		}
	}
	reached("desk", named)
	reached("desk@ld01", named)
	reached("desk@ld02", far)
	reached("lamp", far)
	reached("lamp@ld02", far)
	reached("one", named)
	reached("one@ld01", named)
	refused(t, f.post("send", sender, m{"to": "lamp@ld03", "text": "x"}), http.StatusNotFound, api.NoAddress)
	// With nobody holding the name the ids are reached, on every host.
	f.register(named, "chair")
	reached("desk@ld01", called)
	refused(t, f.post("send", sender, m{"to": "desk", "text": "x"}), http.StatusUnprocessableEntity, api.Ambiguous+"\ndesk@ld01\nlamp@ld02")
	f.end(far)
	reached("desk", called)
}

// R-LNT1-8PXP
func TestAmbiguous(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s", "p")
	f.register(s, "alpha")
	for _, host := range []string{"b", "C", "a.b", "a-b", "gone"} {
		f.register(on(host, "same", "p"), "alpha")
	}
	f.end(on("gone", "same", "p"))
	f.register(on("a.b", "another", "p"), "beta")
	f.register(on("zz", "s", "q"), "alphabet")
	f.register(session{"bob", "zz", "s", "p"}, "alpha")
	f.join(on("dd", "same", "p"))
	refusal := func(to, want string) {
		t.Helper()
		refused(t, f.post("send", s, m{"to": to, "text": "x"}), http.StatusUnprocessableEntity, want)
		refused(t, f.post("watch", s, m{"to": to}), http.StatusUnprocessableEntity, want)
	}
	refusal("alpha", api.Ambiguous+"\nalpha@C\nalpha@a-b\nalpha@a.b\nalpha@b\nalpha@ld01")
	refusal("same", api.Ambiguous+"\nalpha@C\nalpha@a-b\nalpha@a.b\nalpha@b\nsame@dd")
	// It is the host that orders them, whatever stands before it.
	f.register(on("h1", "turn", "p"), "zeta")
	f.register(on("h2", "turn", "p"), "yankee")
	f.join(on("h3", "turn", "p"))
	refusal("turn", api.Ambiguous+"\nzeta@h1\nyankee@h2\nturn@h3")

	// More than one reading of the records holds.
	want := api.Ambiguous
	for i := range paging.MaxLimit + 1 {
		host := fmt.Sprintf("h%04d", i)
		_, _, err := f.store.Register(t.Context(), store.Session{User: "ann", Host: host, ID: "s", Process: "q"}, "many")
		ok(t, err)
		want += "\nmany@" + host
	}
	refusal("many", want)
}

// R-LP0X-MHOE
func TestSendToNobody(t *testing.T) {
	f := newFixture(t)
	s, ended := on("ld01", "a", "p"), on("ld01", "b", "p")
	f.register(s, "former")
	f.register(s, "alpha")
	f.register(ended, "gone")
	f.end(ended)
	f.register(session{"bob", "ld01", "c", "p"}, "foreign")
	longest := strings.Repeat("n", 64) + "@" + strings.Repeat("h", 255)
	for _, to := range []string{
		"nobody", "nobody@ld01", "alpha@ld02", "a@ld02", "alph", "former", "former@ld01", "gone", "gone@ld01", "b", "b@ld01",
		"foreign", "foreign@ld01", "c", store.Service, store.Service + "@ld01", longest,
	} {
		refused(t, f.post("send", s, m{"to": to, "text": "x"}), http.StatusNotFound, api.NoAddress)
	}
}

// R-C4EO-S9GC
func TestSendRefusals(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "a", "p")
	f.register(s, "alpha")
	longest := strings.Repeat("n", 64) + "@" + strings.Repeat("h", 255)
	f.watch(s, longest)
	f.told(s, m{"address": longest})
	for _, to := range []string{"", "@", "@ld01", "alpha@", "alpha@ld01@ld01", "alpha@@ld01", "alpha ", "al*", "alpha@ld*", "alpha@l d", "é", "alpha@é", "n" + longest, longest + "h", strings.Repeat("n", 65)} {
		refused(t, f.post("send", s, m{"to": to, "text": "x"}), http.StatusBadRequest, api.BadRequest)
		refused(t, f.post("watch", s, m{"to": to}), http.StatusBadRequest, api.BadRequest)
	}
	refused(t, f.post("send", s, m{"to": "alpha", "text": ""}), http.StatusBadRequest, api.BadRequest)
	for _, text := range []string{strings.Repeat("x", api.MaxText+1), strings.Repeat("é", api.MaxText/2) + "x", strings.Repeat("日", api.MaxText/3+1)} {
		refused(t, f.post("send", s, m{"to": "alpha", "text": text}), http.StatusRequestEntityTooLarge, api.TooLarge)
	}
	whole := strings.Repeat("é", api.MaxText/2)
	f.send(s, "alpha", whole)
	eq(t, f.peek(s, nil), []string{whole})
}

// R-LQ8U-09F3
func TestSendToSilent(t *testing.T) {
	f := newFixture(t)
	s, named, bare := on("ld01", "a", "p"), on("ld01", "b", "p"), on("ld01", "bare", "p")
	f.register(s, "alpha")
	f.register(named, "beta")
	f.join(bare)
	f.advance(silent)
	eq(t, names(t, f.get("ann", "all=true&state=silent")), []string{"alpha@ld01", "bare@ld01", "beta@ld01"})
	for to, recipient := range map[string]session{"beta": named, "bare": bare} {
		f.send(s, to, "while silent")
		eq(t, names(t, f.get("ann", "all=true&state=silent&name="+to)), []string{to + "@ld01"})
		eq(t, f.peek(recipient, nil), []string{"while silent"})
	}
}

// ends is each way in which the session ends; the one that takes its name or its
// id is left registered.
func (f *fixture) ends(s session) map[string]func() {
	resumed, next := s, s
	resumed.process = "resumed"
	next.id = "next"
	return map[string]func(){
		"reported over": func() { f.end(s) },
		"process over": func() {
			eq(f.t, f.do(s.user, http.MethodPost, "/api/end", encode(f.t, m{"host": s.host, "process": s.process})).Code, http.StatusNoContent)
		},
		"handed over":             func() { f.register(next, f.nameOf(s)) },
		"resumed":                 func() { object(f.t, f.post("register", resumed, nil)) },
		"resumed by another name": func() { f.register(resumed, "renamed") },
	}
}

// nameOf is what stands before the @ in the address of ann's live session.
func (f *fixture) nameOf(s session) string {
	f.t.Helper()
	for _, a := range listed(f.t, f.get("ann", "all=true&limit=500&host="+s.host)) {
		if a["session"] == s.id {
			name, _, _ := strings.Cut(a["address"].(string), "@")
			return name
		}
	}
	f.t.Fatalf("%v is not live", s)
	return ""
}

// R-LRGQ-E15S
func TestUnreadEnds(t *testing.T) {
	s, sender := on("ld01", "a", "p"), on("ld02", "sender", "q")
	for way := range newFixture(t).ends(s) {
		t.Run(way, func(t *testing.T) {
			f := newFixture(t)
			f.join(sender)
			f.register(s, "alpha")
			f.send(sender, "alpha", "handed over")
			eq(t, f.peek(s, nil), []string{"handed over"})
			f.send(sender, "a", "never seen")
			f.ends(s)[way]()
			// Whoever has its name or its id by now, or registers with either later.
			for _, later := range []session{on("ld01", "next", "p"), on("ld01", "a", "resumed"), s, on("ld01", "c", "p")} {
				for _, name := range []string{"alpha", "renamed"} {
					f.post("register", later, m{"name": name})
					if w := f.post("wait", later, m{"hold": 0}); w.Code == http.StatusOK {
						eq(t, texts(t, w), []string{})
					}
				}
			}
			f.register(s, "alpha")
			eq(t, f.peek(s, nil), []string{})
		})
	}
}
