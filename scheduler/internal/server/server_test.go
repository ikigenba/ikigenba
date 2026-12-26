package server_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/server"
)

// R-GFYX-UM9B
func TestExportedShapes(t *testing.T) {
	func(func(context.Context, net.Listener, http.Handler, time.Duration, func(context.Context)) error) {}(server.Serve)
	for _, n := range []int{0, 1, 2, 17} {
		e := server.DrainError(struct{ Unfinished int }{n})
		var err error = &e
		want := "stopped with " + strconv.Itoa(n) + " requests unfinished"
		if n == 1 {
			want = "stopped with 1 request unfinished"
		}
		if err.Error() != want {
			t.Fatalf("error of %d = %q, want %q", n, err.Error(), want)
		}
	}
}

type observedListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *observedListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

func listen(t *testing.T) *observedListener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &observedListener{Listener: ln, closed: make(chan struct{})}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func send(t *testing.T, ln net.Listener, method, path string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(c, "%s %s HTTP/1.1\r\nHost: test.invalid\r\nConnection: close\r\n\r\n", method, path); err != nil {
		t.Fatal(err)
	}
	return c
}

func answer(t *testing.T, c net.Conn, body string) {
	t.Helper()
	r, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != http.StatusAccepted || string(b) != body || r.Header.Get("X-Served") != "fixture" {
		t.Fatalf("answer = %d %q %v, want body %q", r.StatusCode, b, r.Header, body)
	}
}

func wait[T any](t *testing.T, c <-chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("what the test waits for did not happen")
		var zero T
		return zero
	}
}

func reply(w http.ResponseWriter, body string) {
	w.Header().Set("X-Served", "fixture")
	w.WriteHeader(http.StatusAccepted)
	_, _ = io.WriteString(w, body)
}

// R-CWX0-3BBL
func TestServeAnswersEveryRequestAndDrains(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan context.Context, 2)
	release := make(chan struct{})
	seen := make(chan string, 4)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/held" {
			started <- r.Context()
			<-release
		}
		seen <- r.Method + " " + r.URL.Path
		reply(w, "served")
	})
	var stops atomic.Int32
	stopping := make(chan context.Context, 2)
	finishStop := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		result <- server.Serve(ctx, ln, h, 8*time.Second, func(c context.Context) {
			stops.Add(1)
			stopping <- c
			<-finishStop
		})
	}()
	for _, r := range [][2]string{{"GET", "/one"}, {"POST", "//two/../three"}, {"OPTIONS", "*"}} {
		answer(t, send(t, ln, r[0], r[1]), "served")
		if got := wait(t, seen); got != r[0]+" "+r[1] {
			t.Fatalf("handler saw %q, want %q", got, r)
		}
	}
	held1 := send(t, ln, "GET", "/held")
	context1 := wait(t, started)
	held2 := send(t, ln, "GET", "/held")
	context2 := wait(t, started)

	begun := time.Now()
	cancel()
	wait(t, ln.closed)
	if c, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second); err == nil {
		_ = c.Close()
		t.Fatal("still accepting once the context is done")
	}
	if context1.Err() != nil || context2.Err() != nil {
		t.Fatal("a request was cancelled inside the grace period")
	}
	select {
	case <-stopping:
		t.Fatal("stop called with requests in progress")
	case err := <-result:
		t.Fatalf("returned with requests in progress: %v", err)
	default:
	}
	close(release)
	answer(t, held1, "served")
	answer(t, held2, "served")
	stopContext := wait(t, stopping)
	if err := stopContext.Err(); err != nil {
		t.Fatalf("stop waited out the drain with every request finished: %v", err)
	}
	deadline, ok := stopContext.Deadline()
	if !ok || deadline.Before(begun.Add(8*time.Second)) || deadline.After(time.Now().Add(8*time.Second)) {
		t.Fatalf("stop's deadline = %v %v", deadline, ok)
	}
	select {
	case err := <-result:
		t.Fatalf("returned before stop did: %v", err)
	default:
	}
	close(finishStop)
	if err := wait(t, result); err != nil || stops.Load() != 1 {
		t.Fatalf("Serve = %v after %d stops", err, stops.Load())
	}
}

// R-CWX0-3BBL
func TestConnectionsWithoutARequestHoldNothingUp(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// One connection sends nothing, one only the start of a request.
	for _, sent := range []string{"", "GET / HTTP/1.1\r\nHost: test"} {
		c, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		if _, err := io.WriteString(c, sent); err != nil {
			t.Fatal(err)
		}
	}
	stopping := make(chan error, 2)
	result := make(chan error, 1)
	go func() {
		result <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reply(w, "served") }), 4*time.Second, func(c context.Context) { stopping <- c.Err() })
	}()
	// Connections are accepted in order, so both are open by this answer.
	answer(t, send(t, ln, "GET", "/"), "served")
	cancel()
	if err := wait(t, stopping); err != nil {
		t.Fatalf("stop waited out the drain with no request in progress: %v", err)
	}
	if err := wait(t, result); err != nil {
		t.Fatal(err)
	}
}

// R-CWX0-3BBL
func TestServeCountsWhatTheDrainCutOff(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan context.Context, 3)
	release, finish := make(chan struct{}), make(chan struct{})
	defer close(release)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- r.Context()
		if r.URL.Path == "/finishes" {
			<-finish
			reply(w, "finished")
			return
		}
		<-release
	})
	var stops atomic.Int32
	stopping := make(chan error, 2)
	result := make(chan error, 1)
	go func() {
		result <- server.Serve(ctx, ln, h, 300*time.Millisecond, func(c context.Context) {
			stops.Add(1)
			stopping <- c.Err()
		})
	}()
	send(t, ln, "GET", "/one")
	context1 := wait(t, started)
	send(t, ln, "GET", "/two")
	context2 := wait(t, started)
	finishes := send(t, ln, "GET", "/finishes")
	wait(t, started)
	cancel()
	close(finish)
	answer(t, finishes, "finished")
	err := wait(t, result)
	var drained *server.DrainError
	if !errors.As(err, &drained) || drained.Unfinished != 2 {
		t.Fatalf("Serve = %v, want two unfinished", err)
	}
	if context1.Err() == nil || context2.Err() == nil {
		t.Fatal("an unfinished request's context is not done")
	}
	if stopErr := wait(t, stopping); stopErr == nil || stops.Load() != 1 {
		t.Fatalf("stop's context = %v after %d stops", stopErr, stops.Load())
	}
}

// R-CWX0-3BBL
func TestStopIsBoundedByTheDrain(t *testing.T) {
	ln := listen(t)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		result <- server.Serve(ctx, ln, http.NotFoundHandler(), 100*time.Millisecond, func(c context.Context) { <-c.Done() })
	}()
	cancel()
	if err := wait(t, result); err != nil {
		t.Fatalf("Serve = %v, want nil with every request finished", err)
	}
}

type temporaryError struct{}

func (temporaryError) Error() string   { return "made-up passing failure" }
func (temporaryError) Timeout() bool   { return false }
func (temporaryError) Temporary() bool { return true }

// failingListener answers Accept with failure, once, before what it wraps.
type failingListener struct {
	net.Listener
	failure error
	failed  atomic.Bool
}

func (l *failingListener) Accept() (net.Conn, error) {
	if !l.failed.Swap(true) {
		return nil, l.failure
	}
	return l.Listener.Accept()
}

// R-CWX0-3BBL
func TestServeReturnsAListenerFailure(t *testing.T) {
	ln := &failingListener{Listener: listen(t), failure: errors.New("made-up listener failure")}
	result := make(chan error, 1)
	go func() {
		result <- server.Serve(context.Background(), ln, http.NotFoundHandler(), time.Second, func(context.Context) {})
	}()
	err := wait(t, result)
	var drained *server.DrainError
	if err == nil || !strings.Contains(err.Error(), "made-up listener failure") || errors.As(err, &drained) {
		t.Fatalf("Serve = %v", err)
	}
}

// R-CWX0-3BBL
func TestTheEndOfTheDrainDoesNotHideAFailure(t *testing.T) {
	for range 40 {
		ln := &failingListener{Listener: listen(t), failure: errors.New("made-up listener failure")}
		stops := 0
		err := server.Serve(context.Background(), ln, http.NotFoundHandler(), 5*time.Millisecond, func(c context.Context) {
			stops++
			<-c.Done()
		})
		if err == nil || !strings.Contains(err.Error(), "made-up listener failure") || stops != 1 {
			t.Fatalf("Serve = %v after %d stops", err, stops)
		}
	}
}

// brokenListener fails once broken is closed.
type brokenListener struct {
	net.Listener
	conns  chan net.Conn
	broken chan struct{}
}

func (l *brokenListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.broken:
		return nil, errors.New("made-up listener failure")
	}
}

// R-CWX0-3BBL
func TestAnUnfinishedRequestDoesNotHideAFailure(t *testing.T) {
	for range 40 {
		ln := &brokenListener{Listener: listen(t), conns: make(chan net.Conn, 1), broken: make(chan struct{})}
		started, release := make(chan struct{}), make(chan struct{})
		result := make(chan error, 1)
		go func() {
			result <- server.Serve(context.Background(), ln, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				close(started)
				<-release
			}), 5*time.Millisecond, func(context.Context) {})
		}()
		send(t, ln.Listener, "GET", "/")
		c, err := ln.Listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		ln.conns <- c
		wait(t, started)
		close(ln.broken)
		err = wait(t, result)
		close(release)
		var drained *server.DrainError
		if err == nil || errors.As(err, &drained) || !strings.Contains(err.Error(), "made-up listener failure") {
			t.Fatalf("Serve = %v", err)
		}
	}
}

// doneAfterFailure is a context that is done as soon as somebody has seen that
// it was not when the listener had failed.
type doneAfterFailure struct {
	context.Context
	cancel context.CancelFunc
	ln     *failingListener
}

func (c doneAfterFailure) Err() error {
	err := c.Context.Err()
	if c.ln.failed.Load() {
		c.cancel()
	}
	return err
}

// R-CWX0-3BBL
func TestCancellationDoesNotHideAnEarlierFailure(t *testing.T) {
	for range 50 {
		ln := &failingListener{Listener: listen(t), failure: errors.New("made-up listener failure")}
		inner, cancel := context.WithCancel(context.Background())
		stops := 0
		err := server.Serve(doneAfterFailure{inner, cancel, ln}, ln, http.NotFoundHandler(), time.Second, func(context.Context) { stops++ })
		cancel()
		if err == nil || !strings.Contains(err.Error(), "made-up listener failure") || stops != 1 {
			t.Fatalf("Serve = %v after %d stops", err, stops)
		}
	}
}

// R-CWX0-3BBL
func TestServeOutlivesATemporaryFailure(t *testing.T) {
	ln := &failingListener{Listener: listen(t), failure: temporaryError{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		result <- server.Serve(ctx, ln, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reply(w, "served") }), time.Second, func(context.Context) {})
	}()
	answer(t, send(t, ln, "GET", "/"), "served")
	cancel()
	if err := wait(t, result); err != nil {
		t.Fatal(err)
	}
}
