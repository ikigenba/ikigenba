package checks_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/campaigns"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

const home = "https://michaelgreenly.dev/"

// body counts what is read of it and whether it was closed.
type body struct {
	r      io.Reader
	read   int
	closed bool
}

func (b *body) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.read += n
	return n, err
}
func (b *body) Close() error { b.closed = true; return nil }

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errors.New("cut off") }

type answer struct {
	status   int
	kind     string
	location string
	body     io.Reader
	err      error
}

type asked struct {
	req      *http.Request
	at       time.Time
	deadline time.Time
	bounded  bool
	body     *body
}

// site is a Transport that answers each address with what the test chose and
// records what it was asked for.
type site struct {
	answers map[string]answer
	asked   []asked
}

func (s *site) RoundTrip(r *http.Request) (*http.Response, error) {
	a := asked{req: r, at: time.Now()}
	a.deadline, a.bounded = r.Context().Deadline()
	reply, ok := s.answers[r.URL.String()]
	if !ok {
		reply = answer{status: 200, kind: "text/html", body: strings.NewReader("a page")}
	}
	if reply.body == nil {
		reply.body = strings.NewReader("")
	}
	a.body = &body{r: reply.body}
	s.asked = append(s.asked, a)
	if reply.err != nil {
		return nil, reply.err
	}
	h := http.Header{}
	if reply.kind != "" {
		h.Set("Content-Type", reply.kind)
	}
	if reply.location != "" {
		h.Set("Location", reply.location)
	}
	return &http.Response{StatusCode: reply.status, Header: h, Body: a.body, Request: r, ProtoMajor: 1, ProtoMinor: 1}, nil
}

func (s *site) pages() []string {
	pages := []string{}
	for _, a := range s.asked {
		pages = append(pages, a.req.URL.String())
	}
	return pages
}

// R-ZHPI-VGB3
func TestDeclarations(t *testing.T) {
	_ = []func(*http.Client, string) *checks.Checker{checks.New}
	_ = []interface {
		Allowed(page string) bool
		Check(ctx context.Context, page string) string
	}{checks.New(nil, home)}
	_ = []func() *http.Client{checks.Client}
	_ = []func(context.Context, *store.Store, *checks.Checker) <-chan struct{}{checks.StartPass}
	if checks.Timeout != 5*time.Second || checks.MaxRedirects != 3 || checks.MaxBody != 65536 || checks.MaxPage != 2000 || checks.BatchSize != 100 {
		t.Fatal("bounds")
	}
	got := []string{checks.UserAgent, checks.Cookie, checks.ReasonOutside, checks.ReasonUnreachable, checks.ReasonStatus, checks.ReasonRedirect, checks.ReasonNotHTML}
	want := []string{"ikigenba-campaigns page check", "ikigenba_visitor=vis_0000000000000000", "outside", "unreachable", "status", "redirect", "not_html"}
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func refused() []string {
	return []string{
		"", "/schedule/", "//michaelgreenly.dev/", "michaelgreenly.dev/",
		"http://michaelgreenly.dev/", "ftp://michaelgreenly.dev/", "https:michaelgreenly.dev/",
		"https://michaelgreenly.dev:8443/", "https://michaelgreenly.dev:443/", "https://www.michaelgreenly.dev/",
		"https://michaelgreenly.dev.other.example/", "https://other.example/michaelgreenly.dev/",
		"https://user@michaelgreenly.dev/", "https://user:word@michaelgreenly.dev/", "https://@michaelgreenly.dev/", "https://michaelgreenly.dev@other.example/",
		"https://michaelgreenly.dev\\@other.example/", "https://michaelgreenly.dev/a\\b", "https://michaelgreenly.dev/\\c/",
		"https://michaelgreenly.dev/a b", " https://michaelgreenly.dev/", "https://michaelgreenly.dev/\t", "https://michaelgreenly.dev/\n", "https://michaelgreenly.dev/\x7f", "https://michaelgreenly.dev/caf\u00e9",
		"https://michaelgreenly.dev/%zz",
		"https://michaelgreenly.dev/c", "https://michaelgreenly.dev/c/", "https://michaelgreenly.dev/c/?t=x", "https://michaelgreenly.dev/c?t=x", "https://michaelgreenly.dev/c#x", "https://michaelgreenly.dev/c/below",
		"https://michaelgreenly.dev/t", "https://michaelgreenly.dev/t/", "https://michaelgreenly.dev/t/abc",
		"https://michaelgreenly.dev/a/../c/", "https://michaelgreenly.dev/a/%2e%2e/c/", "https://michaelgreenly.dev/../t/x", "https://michaelgreenly.dev/./c", "https://michaelgreenly.dev//c//",
		"https://michaelgreenly.dev/%63/", "https://michaelgreenly.dev/%74/x", "https://michaelgreenly.dev/%2Fc/", "https://michaelgreenly.dev/c%2Fx", "https://michaelgreenly.dev/a%2F..%2Fc",
		home + strings.Repeat("a", checks.MaxPage-len(home)+1),
	}
}

// R-ZIXF-981S
func TestAllowed(t *testing.T) {
	c := checks.New(nil, home)
	for _, page := range []string{
		"https://michaelgreenly.dev/", "https://michaelgreenly.dev", "https://michaelgreenly.dev/schedule/?a=b",
		"HTTPS://MichaelGreenly.DEV/schedule/", "https://michaelgreenly.dev/?t=/c/", "https://michaelgreenly.dev/#/t/",
		"https://michaelgreenly.dev/calls/", "https://michaelgreenly.dev/talks", "https://michaelgreenly.dev/a/c/", "https://michaelgreenly.dev/c/../a", "https://michaelgreenly.dev/C/",
		"https://michaelgreenly.dev/~!$&'()*+,;=:@",
		home + strings.Repeat("a", checks.MaxPage-len(home)),
	} {
		if !c.Allowed(page) {
			t.Errorf("refused %q", page)
		}
	}
	for _, page := range refused() {
		if c.Allowed(page) {
			t.Errorf("allowed %q", page)
		}
	}
	port := checks.New(nil, "HTTP://Loop.Example:8080/start")
	if !port.Allowed("http://loop.example:8080/x") || port.Allowed("http://loop.example/x") || port.Allowed("https://loop.example:8080/x") {
		t.Error("a homepage with a port")
	}
	// The Kelvin sign folds to k, but is another host.
	if checks.New(nil, "https://kay.example/").Allowed("https://%E2%84%AAay.example/") {
		t.Error("allowed a host that only folds to the homepage's")
	}
}

func hops(n, status int) map[string]answer {
	answers := map[string]answer{}
	for i := range n {
		answers[fmt.Sprintf("%shop%d", home, i)] = answer{status: status, location: fmt.Sprintf("/hop%d", i+1)}
	}
	return answers
}

// R-ZK5B-MZSH
func TestCheckOutcomes(t *testing.T) {
	html := func(b io.Reader) answer { return answer{status: 200, kind: "text/html", body: b} }
	for _, c := range []struct {
		name  string
		reply answer
		want  string
	}{
		{"page", html(strings.NewReader("x")), ""},
		{"kind with a parameter", answer{status: 200, kind: "Text/HTML; charset=utf-8", body: strings.NewReader("x")}, ""},
		{"empty", html(nil), checks.ReasonNotHTML},
		{"text", answer{status: 200, kind: "text/plain", body: strings.NewReader("<html>")}, checks.ReasonNotHTML},
		{"longer kind", answer{status: 200, kind: "text/html5", body: strings.NewReader("x")}, checks.ReasonNotHTML},
		{"no kind", answer{status: 200, body: strings.NewReader("<html>")}, checks.ReasonNotHTML},
		{"no answer", answer{err: errors.New("refused")}, checks.ReasonUnreachable},
		{"body cut off", html(io.MultiReader(strings.NewReader("x"), broken{})), checks.ReasonUnreachable},
		{"no body to be had", html(broken{}), checks.ReasonUnreachable},
		{"broken past what is read", html(io.MultiReader(io.LimitReader(endless{}, checks.MaxBody), broken{})), ""},
		{"created", answer{status: 201, kind: "text/html", body: strings.NewReader("x")}, checks.ReasonStatus},
		{"choices", answer{status: 300, kind: "text/html", location: "/other", body: strings.NewReader("x")}, checks.ReasonStatus},
		{"unchanged", answer{status: 304, location: "/other"}, checks.ReasonStatus},
		{"missing", answer{status: 404, kind: "text/html", body: strings.NewReader("x")}, checks.ReasonStatus},
		{"error", answer{status: 500, kind: "text/html", body: strings.NewReader("x")}, checks.ReasonStatus},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &site{answers: map[string]answer{home + "page": c.reply}}
			got := checks.New(&http.Client{Transport: s}, home).Check(context.Background(), home+"page")
			if got != c.want || !reflect.DeepEqual(s.pages(), []string{home + "page"}) {
				t.Fatalf("%q, asked for %v", got, s.pages())
			}
		})
	}
}

// R-ZK5B-MZSH
func TestCheckSendsNothingOutside(t *testing.T) {
	s := &site{}
	c := checks.New(&http.Client{Transport: s}, home)
	for _, page := range refused() {
		if got := c.Check(context.Background(), page); got != checks.ReasonOutside {
			t.Errorf("%q: %q", page, got)
		}
	}
	if len(s.asked) != 0 {
		t.Fatalf("asked for %v", s.pages())
	}
}

// R-ZK5B-MZSH
func TestCheckRedirects(t *testing.T) {
	for _, status := range []int{301, 302, 303, 307, 308} {
		for n := range 6 {
			s := &site{answers: hops(n, status)}
			got := checks.New(&http.Client{Transport: s}, home).Check(context.Background(), home+"hop0")
			want, requests := "", n+1
			if n > checks.MaxRedirects {
				want, requests = checks.ReasonRedirect, checks.MaxRedirects+1
			}
			if got != want || len(s.asked) != requests {
				t.Fatalf("%d behind %d: %q, asked for %v", status, n, got, s.pages())
			}
			for i, page := range s.pages() {
				if page != fmt.Sprintf("%shop%d", home, i) {
					t.Fatalf("asked for %v", s.pages())
				}
			}
		}
	}

	start := home + "a/b"
	for location, next := range map[string]string{"c": home + "a/c", "../d?x=y": home + "d?x=y", home + "e": home + "e", "//MICHAELGREENLY.dev/f": "https://MICHAELGREENLY.dev/f", "?q": home + "a/b?q", "/caf\u00e9": home + "caf%C3%A9", home + "caf\u00e9": home + "caf%C3%A9", "/a b": home + "a%20b"} {
		s := &site{answers: map[string]answer{start: {status: 302, location: location}}}
		got := checks.New(&http.Client{Transport: s}, home).Check(context.Background(), start)
		if got != "" || !reflect.DeepEqual(s.pages(), []string{start, next}) {
			t.Errorf("%q: %q, asked for %v", location, got, s.pages())
		}
	}

	bad := []string{"../c/", "../c", "/x/../t/y", "/%63/?t=x", "/a/%2e%2e/t/", "//other.example/", "/\\other.example/", "\\\\other.example\\", "//other.example/caf\u00e9", "/caf\u00e9/../c/", "/caf\u00e9\\b", "/a\tb", "mailto:x", "https://michaelgreenly.dev:bad/", "/" + strings.Repeat("a", checks.MaxPage)}
	for _, location := range refused() {
		// Resolving escapes these two into allowed addresses.
		if location == home+"a b" || location == home+"caf\u00e9" {
			continue
		}
		if strings.Contains(location, ":") || location == "" || strings.HasPrefix(location, "//www") {
			bad = append(bad, location)
		}
	}
	for _, location := range bad {
		s := &site{answers: map[string]answer{start: {status: 302, location: location, kind: "text/html", body: strings.NewReader("x")}}}
		got := checks.New(&http.Client{Transport: s}, home).Check(context.Background(), start)
		if got != checks.ReasonRedirect || !reflect.DeepEqual(s.pages(), []string{start}) {
			t.Errorf("%q: %q, asked for %v", location, got, s.pages())
		}
	}

	s := &site{answers: map[string]answer{start: {status: 302, location: "/gone"}, home + "gone": {status: 404}}}
	if got := checks.New(&http.Client{Transport: s}, home).Check(context.Background(), start); got != checks.ReasonStatus {
		t.Errorf("a redirect to a missing page: %q", got)
	}
}

// R-ZLD8-0RJ6
func TestCheckRequests(t *testing.T) {
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(home)
	if err != nil {
		t.Fatal(err)
	}
	jar.SetCookies(u, []*http.Cookie{{Name: "session", Value: "kept", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode}})
	s := &site{answers: hops(3, 302)}
	s.answers[home+"hop3"] = answer{status: 200, kind: "text/html", body: endless{}}
	client := &http.Client{Transport: s, Jar: jar, Timeout: time.Nanosecond, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("no redirects") }}
	ctx := identity.NewContext(context.Background(), identity.Caller{UserID: "user-a", RequestID: "request-a"})
	ctx = events.NewContext(ctx, events.Cause{ID: "evt_0123456789abcdef", Depth: 1})
	if got := checks.New(client, home).Check(ctx, home+"hop0"); got != "" {
		t.Fatal(got)
	}
	if len(s.asked) != 4 {
		t.Fatalf("asked for %v", s.pages())
	}
	want := http.Header{"User-Agent": {checks.UserAgent}, "Cookie": {checks.Cookie}, "Accept": {"text/html"}}
	for i, a := range s.asked {
		if a.req.Method != http.MethodGet || !reflect.DeepEqual(a.req.Header, want) {
			t.Errorf("request %d: %s %v", i, a.req.Method, a.req.Header)
		}
		if a.req.Body != nil && a.req.Body != http.NoBody || a.req.ContentLength != 0 {
			t.Errorf("request %d has a body", i)
		}
		if !a.bounded || a.deadline.After(s.asked[0].at.Add(checks.Timeout)) {
			t.Errorf("request %d ends at %v, the first was sent at %v", i, a.deadline, s.asked[0].at)
		}
		if !a.body.closed || a.body.read > checks.MaxBody {
			t.Errorf("answer %d: closed %v, read %d", i, a.body.closed, a.body.read)
		}
	}
	for _, reply := range []answer{{status: 404, body: endless{}}, {status: 200, kind: "text/plain", body: endless{}}, {status: 302, body: endless{}}, {status: 200, kind: "text/html", body: broken{}}} {
		s := &site{answers: map[string]answer{home: reply}}
		checks.New(&http.Client{Transport: s}, home).Check(context.Background(), home)
		if len(s.asked) != 1 || !s.asked[0].body.closed || s.asked[0].body.read > checks.MaxBody {
			t.Errorf("status %d: body not closed or read too far", reply.status)
		}
	}
	if got := checks.New(nil, home).Check(context.Background(), home); got != checks.ReasonUnreachable {
		t.Errorf("without a client: %q", got)
	}
	if got := checks.New(nil, home).Check(context.Background(), home+"c/"); got != checks.ReasonOutside {
		t.Errorf("without a client, outside: %q", got)
	}
}

// waiting is a Transport that answers only when the request's context ends.
type waiting struct{ asked chan struct{} }

func (w waiting) RoundTrip(r *http.Request) (*http.Response, error) {
	w.asked <- struct{}{}
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// R-ZK5B-MZSH R-ZLD8-0RJ6
func TestCheckOverLoopback(t *testing.T) {
	type got struct {
		uri    string
		header http.Header
	}
	var mu sync.Mutex
	var seen []got
	stopped := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, got{r.RequestURI, r.Header.Clone()})
		mu.Unlock()
		switch r.URL.Path {
		case "/from":
			http.SetCookie(w, &http.Cookie{Name: "given", Value: "x", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/endless", http.StatusFound)
		case "/endless":
			defer close(stopped)
			w.Header().Set("Content-Type", "text/html")
			chunk := make([]byte, 4096)
			for {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		case "/short":
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", "10")
			_, _ = w.Write([]byte("x"))
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := checks.New(srv.Client(), srv.URL)
	if reason := c.Check(context.Background(), srv.URL+"/from"); reason != "" {
		t.Fatal(reason)
	}
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the endless body was not given up")
	}
	if reason := c.Check(context.Background(), srv.URL+"/short"); reason != checks.ReasonUnreachable {
		t.Fatalf("a body cut short: %q", reason)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 || seen[0].uri != "/from" || seen[1].uri != "/endless" {
		t.Fatalf("%+v", seen)
	}
	for _, g := range seen {
		// The transport itself asks for compression.
		g.header.Del("Accept-Encoding")
		if want := (http.Header{"User-Agent": {checks.UserAgent}, "Cookie": {checks.Cookie}, "Accept": {"text/html"}}); !reflect.DeepEqual(g.header, want) {
			t.Fatalf("%v", g.header)
		}
	}
}

// R-ZML4-EJ9V
func TestClientAsksNoProxy(t *testing.T) {
	var proxied, direct, handshakes atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxied.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		direct.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("x"))
	}))
	defer plain.Close()
	secure := httptest.NewUnstartedServer(http.NotFoundHandler())
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			handshakes.Add(1)
		}
	}
	secure.StartTLS()
	defer secure.Close()
	// Go never sends a loopback address to a proxy. 0.0.0.0 reaches this machine
	// and is not taken for one, so the variables would apply to it.
	here := func(s string) string { return strings.Replace(s, "127.0.0.1", "0.0.0.0", 1) }
	for _, address := range []string{here(plain.URL), here(secure.URL)} {
		req := httptest.NewRequest(http.MethodGet, address, nil)
		if u, err := http.ProxyFromEnvironment(req); err != nil || u == nil {
			t.Fatalf("the variables do not apply to %s: %v %v", address, u, err)
		}
	}
	client := checks.Client()
	defer client.CloseIdleConnections()
	if got := checks.New(client, here(plain.URL)).Check(context.Background(), here(plain.URL)); got != "" || direct.Load() != 1 {
		t.Fatalf("%q, asked directly %d times", got, direct.Load())
	}
	// The certificate is not trusted, but the connection reached the server.
	if got := checks.New(client, here(secure.URL)).Check(context.Background(), here(secure.URL)); got != checks.ReasonUnreachable || handshakes.Load() == 0 {
		t.Fatalf("%q, connected directly %d times", got, handshakes.Load())
	}
	if proxied.Load() != 0 {
		t.Fatalf("the proxy was asked %d times", proxied.Load())
	}
}

type records struct {
	t   *testing.T
	d   *db.DB
	st  *store.Store
	now time.Time
}

func open(t *testing.T) *records {
	t.Helper()
	r := &records{t: t, now: time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)}
	clock := func() time.Time { return r.now }
	d, err := db.Open(context.Background(), db.Config{Path: filepath.Join(t.TempDir(), "campaigns.db"), Migrations: campaigns.Migrations(), Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	r.d, r.st = d, store.New(d, store.Config{Now: clock, Rand: rand.NewChaCha8([32]byte{1})})
	return r
}

// use makes n tracking ids, each with a page of its own, and returns the id of each page.
func (r *records) use(n int) map[string]string {
	r.t.Helper()
	ids := map[string]string{}
	for i := range n {
		page := fmt.Sprintf("%spage%d", home, i)
		rows, err := r.st.CreateTrackingIDs(context.Background(), []store.TrackingInput{{Label: "an ad", Page: page}}, "user-a", "")
		if err != nil {
			r.t.Fatal(err)
		}
		ids[page] = rows[0].TrackingID.ID
	}
	return ids
}

func (r *records) due() []string {
	r.t.Helper()
	pages, err := r.st.DuePages(context.Background(), 1000)
	if err != nil {
		r.t.Fatal(err)
	}
	return pages
}

func (r *records) state(id string) store.PageState {
	r.t.Helper()
	row, err := r.st.GetTrackingID(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return row.Page
}

// transport calls do for each request, numbered from 0.
type transport struct {
	mu    sync.Mutex
	pages []string
	do    func(i int, r *http.Request) (*http.Response, error)
}

func (s *transport) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	i := len(s.pages)
	s.pages = append(s.pages, r.URL.String())
	s.mu.Unlock()
	return s.do(i, r)
}

func reply(status int) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader("x"))}
}

func wait(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the pass did not end")
	}
}

// R-ZNT0-SB0K
func TestPassChecksEveryPageDueOnce(t *testing.T) {
	r := open(t)
	ids := r.use(checks.BatchSize + 1)
	due := r.due()
	if len(due) != checks.BatchSize+1 {
		t.Fatalf("%d pages due", len(due))
	}
	odd := func(i int) bool { return i%2 == 1 }
	var busy atomic.Int32
	s := &transport{}
	s.do = func(i int, _ *http.Request) (*http.Response, error) {
		if busy.Add(1) != 1 {
			t.Error("two checks at once")
		}
		defer busy.Add(-1)
		if i > 0 && r.state(ids[due[i-1]]).Checked.IsZero() {
			t.Errorf("check %d began before the one before it was recorded", i)
		}
		if odd(i) {
			return reply(500), nil
		}
		return reply(200), nil
	}
	c := checks.New(&http.Client{Transport: s}, home)
	wait(t, checks.StartPass(context.Background(), r.st, c))
	if !reflect.DeepEqual(s.pages, due) {
		t.Fatalf("asked for %v, due %v", s.pages, due)
	}
	if left := r.due(); len(left) != 0 {
		t.Fatalf("still due: %v", left)
	}

	// A second failure shows which result each page was given.
	r.now = r.now.Add(store.RecheckFailed)
	again := r.due()
	s.pages = nil
	s.do = func(int, *http.Request) (*http.Response, error) { return reply(500), nil }
	wait(t, checks.StartPass(context.Background(), r.st, c))
	if len(again) != checks.BatchSize/2 || !reflect.DeepEqual(s.pages, again) {
		t.Fatalf("asked again for %v, due %v", s.pages, again)
	}
	for i, page := range due {
		got := r.state(ids[page])
		want := store.PageState{URL: page, Checked: r.now.Add(-store.RecheckFailed)}
		if odd(i) {
			want = store.PageState{URL: page, Failing: true, Reason: checks.ReasonStatus, Checked: r.now}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("page %d: %+v, want %+v", i, got, want)
		}
	}
}

// R-ZNT0-SB0K
func TestPassReturnsAtOnceAndEndsWithItsContext(t *testing.T) {
	r := open(t)
	ids := r.use(3)
	due := r.due()
	held := waiting{make(chan struct{}, 1)}
	s := &transport{do: func(i int, req *http.Request) (*http.Response, error) {
		if i == 0 {
			return reply(200), nil
		}
		return held.RoundTrip(req)
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := checks.New(&http.Client{Transport: s}, home)
	done := checks.StartPass(ctx, r.st, c)
	select {
	case <-held.asked:
	case <-time.After(10 * time.Second):
		t.Fatal("no second check")
	}
	select {
	case <-done:
		t.Fatal("the pass ended during a check")
	default:
	}
	cancel()
	wait(t, done)
	if !reflect.DeepEqual(s.pages, due[:2]) {
		t.Fatalf("asked for %v", s.pages)
	}
	if r.state(ids[due[0]]).Checked.IsZero() || !reflect.DeepEqual(r.due(), due[1:]) {
		t.Fatalf("still due: %v", r.due())
	}
	wait(t, checks.StartPass(ctx, r.st, c))
	if len(s.pages) != 2 {
		t.Fatalf("a pass begun after its context ended asked for %v", s.pages[2:])
	}

	// A check that passes just as the context ends is not recorded either.
	late, stop := context.WithCancel(context.Background())
	defer stop()
	s.do = func(int, *http.Request) (*http.Response, error) {
		stop()
		return reply(200), nil
	}
	wait(t, checks.StartPass(late, r.st, c))
	if len(s.pages) != 3 || !reflect.DeepEqual(r.due(), due[1:]) {
		t.Fatalf("asked for %v, still due %v", s.pages, r.due())
	}
}

// R-ZNT0-SB0K
func TestPassEndsOnStoreError(t *testing.T) {
	r := open(t)
	r.use(3)
	due := r.due()
	s := &transport{do: func(i int, _ *http.Request) (*http.Response, error) {
		if i == 1 {
			r.d.SetFailing(true)
		}
		return reply(200), nil
	}}
	c := checks.New(&http.Client{Transport: s}, home)
	wait(t, checks.StartPass(context.Background(), r.st, c))
	wait(t, checks.StartPass(context.Background(), r.st, c))
	if !reflect.DeepEqual(s.pages, due[:2]) {
		t.Fatalf("asked for %v", s.pages)
	}
	r.d.SetFailing(false)
	if got := r.due(); !reflect.DeepEqual(got, due[1:]) {
		t.Fatalf("still due: %v", got)
	}
}
