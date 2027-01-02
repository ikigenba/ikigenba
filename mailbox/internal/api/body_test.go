package api_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// R-B8PA-U86A
func TestBody(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	const members = `"host":"ld01","session":"s1","process":"p1"`
	send := func(call, body string) int {
		w := f.do("ann", http.MethodPost, "/api/"+call, body)
		if w.Code == http.StatusBadRequest {
			refused(t, w, http.StatusBadRequest, api.BadRequest)
		}
		return w.Code
	}
	for _, kind := range []string{"", "text/plain", "application/x-www-form-urlencoded", "application/json; charset=latin1"} {
		r := request(t.Context(), "ann", http.MethodPost, "/api/register", "{"+members+`,"name":"reviewer"}`)
		if kind != "" {
			r.Header.Set("Content-Type", kind)
		}
		eq(t, object(t, f.serve(r)), m{"address": "reviewer@ld01"})
	}

	// Members that are unknown, one spelled in other capitals among them, and null.
	f.register(s, "reviewer")
	eq(t, send("register", " {"+members+`,"Name":5,"NAME":"x","extra":{"name":["\ud800"]},"name":null} `+"\n"), 200)
	eq(t, names(t, f.get("ann", "")), []string{"reviewer@ld01"})
	eq(t, send("wait", "{"+members+`,"confirm":null,"hold":0}`), 200)
	held := f.hold(s, m{"hold": nil, "confirm": nil})
	eq(t, held.d, hold)
	// A null session is none, so the end is of the whole process.
	eq(t, send("end", `{"host":"ld01","process":"p1","session":null}`), 204)
	refused(t, held.answer(), http.StatusGone, api.NoSession)
	f.register(s, "reviewer")

	for _, body := range []string{
		"", " ", "null", "true", "5", `"x"`, "[]", "[{" + members + "}]", "{", "{" + members, "{" + members + ",}",
		"{" + members + "} x", "{" + members + "}{}", "{" + members + "}]", "host=ld01", "\ufeff{" + members + "}",
		"{" + members + ",\"extra\":\"\xff\"}", "{'host':'ld01'}",
	} {
		for _, call := range []string{"register", "end", "send", "watch", "wait"} {
			eq(t, send(call, body), 400)
		}
	}

	// Every member missing, null or of another type.
	full := map[string]m{
		"register": s.with(m{"name": "reviewer"}),
		"end":      s.with(nil),
		"send":     s.with(m{"to": "reviewer", "text": "x"}),
		"watch":    s.with(m{"to": "reviewer"}),
		"wait":     s.with(m{"confirm": 0, "hold": 0}),
	}
	optional := map[string]bool{"register name": true, "end session": true, "wait confirm": true, "wait hold": true}
	for call, members := range full {
		for member := range members {
			change := func(value any) string {
				other := m{}
				for k, v := range members {
					other[k] = v
				}
				other[member] = value
				return encode(t, other)
			}
			wrong := []any{true, []string{"x"}, m{"x": "y"}, 1.5}
			if member == "confirm" || member == "hold" {
				wrong = append(wrong, "0")
			} else {
				wrong = append(wrong, 7)
			}
			if !optional[call+" "+member] {
				wrong = append(wrong, nil)
				delete(members, member)
				eq(t, send(call, encode(t, members)), 400)
				members[member] = "x"
			}
			for _, value := range wrong {
				if got := send(call, change(value)); got != 400 {
					t.Errorf("%s with %s %v is answered %d", call, member, value, got)
				}
			}
		}
	}

	// Half a surrogate pair is no text, and both halves are one.
	for text, status := range map[string]int{
		`\ud83d\ude00`: 200, `\\ud83d`: 200, `\ufffd`: 200, `\u0000`: 200,
		`\ud83d`: 400, `\ude00`: 400, `\ud83dx`: 400, `\ud83d\n`: 400, `\ude00\ud83d`: 400, `\ud83d\ud83d\ude00`: 400, `\\\ud83d`: 400,
	} {
		if got := send("send", "{"+members+`,"to":"reviewer","text":"`+text+`"}`); got != status {
			t.Errorf("text %s is answered %d; want %d", text, got, status)
		}
	}
}

// R-B9X7-7ZWZ
func TestBodySize(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	f.register(s, "reviewer")
	body := func(size int) string {
		members := encode(t, s.with(m{"to": "reviewer", "text": "x", "hold": 0}))
		return members + strings.Repeat(" ", size-len(members))
	}
	for _, call := range []string{"register", "send", "watch", "wait", "end"} {
		if w := f.do("ann", http.MethodPost, "/api/"+call, body(api.MaxBody)); w.Code >= 300 {
			t.Errorf("%s is answered %d", call, w.Code)
		}
		refused(t, f.do("ann", http.MethodPost, "/api/"+call, body(api.MaxBody+1)), http.StatusRequestEntityTooLarge, api.TooLarge)
		refused(t, f.do("ann", http.MethodPost, "/api/"+call, strings.Repeat("x", api.MaxBody+1)), http.StatusRequestEntityTooLarge, api.TooLarge)
	}
	f.register(s, "reviewer")
	sent := object(t, f.do("ann", http.MethodPost, "/api/send", fmt.Sprintf(`{"host":"ld01","session":"s1","process":"p1","to":"reviewer","text":"%s"}`, strings.Repeat(`\u0061`, api.MaxText))))
	eq(t, sent["address"], any("reviewer@ld01"))
	eq(t, f.peek(s, nil), []string{strings.Repeat("a", api.MaxText)})
}

// R-WV0C-357K
func TestIdentifiers(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	const all = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._-"
	check := func(call string, further m, taken bool) {
		t.Helper()
		w := f.post(call, s, further)
		if !taken {
			refused(t, w, http.StatusBadRequest, api.BadRequest)
		} else if w.Code >= 300 {
			t.Errorf("%s with %v is answered %d", call, further, w.Code)
		}
	}
	for _, name := range []string{"a", "-", ".", all[:64], all[1:], strings.Repeat("x", 64)} {
		check("register", m{"name": name}, true)
	}
	foreign := []string{"", " ", "a b", "a@b", "a*", "a/b", "a+b", "a:b", "a\n", "a\x00", "é", "٣", "ａ", "a~"}
	for _, name := range append(foreign, strings.Repeat("x", 65), strings.Repeat("é", 32)) {
		check("register", m{"name": name}, false)
	}
	f.register(s, "reviewer")
	calls := map[string]m{"register": {"name": "other"}, "end": {}, "send": {"to": "reviewer@ld01", "text": "x"}, "watch": {"to": "reviewer@ld01"}, "wait": {"hold": 0}}
	with := func(call, member, value string) m {
		further := m{member: value}
		for k, v := range calls[call] {
			further[k] = v
		}
		return further
	}
	for call := range calls {
		for _, host := range append(foreign, strings.Repeat("x", 256)) {
			check(call, with(call, "host", host), false)
		}
		for _, member := range []string{"session", "process"} {
			for _, value := range []string{"", strings.Repeat("x", 256), strings.Repeat("é", 128), strings.Repeat("x", 254) + "é"} {
				check(call, with(call, member, value), false)
			}
		}
	}
	f.expect("reviewer@ld01", store.Registered, f.stamp())
	for _, host := range []string{"a", "_", all, strings.Repeat("x", 255)} {
		for _, key := range []string{"x", " ", "\x00", "\n", "日本", strings.Repeat("x", 255), strings.Repeat("é", 127) + "x"} {
			odd := on(host, key, key)
			f.register(odd, "odd")
			f.send(odd, "odd@"+host, "x")
			eq(t, f.peek(odd, nil), []string{"x"})
			object(t, f.post("wait", odd, m{"hold": 0, "confirm": f.send(odd, "odd@"+host, "y")}))
			f.end(odd)
		}
	}
}
