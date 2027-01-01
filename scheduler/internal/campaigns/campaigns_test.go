package campaigns_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
)

type object = map[string]any

// fake is campaigns' socket. It keeps the body of each request, by method and
// path, before answer answers it.
type fake struct {
	socket string
	answer http.HandlerFunc

	mu     sync.Mutex
	bodies map[string][]string
}

func newFake(t *testing.T, answer http.HandlerFunc) *fake {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc") // short, as a socket's path must be
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &fake{socket: filepath.Join(dir, "campaigns"), answer: answer, bodies: map[string][]string{}}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(f)
	_ = srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	t.Cleanup(srv.Close)
	return f
}

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.bodies[r.Method+" "+r.URL.Path] = append(f.bodies[r.Method+" "+r.URL.Path], string(body))
	f.mu.Unlock()
	r.Body = io.NopCloser(strings.NewReader(string(body)))
	f.answer(w, r)
}

func (f *fake) seen() map[string][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies
}

// says answers every request with that status and body.
func says(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

// never is the timer of a wait that does not end.
func never(time.Duration) <-chan time.Time { return nil }

// newClient returns a client whose services file gives name that socket.
func newClient(t *testing.T, name, socket string, after func(time.Duration) <-chan time.Time) *campaigns.Client {
	t.Helper()
	path := filepath.Join(t.TempDir(), "services.json")
	services := object{"services": []object{{"name": name, "url": "https://" + name + ".example.com", "socket": socket, "description": "fixture", "enabled": true, "mcp": false}}}
	if err := os.WriteFile(path, []byte(spelled(services)), 0600); err != nil {
		t.Fatal(err)
	}
	return at(t, path, after)
}

func at(t *testing.T, path string, after func(time.Duration) <-chan time.Time) *campaigns.Client {
	t.Helper()
	w := telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: time.Now})
	t.Cleanup(func() { w.Shutdown(context.Background(), "test over") })
	return campaigns.New(campaigns.Config{ServicesPath: path, Telemetry: w, After: after})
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

// R-3G4R-0M7M: each conversion compiles only for exactly these fields in this order.
func TestDeclarations(t *testing.T) {
	const (
		find           time.Duration = campaigns.FindWithin
		codes, longest int           = campaigns.MaxCodes, campaigns.MaxAnswer
	)
	eq(t, "wait", find, 2*time.Second)
	eq(t, "bounds", []int{codes, longest}, []int{100, 1 << 20})
	if campaigns.ErrUnavailable == nil {
		t.Fatal("ErrUnavailable is nil")
	}
	_ = campaigns.Tracking(struct{ ID, Candidate, Label string }{})
	_ = campaigns.Config(struct {
		ServicesPath string
		Telemetry    *telemetry.Writer
		After        func(d time.Duration) <-chan time.Time
	}{})
	func(func(campaigns.Config) *campaigns.Client) {}(campaigns.New)
	func(interface {
		Find(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)
	}) {
	}((*campaigns.Client)(nil))
}

// R-3NG5-B8NS
func TestFind(t *testing.T) {
	// It knows every code but those that begin with "un", and tells of one
	// nobody asked about.
	f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
		var asked struct{ Codes []string }
		_ = json.NewDecoder(r.Body).Decode(&asked)
		list := []object{{"code": "nobody asked", "id": "x"}}
		for _, c := range asked.Codes {
			if !strings.HasPrefix(c, "un") {
				list = append(list, object{"code": c, "id": "id of " + c, "candidate": "candidate of " + c, "label": "label of " + c})
			}
		}
		says(200, spelled(object{"tracking": list}))(w, r)
	})
	var codes, given []string
	want := map[string]campaigns.Tracking{}
	for n := range 2*campaigns.MaxCodes + 1 {
		c := fmt.Sprint("code ", n)
		if n%10 == 0 {
			c = fmt.Sprint("unknown ", n)
		} else {
			want[c] = campaigns.Tracking{ID: "id of " + c, Candidate: "candidate of " + c, Label: "label of " + c}
		}
		codes = append(codes, c)
		// Each comes again at once, and some ever further on, in the end more than a
		// request's worth of codes later.
		given = append(given, c, c, codes[n/3])
	}
	found, err := newClient(t, "campaigns", f.socket, never).Find(t.Context(), given)
	eq(t, "error", err, nil)
	eq(t, "found", found, want)

	seen := f.seen()
	eq(t, "kinds of request", len(seen), 1)
	var asked []string
	for _, raw := range seen["POST /tracking"] {
		var body map[string][]string
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatal(err)
		}
		if len(body) != 1 || len(body["codes"]) > campaigns.MaxCodes {
			t.Fatalf("asked for %s", raw)
		}
		asked = append(asked, body["codes"]...)
	}
	slices.Sort(asked)
	slices.Sort(codes)
	eq(t, "codes asked for", asked, codes)
}

// unavailable checks that a Find gets no usable answer.
func unavailable(t *testing.T, what string, c *campaigns.Client) {
	t.Helper()
	if found, err := c.Find(t.Context(), []string{"a"}); !errors.Is(err, campaigns.ErrUnavailable) {
		t.Errorf("%s: %v, %v", what, found, err)
	}
}

// R-3HCN-EDYB
func TestNoUsableAnswer(t *testing.T) {
	const usable = `{"tracking":[]}`
	good := newFake(t, says(200, usable))
	unavailable(t, "no services file", at(t, filepath.Join(t.TempDir(), "none"), never))
	unavailable(t, "no campaigns", newClient(t, "telemetry", good.socket, never))
	unavailable(t, "no socket", newClient(t, "campaigns", "", never))

	for _, status := range []int{201, 307, 404, 500} {
		f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/elsewhere" {
				says(200, usable)(w, r)
				return
			}
			w.Header().Set("Location", "/elsewhere")
			says(status, usable)(w, r)
		})
		unavailable(t, fmt.Sprint("status ", status), newClient(t, "campaigns", f.socket, never))
	}

	longest := usable + strings.Repeat(" ", campaigns.MaxAnswer-len(usable))
	c := newClient(t, "campaigns", newFake(t, says(200, longest)).socket, never)
	if _, err := c.Find(t.Context(), []string{"a"}); err != nil {
		t.Errorf("the longest answer: %v", err)
	}
	for what, body := range map[string]string{
		"too long": longest + " ", "empty": "", "no JSON": "<p>", "no object": "[]", "null": "null", "more than an object": usable + "{}", "no member": "{}",
		"a null member": `{"tracking":null}`, "a text": `{"tracking":"a"}`, "an object": `{"tracking":{}}`,
		"no code": `{"tracking":[{"code":"a","id":"1"},{"id":"1"}]}`, "no id": `{"tracking":[{"code":"a","id":"1"},{"code":"b"}]}`, "a tracking that is no object": `{"tracking":["a"]}`,
	} {
		unavailable(t, what, newClient(t, "campaigns", newFake(t, says(200, body)).socket, never))
	}
}

// R-3HCN-EDYB
func TestLateAnswer(t *testing.T) {
	var many []string // two requests' worth
	for n := range campaigns.MaxCodes + 1 {
		many = append(many, fmt.Sprint("code ", n))
	}
	for what, begun := range map[string]string{"no answer": "", "half an answer": `{"tracking":[]`} {
		timer := make(chan time.Time, 1)
		var answered sync.Once
		f := newFake(t, func(w http.ResponseWriter, r *http.Request) {
			first := false
			answered.Do(func() { first = true })
			if first {
				says(200, `{"tracking":[]}`)(w, r)
				return
			}
			if begun != "" {
				_, _ = io.WriteString(w, begun)
				_ = http.NewResponseController(w).Flush()
			}
			timer <- time.Time{} // the wait is over
			<-r.Context().Done()
		})
		var waits []time.Duration
		c := newClient(t, "campaigns", f.socket, func(d time.Duration) <-chan time.Time {
			waits = append(waits, d)
			return timer
		})
		if found, err := c.Find(t.Context(), many); !errors.Is(err, campaigns.ErrUnavailable) {
			t.Errorf("%s: %v, %v", what, found, err)
		}
		eq(t, "waits", waits, []time.Duration{campaigns.FindWithin})
	}
}
