package web_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/calls"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/email"
	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/pages"
	"github.com/ikigenba/ikigenba/campaigns/internal/settings"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/tools"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
	"github.com/ikigenba/ikigenba/campaigns/internal/web"
)

// seeded is a source two fixtures draw the same values from.
type seeded struct {
	mu sync.Mutex
	r  *rand.ChaCha8
}

func (s *seeded) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.r.Read(p)
}

// site answers every page as one that opens.
type site struct{}

func (site) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("page")), Request: r}, nil
}

func fixture(t *testing.T) (web.Config, *telemetry.Capture, *events.Capture) {
	t.Helper()
	t.Setenv(services.Variable, "")
	now := func() time.Time { return time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC) }
	d, e := db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "db"), Migrations: campaigns.Migrations(), Now: now})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = d.Close() })
	rnd := &seeded{r: rand.NewChaCha8([32]byte{7})}
	tc, ec := &telemetry.Capture{}, &events.Capture{}
	w := telemetry.New(telemetry.Config{Service: pages.ServiceName, Sink: tc, Now: now, Rand: rnd, Stderr: io.Discard, Sleep: func(context.Context, time.Duration) {}})
	em := events.New(events.Config{Service: pages.ServiceName, Sink: ec, Now: now, Rand: rnd, Telemetry: w, Emits: trail.Emits(), Stderr: io.Discard, Sleep: func(context.Context, time.Duration) {}})
	t.Cleanup(func() { em.Shutdown(context.Background()); w.Shutdown(context.Background(), "test") })
	return web.Config{Banner: func(u page.User) page.Banner {
		return page.Banner{Email: u.Email, ProfileURL: u.ProfileURL, LogoutURL: u.LogoutURL}
	}, MCP: mcp.NewServer(mcp.ServerConfig{Name: pages.ServiceName, Telemetry: w}), Store: store.New(d, store.Config{Now: now, Rand: rnd}), Telemetry: w, Events: em, Settings: settings.Defaults(), Unknown: links.NewLimiter(now), Pages: checks.New(&http.Client{Transport: site{}}, settings.Defaults().DefaultDestination), Email: email.New(email.Config{Now: now})}, tc, ec
}
func request(h http.Handler, method, path, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://campaigns.test"+path, nil)
	r.Header.Set("X-User-Id", user)
	r.Header.Set("X-User-Email", "mgreenly+fake00@gmail.com")
	r.Header.Set("X-Request-Id", "chosen-request")
	r.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func same(t *testing.T, a, b *httptest.ResponseRecorder) {
	t.Helper()
	if a.Code != b.Code || !reflect.DeepEqual(a.Header(), b.Header()) || a.Body.String() != b.Body.String() {
		t.Fatalf("answers differ: %d %v %q / %d %v %q", a.Code, a.Header(), a.Body.String(), b.Code, b.Header(), b.Body.String())
	}
}

// R-V0QS-DQFF R-K6AO-NOYW R-Q29P-XSL4 R-Q75B-GVJW R-V36L-59WT R-Q9L4-8F1A R-K52S-9X87
func TestRouteDispatch(t *testing.T) {
	cfg, tc, ec := fixture(t)
	h := web.Handler(cfg)
	ps, e := pages.Load()
	if e != nil {
		t.Fatal(e)
	}
	ph := identity.Optional(pages.Handler(pages.Config{Banner: cfg.Banner, Pages: ps, Store: cfg.Store, MCP: cfg.MCP}))
	for _, user := range []string{"", "owner"} {
		for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
			for _, path := range []string{"/declarations", "/events", "/mcp", "/_appkit/theme.css", "/", "/about", "/tools", "/nope", "/campaigns/camp_5a5a5a5a5a5a5a5a", "/t", "/mcp/", "/events/", "/declarations/", "/calls/", "/tracking/", "/visitor", "/Calls", "/T/x", "/_appkit", "/%74ools", "/campaigns%2Fcamp_5a5a5a5a5a5a5a5a"} {
				if path == "/mcp" && user != "" {
					continue
				}
				a := request(h, method, path, user)
				if len(a.Header().Values("Set-Cookie")) != 0 {
					t.Fatal("cookie")
				}
				var expected http.Handler
				switch path {
				case "/declarations":
					expected = events.DeclarationsHandler(cfg.Events, calls.Handlers(cfg.Store))
				case "/events":
					expected = events.DeliveryHandler(calls.Handlers(cfg.Store))
				case "/mcp":
					expected = identity.Require(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("guest reached MCP") }))
				case "/_appkit/theme.css":
					expected = page.Static()
				default:
					expected = ph
				}
				same(t, a, request(expected, method, path, user))
			}
		}
	}
	if e = cfg.Telemetry.Flush(context.Background()); e != nil {
		t.Fatal(e)
	}
	for _, event := range tc.Events() {
		if event.Name != "request.started" && event.Name != "request.finished" {
			t.Fatal(event)
		}
	}
	if len(ec.Events()) != 0 {
		t.Fatal("bus event")
	}
}

// told is one request made of both a handler and what it stands for.
type told struct {
	method, path, body string
	headers            http.Header
}

func (q told) make() *http.Request {
	r := httptest.NewRequest(q.method, "http://campaigns.test"+q.path, strings.NewReader(q.body))
	for name, values := range q.headers {
		r.Header[name] = values
	}
	if r.Header.Get("X-Request-Id") == "" {
		r.Header.Set("X-Request-Id", "chosen-request")
	}
	return r
}

type side struct {
	cfg    web.Config
	trail  *telemetry.Capture
	bus    *events.Capture
	piece  store.Piece
	ids    []store.TrackingID
	member store.Member
}

// newSide builds one of two equal sides: a member's piece that leads to a page
// of the site, and a tracking id no piece points at.
func newSide(t *testing.T) *side {
	t.Helper()
	s := &side{}
	s.cfg, s.trail, s.bus = fixture(t)
	ctx := context.Background()
	c, e := s.cfg.Store.CreateCampaign(ctx, store.Campaign{CreatedUserID: "owner", Name: "chosen campaign", Channels: []string{store.ChannelMail}, Destination: s.cfg.Settings.DefaultDestination + "offer"})
	if e != nil {
		t.Fatal(e)
	}
	m, _, e := s.cfg.Store.AddMember(ctx, store.MemberInput{Campaign: c.ID, UserID: "owner", Candidate: "cand_1234567890abcdef", Channels: c.Channels})
	if e != nil {
		t.Fatal(e)
	}
	rows, e := s.cfg.Store.CreateTrackingIDs(ctx, []store.TrackingInput{{Candidate: "cand_1111111111111111", Page: s.cfg.Settings.DefaultDestination + "letter"}, {Label: "ad"}}, "owner", "")
	if e != nil {
		t.Fatal(e)
	}
	s.piece, s.member = m.Pieces[0].Piece, m.Member
	for _, row := range rows {
		s.ids = append(s.ids, row.TrackingID)
	}
	return s
}

func (s *side) links() links.Config {
	return links.Config{Store: s.cfg.Store, Telemetry: s.cfg.Telemetry, Events: s.cfg.Events, DefaultDestination: s.cfg.Settings.DefaultDestination, Unknown: s.cfg.Unknown, Pages: s.cfg.Pages}
}

// kept is everything the routes of guests leave behind.
type kept struct {
	Visits  [][]store.Visit
	Calls   [][]store.Call
	Unknown []store.UnknownCode
	Listed  []store.Unsubscribed
	Trail   []telemetry.Event
	Bus     []telemetry.Attrs
}

func (s *side) kept(t *testing.T) kept {
	t.Helper()
	ctx := context.Background()
	if e := s.cfg.Events.Flush(ctx); e != nil {
		t.Fatal(e)
	}
	if e := s.cfg.Telemetry.Flush(ctx); e != nil {
		t.Fatal(e)
	}
	var k kept
	ids := []string{s.piece.TrackingID, s.ids[0].ID, s.ids[1].ID}
	for _, id := range ids {
		visits, e := s.cfg.Store.ListTrackingVisits(ctx, id, 0, 1000)
		if e != nil {
			t.Fatal(e)
		}
		calls, e := s.cfg.Store.ListCalls(ctx, id, "", "", 1000)
		if e != nil {
			t.Fatal(e)
		}
		k.Visits, k.Calls = append(k.Visits, visits), append(k.Calls, calls)
	}
	unknown, e := s.cfg.Store.ListUnknownCodes(ctx, "", "", 1000)
	if e != nil {
		t.Fatal(e)
	}
	k.Unknown = unknown
	if k.Listed, e = s.cfg.Store.ListUnsubscribed(ctx, "", "", 1000); e != nil {
		t.Fatal(e)
	}
	for _, event := range s.trail.Events() {
		if event.Name != "request.started" && event.Name != "request.finished" {
			k.Trail = append(k.Trail, event)
		}
	}
	for _, event := range s.bus.Events() {
		k.Bus = append(k.Bus, telemetry.Attrs{"name": event.Name, "request": event.RequestID, "user": event.User, "attrs": event.Attrs})
	}
	return k
}

// compare sends the requests to web's handler on one side and to the package's
// own on the other, and requires the same answers and the same left behind.
func compare(t *testing.T, a, b *side, direct http.Handler, requests []told) kept {
	t.Helper()
	h := web.Handler(a.cfg)
	for _, q := range requests {
		x, y, r := httptest.NewRecorder(), httptest.NewRecorder(), q.make()
		h.ServeHTTP(x, q.make())
		direct.ServeHTTP(y, r.WithContext(identity.NewContext(r.Context(), identity.Caller{RequestID: r.Header.Get("X-Request-Id")})))
		same(t, x, y)
		if len(x.Header().Values("Set-Cookie")) != 0 {
			t.Fatal("cookie")
		}
	}
	got, want := a.kept(t), b.kept(t)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("left %+v, want %+v", got, want)
	}
	return got
}

func identities() []http.Header {
	return []http.Header{
		{"X-Real-Ip": {"192.0.2.1"}},
		{"X-User-Id": {""}, "Cookie": {"session=chosen"}, "X-Real-Ip": {"192.0.2.2"}},
		{"X-User-Id": {"owner"}, "X-User-Email": {"mgreenly+fake00@gmail.com"}, "Authorization": {"Bearer chosen"}, "User-Agent": {"chosen agent"}, "Referer": {"https://referrer.test/"}, "X-Real-Ip": {"192.0.2.3"}, "X-Request-Id": {"second-request"}},
	}
}

// R-J2LN-XOR6 R-V1YO-RI64
func TestGuestTrackingDispatch(t *testing.T) {
	a, b := newSide(t), newSide(t)
	// By position, so that a field out of place does not compile.
	c := a.cfg
	a.cfg = web.Config{c.Banner, c.MCP, c.ServicesPath, c.Store, c.Telemetry, c.Events, c.Candidates, c.Artifacts, c.Settings, c.Unknown, c.Pages, c.Email}
	token, code := a.piece.Token, a.ids[0].Code
	if token != b.piece.Token || code != b.ids[0].Code {
		t.Fatal("the sides differ")
	}
	var requests []told
	for _, headers := range identities() {
		for _, method := range []string{"GET", "HEAD", "POST", "DELETE"} {
			for _, path := range []string{token, strings.ToUpper(token), "%" + strings.ToUpper(hexByte(token[0])) + token[1:], token + "?r=chosen", code, "unknown", strings.Repeat("a", 26), token + "/x", token + "%2Fx", token + "a", "a%2Fb?r=%zz", strings.Repeat("b", 300), ""} {
				requests = append(requests, told{method, "/t/" + path, "body", headers})
			}
		}
	}
	left := compare(t, a, b, links.Handler(b.links()), requests)
	// Four forms of the token and one of the code, by GET and HEAD, for three callers.
	if len(left.Visits[0]) != 24 || len(left.Visits[1]) != 6 || len(left.Unknown) == 0 {
		t.Fatalf("left %+v", left)
	}
	at := a.member.Added.UTC().Format(time.RFC3339)
	want := []telemetry.Attrs{
		{"name": trail.EventMemberOpened, "request": "chosen-request", "user": "", "attrs": events.Attrs{"campaign": a.member.Campaign, "candidate": a.member.Candidate, "at": at}},
		{"name": trail.EventTrackingOpened, "request": "chosen-request", "user": "", "attrs": events.Attrs{"tracking_id": a.ids[0].ID, "candidate": a.ids[0].Candidate, "at": at}},
	}
	if !reflect.DeepEqual(left.Bus, want) {
		t.Fatalf("bus %+v", left.Bus)
	}
	h := web.Handler(newSideOver(a))
	for path, destination := range map[string]string{token: a.cfg.Settings.DefaultDestination + "offer", code: a.cfg.Settings.DefaultDestination + "letter", a.ids[1].Code: a.cfg.Settings.DefaultDestination, "unknown": a.cfg.Settings.DefaultDestination} {
		if w := request(h, "GET", "/t/"+path, ""); w.Code != 302 || w.Header().Get("Location") != destination {
			t.Errorf("%s: %d %q", path, w.Code, w.Header().Get("Location"))
		}
	}
}

func hexByte(b byte) string {
	const digits = "0123456789abcdef"
	return string([]byte{digits[b>>4], digits[b&15]})
}

// newSideOver is s's config with an MCP server no handler has filled yet.
func newSideOver(s *side) web.Config {
	cfg := s.cfg
	cfg.MCP = mcp.NewServer(mcp.ServerConfig{Name: pages.ServiceName, Telemetry: cfg.Telemetry})
	return cfg
}

// R-Y7DC-C64P
func TestVisitorDispatch(t *testing.T) {
	a, b := newSide(t), newSide(t)
	token, code := a.piece.Token, a.ids[0].Code
	var requests []told
	for i, headers := range identities() {
		for _, method := range []string{"POST", "GET", "OPTIONS"} {
			for _, body := range []string{`{"code":"` + token + `","referrer":"https://referrer.test/"}`, `{"code":"` + strings.ToUpper(code) + `"}`, `{"code":"unknown"}`, "{", ""} {
				requests = append(requests, told{method, "/visitor/visit", body, headers})
			}
			for _, body := range []string{`{"address":"mgreenly+one@gmail.com"}`, `{"address":"mgreenly"}`, "{"} {
				requests = append(requests, told{method, "/visitor/unsubscribe", body, headers})
			}
			for _, path := range []string{"/visitor/", "/visitor/visit/", "/visitor/other", "/visitor/%76isit", "/visitor/t/" + token} {
				requests = append(requests, told{method, path, `{"code":"` + token + `"}`, headers})
			}
		}
		if i == 0 {
			crossed := http.Header{"Origin": {"https://other.test"}}
			requests = append(requests, told{"POST", "/visitor/visit", `{"code":"` + token + `"}`, crossed})
		}
	}
	// One caller's unknown codes under both routes, more than one address may have kept.
	flood := http.Header{"X-Real-Ip": {"198.51.100.7"}}
	for range links.UnknownPerAddress {
		requests = append(requests, told{"GET", "/t/flood", "", flood}, told{"POST", "/visitor/visit", `{"code":"flood"}`, flood})
	}
	c := b.links()
	direct := http.NewServeMux()
	direct.Handle("/t/", links.Handler(c))
	direct.Handle("/visitor/", links.Visitor(c))
	left := compare(t, a, b, direct, requests)
	if len(left.Visits[0]) != 6 || len(left.Visits[1]) != 3 {
		t.Fatalf("visits %+v", left.Visits)
	}
	if len(left.Listed) != 1 || left.Listed[0].Address != "mgreenly+one@gmail.com" {
		t.Fatalf("listed %+v", left.Listed)
	}
	flooded := 0
	for _, u := range left.Unknown {
		if u.Code == "flood" {
			flooded = u.Count
		}
	}
	if flooded != links.UnknownPerAddress {
		t.Errorf("the routes count unknown codes apart: %d", flooded)
	}
}

// R-Y7DC-C64P
func TestSchedulerDispatch(t *testing.T) {
	a, b := newSide(t), newSide(t)
	code := a.ids[0].Code
	const times = `"start":"2026-10-08T15:00:00Z","confirmed":"2026-10-05T08:00:00Z"`
	var requests []told
	for _, headers := range identities() {
		for _, method := range []string{"POST", "GET", "PUT"} {
			for _, path := range []string{"/calls", "/tracking", "/calls?query=chosen", "/%74racking"} {
				for _, body := range []string{`{"call":"booking-1","code":"` + code + `",` + times + `}`, `{"call":"booking-2","code":"unknown",` + times + `}`, `{"codes":["` + code + `","unknown"]}`, "{", ""} {
					requests = append(requests, told{method, path, body, headers})
				}
			}
		}
	}
	left := compare(t, a, b, calls.Handler(b.cfg.Store), requests)
	if len(left.Calls[1]) != 1 || left.Calls[1][0].Call != "booking-1" || len(left.Unknown) != 0 {
		t.Fatalf("left %+v", left)
	}
	w := httptest.NewRecorder()
	web.Handler(newSideOver(a)).ServeHTTP(w, told{"POST", "/calls", "{", nil}.make())
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
}

// delivery is the body the events app posts for an event of the name.
func delivery(t *testing.T, name, call, code string) string {
	t.Helper()
	body, e := json.Marshal(map[string]any{
		"id": "evt_0123456789abcdef", "time": "2026-10-05T08:00:00.000000Z", "service": "scheduler", "event": name, "request_id": "scheduler-request", "user": "",
		"attrs": map[string]any{"call": call, "code": code, "start": "2026-10-08T15:00:00Z", "confirmed": "2026-10-05T08:00:00Z", "cancelled": ""},
		"cause": "", "depth": 0, "seq": 1, "received": "2026-10-05T08:00:01.000000Z", "attempt": 1,
	})
	if e != nil {
		t.Fatal(e)
	}
	return string(body)
}

// R-K52S-9X87
func TestDeliveryDispatch(t *testing.T) {
	a, b := newSide(t), newSide(t)
	code := a.ids[0].Code
	if code != b.ids[0].Code {
		t.Fatal("the sides differ")
	}
	var requests []told
	for _, headers := range identities() {
		for _, media := range []string{"application/json", "text/plain", ""} {
			sent := headers.Clone()
			if media != "" {
				sent.Set("Content-Type", media)
			}
			for _, method := range []string{"POST", "GET", "HEAD", "PUT"} {
				for _, path := range []string{"/events", "/events?query=chosen"} {
					for _, body := range []string{delivery(t, "call.moved", "booking-1", code), delivery(t, "call.cancelled", "booking-2", "unknown"), delivery(t, "cron.hourly.fired", "booking-3", code), "{", "", strings.Repeat(" ", events.MaxDeliveryBytes+1)} {
						requests = append(requests, told{method, path, body, sent})
					}
				}
			}
		}
	}
	left := compare(t, a, b, events.DeliveryHandler(calls.Handlers(b.cfg.Store)), requests)
	if len(left.Calls[1]) != 1 || left.Calls[1][0].Call != "booking-1" {
		t.Fatalf("left %+v", left)
	}
}

// R-K52S-9X87
func TestDeliveryOutcomes(t *testing.T) {
	s := newSide(t)
	h := web.Handler(s.cfg)
	post := func(name, call string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, told{"POST", "/events", delivery(t, name, call, s.ids[0].Code), http.Header{"Content-Type": {"application/json"}}}.make())
		return w
	}
	w := post("call.scheduled", "booking-1")
	var answer struct{ Outcome string }
	if e := json.Unmarshal(w.Body.Bytes(), &answer); e != nil || w.Code != 200 || answer.Outcome != events.OutcomeOK {
		t.Fatalf("%d %q %v", w.Code, w.Body, e)
	}
	for _, name := range []string{"cron.hourly.fired", "call.confirmed", "call.scheduled.again", "calls.scheduled"} {
		if w := post(name, "booking-2"); w.Code != 404 || w.Body.Len() != 0 {
			t.Errorf("%s: %d %q", name, w.Code, w.Body)
		}
	}
	if w := request(h, "GET", "/events", ""); w.Code != 405 || !reflect.DeepEqual(w.Header().Values("Allow"), []string{"POST"}) {
		t.Errorf("GET: %d %v", w.Code, w.Header())
	}
	want := []store.Call{{Call: "booking-1", TrackingID: s.ids[0].ID, Start: time.Date(2026, 10, 8, 15, 0, 0, 0, time.UTC), Confirmed: time.Date(2026, 10, 5, 8, 0, 0, 0, time.UTC)}}
	if got := s.kept(t).Calls[1]; !reflect.DeepEqual(got, want) {
		t.Fatalf("held %+v, want %+v", got, want)
	}
}

// R-Q4PI-PC2I R-PZTX-693Q
func TestMCPRegistrationAndCaller(t *testing.T) {
	cfg, tc, _ := fixture(t)
	h := web.Handler(cfg)
	catalog := tools.Catalog()
	registered := cfg.MCP.Tools()
	if len(registered) != len(catalog) {
		t.Fatalf("%d tools", len(registered))
	}
	for i, entry := range catalog {
		if registered[i].Name != entry.Name {
			t.Fatalf("catalog mismatch at %d", i)
		}
	}
	server := httptest.NewServer(h)
	defer server.Close()
	client := mcp.NewClient(mcp.ClientConfig{Endpoint: server.URL + "/mcp"})
	caller := identity.Caller{UserID: "chosen-owner", Email: "mgreenly+fake00@gmail.com", RequestID: "chosen-id"}
	result, e := client.CallTool(context.Background(), caller, "create_campaign", json.RawMessage(`{"name":"chosen name","channels":["mail"]}`))
	if e != nil || result.IsError() {
		t.Fatal(result, e)
	}
	rows, e := cfg.Store.ListCampaigns(context.Background(), "", "", 10)
	if e != nil || len(rows) != 1 {
		t.Fatal(rows, e)
	}
	if rows[0].Campaign.Destination != cfg.Settings.DefaultDestination {
		t.Fatalf("destination %q", rows[0].Campaign.Destination)
	}
	for page, opens := range map[string]bool{cfg.Settings.DefaultDestination + "offer": true, "https://elsewhere.test/": false} {
		args, err := json.Marshal(map[string]any{"name": "led", "channels": []string{"mail"}, "destination": page})
		if err != nil {
			t.Fatal(err)
		}
		if result, e = client.CallTool(context.Background(), caller, "create_campaign", args); e != nil || result.IsError() == opens {
			t.Fatal(page, result, e)
		}
	}
	if rows[0].Campaign.CreatedUserID != caller.UserID || rows[0].Campaign.CreatedUserEmail != caller.Email {
		t.Fatal(rows)
	}
	if e = cfg.Telemetry.Flush(context.Background()); e != nil {
		t.Fatal(e)
	}
	for _, event := range tc.Events() {
		if event.RequestID != caller.RequestID || event.User != caller.UserID {
			t.Fatal(event)
		}
	}
}

// R-K6AO-NOYW
func TestDeclarationsIgnoreRequestInputs(t *testing.T) {
	cfg, _, _ := fixture(t)
	h := web.Handler(cfg)
	expected := events.DeclarationsHandler(cfg.Events, calls.Handlers(cfg.Store))
	const declared = `{"emits":[{"event":"campaign.member.added","attrs":["campaign","candidate","prospect_list"]},{"event":"campaign.member.opened","attrs":["campaign","candidate","at"]},{"event":"campaign.member.rejected","attrs":["campaign","candidate","reason"]},{"event":"campaign.piece.delivered","attrs":["campaign","candidate","piece","channel","how"]},{"event":"tracking_id.opened","attrs":["tracking_id","candidate","at"]}],"accepts":["call.cancelled","call.moved","call.scheduled"]}`
	if w := request(h, "GET", "/declarations", ""); w.Code != 200 || w.Body.String() != declared {
		t.Fatalf("%d %q", w.Code, w.Body)
	}
	if w := request(h, "POST", "/declarations", ""); w.Code != 405 {
		t.Fatal(w.Code)
	}
	for _, method := range []string{"GET", "HEAD", "POST", "DELETE", "OPTIONS"} {
		for _, users := range [][]string{nil, {""}, {"owner", "other"}} {
			for _, target := range []string{"/declarations", "/declarations?query=chosen"} {
				makeRequest := func() *http.Request {
					r := httptest.NewRequest(method, target, bytes.NewBufferString("body-chosen"))
					if users != nil {
						r.Header["X-User-Id"] = users
					}
					r.Header.Set("X-User-Email", "mgreenly+fake00@gmail.com")
					r.Header.Set("X-Request-Id", "declarations-request")
					r.Header.Set("X-Custom", "header-chosen")
					return r
				}
				a, b := httptest.NewRecorder(), httptest.NewRecorder()
				h.ServeHTTP(a, makeRequest())
				expected.ServeHTTP(b, makeRequest())
				same(t, a, b)
			}
		}
	}
}
