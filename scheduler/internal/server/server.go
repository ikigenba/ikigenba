// Package server serves the inherited listener and bounds graceful shutdown.
package server

import (
	"context"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// DrainError reports handlers that did not finish before the drain deadline.
type DrainError struct {
	Unfinished int
}

func (e *DrainError) Error() string {
	if e.Unfinished == 1 {
		return "stopped with 1 request unfinished"
	}
	return "stopped with " + strconv.Itoa(e.Unfinished) + " requests unfinished"
}

// Serve handles requests until cancellation or a listener failure, then lets
// those in progress finish within drain and calls stop. Requests keep their
// context during the grace period and are cancelled at its end.
func Serve(ctx context.Context, ln net.Listener, h http.Handler, drain time.Duration, stop func(ctx context.Context)) error {
	requests, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	work := &progress{conns: make(map[net.Conn]phase), changed: make(chan struct{}, 1)}
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		// Without this net/http answers "OPTIONS *" itself.
		DisableGeneralOptionsHandler: true,
		// The process writes nothing of its own to standard error while serving.
		ErrorLog:    log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return requests },
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
		ConnState: work.state,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, _ := r.Context().Value(connKey{}).(net.Conn)
			if !work.begin(c) {
				panic(http.ErrAbortHandler)
			}
			defer work.end(c)
			h.ServeHTTP(w, r)
		}),
	}

	served := make(chan struct{})
	watched := &watchedListener{Listener: ln, ctx: ctx}
	go func() {
		defer close(served)
		_ = srv.Serve(watched)
	}()
	select {
	case <-served:
	case <-ctx.Done():
	}

	deadline, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	// Given a context already done, Shutdown stops accepting, closes the idle
	// connections and returns. What it would wait for next includes connections
	// that have sent nothing, so the calls in progress are waited for here.
	now, cancelNow := context.WithCancel(deadline)
	cancelNow()
	_ = srv.Shutdown(now)
	work.await(deadline, work.called)
	unfinished := work.close()
	if unfinished != 0 {
		cancelRequests()
		_ = srv.Close()
	}
	stop(deadline)
	// The last answers may still be on their way out.
	work.await(deadline, work.answered)
	_ = srv.Close()

	if err := watched.failure(); err != nil {
		return err
	}
	if unfinished != 0 {
		return &DrainError{Unfinished: unfinished}
	}
	return nil
}

type connKey struct{}

// phase is how far a connection is with the request it carries.
type phase int

const (
	received phase = iota // read, its call not yet begun
	calling
	returned // its answer may still be being written
)

// progress follows the calls of the handler and the connections with a request
// on them. One goroutine at a time awaits it.
type progress struct {
	mu      sync.Mutex
	calls   int
	conns   map[net.Conn]phase
	closed  bool
	changed chan struct{}
}

func (p *progress) signal() {
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

func (p *progress) state(c net.Conn, s http.ConnState) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch s {
	case http.StateActive:
		p.conns[c] = received
	case http.StateIdle, http.StateClosed, http.StateHijacked:
		delete(p.conns, c)
	}
	p.signal()
}

// begin counts a call, and is false once no more may start.
func (p *progress) begin(c net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	p.calls++
	p.conns[c] = calling
	return true
}

func (p *progress) end(c net.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls--
	if _, ok := p.conns[c]; ok {
		p.conns[c] = returned
	}
	p.signal()
}

// close lets no more calls begin and returns how many are in progress.
func (p *progress) close() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return p.calls
}

// called reports whether every request received has had its call.
func (p *progress) called() bool {
	for _, at := range p.conns {
		if at == received {
			return false
		}
	}
	return p.calls == 0
}

// answered reports whether no connection has a request on it.
func (p *progress) answered() bool { return len(p.conns) == 0 }

// await returns once done holds, or ctx is done.
func (p *progress) await(ctx context.Context, done func() bool) {
	for {
		p.mu.Lock()
		ok := done()
		p.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-p.changed:
		case <-ctx.Done():
			return
		}
	}
}

// watchedListener keeps the error that ended accepting before ctx was done, so
// that neither a cancellation nor the end of the drain can hide it.
type watchedListener struct {
	net.Listener
	ctx    context.Context
	mu     sync.Mutex
	failed error
}

func (l *watchedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil && !temporary(err) {
		// ctx is read under the lock: whoever calls failure once ctx is done
		// then sees every error that came before.
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.ctx.Err() == nil {
			l.failed = err
		}
	}
	return c, err
}

func (l *watchedListener) failure() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.failed
}

// temporary reports whether net/http goes on accepting after err. Like it,
// this looks at err alone and at nothing err wraps.
func temporary(err any) bool {
	e, ok := err.(interface {
		Timeout() bool
		Temporary() bool
	})
	return ok && e.Temporary()
}
