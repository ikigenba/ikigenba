// Package api answers mailbox's HTTP interface: register, end, list, send and
// wait.
package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// The longest text of a message and the longest body of a request, in bytes.
const (
	MaxText = 65536
	MaxBody = 512 << 10
)

// The refusals, each one line for a person to read.
const (
	BadRequest = "The request is malformed: a member or parameter is missing or not what this call takes."
	NotAllowed = "This call does not answer that method."
	TooLarge   = "The text or the request is too long."
	NoName     = "This session holds no name. Register one first."
	Taken      = "This session's name was taken over by another registration."
	NoAddress  = "Nobody has registered that address."
	Ambiguous  = "Several addresses have that name. Send to one of these:"
	BadConfirm = "The number to confirm is not that of a message to this session's address."
	Busy       = "Too many waits are open. Please try again in a minute."
)

// Config supplies the records, the timer and the longest time of a hold, and how
// many waits are held at once.
type Config struct {
	Store    *store.Store
	After    func(d time.Duration) <-chan time.Time
	Hold     time.Duration
	MaxWaits int
}

// Server answers the five calls.
type Server struct {
	cfg     Config
	held    chan struct{} // one element for each held wait
	stopped chan struct{}
	stop    func()
}

// New builds a server over the store.
func New(cfg Config) *Server {
	stopped := make(chan struct{})
	return &Server{
		cfg:     cfg,
		held:    make(chan struct{}, cfg.MaxWaits),
		stopped: stopped,
		stop:    sync.OnceFunc(func() { close(stopped) }),
	}
}

// Stop lets every held wait go, and no later one is held.
func (s *Server) Stop() { s.stop() }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/register":
		post(w, r, s.register)
	case "/api/end":
		post(w, r, s.end)
	case "/api/send":
		post(w, r, s.send)
	case "/api/wait":
		post(w, r, s.wait)
	case "/api/list":
		if allowed(w, r, http.MethodGet) {
			s.list(w, r)
		}
	default:
		http.NotFound(w, r)
	}
}

func allowed(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	http.Error(w, NotAllowed, http.StatusMethodNotAllowed)
	return false
}

// user is the id of the signed-in user, whom identity.Require put in the context.
func user(r *http.Request) string {
	caller, _ := identity.FromContext(r.Context())
	return caller.UserID
}

// answer writes the value as the whole body of a 200.
func answer(w http.ResponseWriter, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		panic(err) // The answers are strings and numbers, which always encode.
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// refuse answers with what an error of the store means.
func refuse(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrTaken):
		http.Error(w, Taken, http.StatusConflict)
	case errors.Is(err, store.ErrNoName):
		http.Error(w, NoName, http.StatusGone)
	case errors.Is(err, store.ErrNoAddress):
		http.Error(w, NoAddress, http.StatusNotFound)
	case errors.Is(err, store.ErrConfirm):
		http.Error(w, BadConfirm, http.StatusBadRequest)
	default:
		http.Error(w, store.Unreachable, http.StatusServiceUnavailable)
	}
}

// stamp spells a time as every answer does.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }
