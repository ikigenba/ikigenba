package campaigns_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

const (
	patience = 20 * time.Second
	code     = "madeupcodemadeupcodemade22"
)

type object = map[string]any

// request is one the fake campaigns received.
type request struct {
	method, path, contentType string
	body                      string
}

// fake is campaigns' socket. It answers as answer says, and holds a request it
// has no answer for until the client gives it up.
type fake struct {
	t      *testing.T
	socket string

	mu       sync.Mutex
	changed  chan struct{} // closed at each change
	answer   http.HandlerFunc
	requests []request
	open     map[net.Conn]bool
	busy     int
	most     int // requests there were at once
}

func newFake(t *testing.T, answer http.HandlerFunc) *fake {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &fake{t: t, socket: filepath.Join(dir, "campaigns"), answer: answer, changed: make(chan struct{}), open: map[net.Conn]bool{}}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: f, ReadHeaderTimeout: time.Minute, ConnState: func(c net.Conn, state http.ConnState) {
		f.change(func() {
			if state == http.StateClosed {
				delete(f.open, c)
			} else {
				f.open[c] = true
			}
		})
	}}
	done := make(chan struct{})
	go func() { defer close(done); _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); <-done })
	return f
}

func (f *fake) change(do func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	do()
	close(f.changed)
	f.changed = make(chan struct{})
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	var answer http.HandlerFunc
	f.change(func() {
		f.requests = append(f.requests, request{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(body)})
		f.busy++
		f.most = max(f.most, f.busy)
		answer = f.answer
	})
	defer f.change(func() { f.busy-- })
	if answer == nil {
		<-r.Context().Done()
		return
	}
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	answer(w, r)
}

func (f *fake) until(what string, done func() bool) {
	f.t.Helper()
	deadline := time.After(patience)
	for {
		f.mu.Lock()
		ok, changed := done(), f.changed
		f.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-changed:
		case <-deadline:
			f.t.Fatalf("waited too long for %s", what)
		}
	}
}

func (f *fake) seen() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

// says answers every request with that status and body.
func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// rig is a client and what it was given.
type rig struct {
	t       *testing.T
	client  *campaigns.Client
	path    string // of the services file
	writer  *telemetry.Writer
	capture *telemetry.Capture
	timer   chan time.Time // which every After returns

	mu    sync.Mutex
	asked []time.Duration // of After
}

func newRig(t *testing.T, entries ...object) *rig {
	t.Helper()
	r := &rig{t: t, path: filepath.Join(t.TempDir(), "services.json"), capture: &telemetry.Capture{}, timer: make(chan time.Time, 1)}
	r.publish(entries...)
	r.writer = telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: r.capture, Stderr: io.Discard, Now: time.Now})
	t.Cleanup(func() { r.writer.Shutdown(context.Background(), "test over") })
	r.client = campaigns.New(campaigns.Config{ServicesPath: r.path, Telemetry: r.writer, After: func(d time.Duration) <-chan time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.asked = append(r.asked, d)
		return r.timer
	}})
	return r
}

func (r *rig) publish(entries ...object) {
	r.t.Helper()
	all := append([]object{service("telemetry", "/nowhere/telemetry")}, entries...)
	if err := os.WriteFile(r.path, []byte(spelled(object{"services": all})), 0600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) waits() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked)
}

// called returns the path and status of each sibling.called.
func (r *rig) called() []any {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), patience)
	defer cancel()
	if err := r.writer.Flush(ctx); err != nil {
		r.t.Fatal(err)
	}
	var all []any
	for _, e := range r.capture.Events() {
		if e.Name != "sibling.called" {
			continue
		}
		if e.Attrs["target"] != "campaigns" || e.Attrs["method"] != http.MethodPost {
			r.t.Errorf("sibling.called %v", e.Attrs)
		}
		all = append(all, e.Attrs["path"], e.Attrs["status"])
	}
	return all
}

func service(name, socket string) object {
	return object{"name": name, "url": "https://" + name + ".example.com", "socket": socket, "description": "fixture", "enabled": true, "mcp": false}
}

func spelled(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func eq[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: %+v, want %+v", what, got, want)
	}
}

func read(t *testing.T, text string) object {
	t.Helper()
	var v object
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return v
}

var call = store.Telling{Booking: "a-booking", Code: code, Start: time.Date(2027, 1, 7, 16, 0, 0, 0, time.UTC), Confirmed: time.Date(2027, 1, 4, 15, 4, 5, 0, time.UTC)}

// R-I5FO-WL1Z: each conversion compiles only for exactly these fields in this order.
func TestDeclarations(t *testing.T) {
	const (
		tell, find     time.Duration = campaigns.TellWithin, campaigns.FindWithin
		codes, longest int           = campaigns.MaxCodes, campaigns.MaxAnswer
	)
	eq(t, "waits", []time.Duration{tell, find}, []time.Duration{10 * time.Second, 2 * time.Second})
	eq(t, "bounds", []int{codes, longest}, []int{100, 1 << 20})
	if campaigns.ErrUnavailable == nil {
		t.Fatal("ErrUnavailable is nil")
	}
	eq(t, "tracking", campaigns.Tracking(struct{ ID, Candidate, Label string }{"i", "c", "l"}), campaigns.Tracking{ID: "i", Candidate: "c", Label: "l"})
	build := []func(campaigns.Config) *campaigns.Client{campaigns.New}[0]
	var c interface {
		Tell(ctx context.Context, t store.Telling) (known bool, err error)
		Find(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)
	} = build(campaigns.Config(struct {
		ServicesPath string
		Telemetry    *telemetry.Writer
		After        func(d time.Duration) <-chan time.Time
	}{}))
	if _, err := c.Tell(t.Context(), call); !errors.Is(err, campaigns.ErrUnavailable) {
		t.Fatal(err)
	}
}

// R-I6NL-ACSO
func TestRequests(t *testing.T) {
	first, second := newFake(t, says(200, `{"known":true,"tracking":[]}`)), newFake(t, says(200, `{"known":true,"tracking":[]}`))
	r := newRig(t, service("campaigns", first.socket))
	both := func() {
		t.Helper()
		if _, err := r.client.Tell(t.Context(), call); err != nil {
			t.Fatal(err)
		}
		if _, err := r.client.Find(t.Context(), []string{code}); err != nil {
			t.Fatal(err)
		}
	}
	both()
	r.publish(service("campaigns", second.socket)) // which moved
	both()
	for _, f := range []*fake{first, second} {
		seen := f.seen()
		eq(t, "requests", len(seen), 2)
		for i, path := range []string{"/calls", "/tracking"} {
			eq(t, "request", request{seen[i].method, seen[i].path, seen[i].contentType, ""}, request{http.MethodPost, path, "application/json", ""})
			read(t, seen[i].body)
		}
	}
	eq(t, "sibling.called", r.called(), []any{"/calls", int64(200), "/tracking", int64(200), "/calls", int64(200), "/tracking", int64(200)})
}

// R-I6NL-ACSO
func TestNoRedirectIsFollowed(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "/elsewhere")
			says(status, `{"known":true,"tracking":[]}`)(w, r)
		})
		r := newRig(t, service("campaigns", f.socket))
		_, told := r.client.Tell(t.Context(), call)
		_, found := r.client.Find(t.Context(), []string{code})
		if !errors.Is(told, campaigns.ErrUnavailable) || !errors.Is(found, campaigns.ErrUnavailable) {
			t.Fatalf("%d: %v, %v", status, told, found)
		}
		eq(t, "sibling.called", r.called(), []any{"/calls", int64(status), "/tracking", int64(status)})
		eq(t, "requests", len(f.seen()), 2)
	}
}

// R-I6NL-ACSO
func TestNoConnectionIsKept(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"an answer":     says(200, `{"known":true}`),
		"a failure":     says(503, strings.Repeat("x", 100000)),
		"half a body":   half(`{"known":`),
		"no answer":     nil,
		"a long answer": says(200, strings.Repeat(" ", 3*campaigns.MaxAnswer)),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, answer)
			r := newRig(t, service("campaigns", f.socket))
			go func() {
				f.until("a request", func() bool { return len(f.requests) > 0 })
				if name == "no answer" || name == "half a body" {
					r.timer <- time.Time{}
				}
			}()
			_, _ = r.client.Tell(t.Context(), call)
			f.until("the end of the connection", func() bool { return len(f.requests) == 1 && len(f.open) == 0 })
		})
	}
}

// half begins an answer and never ends it.
func half(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
	}
}

// R-I7VH-O4JD
func TestTell(t *testing.T) {
	f := newFake(t, says(200, `{"known":true}`))
	r := newRig(t, service("campaigns", f.socket))
	want := object{"call": "a-booking", "code": code, "start": "2027-01-07T16:00:00Z", "confirmed": "2027-01-04T15:04:05Z", "cancelled": nil}
	tokyo := time.FixedZone("tokyo", 9*3600)
	elsewhere := store.Telling{Booking: call.Booking, Code: call.Code, Start: call.Start.In(tokyo), Confirmed: call.Confirmed.In(tokyo).Add(7 * time.Millisecond)}
	cancelled := call
	cancelled.Cancelled = time.Date(2027, 1, 7, 0, 30, 0, 0, tokyo)
	ended := maps.Clone(want)
	ended["cancelled"] = "2027-01-06T15:30:00Z"
	for i, x := range []struct {
		telling store.Telling
		want    object
	}{{call, want}, {elsewhere, want}, {cancelled, ended}} {
		known, err := r.client.Tell(t.Context(), x.telling)
		eq(t, "answer", []any{known, err}, []any{true, nil})
		eq(t, "requests", len(f.seen()), i+1)
		eq(t, "body", read(t, f.seen()[i].body), x.want)
	}
}

// R-6H6E-9Q24
func TestFind(t *testing.T) {
	// It knows every code but those that begin with "un".
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		var asked struct{ Codes []string }
		_ = json.NewDecoder(r.Body).Decode(&asked)
		list := []object{{"code": "nobody asked", "id": "x"}}
		for _, c := range asked.Codes {
			if !strings.HasPrefix(c, "un") {
				list = append(list, object{"code": c, "id": "id of " + c, "candidate": "candidate of " + c, "label": "label of " + c, "more": 5})
			}
		}
		says(200, spelled(object{"tracking": list, "more": true}))(w, r)
	})
	r := newRig(t, service("campaigns", f.socket))
	var codes []string
	want := map[string]campaigns.Tracking{}
	for n := range 250 {
		c := fmt.Sprint("code ", n)
		if n%10 == 0 {
			c = fmt.Sprint("unknown ", n)
		} else {
			want[c] = campaigns.Tracking{ID: "id of " + c, Candidate: "candidate of " + c, Label: "label of " + c}
		}
		codes = append(codes, c, "", c)
	}
	given := slices.Clone(codes)
	found, err := r.client.Find(t.Context(), codes)
	eq(t, "error", err, nil)
	eq(t, "found", found, want)
	eq(t, "codes", codes, given)
	asked := []string{}
	for _, q := range f.seen() {
		eq(t, "path", q.path, "/tracking")
		body := read(t, q.body)
		list, _ := body["codes"].([]any)
		if len(body) != 1 || len(list) < 1 || len(list) > campaigns.MaxCodes {
			t.Fatalf("asked for %s", q.body)
		}
		for _, c := range list {
			text, _ := c.(string)
			asked = append(asked, text)
		}
	}
	slices.Sort(asked)
	slices.Sort(given)
	eq(t, "codes asked for", asked, slices.Compact(given)[1:]) // the first is empty
	eq(t, "requests at once", f.most, 1)
	eq(t, "waits", r.waits(), []time.Duration{campaigns.FindWithin})
}

// R-6H6E-9Q24
func TestFindWhatIsLeftOut(t *testing.T) {
	f := newFake(t, says(200, `{"tracking":[{"code":"a","id":"1"},{"code":"b","id":"2","candidate":5,"label":null},{"code":"c","id":"3","candidate":"","label":["x"]},{"code":"d","id":"4","label":"l"},{"code":"A","id":"5"}]}`))
	r := newRig(t, service("campaigns", f.socket))
	found, err := r.client.Find(t.Context(), []string{"d", "c", "b", "a", "e"})
	eq(t, "error", err, nil)
	eq(t, "found", found, map[string]campaigns.Tracking{"a": {ID: "1"}, "b": {ID: "2"}, "c": {ID: "3"}, "d": {ID: "4", Label: "l"}})
}

// R-6H6E-9Q24
func TestFindNothing(t *testing.T) {
	f := newFake(t, nil)
	for _, r := range []*rig{newRig(t, service("campaigns", f.socket)), newRig(t)} {
		for _, codes := range [][]string{nil, {}, {""}, {"", ""}} {
			found, err := r.client.Find(t.Context(), codes)
			eq(t, "error", err, nil)
			eq(t, "found", found, map[string]campaigns.Tracking{})
		}
	}
	eq(t, "requests", len(f.seen()), 0)
}

// both runs a Tell and a Find and checks that neither gets an answer.
func (r *rig) nothing(ctx context.Context) {
	r.t.Helper()
	known, err := r.client.Tell(ctx, call)
	if known || !errors.Is(err, campaigns.ErrUnavailable) {
		r.t.Errorf("Tell: %v, %v", known, err)
	}
	found, err := r.client.Find(ctx, []string{"a", "b"})
	if found != nil || !errors.Is(err, campaigns.ErrUnavailable) {
		r.t.Errorf("Find: %v, %v", found, err)
	}
}

// R-IABA-FO0R
func TestNoCampaigns(t *testing.T) {
	f := newFake(t, says(200, `{"known":true,"tracking":[]}`))
	r := newRig(t, service("campaign", f.socket))
	r.nothing(t.Context())
	r.publish(service("campaigns", ""))
	r.nothing(t.Context())
	if err := os.WriteFile(r.path, []byte("no JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	r.nothing(t.Context())
	if err := os.Remove(r.path); err != nil {
		t.Fatal(err)
	}
	r.nothing(t.Context())
	eq(t, "requests", len(f.seen()), 0)
	r.publish(service("campaigns", f.socket+"-gone")) // where nobody listens
	r.nothing(t.Context())
	r.publish(service("campaigns", f.socket))
	if known, err := r.client.Tell(t.Context(), call); !known || err != nil {
		t.Fatalf("%v, %v", known, err)
	}
}

// R-IABA-FO0R
func TestUsableAnswers(t *testing.T) {
	page := "<!doctype html><title>A page</title>"
	for _, body := range []string{"", page, "null", "[]", "5", `"x"`, "{}", "{", `{"known":true}{}`, `{"known":true} x`} {
		r := newRig(t, service("campaigns", newFake(t, says(200, body)).socket))
		if body == `{"known":true}{}` || body == `{"known":true} x` {
			_, err := r.client.Tell(t.Context(), call)
			eq(t, body, errors.Is(err, campaigns.ErrUnavailable), true)
			continue
		}
		r.nothing(t.Context())
	}
	for _, status := range []int{201, 202, 204, 302, 400, 404, 500, 503} {
		body := `{"known":true,"tracking":[]}`
		if status == 204 {
			body = ""
		}
		newRig(t, service("campaigns", newFake(t, says(status, body)).socket)).nothing(t.Context())
	}
	for body, want := range map[string]any{
		`{"known":true}`: true, `{"known":false}`: false, `{"more":[5], "known" : true }`: true,
		`{"known":"yes"}`: nil, `{"known":null}`: nil, `{"known":1}`: nil, `{"known":"true"}`: nil, `{"known":{}}`: nil, `{"Known":true}`: nil,
	} {
		r := newRig(t, service("campaigns", newFake(t, says(200, body)).socket))
		known, err := r.client.Tell(t.Context(), call)
		if want == nil {
			eq(t, body, []any{known, errors.Is(err, campaigns.ErrUnavailable)}, []any{false, true})
			continue
		}
		eq(t, body, []any{known, err}, []any{want, nil})
	}
	for body, usable := range map[string]bool{
		`{"tracking":[]}`: true, `{"tracking":[{"code":"a","id":"1"}]}`: true, `{"tracking":[{"code":"z","id":"1"}]}`: true,
		`{"tracking":null}`: false, `{"tracking":{}}`: false, `{"tracking":"a"}`: false, `{"tracking":true}`: false, `{"Tracking":[]}`: false,
		`{"tracking":[null]}`: false, `{"tracking":["a"]}`: false, `{"tracking":[{}]}`: false, `{"tracking":[{"code":"a"}]}`: false, `{"tracking":[{"id":"1"}]}`: false,
		`{"tracking":[{"code":"","id":"1"}]}`: false, `{"tracking":[{"code":"a","id":""}]}`: false, `{"tracking":[{"code":"a","id":1}]}`: false,
		`{"tracking":[{"code":5,"id":"1"}]}`: false, `{"tracking":[{"code":"a","id":"1"},{"code":"z"}]}`: false,
	} {
		r := newRig(t, service("campaigns", newFake(t, says(200, body)).socket))
		found, err := r.client.Find(t.Context(), []string{"a", "b"})
		if eq(t, body, err == nil, usable); !usable {
			eq(t, body, []any{found == nil, errors.Is(err, campaigns.ErrUnavailable)}, []any{true, true})
		}
	}
}

// R-IABA-FO0R
func TestTheLongestAnswer(t *testing.T) {
	filled := func(body string, size int) string { return body + strings.Repeat(" ", size-len(body)) }
	for more, usable := range []bool{true, false} {
		r := newRig(t, service("campaigns", newFake(t, says(200, filled(`{"known":true,"tracking":[]}`, campaigns.MaxAnswer+more))).socket))
		known, told := r.client.Tell(t.Context(), call)
		_, found := r.client.Find(t.Context(), []string{"a"})
		eq(t, "usable", []bool{known, told == nil, found == nil}, []bool{usable, usable, usable})
	}
	// One without an end is given up by itself.
	ended := make(chan struct{}, 2)
	endless := newFake(t, func(w http.ResponseWriter, _ *http.Request) {
		for {
			if _, err := io.WriteString(w, strings.Repeat(" ", 4096)); err != nil {
				ended <- struct{}{}
				return
			}
		}
	})
	newRig(t, service("campaigns", endless.socket)).nothing(t.Context())
	for range 2 {
		select {
		case <-ended:
		case <-time.After(patience):
			t.Fatal("the answer is still read")
		}
	}
}

// R-IABA-FO0R
func TestWaits(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{"no answer": nil, "half an answer": half(`{"known":true,"tracking":[]`)} {
		t.Run(name, func(t *testing.T) {
			f := newFake(t, answer)
			r := newRig(t, service("campaigns", f.socket))
			methods := []func(context.Context) error{
				func(ctx context.Context) error { _, err := r.client.Tell(ctx, call); return err },
				func(ctx context.Context) error {
					found, err := r.client.Find(ctx, []string{"a"})
					if found != nil {
						t.Errorf("found %v", found)
					}
					return err
				},
			}
			for i, method := range methods {
				for j, end := range []func(cancel func()){func(func()) { r.timer <- time.Time{} }, func(cancel func()) { cancel() }} {
					ctx, cancel := context.WithCancel(t.Context())
					result := make(chan error, 1)
					go func() { result <- method(ctx) }()
					f.until("the request", func() bool { return len(f.requests) == 2*i+j+1 })
					select {
					case err := <-result:
						t.Fatalf("it did not wait: %v", err)
					default:
					}
					end(cancel)
					select {
					case err := <-result:
						eq(t, "error", errors.Is(err, campaigns.ErrUnavailable), true)
					case <-time.After(patience):
						t.Fatal("it waits for ever")
					}
					cancel()
				}
			}
			tell, find := campaigns.TellWithin, campaigns.FindWithin
			eq(t, "waits", r.waits(), []time.Duration{tell, tell, find, find})
		})
	}
}

// R-IABA-FO0R: the wait is one for all the requests of a Find, and what the
// first of them brought is not returned without the rest.
func TestFindIsWholeOrNothing(t *testing.T) {
	codes := []string{}
	for n := range campaigns.MaxCodes + 1 {
		codes = append(codes, fmt.Sprint("code ", n))
	}
	f := newFake(t, nil)
	first := true
	f.answer = func(w http.ResponseWriter, r *http.Request) {
		if first {
			first = false
			says(200, `{"tracking":[{"code":"code 0","id":"1"}]}`)(w, r)
			return
		}
		<-r.Context().Done()
	}
	r := newRig(t, service("campaigns", f.socket))
	go func() {
		f.until("the second request", func() bool { return len(f.requests) == 2 })
		r.timer <- time.Time{}
	}()
	found, err := r.client.Find(t.Context(), codes)
	eq(t, "found", found, nil)
	eq(t, "error", errors.Is(err, campaigns.ErrUnavailable), true)
	eq(t, "waits", r.waits(), []time.Duration{campaigns.FindWithin})
}
