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

// holder is the id of the session that holds ann's address, and nil when nobody
// does.
func (f *fixture) holder(address string) any {
	f.t.Helper()
	for _, a := range listed(f.t, f.get("ann", "all=true&limit=500")) {
		if a["address"] == address {
			return a["session"]
		}
	}
	f.t.Fatalf("%s is not listed", address)
	return nil
}

// R-JRGS-0H86
func TestRegister(t *testing.T) {
	f := newFixture(t)
	first, next, resumed := on("ld01", "s1", "p1"), on("ld01", "s2", "p2"), on("ld01", "s2", "p3")
	holds := func(s session) {
		t.Helper()
		f.register(s, "reviewer")
		eq(t, f.holder("reviewer@"+s.host), any(s.id))
		f.send(s, "reviewer@"+s.host, "x")
		eq(t, f.peek(s, nil), []string{"x"})
	}
	// A name that is new, one whose session ended, one given up, one of the same
	// session id in another process, and the same on another host.
	holds(first)
	f.end(first)
	holds(next)
	f.register(next, "builder")
	holds(first)
	f.end(first)
	f.register(next, "reviewer")
	holds(resumed)
	holds(on("ld02", "s1", "p1"))
	eq(t, f.holder("reviewer@ld01"), any("s2"))
}

// R-L32Q-QMBW
func TestRegisterHeldName(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s", "p")
	for _, holder := range []session{on("ld01", "s1", "p1"), on("ld01", "two\nlines \"<é>\"\u2028", "a 'process'\n{}")} {
		f.register(holder, "reviewer")
		f.advance(silent)
		for _, name := range []string{"reviewer", "REVIEWER"} {
			isHeld(t, f.post("register", s, m{"name": name}), holder)
		}
		refused(t, f.post("wait", s, nil), http.StatusGone, api.NoSession)
		eq(t, f.holder("reviewer@ld01"), any(holder.id))
		f.end(holder)
	}
	// Also when the one that asks is live, which it stays.
	f.register(on("ld01", "s1", "p1"), "reviewer")
	f.register(s, "builder")
	isHeld(t, f.post("register", s, m{"name": "reviewer"}), on("ld01", "s1", "p1"))
	eq(t, f.holder("builder@ld01"), any("s"))
}

// R-FBUB-5ZZA
func TestRegisterHandsOver(t *testing.T) {
	f := newFixture(t)
	old, next, named, bare := on("ld01", "old", "p"), on("ld01", "next", "p"), on("ld01", "named", "p"), on("ld01", "bare", "p")
	far := on("ld02", "old", "p")
	f.register(old, "reviewer")
	f.register(far, "reviewer")
	f.register(named, "builder")
	f.join(bare)
	f.send(old, "old@ld01", "unread")
	f.register(next, "reviewer")
	eq(t, f.holder("reviewer@ld01"), any("next"))
	eq(t, f.peek(next, nil), []string{})
	refused(t, f.post("wait", old, nil), http.StatusConflict, api.Taken)
	eq(t, names(t, f.get("ann", "all=true")), []string{"bare@ld01", "builder@ld01", "reviewer@ld01", "reviewer@ld02"})
	// One that was live takes it too, and its own name is then nobody's.
	f.register(named, "reviewer")
	eq(t, f.holder("reviewer@ld01"), any("named"))
	eq(t, f.holder("builder@ld01"), nil)
	refused(t, f.post("wait", next, nil), http.StatusConflict, api.Taken)
	// Any other register leaves the rest of the process alone.
	f.register(next, "another")
	f.join(on("ld01", "late", "p"))
	f.register(named, "builder")
	for _, s := range []session{far, next, named, bare, on("ld01", "late", "p")} {
		eq(t, f.peek(s, nil), []string{})
	}
}

// R-L5IJ-I5TA
func TestRegisterResumes(t *testing.T) {
	for _, before := range []string{"", "reviewer"} {
		for _, after := range []string{"", "reviewer", "builder"} {
			t.Run(before+" "+after, func(t *testing.T) {
				f := newFixture(t)
				old, next, far := on("ld01", "s1", "p1"), on("ld01", "s1", "p2"), on("ld02", "s1", "p1")
				name := func(s session, name string) m {
					further := m{}
					if name != "" {
						further["name"] = name
					}
					return object(t, f.post("register", s, further))
				}
				name(old, before)
				f.join(far)
				f.send(far, "s1@ld01", "unread")
				address := name(next, after)["address"].(string)
				refused(t, f.post("wait", old, nil), http.StatusConflict, api.Taken)
				eq(t, f.peek(next, nil), []string{})
				eq(t, f.peek(far, nil), []string{})
				live := []string{}
				for _, a := range listed(t, f.get("ann", "all=true&host=ld01")) {
					if a["state"] != store.Ended {
						live = append(live, a["address"].(string))
					}
				}
				eq(t, live, []string{address})
			})
		}
	}
}

// R-L6QF-VXJZ
func TestRegisterWithoutName(t *testing.T) {
	f := newFixture(t)
	s, resumed, other := on("ld01", "s1", "p1"), on("ld01", "s1", "p2"), on("ld01", "s2", "p1")
	back := func(s session) {
		t.Helper()
		eq(t, object(t, f.post("register", s, nil)), m{"address": "reviewer@ld01"})
		eq(t, f.holder("reviewer@ld01"), any(s.id))
	}
	f.join(s)
	eq(t, f.holder("s1@ld01"), any("s1"))
	f.register(s, "first")
	f.register(s, "reviewer")
	for _, never := range []session{other, on("ld02", "s1", "p1"), {"bob", "ld01", "s1", "p1"}} {
		f.join(never)
	}
	// Still its own, from another process, and after an end.
	back(s)
	back(resumed)
	f.end(resumed)
	back(resumed)
	f.end(resumed)
	back(s)
	// Held by another, of another process or of its own, which then stays live.
	for _, holder := range []session{on("ld01", "s3", "p3"), on("ld01", "s3", "p1")} {
		f.end(s)
		f.register(holder, "reviewer")
		for range 2 {
			eq(t, object(t, f.post("register", s, nil)), m{"address": "s1@ld01", "held": "reviewer@ld01"})
			eq(t, f.holder("reviewer@ld01"), any("s3"))
			eq(t, f.holder("s1@ld01"), any("s1"))
		}
		f.end(holder)
		back(s)
	}
}

// R-L7YC-9PAO
func TestRegisterRefusals(t *testing.T) {
	f := newFixture(t)
	holder := on("ld01", "holder", "q")
	for _, id := range []string{"two words", "é", "a@b", "a*", strings.Repeat("x", 65)} {
		s := on("ld01", id, "p")
		refused(t, f.post("register", s, nil), http.StatusUnprocessableEntity, api.NeedsName)
		refused(t, f.post("wait", s, nil), http.StatusGone, api.NoSession)
		f.register(s, "reviewer")
		f.end(s)
		eq(t, object(t, f.post("register", s, nil)), m{"address": "reviewer@ld01"})
		f.end(s)
		// Its name is another's by now.
		f.register(holder, "reviewer")
		refused(t, f.post("register", s, nil), http.StatusUnprocessableEntity, api.NeedsName)
		f.end(holder)
	}
	f.join(on("ld01", strings.Repeat("x", 64), "p"))

	s := on("ld01", "s", "p")
	for _, own := range []string{store.Service, strings.ToUpper(store.Service), strings.ToUpper(store.Service[:1]) + store.Service[1:]} {
		refused(t, f.post("register", s, m{"name": own}), http.StatusUnprocessableEntity, api.Reserved)
		refused(t, f.post("register", on("ld01", own, "p"), nil), http.StatusUnprocessableEntity, api.Reserved)
		refused(t, f.post("register", on("ld01", own, "p"), m{"name": "fine"}), http.StatusUnprocessableEntity, api.Reserved)
	}
	refused(t, f.post("wait", s, nil), http.StatusGone, api.NoSession)
	f.register(s, store.Service+"s")
	// Only the case of ASCII letters is no matter: ſ is another letter than s.
	f.register(on("ld01", strings.Replace(store.Service, "s", "ſ", 1), "p"), "fine")
}

// R-L968-NH1D
func TestRegisterAgain(t *testing.T) {
	for _, first := range []string{"", "one"} {
		t.Run("first "+first, func(t *testing.T) {
			f := newFixture(t)
			s, watched, watcher := on("ld01", "s", "p"), on("ld01", "watched", "q"), on("ld01", "watcher", "r")
			f.join(watched)
			f.join(watcher)
			address := "s@ld01"
			again := func(name string) {
				t.Helper()
				if name != "" {
					address = name + "@ld01"
					f.register(s, name)
				} else {
					eq(t, object(t, f.post("register", s, nil)), m{"address": address})
				}
			}
			again(first)
			f.watch(s, "watched")
			f.watch(watcher, "s")
			confirmed := f.send(watcher, "s", "confirmed")
			f.send(watcher, "s", "unread")

			// Registered stays registered, and listening stays listening.
			state := store.Registered
			for round := range 2 {
				for _, name := range []string{"", fmt.Sprint("two", round), "", "three", "Three"} {
					former := address
					f.advance(silent)
					f.expect(address, store.Silent, listed(t, f.get("ann", "all=true&state=silent&name="+strings.TrimSuffix(address, "@ld01")))[0]["last_heard"].(string))
					again(name)
					f.expect(address, state, f.stamp())
					if !strings.EqualFold(former, address) && former != "s@ld01" {
						eq(t, f.holder(former), nil)
						eq(t, names(t, f.get("ann", "state=ended&name="+strings.TrimSuffix(former, "@ld01"))), []string{former})
					}
				}
				if state == store.Registered {
					eq(t, f.peek(s, m{"confirm": confirmed}), []string{"unread"})
					state = store.Listening
				}
			}
			eq(t, f.peek(s, nil), []string{"unread"})
			last := f.send(watcher, "s", "last")
			eq(t, f.peek(s, m{"confirm": confirmed}), []string{"unread", "last"})

			held := f.hold(s, m{"confirm": last})
			again("four")
			again("")
			f.expect("four@ld01", store.Listening, f.stamp())
			f.end(watched)
			eq(t, messages(t, held.answer())[0]["exit"], any(map[string]any{"address": "watched@ld01", "session": "watched"}))
			f.told(s, m{"address": "watched@ld01", "session": "watched"})
			eq(t, f.peek(watcher, nil), []string{})
			f.end(s)
			f.told(watcher, m{"address": "s@ld01", "session": "s"})
		})
	}
}

// R-LAE5-18S2
func TestEnd(t *testing.T) {
	f := newFixture(t)
	a, b, c, d := on("ld01", "a", "p"), on("ld01", "b", "p"), on("ld01", "c", "q"), on("ld02", "d", "p")
	e, upper, bob := on("ld01", "e", "p"), on("ld01", "upper", "P"), session{"bob", "ld01", "a", "p"}
	bare, both := on("ld01", "bare", "p"), on("ld01", "both", "p")
	for _, s := range []session{a, b, c, d, e, upper, bob} {
		f.register(s, "n"+s.id)
	}
	f.join(bare)
	f.join(both)
	// The id and the process of a, on another host.
	f.join(on("ld02", "a", "p"))
	gone := func(w int, header http.Header, body string) {
		t.Helper()
		eq(t, w, http.StatusNoContent)
		eq(t, body, "")
		eq(t, header.Get("Content-Type"), "")
	}
	for _, s := range []session{a, bare} {
		w := f.post("end", s, nil)
		gone(w.Code, w.Header(), w.Body.String())
		refused(t, f.post("wait", s, nil), http.StatusGone, api.NoSession)
	}
	eq(t, names(t, f.get("ann", "state=ended")), []string{"na@ld01"})
	eq(t, names(t, f.get("ann", "all=true&state=registered")), []string{"a@ld02", "both@ld01", "nb@ld01", "nc@ld01", "nd@ld02", "ne@ld01", "nupper@ld01"})
	w := f.do("ann", http.MethodPost, "/api/end", `{"host":"ld01","process":"p"}`)
	gone(w.Code, w.Header(), w.Body.String())
	for _, s := range []session{b, e, both} {
		refused(t, f.post("wait", s, nil), http.StatusGone, api.NoSession)
	}
	eq(t, names(t, f.get("ann", "state=ended")), []string{"na@ld01", "nb@ld01", "ne@ld01"})
	eq(t, names(t, f.get("ann", "all=true&state=registered")), []string{"a@ld02", "nc@ld01", "nd@ld02", "nupper@ld01"})
	eq(t, names(t, f.get("bob", "state=registered")), []string{"na@ld01"})
}

// R-LBM1-F0IR
func TestEndOfNone(t *testing.T) {
	f := newFixture(t)
	old, s, never, over, watcher := on("ld01", "s1", "p1"), on("ld01", "s1", "p2"), on("ld01", "s2", "p3"), on("ld01", "s4", "p4"), on("ld02", "w", "p")
	f.register(old, "reviewer")
	f.register(s, "reviewer")
	f.register(over, "builder")
	f.end(over)
	f.join(watcher)
	f.watch(watcher, "reviewer")
	f.send(watcher, "reviewer", "kept")
	before := listed(t, f.get("ann", "all=true"))
	f.advance(time.Minute)
	for _, none := range []session{old, never, over, on("ld02", "s1", "p2")} {
		f.end(none)
		eq(t, f.do("ann", http.MethodPost, "/api/end", encode(t, m{"host": none.host, "process": none.process})).Code, http.StatusNoContent)
		eq(t, listed(t, f.get("ann", "all=true")), before)
	}
	refused(t, f.post("wait", old, nil), http.StatusConflict, api.Taken)
	eq(t, f.peek(s, nil), []string{"kept"})
	eq(t, f.peek(watcher, nil), []string{})
	f.end(s)
	f.told(watcher, m{"address": "reviewer@ld01", "session": "s1"})
}

// R-LCTX-SS9G
func TestList(t *testing.T) {
	f := newFixture(t)
	eq(t, object(t, f.get("ann", "")), m{"addresses": []any{}})
	want := []string{"-@b", "B@b", "B@b.c", "_@b", "a@B", "a@_", "a@a", "a-b@a", "a.b@a", "a0@a", "ab@a", "b@a"}
	for _, i := range []int{7, 2, 11, 0, 5, 9, 1, 3, 10, 6, 4, 8} {
		name, host, _ := strings.Cut(want[i], "@")
		f.register(on(host, "of "+want[i], "p"), name)
	}
	f.register(session{"bob", "a", "s", "p"}, "bob")
	f.end(on("b.c", "of B@b.c", "p"))
	f.peek(on("a", "of b@a", "p"), nil)
	// One that is given up stays.
	f.register(on("z", "s", "p"), "z0")
	f.register(on("z", "s", "p"), "z1")
	// One that another session takes is there once, whether its holder gave it up
	// or ended.
	f.register(on("z", "former", "p"), "z2")
	f.register(on("z", "former", "p"), "z3")
	f.register(on("z", "t", "p"), "z2")
	f.end(on("z", "former", "p"))
	f.register(on("z", "u", "p"), "z3")
	entries := listed(t, f.get("ann", ""))
	eq(t, len(entries), len(want)+4)
	for i, entry := range entries[:len(want)] {
		expected := m{"address": want[i], "state": store.Registered, "last_heard": f.stamp(), "session": "of " + want[i]}
		switch want[i] {
		case "B@b.c":
			expected["state"] = store.Ended
			delete(expected, "session")
		case "b@a":
			expected["state"] = store.Listening
		}
		eq(t, entry, expected)
	}
	eq(t, entries[len(want):], []m{
		{"address": "z0@z", "state": store.Ended, "last_heard": f.stamp()},
		{"address": "z1@z", "state": store.Registered, "last_heard": f.stamp(), "session": "s"},
		{"address": "z2@z", "state": store.Registered, "last_heard": f.stamp(), "session": "t"},
		{"address": "z3@z", "state": store.Registered, "last_heard": f.stamp(), "session": "u"},
	})
}

// R-LE1U-6K05
func TestListAll(t *testing.T) {
	f := newFixture(t)
	// The sessions bb, dd and ee have no name, and are called as the names of others.
	f.register(on("h", "a", "p"), "bb")
	f.register(on("h", "c", "p"), "bb2")
	f.register(on("h", "c", "p"), "dd")
	f.join(on("h", "bb", "p"))
	f.join(on("g", "bb", "p"))
	f.join(on("h", "dd", "p"))
	f.register(on("h", "z", "p"), "ee")
	f.join(on("h", "ee", "p"))
	f.join(on("h", "over", "p"))
	f.end(on("h", "over", "p"))
	f.join(on("h", "aa", "p"))
	f.end(on("h", "c", "p"))
	f.join(session{"bob", "h", "bob", "p"})
	f.peek(on("h", "dd", "p"), nil)
	entries := func(query string) []string {
		t.Helper()
		list := []string{}
		for _, a := range listed(t, f.get("ann", query)) {
			list = append(list, fmt.Sprint(a["address"], " ", a["session"]))
		}
		return list
	}
	for query, want := range map[string][]string{
		"all=true":                   {"aa@h aa", "bb@g bb", "bb@h a", "bb@h bb", "bb2@h <nil>", "dd@h <nil>", "dd@h dd", "ee@h ee", "ee@h z"},
		"all=true&host=g":            {"bb@g bb"},
		"all=true&name=b*":           {"bb@g bb", "bb@h a", "bb@h bb", "bb2@h <nil>"},
		"all=true&name=aa":           {"aa@h aa"},
		"all=true&state=registered":  {"aa@h aa", "bb@g bb", "bb@h a", "bb@h bb", "ee@h ee", "ee@h z"},
		"all=true&state=listening":   {"dd@h dd"},
		"all=true&state=ended":       {"bb2@h <nil>", "dd@h <nil>"},
		"all=false":                  {"bb@h a", "bb2@h <nil>", "dd@h <nil>", "ee@h z"},
		"all=":                       {"bb@h a", "bb2@h <nil>", "dd@h <nil>", "ee@h z"},
		"":                           {"bb@h a", "bb2@h <nil>", "dd@h <nil>", "ee@h z"},
		"all=false&state=registered": {"bb@h a", "ee@h z"},
	} {
		if got := entries(query); !slices.Equal(got, want) {
			t.Errorf("%s lists %q; want %q", query, got, want)
		}
	}
	eq(t, listed(t, f.get("ann", "all=true&name=aa")), []m{{"address": "aa@h", "state": store.Registered, "last_heard": f.stamp(), "session": "aa"}})
}

// R-LF9Q-KBQU
func TestListFilters(t *testing.T) {
	f := newFixture(t)
	for _, address := range []string{"rev@ld01", "rev@ld02", "rev.a@ld01", "rev-a@ld01", "Prev@ld01", "a.rev@ld011", "r_v@ld01"} {
		name, host, _ := strings.Cut(address, "@")
		f.register(on(host, "of "+address, "p"), name)
	}
	f.advance(silent)
	f.register(on("ld01", "of rev@ld01", "p"), "rev")
	f.peek(on("ld01", "of rev.a@ld01", "p"), nil)
	f.end(on("ld01", "of r_v@ld01", "p"))
	all := []string{"Prev@ld01", "a.rev@ld011", "r_v@ld01", "rev@ld01", "rev@ld02", "rev-a@ld01", "rev.a@ld01"}
	for query, want := range map[string][]string{
		"state=&host=&name=":               all,
		"state=registered":                 {"rev@ld01"},
		"state=listening":                  {"rev.a@ld01"},
		"state=ended":                      {"r_v@ld01"},
		"state=silent":                     {"Prev@ld01", "a.rev@ld011", "rev@ld02", "rev-a@ld01"},
		"host=ld02":                        {"rev@ld02"},
		"host=ld0":                         {},
		"name=rev":                         {"rev@ld01", "rev@ld02"},
		"name=*":                           all,
		"name=rev*":                        {"rev@ld01", "rev@ld02", "rev-a@ld01", "rev.a@ld01"},
		"name=*rev":                        {"Prev@ld01", "a.rev@ld011", "rev@ld01", "rev@ld02"},
		"name=*r*v*":                       all,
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
	var all, every []string
	for i := range 2*paging.DefaultLimit + 1 {
		// Two hosts for each name, and on one of them a session without a name that
		// is called as the name is, so that pages end between them.
		name, host := fmt.Sprintf("n%02d", i/2), fmt.Sprintf("h%d", i%2)
		f.register(on(host, "s"+name, "p"), name)
		address := name + "@" + host
		all = append(all, address)
		if i%2 == 0 {
			f.join(on(host, name, "p"))
			every = append(every, address+" "+name)
		}
		every = append(every, address+" s"+name)
	}
	for query, size := range map[string]int{
		"": paging.DefaultLimit, "limit=": paging.DefaultLimit, "limit=1": 1, "limit=7": 7, "limit=50": 50, "limit=51": 51, "limit=500": 500,
		"host=h0&limit=26": 26, "host=h0&limit=5": 5, "all=true&limit=1": 1, "all=true&limit=7": 7, "all=true&limit=77": 77,
	} {
		want := all
		switch {
		case strings.Contains(query, "host"):
			want = nil
			for i := 0; i < len(all); i += 2 {
				want = append(want, all[i])
			}
		case strings.Contains(query, "all"):
			want = every
		}
		page := ""
		for {
			w := f.get("ann", query+"&page="+page)
			n := min(size, len(want))
			var got []string
			for _, a := range listed(t, w) {
				entry := a["address"].(string)
				if strings.Contains(query, "all") {
					entry += " " + a["session"].(string)
				}
				got = append(got, entry)
			}
			eq(t, got, want[:n])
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

// R-LGHM-Y3HJ
func TestListRefusals(t *testing.T) {
	f := newFixture(t)
	f.register(on("ld01", "a", "p"), "a")
	f.register(on("ld01", "b", "p"), "b")
	next := object(t, f.get("ann", "limit=1"))["next"].(string)
	for _, page := range []string{"x", next + "x", next[1:], paging.Token{Tool: "another"}.Encode("a", "ld01", "a")} {
		refused(t, f.get("ann", "page="+url.QueryEscape(page)), http.StatusBadRequest, paging.BadPage)
	}
	for text, limit := range map[string]int{"0": 0, "-1": -1, "501": 501, "99999999999999999999": math.MaxInt, "-99999999999999999999": math.MinInt} {
		_, err := paging.Window(&limit)
		refused(t, f.get("ann", "limit="+text), http.StatusBadRequest, err.Error())
	}
	long := strings.Repeat("x", 65)
	for _, query := range []string{
		"limit=x", "limit=1.5", "limit=99999999999999999999x", "limit=-99999999999999999999.5", "limit=0x10", "limit=%205", "limit=1_0",
		"state=open", "state=Ended", "state=*", "state=%20",
		"host=a*", "host=a%20b", "host=a@b", "host=%C3%A9", "host=" + strings.Repeat("x", 256),
		"name=a%20b", "name=a?", "name=[a]", "name=a@b", "name=%C3%A9", "name=" + long, "name=" + strings.Repeat("*", 65), "name=%zz",
		"all=yes", "all=1", "all=TRUE", "all=*", "all=%20true",
	} {
		refused(t, f.get("ann", query), http.StatusBadRequest, api.BadRequest)
	}
	for _, query := range []string{"limit=1", "limit=500", "name=" + long[:64], "name=" + strings.Repeat("*", 64), "host=" + strings.Repeat("x", 255), "all=true", "limit=&state=&host=&name=&all=&page="} {
		object(t, f.get("ann", query))
	}
}

// R-LHPJ-BV88
func TestStates(t *testing.T) {
	f := newFixture(t)
	s, sender := on("ld01", "s1", "p1"), on("ld01", "s2", "p2")
	f.register(sender, "sender")
	is := func(address, state string) {
		t.Helper()
		f.expect(address, state, f.stamp())
	}
	for _, lose := range []func(){func() { f.end(s) }, func() { f.register(s, "another") }, func() { f.register(on("ld01", "s1", "p3"), "another") }} {
		f.end(s)
		f.register(s, "reviewer")
		is("reviewer@ld01", store.Registered)
		f.send(s, "reviewer", "x")
		f.watch(s, "sender")
		f.send(sender, "reviewer", "x")
		refused(t, f.post("wait", s, m{"confirm": 1 << 40}), http.StatusBadRequest, api.BadConfirm)
		is("reviewer@ld01", store.Registered)
		f.register(s, "renamed")
		is("renamed@ld01", store.Registered)
		f.peek(s, nil)
		is("renamed@ld01", store.Listening)
		f.register(s, "reviewer")
		f.send(s, "reviewer", "x")
		is("reviewer@ld01", store.Listening)
		lose()
		is("reviewer@ld01", store.Ended)
		f.register(on("ld01", "s3", "p3"), "reviewer")
		is("reviewer@ld01", store.Registered)
		f.end(on("ld01", "s3", "p3"))
	}
	// The same without a name, and for one that is registered anew.
	bare := on("ld01", "bare", "p")
	for range 2 {
		f.join(bare)
		is("bare@ld01", store.Registered)
		f.peek(bare, nil)
		is("bare@ld01", store.Listening)
		f.end(bare)
	}
	// It listens as soon as its first wait is held.
	first := on("ld01", "first", "p4")
	f.register(first, "builder")
	is("builder@ld01", store.Registered)
	held := f.hold(first, nil)
	is("builder@ld01", store.Listening)
	held.fire <- f.clock()
	eq(t, texts(t, held.answer()), []string{})
	is("builder@ld01", store.Listening)
	// One that takes the id or the name of a listening session is a new one.
	for _, s := range []session{on("ld01", "first", "p5"), on("ld01", "next", "p5")} {
		f.register(s, "builder")
		is("builder@ld01", store.Registered)
		f.peek(s, nil)
		is("builder@ld01", store.Listening)
	}
}

// R-BVVE-3V9H
func TestSilence(t *testing.T) {
	f := newFixture(t)
	named, bare, over := on("ld01", "s1", "p1"), on("ld01", "bare", "p1"), on("ld01", "s2", "p2")
	f.register(over, "over")
	f.end(over)
	overAt := f.stamp()
	f.register(named, "reviewer")
	f.join(bare)
	for address, s := range map[string]session{"reviewer@ld01": named, "bare@ld01": bare} {
		object(t, f.post("register", s, nil))
		quiet := func(before string) {
			t.Helper()
			heard := f.stamp()
			f.advance(silent - time.Millisecond)
			f.expect(address, before, heard)
			f.advance(time.Millisecond)
			f.expect(address, store.Silent, heard)
			f.advance(silent)
			f.expect(address, store.Silent, heard)
		}
		quiet(store.Registered)
		f.expect("over@ld01", store.Ended, overAt)
		object(t, f.post("register", s, nil))
		quiet(store.Registered)
		f.send(s, address, "x")
		quiet(store.Registered)
		f.watch(s, address)
		quiet(store.Registered)
		f.peek(s, nil)
		quiet(store.Listening)
		f.send(s, address, "x")
		quiet(store.Listening)
		f.watch(s, address)
		quiet(store.Listening)
		object(t, f.post("register", s, nil))
		quiet(store.Listening)
		f.peek(s, nil)
		f.expect(address, store.Listening, f.stamp())
	}
}

// R-KOLM-X2PR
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
	heard(func() { f.watch(s, "reviewer") })
	heard(func() { f.watch(s, "nobody") })
	heard(func() { f.peek(s, nil) })
	heard(func() { f.register(other, "other"); f.register(s, "reviewer") })
	// Neither what others do nor what is refused is contact.
	f.register(on("ld02", "s", "p"), "other")
	at := f.stamp()
	f.send(s, "other@ld01", "x")
	f.advance(time.Minute)
	f.send(other, "reviewer", "y")
	f.watch(other, "reviewer")
	f.peek(other, nil)
	refused(t, f.post("wait", s, m{"confirm": 1 << 40}), http.StatusBadRequest, api.BadConfirm)
	refused(t, f.post("send", s, m{"to": "nobody", "text": "x"}), http.StatusNotFound, api.NoAddress)
	refused(t, f.post("watch", s, m{"to": "other"}), http.StatusUnprocessableEntity, api.Ambiguous+"\nother@ld01\nother@ld02")
	isHeld(t, f.post("register", s, m{"name": "other"}), other)
	refused(t, f.post("wait", on("ld01", "s1", "p9"), nil), http.StatusGone, api.NoSession)
	f.expect("reviewer@ld01", store.Listening, at)
	f.end(on("ld02", "s", "p"))

	// An address nobody holds was last heard from by its holder while it held it,
	// which giving it up is not, but a wait open until then is.
	third := on("ld01", "s3", "p3")
	for _, lose := range []func(){func() { f.end(third) }, func() { f.register(third, "another") }} {
		f.register(third, "given-up")
		registered := f.stamp()
		f.advance(time.Minute)
		lose()
		f.expect("given-up@ld01", store.Ended, registered)
		f.register(third, "another")
		f.peek(third, nil)
		f.expect("given-up@ld01", store.Ended, registered)
	}
	f.register(third, "given-up")
	held := f.hold(third, nil)
	f.advance(time.Minute)
	f.register(third, "another")
	lost := f.stamp()
	f.advance(time.Minute)
	f.expect("given-up@ld01", store.Ended, lost)
	f.expect("another@ld01", store.Listening, f.stamp())
	held.fire <- f.clock()
	eq(t, texts(t, held.answer()), []string{})
	f.expect("given-up@ld01", store.Ended, lost)
	f.expect("another@ld01", store.Listening, f.stamp())
	held = f.hold(third, nil)
	f.advance(time.Minute)
	lost = f.stamp()
	f.end(third)
	refused(t, held.answer(), http.StatusGone, api.NoSession)
	f.advance(time.Minute)
	f.expect("another@ld01", store.Ended, lost)

	last := f.send(s, "reviewer", "z")
	held = f.hold(other, m{"confirm": f.send(s, "other", "x")})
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
	// So it is when a message answers it.
	held = f.hold(s, nil)
	f.advance(time.Minute)
	f.send(other, "reviewer", "woken")
	eq(t, texts(t, held.answer()), []string{"woken"})
	closed = f.stamp()
	f.advance(time.Minute)
	f.expect("reviewer@ld01", store.Listening, closed)
}

// R-KZF1-LB3T
func TestCase(t *testing.T) {
	f := newFixture(t)
	s, respelled, upper := on("ld01", "s1", "p"), on("LD01", "S1", "p"), on("ld01", "s1", "P")
	watcher := on("ld02", "w", "q")
	f.join(watcher)
	f.register(s, "reviewer")
	f.send(watcher, "Reviewer@Ld01", "one")
	f.send(watcher, "S1", "two")
	eq(t, f.peek(respelled, nil), []string{"one", "two"})
	isHeld(t, f.post("register", on("Ld01", "other", "q"), m{"name": "REVIEWER"}), s)

	// The same session under other spellings, which are then the ones shown.
	f.register(respelled, "Reviewer")
	f.watch(watcher, "REVIEWER")
	eq(t, listed(t, f.get("ann", "all=true&host=ld01")), []m{{"address": "Reviewer@LD01", "state": store.Listening, "last_heard": f.stamp(), "session": "S1"}})
	for _, query := range []string{"host=LD01", "host=ld01", "name=reviewer", "name=REV*", "name=*VIEWER&host=lD01"} {
		eq(t, names(t, f.get("ann", query)), []string{"Reviewer@LD01"})
	}
	for _, to := range []string{"reviewer", "s1", "s1@ld01"} {
		eq(t, object(t, f.post("send", watcher, m{"to": to, "text": "x"}))["address"], any("Reviewer@LD01"))
	}
	eq(t, len(f.peek(s, nil)), 5)
	f.register(on("Ld01", "a", "q"), "twin")
	f.register(on("ld03", "a", "q"), "TWIN")
	refused(t, f.post("send", s, m{"to": "Twin", "text": "x"}), http.StatusUnprocessableEntity, api.Ambiguous+"\ntwin@Ld01\nTWIN@ld03")
	// A session without a name is filtered by its id.
	f.join(on("LD04", "Bare", "q"))
	for _, query := range []string{"name=bare", "name=bA*", "host=ld04"} {
		eq(t, names(t, f.get("ann", "all=true&"+query)), []string{"Bare@LD04"})
	}
	// An open wait is the session's however it, a message or an end spells it.
	for _, waiting := range []session{watcher, on("LD02", "W", "q")} {
		held := f.hold(waiting, nil)
		f.send(s, "W@LD02", "woken")
		eq(t, texts(t, held.answer()), []string{"woken"})
		f.peek(watcher, m{"confirm": f.send(s, "w", "last")})
	}

	// A process is another one.
	refused(t, f.post("wait", upper, nil), http.StatusGone, api.NoSession)
	f.end(upper)
	eq(t, f.do("ann", http.MethodPost, "/api/end", `{"host":"ld01","process":"P"}`).Code, http.StatusNoContent)
	eq(t, f.holder("Reviewer@LD01"), any("S1"))
	eq(t, object(t, f.post("register", upper, nil))["address"], any("Reviewer@ld01"))
	refused(t, f.post("wait", s, nil), http.StatusConflict, api.Taken)
	f.told(watcher, m{"address": "Reviewer@LD01", "session": "S1"})
	held := f.hold(on("LD01", "s1", "P"), nil)
	f.end(on("LD01", "S1", "P"))
	refused(t, held.answer(), http.StatusGone, api.NoSession)
	refused(t, f.post("wait", upper, nil), http.StatusGone, api.NoSession)

	// Of other letters the case tells two ids apart.
	f.register(on("ld01", "é", "p"), "small")
	f.register(on("ld01", "É", "p"), "capital")
	eq(t, f.holder("small@ld01"), any("é"))
	eq(t, f.holder("capital@ld01"), any("É"))

	eq(t, f.do("ann", http.MethodPost, "/api/end", `{"host":"LD01","process":"p"}`).Code, http.StatusNoContent)
	eq(t, f.holder("small@ld01"), nil)
	eq(t, f.holder("capital@ld01"), nil)
}
