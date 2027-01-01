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

// Serve answers requests with h until ctx is done or ln fails, closing a connection
// whose request's headers take longer than header. It then calls stop and lets the
// requests in progress finish, both within drain.
func Serve(ctx context.Context, ln net.Listener, h http.Handler, header, drain time.Duration, stop func(ctx context.Context)) error {
	// The connections with a request that is being answered, which one is until
	// the last of its answer is written.
	var mu sync.Mutex
	answering := make(map[net.Conn]struct{})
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
				mu.Lock()
				defer mu.Unlock()
				delete(answering, c)
			}
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, _ := r.Context().Value(connection{}).(net.Conn)
			mu.Lock()
			answering[c] = struct{}{}
			mu.Unlock()
			h.ServeHTTP(w, r)
		}),
	}
	var failure error
	over := make(chan struct{})
	go func() {
		defer close(over)
		if err := srv.Serve(ln); ctx.Err() == nil {
			failure = err
		}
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
		mu.Lock()
		unfinished = len(answering)
		mu.Unlock()
		_ = srv.Close()
	}
	if failure != nil {
		return failure
	}
	if unfinished > 0 {
		return &DrainError{Unfinished: unfinished}
	}
	return nil
}
