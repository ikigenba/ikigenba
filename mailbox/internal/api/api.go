// Package api answers mailbox's HTTP interface: register, end, list, send,
// watch and wait.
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
	NoSession  = "This session is not live: it has ended or was never registered."
	Taken      = "This session was replaced by another session or process."
	Held       = "Another session holds that name:"
	NeedsName  = "This session needs a name, because its id cannot be used as an address."
	Reserved   = "That name or session id belongs to the service itself."
	NoAddress  = "No live session has that address."
	Ambiguous  = "Several live sessions have that address. Use one of these:"
	BadConfirm = "The number to confirm is not that of a message to this session."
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

// Server answers the six calls.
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
	case "/api/watch":
		post(w, r, s.watch)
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

// encode is the JSON of a part of an answer.
func encode(value any) []byte {
	body, err := json.Marshal(value)
	if err != nil {
		panic(err) // The answers are strings and numbers, which always encode.
	}
	return body
}

// answer writes the value as the whole body of a 200.
func answer(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(encode(value))
}

// refuse answers with what an error of the store means.
func refuse(w http.ResponseWriter, err error) {
	var holder *store.HeldError
	switch {
	case errors.As(err, &holder):
		http.Error(w, Held+"\n"+string(encode(struct {
			Session string `json:"session"`
			Process string `json:"process"`
		}{holder.Session, holder.Process})), http.StatusConflict)
	case errors.Is(err, store.ErrTaken):
		http.Error(w, Taken, http.StatusConflict)
	case errors.Is(err, store.ErrNoSession):
		http.Error(w, NoSession, http.StatusGone)
	case errors.Is(err, store.ErrNeedsName):
		http.Error(w, NeedsName, http.StatusUnprocessableEntity)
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
