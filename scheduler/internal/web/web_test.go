package web_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/web"
)

// R-355N-KOJD: the conversion compiles only for exactly these fields in this order.
func TestConfigShape(_ *testing.T) {
	_ = web.Config(struct {
		MCP            *mcp.Server
		Pages, Visitor http.Handler
		Calls          *calls.Engine
		Settings       settings.Settings
		Telemetry      *telemetry.Writer
		Events         *events.Emitter
		Now            func() time.Time
	}{})
	func(func(web.Config) http.Handler) {}(web.Handler)
}

// named answers every request with its name.
func named(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("X-Answered-By", name) })
}

func newConfig(t *testing.T) web.Config {
	t.Helper()
	w := telemetry.New(telemetry.Config{Service: "scheduler", Version: "test", Sink: &telemetry.Capture{}, Stderr: io.Discard, Now: time.Now})
	t.Cleanup(func() { w.Shutdown(context.Background(), "test over") })
	return web.Config{MCP: mcp.NewServer(mcp.ServerConfig{Name: "scheduler", Version: "test", Telemetry: w}), Pages: named("pages"), Visitor: named("visitor"), Telemetry: w, Now: time.Now}
}

// delivery is the body of an event the bus hands to a service.
func delivery(t *testing.T) string {
	t.Helper()
	e := events.Event{ID: "evt_0123456789abcdef", Time: time.Unix(0, 0), Service: "elsewhere", Name: "made.up", Seq: 1, Received: time.Unix(1, 0)}
	raw, err := e.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(raw), "}") + `,"attempt":1}`
}

// R-36DJ-YGA2
func TestThePathChoosesWhoAnswers(t *testing.T) {
	cfg := newConfig(t)
	cfg.Events = events.New(events.Config{Service: "scheduler", Sink: &events.Capture{}, Emits: []events.Emission{{Event: "made.up", Attrs: []string{"one"}}, {Event: "also.made_up", Attrs: []string{"two"}}}})
	t.Cleanup(func() { cfg.Events.Shutdown(context.Background()) })
	h := web.Handler(cfg)
	body := delivery(t)
	// With these headers each of appkit's handlers goes as far as it can.
	signed := http.Header{"X-User-Id": {"user-other"}, "Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}, events.CauseHeader: {"evt_0123456789abcdef"}, events.DepthHeader: {"1"}}
	ask := func(h http.Handler, method, path string, header http.Header) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://scheduler.example.com"+path, strings.NewReader(body))
		r.Header = header.Clone()
		r.Header.Set("X-Request-Id", "made-up-request")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		who     string
		handler http.Handler
		headers []http.Header
		paths   []string
	}{
		{"mcp", identity.Require(cfg.MCP), []http.Header{signed}, []string{"/mcp", "/%6dcp", "/mcp?x=/visitor/"}},
		{"the event bus's deliveries", events.DeliveryHandler(nil), []http.Header{{}, signed}, []string{"/events", "/%65vents", "/events?x=/mcp"}},
		{"the event bus's declarations", events.DeclarationsHandler(cfg.Events, nil), []http.Header{{}, signed}, []string{"/declarations", "/declaration%73", "/declarations?x=/mcp"}},
		{"visitor", cfg.Visitor, []http.Header{{}, signed}, []string{"/visitor/", "/visitor/hold", "/visitor/../mcp", "/visitor%2Fhold", "/visitor/events"}},
		{"pages", cfg.Pages, []http.Header{{}, signed}, []string{
			"/", "/owner", "/visitor", "/visitors/x", "//visitor/hold", "/x/visitor/hold", "/mcp/", "//mcp", "/x/../mcp", "/MCP", "/?x=/mcp",
			"/events/", "//events", "/Events", "/events/x", "/x/../events", "/declarations/", "//declarations", "/Declarations", "/declarations/x", "/declaration",
		}},
	} {
		for _, path := range c.paths {
			for _, method := range []string{"GET", "HEAD", "POST", "PUT", "DELETE", "OPTIONS"} {
				for _, header := range c.headers {
					got, want := ask(h, method, path, header), ask(c.handler, method, path, header)
					if got.Code != want.Code || !reflect.DeepEqual(got.Header(), want.Header()) || got.Body.String() != want.Body.String() {
						t.Errorf("%s %s with %v is answered %d %v %q, want by %s %d %v %q", method, path, header, got.Code, got.Header(), got.Body, c.who, want.Code, want.Header(), want.Body)
					}
				}
			}
		}
	}
}

// R-7LNV-R28O
func TestMCPNeedsASignedInUser(t *testing.T) {
	cfg := newConfig(t)
	called := 0
	mcp.AddTool(cfg.MCP, mcp.Tool[struct{}, struct{}]{Name: "probe", Description: "Counts its calls.", Effect: mcp.Read, Handler: func(context.Context, identity.Caller, struct{}) (struct{}, error) {
		called++
		return struct{}{}, nil
	}})
	call := func(h http.Handler, user string) error {
		srv := httptest.NewServer(h)
		defer srv.Close()
		client := mcp.NewClient(mcp.ClientConfig{Endpoint: srv.URL + "/mcp", HTTPClient: srv.Client(), Name: "tests", Version: "test"})
		_, err := client.CallTool(t.Context(), identity.Caller{UserID: user, Email: "owner@example.com"}, "probe", json.RawMessage("{}"))
		return err
	}
	h := web.Handler(cfg)
	var got, want *mcp.HTTPError
	if !errors.As(call(h, ""), &got) || !errors.As(call(identity.Require(http.NotFoundHandler()), ""), &want) || *got != *want {
		t.Fatalf("a call by nobody is answered %+v, want %+v", got, want)
	}
	if called != 0 {
		t.Fatal("a call by nobody reached the tool")
	}
	if err := call(h, "user-other"); err != nil || called != 1 {
		t.Fatalf("a signed-in user's call: %v, %d calls", err, called)
	}
}
