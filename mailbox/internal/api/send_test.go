package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// R-OYRK-OTFK
func TestSend(t *testing.T) {
	f := newFixture(t)
	a, b, bob := on("ld01", "a", "p"), on("ld02", "b", "p"), session{"bob", "ld01", "a", "p"}
	f.register(a, "alpha")
	f.register(b, "beta")
	f.register(bob, "alpha")
	last := 0.0
	for i, tc := range []struct {
		from    session
		to, got string
	}{{a, "beta", "beta@ld02"}, {a, "beta@ld02", "beta@ld02"}, {bob, "alpha", "alpha@ld01"}, {b, "alpha@ld01", "alpha@ld01"}, {a, "alpha", "alpha@ld01"}} {
		sent := object(t, f.post("send", tc.from, m{"to": tc.to, "text": fmt.Sprint("text ", i)}))
		number := sent["number"].(float64)
		if number <= last || number != float64(int64(number)) {
			t.Fatalf("number %v follows %v", number, last)
		}
		last = number
		eq(t, sent, m{"address": tc.got, "number": number})
	}
	handed := func(s session) (all []string) {
		for _, message := range object(t, f.post("wait", s, nil))["messages"].([]any) {
			all = append(all, message.(map[string]any)["from"].(string)+" "+message.(map[string]any)["text"].(string))
		}
		return all
	}
	eq(t, handed(b), []string{"alpha@ld01 text 0", "alpha@ld01 text 1"})
	eq(t, handed(a), []string{"beta@ld02 text 3", "alpha@ld01 text 4"})
	eq(t, handed(bob), []string{"alpha@ld01 text 2"})
}

// R-BZJ3-96HK
func TestSendToName(t *testing.T) {
	f := newFixture(t)
	a, b := on("ld01", "a", "p"), on("ld02", "b", "p")
	f.register(a, "alpha")
	f.register(b, "beta")
	to := func() any { return object(t, f.post("send", a, m{"to": "beta", "text": "x"}))["address"] }
	eq(t, to(), any("beta@ld02"))
	f.end(b)
	eq(t, to(), any("beta@ld02"))
	// An ended one counts, so that with another there are two.
	f.register(on("ld03", "c", "p"), "beta")
	refused(t, f.post("send", a, m{"to": "beta", "text": "x"}), http.StatusUnprocessableEntity, api.Ambiguous+"\nbeta@ld02\nbeta@ld03")
}

// R-C1YW-0PYY
func TestSendAmbiguous(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "a", "p")
	f.register(s, "alpha")
	f.register(s, "sender")
	for _, host := range []string{"b", "B", "a.b", "a-b"} {
		f.register(on(host, "s", "p"), "alpha")
	}
	f.register(on("zz", "s", "p"), "alphabet")
	f.register(on("zz", "t", "p"), "Alpha")
	f.register(session{"bob", "zz", "s", "p"}, "alpha")
	f.end(on("B", "s", "p"))
	refused(t, f.post("send", s, m{"to": "alpha", "text": "x"}), http.StatusUnprocessableEntity,
		api.Ambiguous+"\nalpha@B\nalpha@a-b\nalpha@a.b\nalpha@b\nalpha@ld01")

	// More than one reading of the records holds.
	want := api.Ambiguous
	for i := range paging.MaxLimit + 1 {
		host := fmt.Sprintf("h%04d", i)
		_, err := f.store.Register(t.Context(), store.Session{User: "ann", Host: host, ID: "s", Process: "q"}, "many")
		ok(t, err)
		want += "\nmany@" + host
	}
	refused(t, f.post("send", s, m{"to": "many", "text": "x"}), http.StatusUnprocessableEntity, want)
}

// R-C36S-EHPN, R-C4EO-S9GC
func TestSendRefusals(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "a", "p")
	f.register(s, "alpha")
	f.register(session{"bob", "ld01", "a", "p"}, "foreign")
	longest := strings.Repeat("n", 64) + "@" + strings.Repeat("h", 255)
	for _, to := range []string{"nobody", "nobody@ld01", "alpha@ld02", "Alpha", "ALPHA@ld01", "alph", "foreign", "foreign@ld01", longest} {
		refused(t, f.post("send", s, m{"to": to, "text": "x"}), http.StatusNotFound, api.NoAddress)
	}
	for _, to := range []string{"", "@", "@ld01", "alpha@", "alpha@ld01@ld01", "alpha@@ld01", "alpha ", "al*", "alpha@ld*", "alpha@l d", "é", "alpha@é", "n" + longest, longest + "h", strings.Repeat("n", 65)} {
		refused(t, f.post("send", s, m{"to": to, "text": "x"}), http.StatusBadRequest, api.BadRequest)
	}
	refused(t, f.post("send", s, m{"to": "alpha", "text": ""}), http.StatusBadRequest, api.BadRequest)
	for _, text := range []string{strings.Repeat("x", api.MaxText+1), strings.Repeat("é", api.MaxText/2) + "x", strings.Repeat("日", api.MaxText/3+1)} {
		refused(t, f.post("send", s, m{"to": "alpha", "text": text}), http.StatusRequestEntityTooLarge, api.TooLarge)
	}
	whole := strings.Repeat("é", api.MaxText/2)
	f.send(s, "alpha", whole)
	eq(t, f.peek(s, nil), []string{whole})
}

// R-C5ML-6171
func TestSendToAbsent(t *testing.T) {
	f := newFixture(t)
	s, b, c := on("ld01", "a", "p"), on("ld01", "b", "p"), on("ld01", "c", "p")
	f.register(s, "alpha")
	f.register(b, "beta")
	f.advance(silent)
	eq(t, names(t, f.get("ann", "state=silent")), []string{"alpha@ld01", "beta@ld01"})
	f.send(s, "beta", "while silent")
	first := f.peek(b, nil)
	eq(t, first, []string{"while silent"})
	f.end(b)
	f.send(s, "beta", "while ended")
	f.advance(time.Minute)
	f.register(c, "beta")
	eq(t, f.peek(c, nil), []string{"while silent", "while ended"})
	f.end(c)
	f.send(s, "beta@ld01", "ended again")
	f.register(b, "beta")
	eq(t, f.peek(b, nil), []string{"while silent", "while ended", "ended again"})
}
