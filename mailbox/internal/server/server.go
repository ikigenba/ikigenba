// Package server serves a listener until it is told to stop or the listener fails.
package server

import (
	"context"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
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

// stage is how far the answer to a request has come.
type stage int

const (
	handling stage = iota
	writing
	lost
)

// answers holds the stage of each request that is being answered, which one is
// until the last of its answer is written, and of those that were cut off.
type answers struct {
	mu      sync.Mutex
	changed *sync.Cond
	stages  map[net.Conn]stage
	cutting bool
}

func (a *answers) begin(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stages[c] = handling
}

// move takes the request on c from one stage to the next, if it is at that stage.
func (a *answers) move(c net.Conn, from, to stage) {
	if at, ok := a.stages[c]; ok && at == from {
		a.stages[c] = to
		a.changed.Broadcast()
	}
}

func (a *answers) handled(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.move(c, handling, writing)
}

func (a *answers) failed(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cutting {
		a.move(c, handling, lost)
		a.move(c, writing, lost)
	}
}

func (a *answers) end(c net.Conn) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stages[c] != lost {
		delete(a.stages, c)
		a.changed.Broadcast()
	}
}

// cut closes the connections and returns how many requests that cut off. An
// answer that was being written may still have got out whole, so it waits to see.
func (a *answers) cut(closeAll func() error) int {
	a.mu.Lock()
	a.cutting = true
	a.mu.Unlock()
	_ = closeAll()
	a.mu.Lock()
	defer a.mu.Unlock()
	for slices.Contains(slices.Collect(maps.Values(a.stages)), writing) {
		a.changed.Wait()
	}
	return len(a.stages)
}

// conn tells answers when a write fails and when the last one is done.
type conn struct {
	net.Conn
	answers *answers
}

func (c *conn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if err != nil {
		c.answers.failed(c)
	}
	return n, err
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
	going := &answers{stages: make(map[net.Conn]stage)}
	going.changed = sync.NewCond(&going.mu)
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
			if state == http.StateIdle || state == http.StateClosed {
				going.end(c)
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, _ := r.Context().Value(connection{}).(net.Conn)
			going.begin(c)
			defer going.handled(c)
			h.ServeHTTP(w, r)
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
		unfinished = going.cut(srv.Close)
	}
	if from.failure != nil {
		return from.failure
	}
	if unfinished > 0 {
		return &DrainError{Unfinished: unfinished}
	}
	return nil
}
