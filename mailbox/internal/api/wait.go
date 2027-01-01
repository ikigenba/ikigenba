package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/ikigenba/ikigenba/mailbox/internal/store"
)

// errBusy refuses a wait that would be held beyond the limit.
var errBusy = errors.New("too many waits held")

func (s *Server) wait(w http.ResponseWriter, r *http.Request, b *body) {
	// A hold is counted in seconds up to the longest, so that none overflows.
	longest := int(s.cfg.Hold / time.Second)
	session, confirm, seconds := b.session(r), b.count("confirm", 0), b.count("hold", longest+1)
	if b.bad {
		http.Error(w, BadRequest, http.StatusBadRequest)
		return
	}
	hold := s.cfg.Hold
	if seconds <= longest {
		hold = time.Duration(seconds) * time.Second
	}
	// Listen is first because an open watch is contact, which a refused wait is
	// not, and Watch is before the first reading so that no message falls between.
	address, err := s.cfg.Store.Listen(r.Context(), session, int64(confirm))
	if err != nil {
		refuse(w, err)
		return
	}
	changed, release := s.cfg.Store.Watch(session)
	defer release()
	messages, err := s.cfg.Store.Unconfirmed(r.Context(), session, address, 0)
	if err == nil && len(messages) == 0 && hold > 0 {
		messages, err = s.hold(r.Context(), session, address, hold, changed)
	}
	switch {
	case errors.Is(err, errBusy):
		http.Error(w, Busy, http.StatusServiceUnavailable)
	case err != nil:
		refuse(w, err)
	default:
		s.handOver(w, r, session, address, messages)
	}
}

// hold waits for a message and returns the first ones, or none when the hold is
// over, the server stops or the client is gone. The caller has its own watch,
// whose channel is changed, open all the while.
func (s *Server) hold(ctx context.Context, session store.Session, address string, d time.Duration, changed <-chan struct{}) ([]store.Message, error) {
	select {
	case <-s.stopped:
		return nil, nil
	default:
	}
	select {
	case s.held <- struct{}{}:
		defer func() { <-s.held }()
	default:
		return nil, errBusy
	}
	over := s.cfg.After(d)
	release := func() {}
	defer func() { release() }()
	for ended := false; ; {
		select {
		case <-changed:
		case <-over:
			ended = true // The timer delivers only once.
		case <-s.stopped:
		case <-ctx.Done():
		}
		// A message that came first is handed over, whatever else has happened.
		select {
		case <-changed:
		default:
			return nil, nil
		}
		// Another wait may have confirmed the message already, and then this one
		// goes on, unless its hold is over.
		release()
		changed, release = s.cfg.Store.Watch(session)
		messages, err := s.cfg.Store.Unconfirmed(ctx, session, address, 0)
		if err != nil || len(messages) > 0 || ended {
			return messages, err
		}
	}
}

// handOver writes the messages and every further one, a batch at a time. When the
// next batch cannot be read it leaves the JSON open, so that no client takes the
// answer for a whole one.
func (s *Server) handOver(w http.ResponseWriter, r *http.Request, session store.Session, address string, messages []store.Message) {
	w.Header().Set("Content-Type", "application/json")
	before := `{"messages":[`
	for {
		for _, m := range messages {
			message, err := json.Marshal(struct {
				Number int64  `json:"number"`
				From   string `json:"from"`
				Sent   string `json:"sent"`
				Text   string `json:"text"`
			}{m.Number, m.From, stamp(m.Sent), m.Text})
			if err != nil {
				return
			}
			if _, err := w.Write(append([]byte(before), message...)); err != nil {
				return
			}
			before = ","
		}
		if len(messages) < store.BatchSize {
			break
		}
		var err error
		messages, err = s.cfg.Store.Unconfirmed(r.Context(), session, address, messages[len(messages)-1].Number)
		if err != nil {
			return
		}
	}
	if before != "," {
		_, _ = w.Write([]byte(before))
	}
	_, _ = w.Write([]byte("]}"))
}
