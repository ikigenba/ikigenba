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
	"os"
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

// R-3OHX-0FTX
func TestSurface(t *testing.T) {
	api := struct {
		serve func(ctx context.Context, ln net.Listener, h http.Handler, header, drain time.Duration, stop func(ctx context.Context)) error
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
			done <- server.Serve(ctx, ln, holding(entered, release), deadline, time.Hour, func(ctx context.Context) {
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
			}), deadline, drain, func(ctx context.Context) { stops <- ctx })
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
			rest, err := io.ReadAll(c)
			if len(rest) != 0 {
				t.Fatalf("a request that was cut off got %q", rest)
			}
			if errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("the connection of a request that was cut off is open")
			}
		}
		if len(stops) != 0 {
			t.Fatal("stop was called again")
		}
	}
}

// headless sends a request's line and then one header after another until the
// server closes the connection, which has to be once header has passed since began.
func headless(t *testing.T, c net.Conn, path string, began time.Time, header time.Duration) {
	t.Helper()
	_, err := fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: example.test\r\n", path)
	for err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		if time.Since(began) > 5*header/2 {
			t.Fatalf("the connection of %s is open after %v", path, time.Since(began))
		}
		if _, err = io.WriteString(c, "X-More: x\r\n"); err != nil {
			break
		}
		if err = c.SetReadDeadline(time.Now().Add(header / 20)); err == nil {
			_, err = c.Read(make([]byte, 1))
		}
	}
	if spent := time.Since(began); spent < header {
		t.Errorf("the connection of %s was closed after %v", path, spent)
	}
}

// Each connection that is closed shows that header has passed, first while a body
// is being sent and then while it is being answered.
// R-N0BQ-SWQB
func TestHeader(t *testing.T) {
	const header = time.Second
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reached, read, release := make(chan string, 10), make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reached <- r.URL.Path
			if r.URL.Path == "/long" {
				body, err := io.ReadAll(r.Body)
				close(read)
				<-release
				_, _ = fmt.Fprint(w, string(body), err, r.Context().Err())
			}
		}), header, time.Hour, func(context.Context) {})
	}()
	long := dial(t, ln)
	defer func() { _ = long.Close() }()
	if _, err := io.WriteString(long, "POST /long HTTP/1.1\r\nHost: example.test\r\nContent-Length: 4\r\n\r\nbo"); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, reached); got != "/long" {
		t.Fatalf("a request for %s", got)
	}

	began := time.Now()
	fresh := dial(t, ln)
	defer func() { _ = fresh.Close() }()
	headless(t, fresh, "/fresh", began, header)
	if _, err := io.WriteString(long, "dy"); err != nil {
		t.Fatal(err)
	}
	receive(t, read)

	kept := ask(t, dial(t, ln), "/first")
	answer(t, kept)
	headless(t, kept, "/second", time.Now(), header)
	close(release)
	if got, want := answer(t, long), fmt.Sprint("body", nil, nil); got != want {
		t.Errorf("the long request was answered %q; want %q", got, want)
	}

	cancel()
	if err := receive(t, done); err != nil {
		t.Fatal(err)
	}
	close(reached)
	for path := range reached {
		if path != "/first" {
			t.Errorf("%s reached the handler", path)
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
		done <- server.Serve(ctx, ln, holding(entered, release), deadline, 100*time.Millisecond, func(context.Context) {})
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
		}), deadline, time.Second, func(context.Context) {})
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

// obliging is a connection that does something before it closes.
type obliging struct {
	net.Conn
	first func()
}

func (c *obliging) Close() error {
	c.first()
	return c.Conn.Close()
}

// A request that is counted is cut off: its handler, done once the drain has passed
// but before the connection is closed, gets no answer out.
// R-5NR9-BWXS
func TestDrainCutsOffWhatItCounts(t *testing.T) {
	ln := &pipes{make(chan net.Conn), make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, release := make(chan string, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, holding(entered, release), deadline, 100*time.Millisecond, func(context.Context) {})
	}()
	client, served := net.Pipe()
	// The server closes the connection for the stop, and again when the request ends.
	closes, settled := make(chan struct{}, 2), make(chan struct{}, 2)
	closes <- struct{}{}
	ln.conns <- &obliging{served, func() {
		select {
		case <-closes:
			close(release)
			receive(t, settled)
		default:
			settled <- struct{}{}
		}
	}}
	ask(t, client, "/late")
	receive(t, entered)
	got := make(chan string, 1)
	go func() {
		rest, _ := io.ReadAll(client)
		got <- string(rest)
	}()
	cancel()
	err := receive(t, done)
	var cut *server.DrainError
	if !errors.As(err, &cut) || cut.Unfinished != 1 {
		t.Fatalf("error %v; want 1 unfinished", err)
	}
	if rest := receive(t, got); rest != "" {
		t.Fatalf("a request that was cut off got %q", rest)
	}
}

// A request is cut off also when its handler, told so by its context, ends without
// another write.
// R-5NR9-BWXS
func TestDrainCountsHandlersThatGiveUp(t *testing.T) {
	const requests = 20
	part := func(w http.ResponseWriter) {
		_, _ = io.WriteString(w, "part")
		_ = http.NewResponseController(w).Flush()
	}
	for name, h := range map[string]http.HandlerFunc{
		"aborts after a part": func(w http.ResponseWriter, r *http.Request) {
			part(w)
			<-r.Context().Done()
			panic(http.ErrAbortHandler)
		},
		"aborts with nothing sent": func(_ http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			panic(http.ErrAbortHandler)
		},
		"returns short of its length": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "10")
			part(w)
			<-r.Context().Done()
		},
	} {
		ln := listen(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered := make(chan struct{}, requests)
		done := make(chan error, 1)
		go func() {
			done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				entered <- struct{}{}
				h(w, r)
			}), deadline, 50*time.Millisecond, func(context.Context) {})
		}()
		for range requests {
			ask(t, dial(t, ln), "/")
			receive(t, entered)
		}
		cancel()
		err := receive(t, done)
		var cut *server.DrainError
		if !errors.As(err, &cut) || cut.Unfinished != requests {
			t.Errorf("a handler that %s: error %v; want %d unfinished", name, err, requests)
		}
	}
}

// A connection its handler took over is the handler's own, and not cut off.
// R-5NR9-BWXS
func TestDrainLeavesOutTakenOver(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered, release := make(chan string, 1), make(chan struct{})
	defer close(release)
	taken := make(chan net.Conn, 1)
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/held" {
				holding(entered, release).ServeHTTP(w, r)
				return
			}
			c, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
			}
			taken <- c
		}), deadline, 50*time.Millisecond, func(context.Context) {})
	}()
	ask(t, dial(t, ln), "/taken")
	own := receive(t, taken)
	defer func() { _ = own.Close() }()
	ask(t, dial(t, ln), "/held")
	receive(t, entered)
	cancel()
	err := receive(t, done)
	var cut *server.DrainError
	if !errors.As(err, &cut) || cut.Unfinished != 1 {
		t.Fatalf("error %v; want 1 unfinished", err)
	}
}

// post sends a request's line and headers, and as much of its body as given.
func post(t *testing.T, c net.Conn, length int, body string) {
	t.Helper()
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(deadline)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(c, "POST / HTTP/1.1\r\nHost: example.test\r\nContent-Length: %d\r\n\r\n%s", length, body); err != nil {
		t.Fatal(err)
	}
}

// An answer that is out is not cut off, though the server keeps the connection a
// while because the client has not sent the whole body. A small body it waits for
// after the answer when the connection is then to be closed, be it for the handler
// or for the stop.
// R-5NR9-BWXS
func TestDrainLeavesOutUnsentBody(t *testing.T) {
	for _, tc := range []struct {
		name             string
		length           int
		closes, stopping bool
	}{
		{"large", 1000000, false, false},
		{"small, closed by the handler", 10, true, false},
		{"small, answered in the drain", 10, false, true},
	} {
		ln := &pipes{make(chan net.Conn), make(chan struct{})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered, release := make(chan string, 1), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.closes {
					w.Header().Set("Connection", "close")
				}
				holding(entered, release).ServeHTTP(w, r)
			}), deadline, 400*time.Millisecond, func(context.Context) {})
		}()
		client, served := net.Pipe()
		ln.conns <- served
		post(t, client, tc.length, "")
		receive(t, entered)
		if tc.stopping {
			cancel()
			receive(t, ln.closed)
		}
		close(release)
		if got := answer(t, client); got != "the answer" {
			t.Fatalf("%s: answer %q", tc.name, got)
		}
		cancel()
		if err := receive(t, done); err != nil {
			t.Errorf("%s: error %v; want none", tc.name, err)
		}
	}
}

// A request whose handler is done is cut off while none or not all of its answer is
// out: the server waits for the rest of the body first, or the client, which sent
// it, takes no answer.
// R-5NR9-BWXS
func TestDrainCountsAnswersNotOut(t *testing.T) {
	const requests = 20
	for _, body := range []string{"", "whole body"} {
		ln := &pipes{make(chan net.Conn), make(chan struct{})}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered, release := make(chan string, requests), make(chan struct{})
		close(release)
		done := make(chan error, 1)
		go func() {
			done <- server.Serve(ctx, ln, holding(entered, release), deadline, 100*time.Millisecond, func(context.Context) {})
		}()
		for range requests {
			client, served := net.Pipe()
			ln.conns <- served
			post(t, client, len("whole body"), body)
			receive(t, entered)
		}
		cancel()
		err := receive(t, done)
		var cut *server.DrainError
		if !errors.As(err, &cut) || cut.Unfinished != requests {
			t.Errorf("body %q: error %v; want %d unfinished", body, err, requests)
		}
	}
}

// A handler that reads the body after a part of its answer is not done.
// R-5NR9-BWXS
func TestDrainCountsHandlerStillReading(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	entered := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Connection", "close")
			_, _ = io.WriteString(w, "part")
			_ = http.NewResponseController(w).Flush()
			entered <- struct{}{}
			_, _ = io.Copy(w, r.Body)
		}), deadline, 100*time.Millisecond, func(context.Context) {})
	}()
	post(t, dial(t, ln), 10, "")
	receive(t, entered)
	cancel()
	err := receive(t, done)
	var cut *server.DrainError
	if !errors.As(err, &cut) || cut.Unfinished != 1 {
		t.Fatalf("error %v; want 1 unfinished", err)
	}
}

// broken is a listener that fails at once, with something done before it fails and
// something when it is closed after.
type broken struct {
	net.Listener
	before, after func()
}

var errBroken = errors.New("the listener broke")

func (l *broken) Accept() (net.Conn, error) { l.before(); return nil, errBroken }
func (l *broken) Close() error              { l.after(); return nil }

// Whichever of the two came first decides, though both are there in one stop.
// R-5NR9-BWXS
func TestListenerFailsAsContextEnds(t *testing.T) {
	nothing := func() {}
	for first, want := range map[bool]error{false: errBroken, true: nil} {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ln := &broken{nil, nothing, cancel}
		if first {
			ln.before, ln.after = cancel, nothing
		}
		err := server.Serve(ctx, ln, http.NotFoundHandler(), deadline, time.Hour, func(context.Context) {})
		if !errors.Is(err, want) {
			t.Errorf("context done first %v: error %v; want %v", first, err, want)
		}
		if ctx.Err() == nil {
			t.Error("the context was not done")
		}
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
		done <- server.Serve(ctx, ln, http.NotFoundHandler(), deadline, 100*time.Millisecond, func(context.Context) {})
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
		done <- server.Serve(ctx, ln, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("one request") }), deadline, time.Hour, func(context.Context) {})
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
