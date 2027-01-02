// Package server serves a listener until it is told to stop or the listener fails.
package server

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// DrainError says how many requests were cut off by a stop.
type DrainError struct {
	Unfinished int
}

func (e *DrainError) Error() string {
	return fmt.Sprintf("the stop cut off %d unfinished request(s)", e.Unfinished)
}

// connection is the key of a request's connection in its context.
type connection struct{}

// answers holds the connections with a request that is being answered, which one
// is until the last of its answer is written.
type answers struct {
	mu    sync.Mutex
	going map[net.Conn]*progress
	over  bool
}

// progress is whether a request's handler has returned and whether any of the
// answer was written.
type progress struct {
	returned, wrote bool
}

func (a *answers) begin(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.going[c] = &progress{}
}

func (a *answers) returned(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.going[c]; p != nil {
		p.returned = true
	}
}

func (a *answers) end(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.going, c)
}

// cut returns how many requests are being answered, and lets none of them write
// any more, so that what it counts is cut off.
func (a *answers) cut() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.over = true
	return len(a.going)
}

// writing says whether the request on c may write.
func (a *answers) writing(c net.Conn) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	p := a.going[c]
	if p == nil {
		return true
	}
	p.wrote = true
	return !a.over
}

// readingBody ends the answer if it is out. Once the handler has returned, net/http
// reads what is left of the body either before it writes any of the answer or after
// it has written all of it.
func (a *answers) readingBody(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if p := a.going[c]; p != nil && p.returned && p.wrote {
		delete(a.going, c)
	}
}

// conn is a connection whose request can be cut off.
type conn struct {
	net.Conn
	answers *answers
}

// Read reads a body when it asks for more than one byte. net/http asks for one to
// see whether the client is gone, and may do so while the answer is being written.
func (c *conn) Read(p []byte) (int, error) {
	if len(p) > 1 {
		c.answers.readingBody(c)
	}
	return c.Conn.Read(p)
}

func (c *conn) Write(p []byte) (int, error) {
	if !c.answers.writing(c) {
		return 0, net.ErrClosed
	}
	return c.Conn.Write(p)
}

// CloseWrite is what net/http calls after an answer when it keeps the connection
// a while longer for a client that is still sending.
func (c *conn) CloseWrite() error {
	c.answers.end(c)
	if w, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return w.CloseWrite()
	}
	return nil
}

// listener keeps the error it failed with, if that was before the stop.
type listener struct {
	net.Listener
	answers *answers
	stopped func() error
	failure error
}

func (l *listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		l.failure = nil
		if l.stopped() == nil {
			l.failure = err
		}
		return nil, err
	}
	return &conn{Conn: c, answers: l.answers}, nil
}

// Serve answers requests with h until ctx is done or ln fails, closing a connection
// whose request's headers take longer than header. It then calls stop and lets the
// requests in progress finish, both within drain.
func Serve(ctx context.Context, ln net.Listener, h http.Handler, header, drain time.Duration, stop func(ctx context.Context)) error {
	going := &answers{going: make(map[net.Conn]*progress)}
	from := &listener{Listener: ln, answers: going, stopped: ctx.Err}
	srv := &http.Server{
		ReadHeaderTimeout: header,
		// Without this net/http answers "OPTIONS *" itself.
		DisableGeneralOptionsHandler: true,
		ErrorLog:                     log.New(io.Discard, "", 0),
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connection{}, c)
		},
		ConnState: func(c net.Conn, state http.ConnState) {
			if state != http.StateNew && state != http.StateActive {
				going.end(c)
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, _ := r.Context().Value(connection{}).(net.Conn)
			going.begin(c)
			h.ServeHTTP(w, r)
			going.returned(c)
		}),
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		_ = srv.Serve(from)
	}()
	select {
	case <-ctx.Done():
	case <-over:
	}

	allowance, cancel := context.WithTimeout(context.Background(), drain)
	defer cancel()
	stop(allowance)
	err := srv.Shutdown(allowance)
	<-over
	unfinished := 0
	if err != nil {
		unfinished = going.cut()
		_ = srv.Close()
	}
	if from.failure != nil {
		return from.failure
	}
	if unfinished > 0 {
		return &DrainError{Unfinished: unfinished}
	}
	return nil
}
