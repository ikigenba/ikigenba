package calls_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

const (
	account  = "account@example.com"
	token    = "made-up-access-token-of-some-length"
	patience = 20 * time.Second
	stuck    = 3 * time.Minute // of real time, for a bubble on a busy machine
	notice   = 2               // in days
	client   = "192.0.2.1"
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
	requests []request
	events   map[string]event
	meet     string              // what comes of asking for a conference
	links    map[string][]string // each link made for an event
	sent     []string            // each message's decoded bytes
	rules    map[string]func(ctx context.Context, r request) verdict
}

func newGoogle() *fakeGoogle {
	return &fakeGoogle{
		events: map[string]event{},
		meet:   meetMade,
		links:  map[string][]string{},
		rules:  map[string]func(context.Context, request) verdict{},
	}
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
	rule := g.rules[q.op]
	g.mu.Unlock()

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

// span is when an event starts and ends.
func (e event) span() (start, end time.Time) {
	read := func(name string) time.Time {
		m := map[string]string{}
		raw, _ := json.Marshal(e[name])
		_ = json.Unmarshal(raw, &m)
		if day, err := time.ParseInLocation(time.DateOnly, m["date"], chicago()); err == nil {
			return day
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

// log returns the requests of that operation.
func (g *fakeGoogle) log(op string) []request {
	g.mu.Lock()
	defer g.mu.Unlock()
	var out []request
	for _, r := range g.requests {
		if r.op == op {
			out = append(out, r)
		}
	}
	return out
}

// asked counts the requests the fake Google received.
func (g *fakeGoogle) asked() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.requests)
}

// triesTo counts the emails to that address the fake Google was asked to send.
func (g *fakeGoogle) triesTo(email string) int {
	n := 0
	for _, r := range g.log(opSend) {
		if addressee(r) == email {
			n++
		}
	}
	return n
}

// addressee is whom the email a request carries goes to.
func addressee(r request) string {
	m, err := mail.ReadMessage(strings.NewReader(message(r.body)))
	if err != nil {
		return err.Error()
	}
	to, err := mail.ParseAddress(m.Header.Get("To"))
	if err != nil {
		return err.Error()
	}
	return to.Address
}

// messages returns the emails sent so far.
func (g *fakeGoogle) messages() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.sent)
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

// bubble runs a test in a bubble of synctest, where time goes by only once
// everything waits, and then at once. One that hangs is ended by the time outside.
func bubble(t *testing.T, test func(t *testing.T)) {
	t.Helper()
	defer time.AfterFunc(stuck, func() { panic(t.Name() + " hangs") }).Stop()
	synctest.Test(t, test)
}

// clock is the time everything under test reads: that of the bubble, which the
// timers go by, how far it was set ahead, and the zone it tells it in.
type clock struct {
	ahead atomic.Int64
	zone  *time.Location
}

func (c *clock) Now() time.Time {
	return time.Now().Round(0).In(c.zone).Add(time.Duration(c.ahead.Load()))
}

// set has the time come, and with it all that falls due until then, and waits for
// what that began. It sets the time back without more.
func (c *clock) set(t time.Time) {
	d := t.Sub(c.Now())
	if d < 0 {
		c.ahead.Add(int64(d))
		return
	}
	time.Sleep(d)
	synctest.Wait()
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
	bus      *events.Capture
	cfg      calls.Config
	engine   *calls.Engine
}

func opened(path string, now func() time.Time) (*db.DB, error) {
	return db.Open(context.Background(), db.Config{Path: path, Migrations: scheduler.Migrations(), Now: now, Service: "scheduler", Stderr: io.Discard})
}

// migrated is the file of a database without records. Every world has a copy,
// since with the race detector the migrations take longer than most tests.
var migrated = sync.OnceValue(func() []byte {
	dir, err := os.MkdirTemp("", "sc")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "scheduler.db")
	d, err := opened(path, func() time.Time { return monday })
	if err != nil {
		panic(err)
	}
	if err := d.Close(); err != nil {
		panic(err)
	}
	raw, err := fs.ReadFile(os.DirFS(dir), "scheduler.db")
	if err != nil {
		panic(err)
	}
	return raw
})

// newWorld builds one whose engine does nothing yet.
func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{
		t: t, clock: &clock{zone: time.UTC}, google: newGoogle(), capture: &telemetry.Capture{}, bus: &events.Capture{},
		settings: settings.Settings{
			DrainSeconds: 5, OwnerName: "Made Up Owner", OwnerEmail: "owner@example.com", OwnerPhone: "(218) 555-0100",
			MeetURL: "https://meet.example.com/abc-defg-hij", OpenHour: 9, CloseHour: 17, FirstDay: time.Monday, LastDay: time.Friday, TimeZone: "America/Chicago",
			GoogleAccount: account, NoticeDays: notice,
			RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 20, SiteURL: "https://example.com/schedule/",
		},
	}
	w.clock.ahead.Store(int64(time.Until(monday)))
	path := filepath.Join(t.TempDir(), "scheduler.db")
	w.must(os.WriteFile(path, migrated(), 0600))
	var err error
	w.db, err = opened(path, w.clock.Now)
	w.must(err)
	t.Cleanup(func() { _ = w.db.Close() })
	w.store = store.New(w.db, store.Config{Now: w.clock.Now, Rand: &source{}, Notice: w.settings.Notice(), RequestsPerHour: 5, MaxHolds: 10, EmailsPerDay: 20,
		Write: func(kind string, b store.Booking, now time.Time) ([]byte, error) {
			return mails.Build(w.settings, kind, b, now)
		}})

	w.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: w.capture, Stderr: io.Discard, Now: w.clock.Now})
	t.Cleanup(func() { w.writer.Shutdown(context.Background(), "test over") })

	w.cfg = calls.Config{
		Store: w.store,
		Google: google.New(google.Config{
			HTTP: &http.Client{Transport: w.google}, Key: google.Key{Email: "signer@example.com", ID: "made-up-key", Private: private()},
			Account: account, Telemetry: w.writer, Now: w.clock.Now, After: time.After,
		}),
		Settings: w.settings, Telemetry: w.writer, Events: w.emitter(w.clock.Now), Now: w.clock.Now, After: time.After,
	}
	w.engine = w.newEngine()
	return w
}

// emitter tells the world's bus of what it is given, and reads the time from now.
func (w *world) emitter(now func() time.Time) *events.Emitter {
	e := events.New(events.Config{Service: "scheduler", Sink: w.bus, Stderr: io.Discard, Now: now, Rand: &source{}, Emits: trail.Emits()})
	w.t.Cleanup(func() { e.Shutdown(context.Background()) })
	return e
}

// newEngine builds another engine over the same store, as a restart would.
func (w *world) newEngine() *calls.Engine {
	e := calls.New(w.cfg)
	w.t.Cleanup(func() { e.Stop(over()) })
	return e
}

// restart stops the engine and begins another over the same store.
func (w *world) restart() {
	w.t.Helper()
	w.engine.Stop(context.Background())
	w.engine = w.newEngine()
	w.start()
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

// did checks that what returned this came about.
func (w *world) did(_ store.Booking, err error) {
	w.t.Helper()
	w.must(err)
}

// start begins the engine and waits until it has done all that is due.
func (w *world) start() {
	w.t.Helper()
	w.engine.Start(context.Background())
	synctest.Wait()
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

// scheduled stores a call whose scheduled email was sent and puts its event on
// the calendar.
func (w *world) scheduled(start time.Time, email string) store.Booking {
	w.t.Helper()
	b := w.held(start, email)
	_, err := w.store.Mark(w.t.Context(), b.ID)
	w.must(err)
	b, err = w.store.Schedule(w.t.Context(), b.ID, "", store.Sent)
	w.must(err)
	w.google.put(b.ID, start, start.Add(time.Hour))
	return b
}

// drain takes the emails that are due for sent.
func (w *world) drain() {
	w.t.Helper()
	for {
		m, _, due, err := w.store.TakeMail(w.t.Context(), nil)
		w.must(err)
		if !due {
			return
		}
		_, err = w.store.MailDone(w.t.Context(), m, store.Sent)
		w.must(err)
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

// built is an email as mails.Build writes it now.
func (w *world) built(kind string, b store.Booking) string {
	w.t.Helper()
	raw, err := mails.Build(w.settings, kind, b, w.clock.Now())
	w.must(err)
	return string(raw)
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
