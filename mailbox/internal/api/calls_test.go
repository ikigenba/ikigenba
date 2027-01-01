package api_test

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// R-BH8L-IMD5
func TestRegister(t *testing.T) {
	f := newFixture(t)
	first := on("ld01", "s1", "p1")
	f.register(first, "reviewer")
	f.expect("reviewer@ld01", store.Registered, f.stamp())
	f.peek(first, nil)
	f.expect("reviewer@ld01", store.Listening, f.stamp())

	// Another session takes it, then the same session id from another process.
	for _, next := range []session{on("ld01", "s2", "p1"), on("ld01", "s2", "p2")} {
		f.register(next, "reviewer")
		f.expect("reviewer@ld01", store.Registered, f.stamp())
		refused(t, f.post("wait", first, m{"hold": 0}), http.StatusConflict, api.Taken)
		f.send(next, "reviewer@ld01", "x")
		f.peek(next, nil)
		f.expect("reviewer@ld01", store.Listening, f.stamp())
		first = next
	}
	// One that ended is taken again.
	f.end(first)
	f.register(first, "reviewer")
	f.expect("reviewer@ld01", store.Registered, f.stamp())
	// The same name on another host is another address.
	f.register(on("ld02", "s1", "p1"), "reviewer")
	f.send(first, "reviewer@ld01", "x")
}

// R-BJOE-A5UJ
func TestRegisterWithoutName(t *testing.T) {
	f := newFixture(t)
	s, resumed, other := on("ld01", "s1", "p1"), on("ld01", "s1", "p2"), on("ld01", "s2", "p1")
	back := func(s session) {
		t.Helper()
		eq(t, object(t, f.post("register", s, nil)), m{"address": "reviewer@ld01"})
		f.send(s, "reviewer", "x")
	}
	refused(t, f.post("register", s, nil), http.StatusGone, api.NoName)
	f.register(s, "first")
	f.register(s, "reviewer")
	for _, never := range []session{other, on("ld02", "s1", "p1"), {"bob", "ld01", "s1", "p1"}} {
		refused(t, f.post("register", never, nil), http.StatusGone, api.NoName)
	}
	// Held, from another process, after an end, and when another holds it.
	back(s)
	held := f.hold(s, m{"confirm": f.send(s, "reviewer", "y")})
	back(resumed)
	refused(t, held.answer(), http.StatusConflict, api.Taken)
	f.expect("reviewer@ld01", store.Registered, f.stamp())
	f.end(resumed)
	back(resumed)
	f.end(resumed)
	back(s)
	f.register(other, "reviewer")
	back(resumed)
	refused(t, f.post("wait", other, nil), http.StatusConflict, api.Taken)
}

// R-WXG4-UOOY
func TestRegisterEndsOthers(t *testing.T) {
	f := newFixture(t)
	s, resumed := on("ld01", "s1", "p1"), on("ld01", "s1", "p2")
	f.register(on("ld01", "s2", "p1"), "other")
	f.register(on("ld02", "s1", "p1"), "elsewhere")
	f.register(s, "one")
	f.register(s, "two")
	f.expect("one@ld01", store.Ended, f.stamp())
	f.register(resumed, "three")
	f.expect("two@ld01", store.Ended, f.stamp())
	f.expect("three@ld01", store.Registered, f.stamp())
	refused(t, f.post("wait", s, nil), http.StatusGone, api.NoName)
	eq(t, names(t, f.get("ann", "state=registered")), []string{"elsewhere@ld02", "other@ld01", "three@ld01"})
}

// R-WYO1-8GFN
func TestRegisterSameName(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	f.register(s, "reviewer")
	f.advance(silent)
	f.expect("reviewer@ld01", store.Silent, listed(t, f.get("ann", ""))[0]["last_heard"].(string))
	f.register(s, "reviewer")
	f.expect("reviewer@ld01", store.Registered, f.stamp())

	held := f.hold(s, nil)
	f.register(s, "reviewer")
	object(t, f.post("register", s, nil))
	f.expect("reviewer@ld01", store.Listening, f.stamp())
	f.send(s, "reviewer", "still open")
	eq(t, texts(t, held.answer()), []string{"still open"})
	f.advance(silent)
	f.register(s, "reviewer")
	f.expect("reviewer@ld01", store.Listening, f.stamp())
}

// R-BNC3-FH2M
func TestEnd(t *testing.T) {
	f := newFixture(t)
	a, b, c, d := on("ld01", "a", "p"), on("ld01", "b", "p"), on("ld01", "c", "q"), on("ld02", "d", "p")
	e, bob := on("ld01", "e", "p"), session{"bob", "ld01", "a", "p"}
	for _, s := range []session{a, b, c, d, e, bob} {
		f.register(s, s.id)
	}
	gone := func(w int, header http.Header, body string) {
		t.Helper()
		eq(t, w, http.StatusNoContent)
		eq(t, body, "")
		eq(t, header.Get("Content-Type"), "")
	}
	w := f.post("end", a, nil)
	gone(w.Code, w.Header(), w.Body.String())
	eq(t, names(t, f.get("ann", "state=ended")), []string{"a@ld01"})
	w = f.do("ann", http.MethodPost, "/api/end", `{"host":"ld01","process":"p"}`)
	gone(w.Code, w.Header(), w.Body.String())
	eq(t, names(t, f.get("ann", "state=ended")), []string{"a@ld01", "b@ld01", "e@ld01"})
	eq(t, names(t, f.get("ann", "state=registered")), []string{"c@ld01", "d@ld02"})
	eq(t, names(t, f.get("bob", "state=registered")), []string{"a@ld01"})
	refused(t, f.post("wait", b, nil), http.StatusGone, api.NoName)
}

// R-BOJZ-T8TB
func TestEndOfNone(t *testing.T) {
	f := newFixture(t)
	old, s, never, over := on("ld01", "s1", "p1"), on("ld01", "s1", "p2"), on("ld01", "s2", "p3"), on("ld01", "s4", "p4")
	f.register(old, "reviewer")
	f.register(s, "reviewer")
	f.register(over, "builder")
	f.end(over)
	before := listed(t, f.get("ann", ""))
	f.advance(time.Minute)
	for _, none := range []session{old, never, over} {
		f.end(none)
		eq(t, f.do("ann", http.MethodPost, "/api/end", encode(t, m{"host": none.host, "process": none.process})).Code, http.StatusNoContent)
		eq(t, listed(t, f.get("ann", "")), before)
	}
	refused(t, f.post("wait", old, nil), http.StatusConflict, api.Taken)
	eq(t, f.peek(s, nil), []string{})
}

// R-BPRW-70K0
func TestList(t *testing.T) {
	f := newFixture(t)
	eq(t, object(t, f.get("ann", "")), m{"addresses": []any{}})
	want := []string{"-@b", "B@b", "B@b.c", "_@b", "a@B", "a@_", "a@b", "a-b@a", "a.b@a", "a0@a", "ab@a", "b@a"}
	for _, i := range []int{7, 2, 11, 0, 5, 9, 1, 3, 10, 6, 4, 8} {
		name, host, _ := strings.Cut(want[i], "@")
		f.register(on(host, want[i], "p"), name)
	}
	f.register(session{"bob", "a", "s", "p"}, "bob")
	f.end(on("b", "B@b", "p"))
	f.peek(on("a", "b@a", "p"), nil)
	entries := listed(t, f.get("ann", ""))
	eq(t, len(entries), len(want))
	for i, entry := range entries {
		state := store.Registered
		switch want[i] {
		case "B@b":
			state = store.Ended
		case "b@a":
			state = store.Listening
		}
		eq(t, entry, m{"address": want[i], "state": state, "last_heard": f.stamp()})
	}
}

// R-BQZS-KSAP
func TestListFilters(t *testing.T) {
	f := newFixture(t)
	for _, address := range []string{"rev@ld01", "rev@LD01", "rev.a@ld01", "rev-a@ld01", "Rev@ld01", "a.rev@ld011", "r_v@ld01"} {
		name, host, _ := strings.Cut(address, "@")
		f.register(on(host, address, "p"), name)
	}
	f.advance(silent)
	f.register(on("ld01", "rev@ld01", "p"), "rev")
	f.peek(on("ld01", "rev.a@ld01", "p"), nil)
	f.end(on("ld01", "r_v@ld01", "p"))
	for query, want := range map[string][]string{
		"state=&host=&name=":               {"Rev@ld01", "a.rev@ld011", "r_v@ld01", "rev@LD01", "rev@ld01", "rev-a@ld01", "rev.a@ld01"},
		"state=registered":                 {"rev@ld01"},
		"state=listening":                  {"rev.a@ld01"},
		"state=ended":                      {"r_v@ld01"},
		"state=silent":                     {"Rev@ld01", "a.rev@ld011", "rev@LD01", "rev-a@ld01"},
		"host=LD01":                        {"rev@LD01"},
		"host=ld0":                         {},
		"name=rev":                         {"rev@LD01", "rev@ld01"},
		"name=*":                           {"Rev@ld01", "a.rev@ld011", "r_v@ld01", "rev@LD01", "rev@ld01", "rev-a@ld01", "rev.a@ld01"},
		"name=rev*":                        {"rev@LD01", "rev@ld01", "rev-a@ld01", "rev.a@ld01"},
		"name=*rev":                        {"a.rev@ld011", "rev@LD01", "rev@ld01"},
		"name=*r*v*":                       {"a.rev@ld011", "r_v@ld01", "rev@LD01", "rev@ld01", "rev-a@ld01", "rev.a@ld01"},
		"name=r_v":                         {"r_v@ld01"},
		"name=rev.a":                       {"rev.a@ld01"},
		"name=rev*a&host=ld01&state=":      {"rev-a@ld01", "rev.a@ld01"},
		"name=re*&host=ld01&state=silent":  {"rev-a@ld01"},
		"name=rev&host=ld01&state=silent":  {},
		"name=%72ev&host=ld01&unknown=yes": {"rev@ld01"},
	} {
		if got := names(t, f.get("ann", query)); !slices.Equal(got, want) {
			t.Errorf("%s lists %v; want %v", query, got, want)
		}
	}
}

// R-BS7O-YK1E
func TestListPages(t *testing.T) {
	f := newFixture(t)
	var all []string
	for i := range 2*paging.DefaultLimit + 1 {
		// Two hosts for each name, so that a page ends between them.
		name, host := fmt.Sprintf("n%02d", i/2), fmt.Sprintf("h%d", i%2)
		f.register(on(host, name, "p"), name)
		all = append(all, name+"@"+host)
	}
	for query, size := range map[string]int{"": paging.DefaultLimit, "limit=": paging.DefaultLimit, "limit=1": 1, "limit=7": 7, "limit=50": 50, "limit=51": 51, "limit=500": 500, "host=h0&limit=26": 26, "host=h0&limit=5": 5} {
		want := all
		if strings.Contains(query, "host") {
			want = nil
			for i := 0; i < len(all); i += 2 {
				want = append(want, all[i])
			}
		}
		page := ""
		for {
			w := f.get("ann", query+"&page="+page)
			n := min(size, len(want))
			eq(t, names(t, w), want[:n])
			want = want[n:]
			next, there := object(t, w)["next"]
			eq(t, there, len(want) > 0)
			if !there {
				break
			}
			page = url.QueryEscape(next.(string))
		}
	}
}

// R-BTFL-CBS3
func TestListRefusals(t *testing.T) {
	f := newFixture(t)
	f.register(on("ld01", "a", "p"), "a")
	f.register(on("ld01", "b", "p"), "b")
	next := object(t, f.get("ann", "limit=1"))["next"].(string)
	for _, page := range []string{"x", next + "x", next[1:], paging.Token{Tool: "another"}.Encode("a", "ld01")} {
		refused(t, f.get("ann", "page="+url.QueryEscape(page)), http.StatusBadRequest, paging.BadPage)
	}
	for text, limit := range map[string]int{"0": 0, "-1": -1, "501": 501, "99999999999999999999": math.MaxInt, "-99999999999999999999": math.MinInt} {
		_, err := paging.Window(&limit)
		refused(t, f.get("ann", "limit="+text), http.StatusBadRequest, err.Error())
	}
	long := strings.Repeat("x", 65)
	for _, query := range []string{
		"limit=x", "limit=1.5", "limit=0x10", "limit=%205", "limit=1_0",
		"state=open", "state=Ended", "state=*", "state=%20",
		"host=a*", "host=a%20b", "host=a@b", "host=%C3%A9", "host=" + strings.Repeat("x", 256),
		"name=a%20b", "name=a?", "name=[a]", "name=a@b", "name=%C3%A9", "name=" + long, "name=" + strings.Repeat("*", 65), "name=%zz",
	} {
		refused(t, f.get("ann", query), http.StatusBadRequest, api.BadRequest)
	}
	for _, query := range []string{"limit=1", "limit=500", "name=" + long[:64], "name=" + strings.Repeat("*", 64), "host=" + strings.Repeat("x", 255)} {
		object(t, f.get("ann", query))
	}
}

// R-BUNH-Q3IS
func TestStates(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	is := func(state string) {
		t.Helper()
		f.expect("reviewer@ld01", state, f.stamp())
	}
	for _, loss := range []func(){func() { f.end(s) }, func() { f.register(s, "another") }} {
		f.register(s, "reviewer")
		is(store.Registered)
		f.send(s, "reviewer", "x")
		is(store.Registered)
		refused(t, f.post("wait", s, m{"confirm": 1 << 40}), http.StatusBadRequest, api.BadConfirm)
		is(store.Registered)
		f.peek(s, nil)
		is(store.Listening)
		f.send(s, "reviewer", "x")
		is(store.Listening)
		loss()
		is(store.Ended)
		f.register(on("ld01", "s2", "p2"), "sender")
		f.send(on("ld01", "s2", "p2"), "reviewer", "x")
		is(store.Ended)
		f.register(on("ld01", "s3", "p3"), "reviewer")
		is(store.Registered)
		f.end(on("ld01", "s3", "p3"))
	}
}

// R-BVVE-3V9H
func TestSilence(t *testing.T) {
	f := newFixture(t)
	s, over := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	f.register(over, "over")
	f.end(over)
	f.register(s, "reviewer")
	quiet := func(before string) {
		t.Helper()
		heard := f.stamp()
		f.advance(silent - time.Millisecond)
		f.expect("reviewer@ld01", before, heard)
		f.advance(time.Millisecond)
		f.expect("reviewer@ld01", store.Silent, heard)
		f.advance(silent)
		f.expect("reviewer@ld01", store.Silent, heard)
	}
	overAt := f.stamp()
	quiet(store.Registered)
	f.expect("over@ld01", store.Ended, overAt)
	f.register(s, "reviewer")
	quiet(store.Registered)
	f.send(s, "reviewer", "x")
	quiet(store.Registered)
	f.peek(s, nil)
	quiet(store.Listening)
	f.send(s, "reviewer", "x")
	quiet(store.Listening)
	f.register(s, "reviewer")
	quiet(store.Listening)
	f.peek(s, nil)
	f.expect("reviewer@ld01", store.Listening, f.stamp())
}

// R-WW88-GWY9
func TestLastHeard(t *testing.T) {
	f := newFixture(t, func(c *api.Config) { c.MaxWaits = 1 })
	s, other := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	heard := func(act func()) {
		t.Helper()
		f.advance(time.Minute)
		act()
		at := f.stamp()
		f.advance(time.Minute)
		state := listed(t, f.get("ann", "name=reviewer"))[0]["state"].(string)
		f.expect("reviewer@ld01", state, at)
	}
	heard(func() { f.register(s, "reviewer") })
	heard(func() { f.register(s, "reviewer") })
	heard(func() { f.send(s, "reviewer", "x") })
	heard(func() { f.peek(s, nil) })
	heard(func() { f.register(other, "other"); f.register(s, "reviewer") })
	// Neither what others do nor what is refused is contact.
	at := f.stamp()
	f.send(s, "other", "x")
	f.advance(time.Minute)
	f.send(other, "reviewer", "y")
	f.peek(other, nil)
	refused(t, f.post("wait", s, m{"confirm": 1 << 40}), http.StatusBadRequest, api.BadConfirm)
	refused(t, f.post("send", s, m{"to": "nobody", "text": "x"}), http.StatusNotFound, api.NoAddress)
	refused(t, f.post("wait", on("ld01", "s1", "p9"), nil), http.StatusGone, api.NoName)
	f.expect("reviewer@ld01", store.Listening, at)
	// Nor is giving up a name, by an end or by registering another.
	third := on("ld01", "s3", "p3")
	for _, lose := range []func(){func() { f.end(third) }, func() { f.register(third, "another") }} {
		f.register(third, "given-up")
		registered := f.stamp()
		f.advance(time.Minute)
		lose()
		f.expect("given-up@ld01", store.Ended, registered)
	}
	f.end(third)

	last := f.send(s, "reviewer", "z")
	held := f.hold(other, m{"confirm": f.send(s, "other", "x")})
	heard(func() {
		refused(t, f.post("wait", s, m{"confirm": last}), http.StatusServiceUnavailable, api.Busy)
	})
	held.fire <- f.clock()
	eq(t, texts(t, held.answer()), []string{})

	// Open, a wait is contact all the while, and then until it closed.
	held = f.hold(s, nil)
	for range 3 {
		f.advance(silent)
		f.expect("reviewer@ld01", store.Listening, f.stamp())
		eq(t, names(t, f.get("ann", "state=silent")), []string{"other@ld01"})
	}
	held.fire <- f.clock()
	eq(t, texts(t, held.answer()), []string{})
	closed := f.stamp()
	f.advance(time.Minute)
	f.expect("reviewer@ld01", store.Listening, closed)
	f.advance(silent)
	f.expect("reviewer@ld01", store.Silent, closed)
}
