package calls_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

const (
	account  = "account@example.com"
	token    = "made-up-access-token-of-some-length"
	patience = 20 * time.Second
	notice   = 2 // in days
	client   = "192.0.2.1"

	// standingCode tells the owner's standing link, however it is spelled.
	standingCode = "abc-defg-hij"
)

// The operations of the fake Google, as its log and a refusal name them.
const (
	opToken  = "token"
	opList   = "events.list"
	opGet    = "events.get"
	opInsert = "events.insert"
	opPatch  = "events.patch"
	opDelete = "events.delete"
	opSend   = "messages.send"
)

var private = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// monday is 9 AM on Monday 2027-01-04 in Chicago; thursday is 10 AM three days
// later, an hour that leaves the owner his notice.
var (
	monday   = time.Date(2027, 1, 4, 15, 0, 0, 0, time.UTC)
	thursday = time.Date(2027, 1, 7, 16, 0, 0, 0, time.UTC)
	errLost  = errors.New("made-up lost answer")
)

// request is one the fake Google received.
type request struct {
	op, id, token string
	query         map[string][]string
	body          []byte
}

// verdict is how the fake Google treats one request: a status other than 0 is
// answered without acting, with the reason why, and lost acts and then gives no
// answer.
type verdict struct {
	status int
	reason string
	lost   bool
}

// said is how Google words that answer.
func (v verdict) said(op string) event {
	if op == opToken {
		return event{"error": v.reason}
	}
	return event{"error": event{"errors": []event{{"reason": v.reason}}}}
}

// event is one the fake calendar keeps, as Google spells it.
type event map[string]any

// What comes of a conference the fake Google is asked for: a link, none yet, a
// failure, or no conference at all.
const (
	meetMade    = "success"
	meetPending = "pending"
	meetFailed  = "failure"
	meetNone    = "none"
)

// fakeGoogle is a token endpoint, a calendar and a mailbox.
type fakeGoogle struct {
	mu       sync.Mutex
	changed  chan struct{} // closed at each change
	requests []request
	events   map[string]event
	meet     string              // what comes of asking for a conference
	links    map[string][]string // each link made for an event
	sent     []string            // each message's decoded bytes
	rules    map[string]func(ctx context.Context, r request) verdict
	busy     map[string]int // requests now in progress by operation
	most     map[string]int // and the most there were
}

func newGoogle() *fakeGoogle {
	return &fakeGoogle{
		changed: make(chan struct{}),
		events:  map[string]event{},
		meet:    meetMade,
		links:   map[string][]string{},
		rules:   map[string]func(context.Context, request) verdict{},
		busy:    map[string]int{},
		most:    map[string]int{},
	}
}

func (g *fakeGoogle) notify() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// on has rule decide what becomes of each request of op; nil lets them pass.
func (g *fakeGoogle) on(op string, rule func(ctx context.Context, r request) verdict) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.rules[op] = rule
}

func (g *fakeGoogle) fail(op string, status int) { g.refuse(op, status, "") }

func (g *fakeGoogle) refuse(op string, status int, reason string) {
	g.on(op, func(context.Context, request) verdict { return verdict{status: status, reason: reason} })
}

func (g *fakeGoogle) put(id string, start, end time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id] = event{"id": id, "status": "confirmed", "start": at(start), "end": at(end)}
}

// tell has the event with that id show those members as well.
func (g *fakeGoogle) tell(id string, members event) {
	g.mu.Lock()
	defer g.mu.Unlock()
	maps.Copy(g.events[id], members)
}

// meets sets what comes of asking for a conference from now on, and of one
// still pending when its event is next asked for.
func (g *fakeGoogle) meets(how string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.meet = how
}

// confer makes the conference asked for, but not on a repeated request. A new
// request replaces the link there is. mu is held.
func (g *fakeGoogle) confer(e event, asked any) {
	id := dig(asked, "createRequest", "requestId")
	if id == nil || g.meet == meetNone || id == dig(e["conferenceData"], "createRequest", "requestId") {
		return
	}
	e["conferenceData"] = event{"createRequest": event{"requestId": id}}
	delete(e, "hangoutLink")
	g.settle(e)
}

// settle has the event's conference become what conferences do now. mu is held.
func (g *fakeGoogle) settle(e event) {
	asked, _ := dig(e["conferenceData"], "createRequest").(event)
	asked["status"] = event{"statusCode": g.meet}
	if g.meet == meetMade {
		id, _ := e["id"].(string)
		request, _ := asked["requestId"].(string)
		link := "https://meet.example.com/own-" + request
		e["hangoutLink"] = link
		g.links[id] = append(g.links[id], link)
	}
}

// dig returns the member that names lead to in v, nil when there is none.
func dig(v any, names ...string) any {
	for _, name := range names {
		switch all := v.(type) {
		case event:
			v = all[name]
		case map[string]any:
			v = all[name]
		default:
			return nil
		}
	}
	return v
}

// shown is the event with that id as Google spells it, empty when there is none.
func (g *fakeGoogle) shown(t *testing.T, id string) string {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	raw, err := json.Marshal(g.events[id])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// link is the Meet link the event with that id shows, empty for none.
func (g *fakeGoogle) link(id string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	link, _ := g.events[id]["hangoutLink"].(string)
	return link
}

// made returns every link made for the event with that id.
func (g *fakeGoogle) made(id string) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.links[id])
}

// free marks an event as one that takes no time.
func (g *fakeGoogle) free(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.events[id]["transparency"] = "transparent"
}

// remove deletes an event as the owner does: Google goes on showing it by its
// id, and refusing that id to another.
func (g *fakeGoogle) remove(id string) { g.tell(id, event{"status": "cancelled"}) }

// move gives an event another start as the owner does.
func (g *fakeGoogle) move(id string, start time.Time) {
	g.tell(id, event{"start": at(start), "end": at(start.Add(time.Hour))})
}

// ids returns the ids of the events that are not deleted.
func (g *fakeGoogle) ids() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	ids := []string{}
	for _, id := range slices.Sorted(maps.Keys(g.events)) {
		if g.events[id]["status"] != "cancelled" {
			ids = append(ids, id)
		}
	}
	return ids
}

func at(t time.Time) map[string]any { return map[string]any{"dateTime": t.Format(time.RFC3339)} }

func (g *fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	q := request{token: r.Header.Get("Authorization"), query: r.URL.Query()}
	if r.Body != nil {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		q.body = body
		_ = r.Body.Close()
	}
	listing := r.URL.Path == "/calendar/v3/calendars/primary/events"
	switch {
	case r.URL.String() == google.AccessURL:
		q.op = opToken
	case r.URL.Host == "gmail.googleapis.com":
		q.op = opSend
	case r.Method == http.MethodGet && listing:
		q.op = opList
	case r.Method == http.MethodGet:
		q.op, q.id = opGet, path.Base(r.URL.Path)
	case r.Method == http.MethodDelete:
		q.op, q.id = opDelete, path.Base(r.URL.Path)
	case r.Method == http.MethodPatch:
		q.op, q.id = opPatch, path.Base(r.URL.Path)
	default:
		q.op = opInsert
	}

	g.mu.Lock()
	g.requests = append(g.requests, q)
	g.busy[q.op]++
	g.most[q.op] = max(g.most[q.op], g.busy[q.op])
	rule := g.rules[q.op]
	g.notify()
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.busy[q.op]--
		g.notify()
	}()

	var v verdict
	if rule != nil {
		v = rule(r.Context(), q)
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	status := v.status
	raw, err := json.Marshal(v.said(q.op))
	if status == 0 {
		status, raw, err = g.act(q)
	}
	if err != nil {
		return nil, err
	}
	if v.lost {
		return nil, errLost
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(raw)), Request: r}, nil
}

func (g *fakeGoogle) act(q request) (int, []byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	status, body := g.done(q)
	raw, err := json.Marshal(body)
	return status, raw, err
}

// done does what q asks and answers as Google does. mu is held.
func (g *fakeGoogle) done(q request) (int, any) {
	if q.op != opToken && q.token != "Bearer "+token {
		return http.StatusUnauthorized, event{}
	}
	switch q.op {
	case opToken:
		if !signed(q.body) {
			return http.StatusBadRequest, event{}
		}
		return http.StatusOK, event{"access_token": token, "expires_in": 3600}
	case opList:
		from, _ := time.Parse(time.RFC3339, q.query["timeMin"][0])
		to, _ := time.Parse(time.RFC3339, q.query["timeMax"][0])
		items := []event{}
		for _, id := range slices.Sorted(maps.Keys(g.events)) {
			if start, end := g.events[id].span(); g.events[id]["status"] != "cancelled" && start.Before(to) && end.After(from) {
				items = append(items, g.events[id])
			}
		}
		return http.StatusOK, event{"items": items}
	case opGet:
		e, ok := g.events[q.id]
		if !ok {
			return http.StatusNotFound, event{}
		}
		if g.meet != meetPending && dig(e["conferenceData"], "createRequest", "requestId") != nil &&
			dig(e["conferenceData"], "createRequest", "status", "statusCode") == meetPending {
			g.settle(e)
		}
		return http.StatusOK, e
	case opDelete:
		e, ok := g.events[q.id]
		if !ok {
			return http.StatusNotFound, event{}
		}
		if e["status"] == "cancelled" {
			return http.StatusGone, event{}
		}
		e["status"] = "cancelled"
		return http.StatusNoContent, event{}
	case opPatch:
		e, ok := g.events[q.id]
		if !ok {
			return http.StatusNotFound, event{}
		}
		return http.StatusOK, g.write(e, q)
	case opInsert:
		var e event
		if err := json.Unmarshal(q.body, &e); err != nil {
			return http.StatusBadRequest, event{}
		}
		id, _ := e["id"].(string)
		if _, ok := g.events[id]; ok {
			return http.StatusConflict, event{}
		}
		g.events[id] = event{"status": "confirmed"}
		return http.StatusOK, g.write(g.events[id], q)
	default:
		g.sent = append(g.sent, message(q.body))
		return http.StatusOK, event{}
	}
}

// write gives e the members q sends, null taking one away, and the conference it
// asks for, which Google heeds only from those who say they know of such. mu is
// held.
func (g *fakeGoogle) write(e event, q request) event {
	var sent event
	if err := json.Unmarshal(q.body, &sent); err != nil {
		panic(err)
	}
	asked := sent["conferenceData"]
	delete(sent, "conferenceData")
	for name, value := range sent {
		if e[name] = value; value == nil {
			delete(e, name)
		}
	}
	if slices.Equal(q.query["conferenceDataVersion"], []string{"1"}) {
		g.confer(e, asked)
	}
	return e
}

// signed says whether a token request carries a statement made with the test's
// key for the account.
func signed(body []byte) bool {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return false
	}
	parts := strings.Split(form.Get("assertion"), ".")
	if len(parts) != 3 {
		return false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	signature, _ := base64.RawURLEncoding.DecodeString(parts[2])
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var who struct{ Sub string }
	return rsa.VerifyPKCS1v15(&private().PublicKey, crypto.SHA256, digest[:], signature) == nil &&
		json.Unmarshal(claims, &who) == nil && who.Sub == account
}

// span is when an event starts and ends; one of dates is taken in Chicago.
func (e event) span() (start, end time.Time) {
	read := func(name string) time.Time {
		m := map[string]string{}
		raw, _ := json.Marshal(e[name])
		_ = json.Unmarshal(raw, &m)
		if day, ok := m["date"]; ok {
			t, _ := time.ParseInLocation(time.DateOnly, day, chicago())
			return t
		}
		t, _ := time.Parse(time.RFC3339, m["dateTime"])
		return t
	}
	return read("start"), read("end")
}

// message is the email a send request carries.
func message(body []byte) string {
	var m struct{ Raw string }
	if err := json.Unmarshal(body, &m); err != nil {
		return err.Error()
	}
	raw, err := base64.URLEncoding.DecodeString(m.Raw)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// log returns the requests of those operations, or all of them for none.
func (g *fakeGoogle) log(ops ...string) []request {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.logged(ops)
}

func (g *fakeGoogle) logged(ops []string) []request {
	var out []request
	for _, r := range g.requests {
		if len(ops) == 0 || slices.Contains(ops, r.op) {
			out = append(out, r)
		}
	}
	return out
}

// ops returns the operations of all requests, in order.
func (g *fakeGoogle) ops() []string {
	var ops []string
	for _, r := range g.log() {
		ops = append(ops, r.op)
	}
	return ops
}

func (g *fakeGoogle) mostAtOnce(op string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.most[op]
}

func (g *fakeGoogle) forget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requests = nil
}

// await waits until n requests of op have been received.
func (g *fakeGoogle) await(t *testing.T, op string, n int) {
	t.Helper()
	g.until(t, op, func() bool { return len(g.logged([]string{op})) >= n })
}

// awaitSent waits until n emails have been accepted.
func (g *fakeGoogle) awaitSent(t *testing.T, n int) {
	t.Helper()
	g.until(t, "emails", func() bool { return len(g.sent) >= n })
}

func (g *fakeGoogle) until(t *testing.T, what string, done func() bool) {
	t.Helper()
	deadline := time.After(patience)
	for {
		g.mu.Lock()
		ok, changed := done(), g.changed
		g.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			t.Fatalf("Google never saw the %s waited for", what)
		}
	}
}

// messages returns the emails sent so far.
func (g *fakeGoogle) messages() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.sent)
}

// recipients returns whom each email sent so far is to, in order.
func (g *fakeGoogle) recipients(t *testing.T) []string {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	out := []string{}
	for _, raw := range g.sent {
		m, err := mail.ReadMessage(bytes.NewReader([]byte(raw)))
		if err != nil {
			t.Fatal(err)
		}
		to, err := m.Header.AddressList("To")
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, to[0].Address)
	}
	return out
}

// gate holds the requests of one operation until it is opened, or until their
// context ends.
type gate struct {
	arrived chan struct{}
	open    chan struct{}
	once    sync.Once
}

func newGate(t *testing.T) *gate {
	t.Helper()
	h := &gate{arrived: make(chan struct{}, 1000), open: make(chan struct{})}
	t.Cleanup(h.release)
	return h
}

func (g *fakeGoogle) hold(t *testing.T, op string) *gate {
	t.Helper()
	h := newGate(t)
	g.on(op, func(ctx context.Context, _ request) verdict {
		h.arrived <- struct{}{}
		select {
		case <-h.open:
		case <-ctx.Done():
		}
		return verdict{}
	})
	return h
}

func (h *gate) release() { h.once.Do(func() { close(h.open) }) }

func (h *gate) wait(t *testing.T) {
	t.Helper()
	receive(t, h.arrived, "a request to be held")
}

func receive[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(patience):
		t.Fatalf("waited too long for %s", what)
		panic("unreachable")
	}
}

// clock is the time everything under test reads.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

func (c *clock) advance(d time.Duration) { c.set(c.Now().Add(d)) }

// source gives different bytes at every read.
type source struct{ n uint64 }

func (s *source) Read(p []byte) (int, error) {
	for i := range p {
		s.n++
		p[i] = byte(s.n * 0x9E3779B97F4A7C15 >> 56)
	}
	return len(p), nil
}

// world is an engine between its store and the fake Google.
type world struct {
	t        *testing.T
	clock    *clock
	db       *db.DB
	store    *store.Store
	google   *fakeGoogle
	settings settings.Settings
	writer   *telemetry.Writer
	capture  *telemetry.Capture
	cfg      calls.Config
	engine   *calls.Engine
	tick     chan time.Time     // delivers to After's channel
	ended    chan time.Duration // what After was asked for, once a pass
	runTick  chan time.Time     // delivers to After's channel for a starting run
	runEnded chan struct{}      // receives once a starting run

	mu     sync.Mutex
	waited func() <-chan time.Time // the wait for a link, nil for none
}

// after is the one timer of the engine and its client: it delivers a wait for a
// link at once, unless waiting says otherwise, never one for an answer of
// campaigns', and those of the passes and of the starting runs when the test
// does.
func (w *world) after(d time.Duration) <-chan time.Time {
	if d == campaigns.TellWithin || d == campaigns.FindWithin {
		return nil
	}
	if d == calls.StartingEvery {
		w.runEnded <- struct{}{}
		return w.runTick
	}
	if d != google.LinkWait {
		w.ended <- d
		return w.tick
	}
	w.mu.Lock()
	waited := w.waited
	w.mu.Unlock()
	if waited != nil {
		return waited()
	}
	now := make(chan time.Time, 1)
	now <- w.clock.Now()
	return now
}

// waiting has each wait for a link last until the gate it returns is opened.
func (w *world) waiting() *gate {
	w.t.Helper()
	h := newGate(w.t)
	delivers := make(chan time.Time)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.waited = func() <-chan time.Time {
		h.arrived <- struct{}{}
		return delivers
	}
	go func() {
		<-h.open
		close(delivers)
	}()
	return h
}

// newWorld builds one where no pass has run.
func newWorld(t *testing.T) *world {
	t.Helper()
	return newWorldWith(t, notice)
}

// newWorldWith builds one whose owner wants that many days' notice.
func newWorldWith(t *testing.T, days int) *world {
	t.Helper()
	w := &world{
		t: t, clock: &clock{now: monday}, google: newGoogle(),
		capture: &telemetry.Capture{},
		tick:    make(chan time.Time), ended: make(chan time.Duration, 100),
		runTick: make(chan time.Time), runEnded: make(chan struct{}, 100),
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Made Up Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17, TimeZone: "America/Chicago",
			GoogleAccount: account, NoticeDays: days,
			RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 20, SiteURL: "https://example.com/schedule/",
		},
	}
	dir, err := os.MkdirTemp("", "sc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	w.db, err = db.Open(context.Background(), db.Config{
		Path: filepath.Join(dir, "scheduler.db"), Migrations: scheduler.Migrations(),
		Now: w.clock.Now, Service: "scheduler", Stderr: io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.db.Close() })
	w.store = store.New(w.db, store.Config{Now: w.clock.Now, Rand: &source{}, Notice: w.settings.Notice(), RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 20})

	w.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: w.capture, Stderr: io.Discard, Now: w.clock.Now})
	t.Cleanup(func() { w.writer.Shutdown(context.Background(), "test over") })

	w.cfg = calls.Config{
		Store: w.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: w.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: w.writer, Now: w.clock.Now, After: w.after,
		}),
		Settings: w.settings, Telemetry: w.writer, Now: w.clock.Now, After: w.after,
	}
	w.engine = w.newEngine()
	return w
}

// newEngine builds another engine over the same store, as a restart would.
func (w *world) newEngine() *calls.Engine {
	e := calls.New(w.cfg)
	w.t.Cleanup(func() { e.Stop(over()) })
	return e
}

// over is a context that is done.
func over() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

// start begins the engine and waits for its first pass and its first starting
// run to end.
func (w *world) start() {
	w.t.Helper()
	w.engine.Start(context.Background())
	w.passed()
	w.ran()
}

// ran waits for a starting run to end.
func (w *world) ran() {
	w.t.Helper()
	receive(w.t, w.runEnded, "a starting run to end")
}

// beginRun has the timer of the starting runs deliver, which begins one.
func (w *world) beginRun() {
	w.t.Helper()
	select {
	case w.runTick <- w.clock.Now():
	case <-time.After(patience):
		w.t.Fatal("nothing waits for the timer of the starting runs")
	}
}

// run runs one whole starting run.
func (w *world) run() {
	w.t.Helper()
	w.beginRun()
	w.ran()
}

func (w *world) passed() {
	w.t.Helper()
	if d := receive(w.t, w.ended, "a pass to end"); d != calls.Every {
		w.t.Fatalf("After was asked for %v, want %v", d, calls.Every)
	}
}

// begin has the timer deliver, which begins a pass.
func (w *world) begin() {
	w.t.Helper()
	select {
	case w.tick <- w.clock.Now():
	case <-time.After(patience):
		w.t.Fatal("nothing waits for the timer")
	}
}

// pass runs one whole pass. Its errands follow any prompted before it, so
// what a call before it queued is dealt with when it returns.
func (w *world) pass() {
	w.t.Helper()
	w.begin()
	w.passed()
}

func (w *world) open(starts ...time.Time) {
	w.t.Helper()
	_, err := w.store.Open(w.t.Context(), starts)
	w.must(err)
}

func ask(start time.Time, email string) store.Request {
	return store.Request{Start: start, Name: "Dana Visitor", Email: email, Phone: "218-555-0142", Note: "a made-up note", Zone: "America/New_York"}
}

// held stores a hold of an hour it opens, with none of the engine's doing.
func (w *world) held(start time.Time, email string) store.Booking {
	w.t.Helper()
	w.open(start)
	b, err := w.store.Hold(w.t.Context(), ask(start, email))
	w.must(err)
	return b
}

// scheduled stores a call and puts its event on the calendar.
func (w *world) scheduled(start time.Time, email string) store.Booking {
	w.t.Helper()
	b := w.held(start, email)
	_, err := w.store.Mark(w.t.Context(), b.ID)
	w.must(err)
	b, err = w.store.Schedule(w.t.Context(), b.ID, "")
	w.must(err)
	w.google.put(b.ID, start, start.Add(time.Hour))
	return b
}

// holdWriter keeps every other write to the database waiting until the gate it
// returns is opened.
func (w *world) holdWriter() *gate {
	w.t.Helper()
	h := newGate(w.t)
	done := make(chan error, 1)
	go func() {
		done <- w.db.Write(context.Background(), func(*sql.Tx) error {
			h.arrived <- struct{}{}
			<-h.open
			return nil
		})
	}()
	w.t.Cleanup(func() {
		h.release()
		w.must(<-done)
	})
	h.wait(w.t)
	return h
}

// awaitStack waits until one goroutine is in all of those functions at once.
func awaitStack(t *testing.T, alternatives ...[]string) {
	t.Helper()
	deadline := time.Now().Add(patience)
	stacks := make([]byte, 1<<22)
	for {
		for _, stack := range strings.Split(string(stacks[:runtime.Stack(stacks, true)]), "\n\n") {
			for _, functions := range alternatives {
				if !slices.ContainsFunc(functions, func(f string) bool { return !strings.Contains(stack, f+"(") }) {
					return
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no goroutine came to be in any of %v", alternatives)
		}
		runtime.Gosched()
	}
}

// drain removes the emails that are due and returns their kinds, in order. No
// errands may be running.
func (w *world) drain() []string {
	w.t.Helper()
	kinds := []string{}
	for {
		m, due, err := w.store.NextMail(w.t.Context())
		w.must(err)
		if !due {
			return kinds
		}
		kinds = append(kinds, m.Kind)
		w.must(w.store.MailDone(w.t.Context(), m, false))
	}
}

func (w *world) booking(id string) store.Booking {
	w.t.Helper()
	b, err := w.store.ByID(w.t.Context(), id)
	w.must(err)
	return b
}

// state returns the state the engine gives an hour, empty for none.
func (w *world) state(start time.Time) string {
	w.t.Helper()
	hours, err := w.engine.Hours(w.t.Context(), start)
	w.must(err)
	if len(hours) == 0 || !hours[0].Start.Equal(start) {
		return ""
	}
	return hours[0].State
}

// recorded returns the events of those names, in order.
func (w *world) recorded(names ...string) []telemetry.Event {
	w.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	w.must(w.writer.Flush(ctx))
	var out []telemetry.Event
	for _, e := range w.capture.Events() {
		if slices.Contains(names, e.Name) {
			out = append(out, e)
		}
	}
	return out
}

// wantGoogle checks the state the engine tells and that nothing denied it.
func (w *world) wantGoogle(what, state string) {
	w.t.Helper()
	wantEqual(w.t, "Google "+what, w.engine.Google(), calls.Google{State: state})
	wantEqual(w.t, "ready "+what, w.engine.Ready(), state == calls.GoogleWorking)
}

// wantDenied checks that the engine tells Google refuses it, and by what.
func (w *world) wantDenied(what, op string, status int, reason string) {
	w.t.Helper()
	got := w.engine.Google()
	wantEqual(w.t, "Google "+what, got.State, calls.GoogleRefusing)
	if got.Denied == nil {
		w.t.Fatalf("%s: nothing denied it", what)
	}
	wantEqual(w.t, "denied "+what, *got.Denied, google.DeniedError{Operation: op, Status: status, Code: reason})
	wantEqual(w.t, "ready "+what, w.engine.Ready(), false)
}

// finished returns the kinds of the emails that ended so, in order.
func (w *world) finished(result string) []string {
	w.t.Helper()
	kinds := []string{}
	for _, e := range w.recorded("mail.finished") {
		if e.Attrs["result"] == result {
			kind, _ := e.Attrs["kind"].(string)
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

// built is an email as mails.Build writes it now.
func (w *world) built(kind string, b store.Booking) string {
	w.t.Helper()
	raw, err := mails.Build(w.settings, kind, b, w.clock.Now())
	w.must(err)
	return string(raw)
}

// texts returns the two texts of a sent email, decoded, one after the other.
func texts(t *testing.T, raw string) string {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(m.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for parts := multipart.NewReader(m.Body, params["boundary"]); ; {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			return all.String()
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(&all, part); err != nil {
			t.Fatal(err)
		}
	}
}

func (w *world) wantRecorded(name string, want ...telemetry.Attrs) {
	w.t.Helper()
	got := []telemetry.Attrs{}
	for _, e := range w.recorded(name) {
		got = append(got, e.Attrs)
	}
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		w.t.Errorf("%s events %v, want %v", name, got, want)
	}
}

func parse(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return at.UTC()
}

// together runs n calls started at the same moment and returns their errors.
func together(n int, call func(i int) error) []error {
	errs := make([]error, n)
	begin := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-begin
			errs[i] = call(i)
		})
	}
	close(begin)
	wg.Wait()
	return errs
}

func wantErr(t *testing.T, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("error %v, want %v", got, want)
	}
}

func wantEqual[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

func chicago() *time.Location {
	l, err := time.LoadLocation("America/Chicago")
	if err != nil {
		panic(err)
	}
	return l
}
