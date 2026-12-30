package google_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
)

const gmailAddress = "gmail.googleapis.com:443"

// protocols are the versions of HTTP a server is held for.
var protocols = map[string]bool{"HTTP/1.1": false, "HTTP/2.0": true}

type connectionKey struct{}

// arrival is one request a server received and the connection it came over.
type arrival struct {
	url, protocol string
	connection    int64
}

// server is a fake Google behind real connections on loopback.
type server struct {
	*rig
	http *http.Client
	// dial makes the connections to Gmail, when not nil.
	dial     func() (net.Conn, error)
	mu       sync.Mutex
	arrivals []arrival
}

// newServer leads every address of Google's to the server. A reply with err
// ends the request without an answer.
func newServer(t *testing.T, http2 bool, replies ...reply) *server {
	t.Helper()
	s := &server{rig: newRig(t, replies...)}
	var connections atomic.Int64
	held := httptest.NewUnstartedServer(s)
	held.EnableHTTP2 = http2
	held.Config.ConnContext = func(ctx context.Context, _ net.Conn) context.Context {
		return context.WithValue(ctx, connectionKey{}, connections.Add(1))
	}
	held.StartTLS()
	t.Cleanup(held.Close)
	transport := held.Client().Transport.(*http.Transport).Clone()
	t.Cleanup(transport.CloseIdleConnections)
	transport.TLSClientConfig.ServerName = "example.com"
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == gmailAddress && s.dial != nil {
			return s.dial()
		}
		var d net.Dialer
		return d.DialContext(ctx, network, held.Listener.Addr().String())
	}
	s.http = &http.Client{Transport: transport}
	s.client = google.New(s.config(s.http))
	return s
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	asked := r.Clone(r.Context())
	asked.URL.Scheme, asked.URL.Host = "https", r.Host
	s.mu.Lock()
	s.arrivals = append(s.arrivals, arrival{asked.URL.String(), r.Proto, r.Context().Value(connectionKey{}).(int64)})
	s.mu.Unlock()
	response, err := s.google.RoundTrip(asked)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer func() { _ = response.Body.Close() }()
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, response.Body)
}

func (s *server) seen() []arrival {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.arrivals)
}

// get makes a request of the test's own with the client's http.Client.
func (s *server) get(target string) error {
	response, err := s.http.Get(target)
	if err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, response.Body)
	return errors.Join(err, response.Body.Close())
}

// requireApart runs a method and checks that each message and each token
// request it sends, sent in all, goes over a connection no request came over
// before.
func (s *server) requireApart(t *testing.T, sent int, run func() error) {
	t.Helper()
	before := s.seen()
	if err := run(); err != nil {
		t.Fatal(err)
	}
	used := map[int64]bool{}
	for _, a := range before {
		used[a.connection] = true
	}
	for _, a := range s.seen()[len(before):] {
		if a.url != google.AccessURL && a.url != google.GmailURL+"/users/me/messages/send" {
			continue
		}
		sent--
		if used[a.connection] {
			t.Errorf("%s went over a connection used before", a.url)
		}
	}
	if sent != 0 {
		t.Errorf("%d fewer requests than expected", sent)
	}
}

func (s *server) send() error { return s.client.Send(context.Background(), rawMail) }

func (s *server) stands() error {
	_, _, err := s.client.Stands(context.Background(), eventID, time.UTC)
	return err
}

func TestConnectionOfItsOwn(t *testing.T) {
	// R-CAZA-GIGR
	for protocol, http2 := range protocols {
		t.Run(protocol+" after answers", func(t *testing.T) {
			s := newServer(t, http2)
			// These leave a connection to each address that can be used again.
			for _, target := range []string{google.GmailURL, google.AccessURL, google.CalendarURL} {
				for range 2 {
					if err := s.get(target); err != nil {
						t.Fatal(err)
					}
				}
				last := s.seen()[len(s.seen())-2:]
				if last[0].connection != last[1].connection || last[1].protocol != protocol {
					t.Fatalf("the test's own requests came as %+v", last)
				}
			}
			for range 2 {
				s.requireApart(t, 2, s.send)
				s.requireApart(t, 1, s.send)
				s.clock.add(time.Hour)
				s.requireApart(t, 1, s.stands)
				s.requireApart(t, 1, s.send)
				s.clock.add(time.Hour)
			}
			for _, a := range s.seen() {
				if a.protocol != protocol {
					t.Errorf("%s came over %s", a.url, a.protocol)
				}
			}
		})
		t.Run(protocol+" after no answer", func(t *testing.T) {
			lost := reply{err: errors.New("lost")}
			s := newServer(t, http2)
			s.google.grants = []reply{lost}
			if s.send() == nil {
				t.Fatal("no error without a token")
			}
			s.requireApart(t, 1, s.stands)
			s.google.replies = []reply{lost}
			if s.send() == nil {
				t.Fatal("no error without an answer")
			}
			s.requireApart(t, 1, s.send)
		})
		// One request is waiting for its answer, or was until its sender gave up.
		for _, gaveUp := range []bool{false, true} {
			held := func(t *testing.T, g *gate, run func(ctx context.Context) error, next func()) {
				t.Helper()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan error, 1)
				open := sync.OnceFunc(func() { close(g.open) })
				defer open()
				go func() { done <- run(ctx) }()
				g.wait(t)
				if gaveUp {
					cancel()
					if <-done == nil {
						t.Fatal("no error without an answer")
					}
				}
				next()
				open()
				if !gaveUp {
					if err := <-done; err != nil {
						t.Fatal(err)
					}
				}
			}
			name := fmt.Sprintf("%s held, given up %t", protocol, gaveUp)
			t.Run(name+" message", func(t *testing.T) {
				g := newGate()
				s := newServer(t, http2, reply{status: 200, body: strings.NewReader("{}"), gate: g})
				held(t, g, func(ctx context.Context) error { return s.client.Send(ctx, rawMail) }, func() {
					s.requireApart(t, 1, s.send)
				})
			})
			t.Run(name+" token", func(t *testing.T) {
				g := newGate()
				s := newServer(t, http2)
				waiting := grant(accessToken, "3600")
				waiting.gate = g
				s.google.grants = []reply{waiting}
				held(t, g, func(ctx context.Context) error { return s.client.Send(ctx, rawMail) }, func() {
					s.requireApart(t, 2, s.send)
				})
			})
			t.Run(name+" other", func(t *testing.T) {
				g := newGate()
				s := newServer(t, http2, reply{status: 200, body: strings.NewReader("{}"), gate: g})
				held(t, g, func(ctx context.Context) error {
					request, err := http.NewRequestWithContext(ctx, http.MethodGet, google.GmailURL, nil)
					if err != nil {
						return err
					}
					response, err := s.http.Do(request)
					if err != nil {
						return err
					}
					return response.Body.Close()
				}, func() { s.requireApart(t, 2, s.send) })
			})
		}
	}
}

// requireSent checks whether err says that the message may have gone out.
func requireSent(t *testing.T, err error, maybe bool) {
	t.Helper()
	if err == nil {
		t.Fatal("no error")
	}
	if errors.Is(err, google.ErrMaybeSent) != maybe {
		t.Errorf("error %v: may be sent %t, want %t", err, !maybe, maybe)
	}
	if maybe {
		requireKind(t, err, google.ErrUnavailable)
	}
}

func TestMaybeSentByStatus(t *testing.T) {
	// R-C9RE-2QQ2
	for _, status := range []int{201, 302, 400, 401, 403, 404, 408, 429, 500, 501, 502, 503, 504, 505} {
		for _, m := range methods() {
			r := newRig(t, answer(status, echo()))
			if err := m.run(r.client); err != nil {
				requireSent(t, err, m.operation == "messages.send" && (status == 502 || status == 504))
			}
			r = newRig(t)
			r.google.grants = []reply{answer(status, echo())}
			requireSent(t, m.run(r.client), false)
		}
	}
}

func TestMaybeSentWithoutAnswer(t *testing.T) {
	// R-C9RE-2QQ2
	get := func(c *httptrace.ClientTrace) { c.GetConn(gmailAddress) }
	got := func(c *httptrace.ClientTrace) { c.GotConn(httptrace.GotConnInfo{}) }
	told := func(steps ...func(*httptrace.ClientTrace)) func(*httptrace.ClientTrace) {
		return func(c *httptrace.ClientTrace) {
			for _, step := range steps {
				step(c)
			}
		}
	}
	lost := errors.New("lost: " + echo())
	dial := &net.OpError{Op: "dial", Net: "tcp", Err: lost}
	for name, c := range map[string]struct {
		reply reply
		maybe bool
	}{
		"nothing told":           {reply{err: lost}, true},
		"time over":              {reply{err: context.DeadlineExceeded}, true},
		"read":                   {reply{err: &net.OpError{Op: "read", Net: "tcp", Err: lost}}, true},
		"no such name":           {reply{err: &net.DNSError{Err: "no such host"}}, false},
		"no such name, wrapped":  {reply{err: &net.OpError{Op: "proxyconnect", Err: &net.DNSError{Err: "no such host"}}}, false},
		"dial":                   {reply{err: dial}, false},
		"dial, wrapped":          {reply{err: fmt.Errorf("wrapped: %w", dial)}, false},
		"dial of a proxy":        {reply{err: &net.OpError{Op: "proxyconnect", Net: "tcp", Err: dial}}, false},
		"dial after a try":       {reply{err: dial, trace: told(get, got)}, false},
		"connecting":             {reply{err: lost, trace: told(get)}, false},
		"connected":              {reply{err: lost, trace: told(get, got)}, true},
		"connecting again":       {reply{err: lost, trace: told(get, got, get)}, false},
		"connected again":        {reply{err: lost, trace: told(get, got, get, got)}, true},
		"connected at last":      {reply{err: lost, trace: told(get, get, got)}, true},
		"answered all the same":  {reply{status: 502, body: strings.NewReader(""), trace: told(get)}, true},
		"refused, once answered": {reply{status: 503, body: strings.NewReader(""), trace: told(get, got)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, m := range methods() {
				err := m.run(newRig(t, c.reply).client)
				requireSent(t, err, c.maybe && m.operation == "messages.send")
				requireKind(t, err, google.ErrUnavailable)

				r := newRig(t)
				r.google.grants = []reply{c.reply}
				err = m.run(r.client)
				requireSent(t, err, false)
				requireKind(t, err, google.ErrUnavailable)
			}
		})
	}
}

func TestMaybeSentOverConnections(t *testing.T) {
	// R-C9RE-2QQ2
	for protocol, http2 := range protocols {
		t.Run(protocol+" answer lost", func(t *testing.T) {
			s := newServer(t, http2, reply{acts: true, err: errors.New("lost")})
			requireSent(t, s.send(), true)
			onlyRequest(t, s.google)
		})
		t.Run(protocol+" no longer waited for", func(t *testing.T) {
			g := newGate()
			s := newServer(t, http2, reply{acts: true, status: 200, body: strings.NewReader("{}"), gate: g})
			defer close(g.open)
			requireSent(t, s.sendUntil(t, g.arrived), true)
			onlyRequest(t, s.google)
		})
		t.Run(protocol+" token lost", func(t *testing.T) {
			s := newServer(t, http2)
			s.google.grants = []reply{{err: errors.New("lost")}}
			requireSent(t, s.send(), false)
		})
		t.Run(protocol+" refused", func(t *testing.T) {
			s := newServer(t, http2)
			closed := listen(t)
			if err := closed.Close(); err != nil {
				t.Fatal(err)
			}
			s.dial = func() (net.Conn, error) { return net.Dial("tcp", closed.Addr().String()) }
			requireSent(t, s.send(), false)
		})
		t.Run(protocol+" still dialling", func(t *testing.T) {
			s := newServer(t, http2)
			dialling, stop := make(chan struct{}), make(chan struct{})
			defer close(stop)
			s.dial = func() (net.Conn, error) {
				close(dialling)
				<-stop
				return nil, errors.New("stopped")
			}
			requireSent(t, s.sendUntil(t, dialling), false)
		})
		t.Run(protocol+" still shaking hands", func(t *testing.T) {
			s := newServer(t, http2)
			silent := listen(t)
			dialled := make(chan struct{})
			s.dial = func() (net.Conn, error) {
				defer close(dialled)
				return net.Dial("tcp", silent.Addr().String())
			}
			requireSent(t, s.sendUntil(t, dialled), false)
		})
	}
}

// sendUntil sends a message and gives up on it once reached is closed.
func (s *server) sendUntil(t *testing.T, reached <-chan struct{}) error {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.client.Send(ctx, rawMail) }()
	select {
	case <-reached:
	case <-time.After(10 * time.Second):
		t.Fatal("the message never got so far")
	}
	cancel()
	return <-done
}

// listen returns a listener on loopback that accepts nothing.
func listen(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}
