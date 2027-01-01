package server_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/mailbox/internal/server"
)

// deadline fails a test that waits for something it started.
const deadline = 10 * time.Second

func receive[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(deadline):
		t.Fatal("what the test waits for did not happen")
		panic("unreachable")
	}
}

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

// ask sends a request for the path and returns the connection.
func ask(t *testing.T, c net.Conn, path string) net.Conn {
	t.Helper()
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(deadline)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: example.test\r\n\r\n", path); err != nil {
		t.Fatal(err)
	}
	return c
}

func dial(t *testing.T, ln net.Listener) net.Conn {
	t.Helper()
	c, err := net.Dial(ln.Addr().Network(), ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func answer(t *testing.T, c net.Conn) string {
	t.Helper()
	r, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// holding answers a request once release is closed, and says when it has it.
func holding(entered chan<- string, release <-chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- r.URL.Path
		<-release
		_, _ = io.WriteString(w, "the answer")
	})
}

// R-5F7Y-NIQX
func TestSurface(t *testing.T) {
	api := struct {
		serve func(ctx context.Context, ln net.Listener, h http.Handler, drain time.Duration, stop func(ctx context.Context)) error
		text  func(*server.DrainError) string
	}{server.Serve, (*server.DrainError).Error}
	if api.text(&server.DrainError{Unfinished: 2}) == "" {
		t.Fatal("no text")
	}
	typ := reflect.TypeFor[server.DrainError]()
	if typ.NumField() != 1 || typ.Field(0).Name != "Unfinished" || typ.Field(0).Type != reflect.TypeFor[int]() {
		t.Fatalf("fields of %v", typ)
	}
}

// A request in progress is answered only after stop, which therefore comes first,
// whether the context is done or the listener fails.
// R-5MJC-Y573, R-5NR9-BWXS
func TestStopComesFirst(t *testing.T) {
	for _, fails := range []bool{false, true} {
		ln := listen(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered, release := make(chan string, 1), make(chan struct{})
		stops := make(chan context.Context, 10)
		done := make(chan error, 1)
		began := time.Now()
		go func() {
			done <- server.Serve(ctx, ln, holding(entered, release), time.Hour, func(ctx context.Context) {
				until, limited := ctx.Deadline()
				if ctx.Err() != nil || !limited || until.Before(began.Add(time.Hour)) || until.After(time.Now().Add(time.Hour)) {
					t.Errorf("stop's context ends at %v, error %v", until, ctx.Err())
				}
				stops <- ctx
				close(release)
			})
		}()
		c := ask(t, dial(t, ln), "/held")
		receive(t, entered)
		if len(stops) != 0 {
			t.Fatal("stop was called before there was a reason")
		}
		if fails {
			if err := ln.Close(); err != nil {
				t.Fatal(err)
			}
		} else {
			cancel()
		}
		if got := answer(t, c); got != "the answer" {
			t.Fatalf("answer %q", got)
		}
		err := receive(t, done)
		if fails != errors.Is(err, net.ErrClosed) || !fails && err != nil {
			t.Fatalf("listener failed %v: error %v", fails, err)
		}
		if len(stops) != 1 {
			t.Fatalf("stop was called %d times", len(stops))
		}
	}
}

// R-5MJC-Y573, R-5NR9-BWXS
func TestDrain(t *testing.T) {
	const drain = 300 * time.Millisecond
	for _, fails := range []bool{false, true} {
		ln := listen(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered, release := make(chan string, 3), make(chan struct{})
		defer close(release)
		h := holding(entered, release)
		stops := make(chan context.Context, 10)
		done := make(chan error, 1)
		go func() {
			done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/quick" {
					_, _ = io.WriteString(w, "quick")
					return
				}
				h.ServeHTTP(w, r)
			}), drain, func(ctx context.Context) { stops <- ctx })
		}()
		if got := answer(t, ask(t, dial(t, ln), "/quick")); got != "quick" {
			t.Fatalf("answer %q", got)
		}
		held := []net.Conn{ask(t, dial(t, ln), "/a"), ask(t, dial(t, ln), "/b")}
		receive(t, entered)
		receive(t, entered)
		asked := time.Now()
		if fails {
			_ = ln.Close()
		} else {
			cancel()
		}
		allowance := receive(t, stops)
		err := receive(t, done)
		if spent := time.Since(asked); spent < drain {
			t.Fatalf("requests were cut off after %v", spent)
		}
		if !errors.Is(allowance.Err(), context.DeadlineExceeded) {
			t.Fatalf("stop's context after the allowance: %v", allowance.Err())
		}
		var cut *server.DrainError
		if fails {
			if !errors.Is(err, net.ErrClosed) {
				t.Fatalf("error %v; want the listener's", err)
			}
		} else if !errors.As(err, &cut) || cut.Unfinished != 2 {
			t.Fatalf("error %v; want 2 unfinished", err)
		}
		for _, c := range held {
			if rest, _ := io.ReadAll(c); len(rest) != 0 {
				t.Fatalf("a request that was cut off got %q", rest)
			}
		}
		if len(stops) != 0 {
			t.Fatal("stop was called again")
		}
	}
}

// pipes is a listener whose connections hold nothing that is not read.
type pipes struct {
	conns  chan net.Conn
	closed chan struct{}
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case c := <-p.conns:
		return c, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}
func (p *pipes) Close() error { close(p.closed); return nil }
func (*pipes) Addr() net.Addr { return &net.UnixAddr{} }

// An answer its client has not taken is unfinished, though its handler is done.
// R-5NR9-BWXS
func TestDrainCountsUnreadAnswer(t *testing.T) {
	ln := &pipes{make(chan net.Conn), make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, release := make(chan string, 1), make(chan struct{})
	close(release)
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, holding(entered, release), 100*time.Millisecond, func(context.Context) {})
	}()
	client, served := net.Pipe()
	ln.conns <- served
	ask(t, client, "/unread")
	receive(t, entered)
	cancel()
	err := receive(t, done)
	var cut *server.DrainError
	if !errors.As(err, &cut) || cut.Unfinished != 1 {
		t.Fatalf("error %v; want 1 unfinished", err)
	}
}

// A request that is answered during the drain is not among those cut off.
// R-5NR9-BWXS
func TestDrainCountsOnlyCutOff(t *testing.T) {
	ln := &pipes{make(chan net.Conn), make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan string, 2)
	releases := map[string]chan struct{}{"/finished": make(chan struct{}), "/cut": make(chan struct{})}
	defer close(releases["/cut"])
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			holding(entered, releases[r.URL.Path]).ServeHTTP(w, r)
		}), time.Second, func(context.Context) {})
	}()
	clients := map[string]net.Conn{}
	for path := range releases {
		client, served := net.Pipe()
		ln.conns <- served
		clients[path] = ask(t, client, path)
		receive(t, entered)
	}
	cancel()
	// The drain has begun once the listener is closed, with both in progress.
	receive(t, ln.closed)
	close(releases["/finished"])
	if got := answer(t, clients["/finished"]); got != "the answer" {
		t.Fatalf("answer %q", got)
	}
	err := receive(t, done)
	var cut *server.DrainError
	if !errors.As(err, &cut) || cut.Unfinished != 1 {
		t.Fatalf("error %v; want 1 unfinished", err)
	}
}

// accepts says each time the server asks for another connection, by when it has
// the one before.
type accepts struct {
	net.Listener
	asked chan struct{}
}

func (l *accepts) Accept() (net.Conn, error) {
	l.asked <- struct{}{}
	return l.Listener.Accept()
}

// A connection that never sent a request is none that is cut off.
// R-5NR9-BWXS
func TestDrainWithoutRequest(t *testing.T) {
	ln := &accepts{listen(t), make(chan struct{}, 10)}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, http.NotFoundHandler(), 100*time.Millisecond, func(context.Context) {})
	}()
	c := dial(t, ln)
	defer func() { _ = c.Close() }()
	receive(t, ln.asked)
	receive(t, ln.asked)
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatalf("error %v; want none", err)
	}
}

// What goes wrong in one request is not written to the process's log, which is
// standard error.
// R-5XIG-E2VC
func TestPanicIsNotLogged(t *testing.T) {
	var logged bytes.Buffer
	before := log.Writer()
	log.SetOutput(&logged)
	defer log.SetOutput(before)
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("one request") }), time.Hour, func(context.Context) {})
	}()
	if rest, _ := io.ReadAll(ask(t, dial(t, ln), "/")); strings.Contains(string(rest), "200") {
		t.Fatalf("answer %q", rest)
	}
	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	if logged.Len() != 0 {
		t.Fatalf("logged %q", logged.String())
	}
}
