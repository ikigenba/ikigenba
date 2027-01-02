package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/mailbox/internal/web"
)

var now = time.Date(2030, 3, 4, 13, 0, 0, 0, time.UTC)

// stub answers with its name, the caller it finds and the length of the body.
type stub struct {
	name    string
	callers []identity.Caller
	during  func(*http.Request)
}

func (s *stub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	caller, _ := identity.FromContext(r.Context())
	s.callers = append(s.callers, caller)
	_, _ = io.Copy(io.Discard, r.Body)
	if s.during != nil {
		s.during(r)
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, s.name)
}

type fixture struct {
	h          http.Handler
	api, pages *stub
	writer     *telemetry.Writer
	capture    *telemetry.Capture
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv(services.Variable, "")
	f := &fixture{api: &stub{name: "api"}, pages: &stub{name: "pages"}, capture: &telemetry.Capture{}}
	f.writer = telemetry.New(telemetry.Config{Service: "mailbox", Sink: f.capture, Now: func() time.Time { return now }})
	t.Cleanup(func() { f.writer.Shutdown(t.Context(), "test over") })
	f.h = web.Handler(web.Config{API: f.api, Pages: f.pages, Telemetry: f.writer})
	return f
}

func (f *fixture) events(t *testing.T) []telemetry.Event {
	t.Helper()
	if err := f.writer.Flush(t.Context()); err != nil {
		t.Fatal(err)
	}
	return f.capture.Events()
}

func request(method, path, user string) *http.Request {
	r := httptest.NewRequest(method, "/", strings.NewReader("a body"))
	r.URL.Path = path
	r.Header.Set("X-User-Email", "ann@example.test")
	r.Header.Set("X-Request-Id", "request one")
	if user != "" {
		r.Header.Set("X-User-Id", user)
	}
	return r
}

// R-5GFV-1AHM
func TestSurface(t *testing.T) {
	_ = struct {
		handler func(web.Config) http.Handler
	}{web.Handler}
	typ := reflect.TypeFor[web.Config]()
	want := []reflect.StructField{
		{Name: "API", Type: reflect.TypeFor[http.Handler]()},
		{Name: "Pages", Type: reflect.TypeFor[http.Handler]()},
		{Name: "Telemetry", Type: reflect.TypeFor[*telemetry.Writer]()},
	}
	if typ.NumField() != len(want) {
		t.Fatalf("%d fields", typ.NumField())
	}
	for i, field := range want {
		if got := typ.Field(i); got.Name != field.Name || got.Type != field.Type {
			t.Errorf("field %d is %s %v", i, got.Name, got.Type)
		}
	}
}

// R-6IRY-Y7VK
func TestRoutes(t *testing.T) {
	f := newFixture(t)
	routes := map[string]string{}
	for _, path := range []string{"/api/register", "/api/end", "/api/send", "/api/watch", "/api/wait", "/api/list"} {
		routes[path] = "api"
	}
	for _, path := range []string{
		"/", "/about", "/api", "/api/", "/api/wait/", "//api/wait", "/api//wait", "/api/./wait", "/x/../api/wait", "/API/wait", "/api/wait ",
		"/api/other", "/api/wait/x", "/mcp", "/events", "/declarations", "/_appkit/theme.css", "",
	} {
		routes[path] = "pages"
	}
	for path, want := range routes {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodOptions, "WAIT"} {
			w := httptest.NewRecorder()
			f.h.ServeHTTP(w, request(method, path, "ann"))
			if w.Code != http.StatusAccepted || w.Body.String() != want {
				t.Errorf("%s %q = %d by %s; want %s", method, path, w.Code, w.Body, want)
			}
		}
	}
	// The path with its encoding undone, and without the query.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/%61pi%2Fwait?x=/about", nil)
	r.Header.Set("X-User-Id", "ann")
	f.h.ServeHTTP(w, r)
	if w.Body.String() != "api" {
		t.Errorf("an encoded path is answered by %s", w.Body)
	}
}

// R-5Q72-3GF6
func TestIdentity(t *testing.T) {
	f := newFixture(t)
	required := identity.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("a request without a user went on") }))
	for _, path := range []string{"/", "/about", "/api/wait", "/api/list", "/api/", "/mcp", "/_appkit/theme.css"} {
		got, want := httptest.NewRecorder(), httptest.NewRecorder()
		f.h.ServeHTTP(got, request(http.MethodGet, path, ""))
		required.ServeHTTP(want, request(http.MethodGet, path, ""))
		if got.Code != want.Code || got.Body.String() != want.Body.String() || !reflect.DeepEqual(got.Header(), want.Header()) {
			t.Errorf("%s without a user = %d %v %q", path, got.Code, got.Header(), got.Body)
		}
	}
	if len(f.api.callers)+len(f.pages.callers) != 0 {
		t.Fatal("a request without a user reached a handler")
	}
	f.h.ServeHTTP(httptest.NewRecorder(), request(http.MethodGet, "/api/list", "ann"))
	f.h.ServeHTTP(httptest.NewRecorder(), request(http.MethodGet, "/", "bob"))
	caller := func(user string) []identity.Caller {
		return []identity.Caller{{UserID: user, Email: "ann@example.test", RequestID: "request one"}}
	}
	if !reflect.DeepEqual(f.api.callers, caller("ann")) || !reflect.DeepEqual(f.pages.callers, caller("bob")) {
		t.Fatalf("callers %v and %v", f.api.callers, f.pages.callers)
	}
}

// R-5ZY9-5MCQ
func TestRequestEvents(t *testing.T) {
	event := func(name, user string, attrs telemetry.Attrs) telemetry.Event {
		return telemetry.Event{Time: now, Service: "mailbox", Name: name, RequestID: "request one", User: user, Attrs: attrs}
	}
	for _, tc := range []struct {
		path, user string
		status     int
		read, sent int
	}{
		{"/api/wait", "ann", http.StatusAccepted, len("a body"), len("api")},
		{"/about", "ann", http.StatusAccepted, len("a body"), len("pages")},
		{"/api/wait", "", http.StatusInternalServerError, 0, len(identity.MissingBody)},
		{"/nowhere", "", http.StatusInternalServerError, 0, len(identity.MissingBody)},
	} {
		f := newFixture(t)
		started := event("request.started", tc.user, telemetry.Attrs{"method": "POST", "path": tc.path})
		during := func(*http.Request) {
			if got := f.events(t); !reflect.DeepEqual(got, []telemetry.Event{started}) {
				t.Errorf("events before the answer: %+v", got)
			}
		}
		f.api.during, f.pages.during = during, during
		f.h.ServeHTTP(httptest.NewRecorder(), request(http.MethodPost, tc.path, tc.user))
		finished := event("request.finished", tc.user, telemetry.Attrs{
			"status": int64(tc.status), "duration_us": int64(0), "request_bytes": int64(tc.read), "response_bytes": int64(tc.sent),
		})
		if got, want := f.events(t), []telemetry.Event{started, finished}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s by %q: events %+v; want %+v", tc.path, tc.user, got, want)
		}
	}
}
