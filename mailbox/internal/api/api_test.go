package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/paging"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/api"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

const (
	silent = time.Hour
	hold   = 30 * time.Minute
	// deadline fails a test that waits for something it started.
	deadline = 10 * time.Second
)

// m is the members of a JSON object.
type m map[string]any

// session is who calls: a signed-in user and the three members.
type session struct{ user, host, id, process string }

// fixture is a server over a store and a database of its own, with a clock and
// timers the test drives.
type fixture struct {
	t      *testing.T
	d      *db.DB
	store  *store.Store
	server *api.Server
	h      http.Handler
	timers chan timer

	mu  sync.Mutex
	now time.Time
}

// timer is one the server asked Config.After for.
type timer struct {
	d    time.Duration
	fire chan time.Time
}

func newFixture(t *testing.T, change ...func(*api.Config)) *fixture {
	t.Helper()
	// Neither in UTC nor a whole second, which the answers have to be.
	start := time.Date(2030, 3, 4, 13, 0, 0, 750_000_000, time.FixedZone("away", -6*3600))
	f := &fixture{t: t, now: start, timers: make(chan timer, 100)}
	d, err := db.Open(t.Context(), db.Config{Path: filepath.Join(t.TempDir(), "mailbox.db"), Migrations: mailbox.Migrations(), Now: f.clock, Service: "mailbox", Stderr: io.Discard})
	ok(t, err)
	t.Cleanup(func() { ok(t, d.Close()) })
	f.d, f.store = d, store.New(d, store.Config{Now: f.clock, Silent: silent})
	cfg := api.Config{Store: f.store, After: f.after, Hold: hold, MaxWaits: 10}
	for _, c := range change {
		c(&cfg)
	}
	f.server = api.New(cfg)
	f.h = identity.Require(f.server)
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// stamp is the present time as an answer spells it.
func (f *fixture) stamp() string { return f.clock().UTC().Format("2006-01-02T15:04:05Z") }

func (f *fixture) after(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	f.timers <- timer{d, fire}
	return fire
}

// neverHeld says that no wait asked for a timer that the test has not seen.
func (f *fixture) neverHeld() {
	f.t.Helper()
	eq(f.t, len(f.timers), 0)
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

// on is a session of the user ann.
func on(host, id, process string) session { return session{"ann", host, id, process} }

// with is the session's members and the further ones.
func (s session) with(further m) m {
	members := m{"host": s.host, "session": s.id, "process": s.process}
	maps.Copy(members, further)
	return members
}

func request(ctx context.Context, user, method, target, body string) *http.Request {
	r := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	r.Header.Set("X-User-Id", user)
	return r
}

func (f *fixture) serve(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f *fixture) do(user, method, target, body string) *httptest.ResponseRecorder {
	return f.serve(request(f.t.Context(), user, method, target, body))
}

func encode(t *testing.T, members m) string {
	t.Helper()
	body, err := json.Marshal(members)
	ok(t, err)
	return string(body)
}

// post calls with the session's members and the further ones.
func (f *fixture) post(call string, s session, further m) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do(s.user, http.MethodPost, "/api/"+call, encode(f.t, s.with(further)))
}

func (f *fixture) get(user, query string) *httptest.ResponseRecorder {
	return f.do(user, http.MethodGet, "/api/list?"+query, "")
}

// object is the JSON object that an answer of 200 holds.
func object(t *testing.T, w *httptest.ResponseRecorder) m {
	t.Helper()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("answer = %d %v %q; want 200 and JSON", w.Code, w.Header(), w.Body)
	}
	var members m
	ok(t, json.Unmarshal(w.Body.Bytes(), &members))
	if members == nil {
		t.Fatalf("answer %q is no object", w.Body)
	}
	return members
}

func refused(t *testing.T, w *httptest.ResponseRecorder, status int, text string) {
	t.Helper()
	if w.Code != status || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" || w.Body.String() != text+"\n" {
		t.Fatalf("answer = %d %v %q; want %d and %q", w.Code, w.Header(), w.Body, status, text)
	}
}

func (f *fixture) register(s session, name string) {
	f.t.Helper()
	eq(f.t, object(f.t, f.post("register", s, m{"name": name})), m{"address": name + "@" + s.host})
}

// join registers a session that never had a name without one.
func (f *fixture) join(s session) {
	f.t.Helper()
	eq(f.t, object(f.t, f.post("register", s, nil)), m{"address": s.id + "@" + s.host})
}

func (f *fixture) watch(s session, to string) {
	f.t.Helper()
	w := f.post("watch", s, m{"to": to})
	eq(f.t, w.Code, http.StatusNoContent)
	eq(f.t, w.Body.String(), "")
}

func (f *fixture) end(s session) {
	f.t.Helper()
	eq(f.t, f.post("end", s, nil).Code, http.StatusNoContent)
}

func (f *fixture) send(s session, to, text string) int64 {
	f.t.Helper()
	number, whole := object(f.t, f.post("send", s, m{"to": to, "text": text}))["number"].(float64)
	if !whole {
		f.t.Fatal("no number")
	}
	return int64(number)
}

// messages is the messages of a wait's answer, each with its members.
func messages(t *testing.T, w *httptest.ResponseRecorder) []m {
	t.Helper()
	list := []m{}
	messages, array := object(t, w)["messages"].([]any)
	if !array {
		t.Fatalf("answer %q has no messages", w.Body)
	}
	for _, message := range messages {
		list = append(list, message.(map[string]any))
	}
	return list
}

// texts is the text of each message of a wait's answer.
func texts(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	list := []string{}
	for _, message := range messages(t, w) {
		list = append(list, message["text"].(string))
	}
	return list
}

// peek is the texts a wait with the further members and a hold of 0 hands over.
func (f *fixture) peek(s session, further m) []string {
	f.t.Helper()
	members := m{"hold": 0}
	maps.Copy(members, further)
	return texts(f.t, f.post("wait", s, members))
}

// told says that the session's unconfirmed messages are exit signals of just now
// with these members exit, and confirms them.
func (f *fixture) told(s session, exits ...m) {
	f.t.Helper()
	handed := messages(f.t, f.post("wait", s, m{"hold": 0}))
	want := []m{}
	for i, exit := range exits {
		text := fmt.Sprintf(store.ExitUnknown, exit["address"])
		if id, known := exit["session"]; known {
			text = fmt.Sprintf(store.ExitText, exit["address"], id)
		}
		signal := m{"from": store.Service + "@" + s.host, "sent": f.stamp(), "text": text, "exit": map[string]any(exit)}
		if i < len(handed) {
			signal["number"] = handed[i]["number"]
		}
		want = append(want, signal)
	}
	eq(f.t, handed, want)
	if len(handed) > 0 {
		eq(f.t, f.peek(s, m{"confirm": handed[len(handed)-1]["number"]}), []string{})
	}
}

// listed is the addresses of an answer to a list, each with its members.
func listed(t *testing.T, w *httptest.ResponseRecorder) []m {
	t.Helper()
	list := []m{}
	addresses, array := object(t, w)["addresses"].([]any)
	if !array {
		t.Fatalf("answer %q has no addresses", w.Body)
	}
	for _, a := range addresses {
		list = append(list, a.(map[string]any))
	}
	return list
}

// names is the addresses of an answer to a list.
func names(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	list := []string{}
	for _, a := range listed(t, w) {
		list = append(list, a["address"].(string))
	}
	return list
}

// expect says how ann's address is listed, whoever holds it.
func (f *fixture) expect(address, state, lastHeard string) {
	f.t.Helper()
	name, host, _ := strings.Cut(address, "@")
	entries := listed(f.t, f.get("ann", "all=true&name="+name+"&host="+host))
	for _, entry := range entries {
		delete(entry, "session")
	}
	eq(f.t, entries, []m{{"address": address, "state": state, "last_heard": lastHeard}})
}

// waiting is a wait that was started.
type waiting struct {
	timer
	t      *testing.T
	cancel context.CancelFunc
	done   chan *httptest.ResponseRecorder
}

// start starts a wait, which has no timer yet.
func (f *fixture) start(s session, further m) *waiting {
	f.t.Helper()
	ctx, cancel := context.WithCancel(f.t.Context())
	f.t.Cleanup(cancel)
	held := &waiting{t: f.t, cancel: cancel, done: make(chan *httptest.ResponseRecorder, 1)}
	r := request(ctx, s.user, http.MethodPost, "/api/wait", encode(f.t, s.with(further)))
	go func() {
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		held.done <- w
	}()
	return held
}

// hold starts a wait and returns once it is held.
func (f *fixture) hold(s session, further m) *waiting {
	f.t.Helper()
	held := f.start(s, further)
	select {
	case held.timer = <-f.timers:
	case w := <-held.done:
		f.t.Fatalf("the wait was not held but answered %d %q", w.Code, w.Body)
	case <-time.After(deadline):
		f.t.Fatal("the wait was not held")
	}
	return held
}

// answer is what the wait, held until something the test did, was answered.
func (w *waiting) answer() *httptest.ResponseRecorder {
	w.t.Helper()
	select {
	case answer := <-w.done:
		return answer
	case <-time.After(deadline):
		w.t.Fatal("the held wait was not answered")
		return nil
	}
}

// leave has the client go away and waits until the wait has ended.
func (w *waiting) leave() {
	w.t.Helper()
	w.cancel()
	w.answer()
}

const (
	_        = api.MaxText
	_        = api.MaxBody
	_ string = api.BadRequest
	_ string = api.NotAllowed
	_ string = api.TooLarge
	_ string = api.NoSession
	_ string = api.Taken
	_ string = api.Held
	_ string = api.NeedsName
	_ string = api.Reserved
	_ string = api.NoAddress
	_ string = api.Ambiguous
	_ string = api.BadConfirm
	_ string = api.Busy
)

// R-B3TP-B57I
func TestSurface(t *testing.T) {
	var got []string
	typ := reflect.TypeFor[api.Config]()
	for i := range typ.NumField() {
		got = append(got, typ.Field(i).Name+" "+typ.Field(i).Type.String())
	}
	eq(t, got, []string{"Store *store.Store", "After func(time.Duration) <-chan time.Time", "Hold time.Duration", "MaxWaits int"})
	eq(t, typ.Field(0).Type, reflect.TypeFor[*store.Store]())
	_ = struct {
		build func(api.Config) *api.Server
		serve func(*api.Server, http.ResponseWriter, *http.Request)
		stop  func(*api.Server)
	}{api.New, (*api.Server).ServeHTTP, (*api.Server).Stop}
}

// R-KVRC-FZVQ
func TestConstants(t *testing.T) {
	eq(t, api.MaxText, 65536)
	eq(t, api.MaxBody, 512<<10)
	copies := []string{api.BadRequest, api.NotAllowed, api.TooLarge, api.NoSession, api.Taken, api.Held, api.NeedsName, api.Reserved, api.NoAddress, api.Ambiguous, api.BadConfirm, api.Busy, store.Unreachable}
	for i, text := range copies {
		if text == "" || strings.Contains(text, "\n") || slices.Contains(copies[:i], text) {
			t.Errorf("copy constant %d is %q", i, text)
		}
	}
}

// R-KWZ8-TRMF
func TestMethods(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	f.register(s, "reviewer")
	for call, further := range map[string]m{"register": {}, "send": {"to": "reviewer", "text": "hello"}, "watch": {"to": "reviewer"}, "wait": {"hold": 0}, "list": nil, "end": nil} {
		allow := http.MethodPost
		if call == "list" {
			allow = http.MethodGet
		}
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions, "post"} {
			if method == allow {
				continue
			}
			w := f.do("ann", method, "/api/"+call, encode(t, s.with(further)))
			refused(t, w, http.StatusMethodNotAllowed, api.NotAllowed)
			eq(t, w.Header().Values("Allow"), []string{allow})
		}
	}
	// Each answers its own method.
	object(t, f.post("register", s, nil))
	object(t, f.post("send", s, m{"to": "reviewer", "text": "hello"}))
	f.watch(s, "reviewer")
	object(t, f.post("wait", s, nil))
	object(t, f.get("ann", ""))
	eq(t, f.post("end", s, nil).Code, http.StatusNoContent)
}

// R-B7HE-GGFL
func TestUsers(t *testing.T) {
	f := newFixture(t)
	ann, bob := on("ld01", "s1", "p1"), session{"bob", "ld01", "s1", "p1"}
	builder := session{"bob", "ld02", "s2", "p2"}
	f.register(ann, "reviewer")
	refused(t, f.post("send", bob, m{"to": "reviewer@ld01", "text": "x"}), http.StatusGone, api.NoSession)
	refused(t, f.post("watch", bob, m{"to": "reviewer@ld01"}), http.StatusGone, api.NoSession)
	refused(t, f.post("wait", bob, m{"hold": 0}), http.StatusGone, api.NoSession)
	eq(t, names(t, f.get("bob", "all=true")), []string{})
	// He never had a name, whatever ann's session of that id is called.
	f.join(bob)
	f.register(bob, "reviewer")
	f.register(ann, "reviewer")
	f.register(builder, "builder")

	for _, to := range []string{"builder", "builder@ld02", "s2", "s2@ld02"} {
		refused(t, f.post("send", ann, m{"to": to, "text": "x"}), http.StatusNotFound, api.NoAddress)
	}
	f.watch(ann, "builder")
	f.told(ann, m{"address": "builder"})
	number := f.send(ann, "reviewer", "for ann")
	f.send(bob, "reviewer@ld01", "for bob")
	refused(t, f.post("wait", bob, m{"confirm": number}), http.StatusBadRequest, api.BadConfirm)
	eq(t, f.peek(ann, nil), []string{"for ann"})
	eq(t, f.peek(bob, nil), []string{"for bob"})
	eq(t, names(t, f.get("ann", "all=true")), []string{"reviewer@ld01"})
	eq(t, names(t, f.get("bob", "all=true")), []string{"builder@ld02", "reviewer@ld01"})
	f.end(bob)
	f.expect("reviewer@ld01", store.Listening, f.stamp())
	eq(t, f.peek(ann, nil), []string{"for ann"})
}

// R-EQY7-LLVP, R-BDKW-DB52
func TestForms(t *testing.T) {
	f := newFixture(t, func(c *api.Config) { c.MaxWaits = 1 })
	a, b, none := on("ld01", "a", "p"), on("ld02", "b", "p"), on("ld01", "none", "p")
	object(t, f.post("register", a, m{"name": "builder"}))
	object(t, f.post("register", b, m{"name": "builder"}))
	object(t, f.get("ann", ""))
	object(t, f.get("ann", "name=nobody"))
	object(t, f.post("wait", a, m{"hold": 0}))
	held := f.hold(a, nil)
	refused(t, f.post("wait", b, nil), http.StatusServiceUnavailable, api.Busy)
	object(t, f.post("send", b, m{"to": "builder@ld01", "text": "x"}))
	object(t, held.answer())
	object(t, f.post("wait", a, nil))

	refused(t, f.do("ann", http.MethodPost, "/api/wait", "x"), http.StatusBadRequest, api.BadRequest)
	refused(t, f.do("ann", http.MethodPut, "/api/wait", "x"), http.StatusMethodNotAllowed, api.NotAllowed)
	refused(t, f.post("wait", a, m{"confirm": 99}), http.StatusBadRequest, api.BadConfirm)
	refused(t, f.post("wait", none, nil), http.StatusGone, api.NoSession)
	refused(t, f.post("send", a, m{"to": "nobody", "text": "x"}), http.StatusNotFound, api.NoAddress)
	for _, call := range []string{"send", "watch"} {
		refused(t, f.post(call, a, m{"to": "builder", "text": "x"}), http.StatusUnprocessableEntity, api.Ambiguous+"\nbuilder@ld01\nbuilder@ld02")
	}
	refused(t, f.post("send", a, m{"to": "builder@ld01", "text": strings.Repeat("x", api.MaxText+1)}), http.StatusRequestEntityTooLarge, api.TooLarge)
	refused(t, f.get("ann", "page=x"), http.StatusBadRequest, paging.BadPage)
	limit := 0
	_, err := paging.Window(&limit)
	refused(t, f.get("ann", "limit=0"), http.StatusBadRequest, err.Error())
	isHeld(t, f.post("register", on("ld01", "c", "q"), m{"name": "builder"}), a)
	refused(t, f.post("register", on("ld01", "not a name", "q"), nil), http.StatusUnprocessableEntity, api.NeedsName)
	refused(t, f.post("register", a, m{"name": store.Service}), http.StatusUnprocessableEntity, api.Reserved)
	f.register(on("ld01", "c", "p"), "builder")
	refused(t, f.post("wait", a, nil), http.StatusConflict, api.Taken)
	f.d.SetFailing(true)
	refused(t, f.get("ann", ""), http.StatusServiceUnavailable, store.Unreachable)
}

// isHeld says that a register was refused because the holder has the name.
func isHeld(t *testing.T, w *httptest.ResponseRecorder, holder session) {
	t.Helper()
	_, line, _ := strings.Cut(strings.TrimSuffix(w.Body.String(), "\n"), "\n")
	refused(t, w, http.StatusConflict, api.Held+"\n"+line)
	eq(t, strings.Contains(line, "\n"), false)
	var members m
	ok(t, json.Unmarshal([]byte(line), &members))
	eq(t, members, m{"session": holder.id, "process": holder.process})
}

// R-KY75-7JD4
func TestRefusedChangesNothing(t *testing.T) {
	f := newFixture(t)
	a, b, c := on("ld01", "a", "pa"), on("ld01", "b", "pb"), on("ld02", "c", "pc")
	lost, ended, bare := on("ld01", "lost", "pa"), on("ld01", "ended", "p"), on("ld01", "bare", "p")
	f.register(lost, "alpha")
	f.register(a, "alpha")
	f.register(ended, "gone")
	f.end(ended)
	f.register(b, "beta")
	f.register(c, "beta")
	f.join(bare)
	f.watch(c, "beta@ld01")
	first := f.send(a, "alpha", "first")
	second := f.send(a, "alpha", "second")
	foreign := f.send(a, "beta@ld01", "foreign")
	eq(t, f.peek(a, m{"confirm": first}), []string{"second"})

	// The records are read past the server, since a wait is itself contact.
	records := func() []any {
		var all []any
		list, more, err := f.store.List(t.Context(), "ann", store.Filter{All: true}, store.Address{}, paging.MaxLimit)
		ok(t, err)
		all = append(all, list, more)
		for _, s := range []session{a, b, c, bare} {
			messages, err := f.store.Unconfirmed(t.Context(), store.Session{User: s.user, Host: s.host, ID: s.id, Process: s.process}, 0)
			ok(t, err)
			all = append(all, messages)
		}
		return all
	}
	before := records()
	f.advance(time.Minute)
	long := strings.Repeat("x", api.MaxText+1)
	for _, tc := range []struct {
		call    string
		s       session
		further m
		status  int
	}{
		{"register", a, m{"name": "not a name"}, 400},
		{"register", a, m{"name": ""}, 400},
		{"register", a, m{"name": "beta"}, 409},
		{"register", on("ld01", "a", "another"), m{"name": "beta"}, 409},
		{"register", on("ld01", "new", "p"), m{"name": "beta"}, 409},
		{"register", on("ld01", "a new one", "p"), nil, 422},
		{"register", a, m{"name": store.Service}, 422},
		{"register", on("ld01", store.Service, "p"), m{"name": "new"}, 422},
		{"end", a, m{"session": ""}, 400},
		{"end", a, m{"process": 5}, 400},
		{"send", a, m{"to": "beta@ld02"}, 400},
		{"send", a, m{"to": "beta@ld02", "text": ""}, 400},
		{"send", a, m{"to": "beta@ld02", "text": long}, 413},
		{"send", a, m{"to": "nobody", "text": "x"}, 404},
		{"send", a, m{"to": "beta", "text": "x"}, 422},
		{"send", lost, m{"to": "alpha", "text": "x"}, 409},
		{"send", ended, m{"to": "alpha", "text": "x"}, 410},
		{"watch", a, m{"to": "beta@"}, 400},
		{"watch", a, m{"to": "beta"}, 422},
		{"watch", lost, m{"to": "beta@ld01"}, 409},
		{"watch", ended, m{"to": "beta@ld01"}, 410},
		{"wait", a, m{"confirm": second + 99}, 400},
		{"wait", a, m{"confirm": foreign}, 400},
		{"wait", a, m{"confirm": -1}, 400},
		{"wait", a, m{"confirm": second, "hold": -1}, 400},
		{"wait", lost, m{"confirm": second}, 409},
		{"wait", ended, m{"confirm": second}, 410},
	} {
		eq(t, f.post(tc.call, tc.s, tc.further).Code, tc.status)
		eq(t, records(), before)
	}
	eq(t, f.do("ann", http.MethodGet, "/api/end", encode(t, a.with(nil))).Code, 405)
	eq(t, f.get("ann", "state=x").Code, 400)
	eq(t, records(), before)

	// The one watch there was is still there, and no other.
	f.end(b)
	f.told(c, m{"address": "beta@ld01", "session": "b"})
	f.end(c)
	eq(t, f.peek(a, nil), []string{"second"})

	// An open wait whose session ends keeps its contact.
	held := f.hold(a, m{"confirm": second})
	f.advance(time.Minute)
	at := f.stamp()
	f.end(a)
	refused(t, held.answer(), http.StatusGone, api.NoSession)
	f.advance(time.Minute)
	f.expect("alpha@ld01", store.Ended, at)
}

// R-BG0P-4UMG
func TestUnreachable(t *testing.T) {
	f := newFixture(t)
	s := on("ld01", "s1", "p1")
	f.register(s, "reviewer")
	f.register(on("ld02", "s1", "p1"), "reviewer")
	f.d.SetFailing(true)
	for call, further := range map[string]m{"register": nil, "end": nil, "send": {"to": "reviewer", "text": "x"}, "watch": {"to": "reviewer"}, "wait": nil} {
		refused(t, f.post(call, s, further), http.StatusServiceUnavailable, store.Unreachable)
	}
	refused(t, f.get("ann", ""), http.StatusServiceUnavailable, store.Unreachable)
	f.neverHeld()
	f.d.SetFailing(false)

	// A wait that is held when they fail: the timer is asked for once it has found
	// no message, and by the time it is woken by one it cannot read it.
	f.server = api.New(api.Config{Store: f.store, Hold: hold, MaxWaits: 1, After: func(time.Duration) <-chan time.Time {
		f.send(s, "reviewer@ld01", "x")
		f.d.SetFailing(true)
		return nil
	}})
	f.h = identity.Require(f.server)
	refused(t, f.post("wait", s, nil), http.StatusServiceUnavailable, store.Unreachable)

	// They fail between two accesses of one call: a write asks for the time once it
	// has begun, so it is the reading after it that fails, of the addresses that
	// are reached or of the messages of a session noted as waiting.
	f.server = api.New(api.Config{Store: store.New(f.d, store.Config{Silent: silent, Now: func() time.Time {
		f.d.SetFailing(true)
		return f.clock()
	}}), After: f.after, Hold: hold, MaxWaits: 1})
	f.h = identity.Require(f.server)
	for call, further := range map[string]m{"send": {"to": "reviewer", "text": "x"}, "watch": {"to": "reviewer"}, "wait": nil} {
		f.d.SetFailing(false)
		refused(t, f.post(call, s, further), http.StatusServiceUnavailable, store.Unreachable)
	}
}
