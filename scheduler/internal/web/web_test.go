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

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/web"
)

// R-P5DC-HBP8: the conversion compiles only for exactly these fields in this order.
func TestConfigShape(_ *testing.T) {
	_ = web.Config(struct {
		MCP            *mcp.Server
		Pages, Visitor http.Handler
		Calls          *calls.Engine
		Settings       settings.Settings
		Telemetry      *telemetry.Writer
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

// R-KBEM-LKZF
func TestThePathChoosesWhoAnswers(t *testing.T) {
	cfg := newConfig(t)
	h := web.Handler(cfg)
	ask := func(h http.Handler, method, path, user string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "https://scheduler.example.com"+path, strings.NewReader("{}"))
		if user != "" {
			r.Header.Set("X-User-Id", user)
		}
		r.Header.Set("X-Request-Id", "made-up-request")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for who, paths := range map[string][]string{
		"mcp":     {"/mcp", "/%6dcp", "/mcp?x=/visitor/"},
		"visitor": {"/visitor/", "/visitor/hold", "/visitor/../mcp", "/visitor%2Fhold"},
		"pages":   {"/", "/owner", "/visitor", "/visitors/x", "//visitor/hold", "/x/visitor/hold", "/mcp/", "//mcp", "/x/../mcp", "/MCP", "/?x=/mcp"},
	} {
		for _, path := range paths {
			for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
				if who != "mcp" {
					for _, user := range []string{"", "user-other"} {
						if by := ask(h, method, path, user).Header().Get("X-Answered-By"); by != who {
							t.Errorf("%s %s by %q is answered by %q, want %s", method, path, user, by, who)
						}
					}
					continue
				}
				got, want := ask(h, method, path, "user-other"), ask(identity.Require(cfg.MCP), method, path, "user-other")
				if got.Code != want.Code || !reflect.DeepEqual(got.Header(), want.Header()) || got.Body.String() != want.Body.String() {
					t.Errorf("%s %s is answered %d %v %q, want %d %v %q", method, path, got.Code, got.Header(), got.Body, want.Code, want.Header(), want.Body)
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
