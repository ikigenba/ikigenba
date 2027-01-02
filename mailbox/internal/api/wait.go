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
	// Listen is first because an open wait is contact, which a refused one is not,
	// and Await is before the first reading so that no message falls between.
	if err := s.cfg.Store.Listen(r.Context(), session, int64(confirm)); err != nil {
		refuse(w, err)
		return
	}
	open := s.await(session)
	defer func() { open.release() }()
	messages, err := s.cfg.Store.Unconfirmed(r.Context(), session, 0)
	if err == nil && len(messages) == 0 && hold > 0 {
		messages, err = s.hold(r.Context(), session, hold, open)
	}
	switch {
	case errors.Is(err, errBusy):
		http.Error(w, Busy, http.StatusServiceUnavailable)
	case err != nil:
		refuse(w, err)
	default:
		s.handOver(w, r, session, messages, open.changed)
	}
}

// opened is a call of Store.Await that is to be released.
type opened struct {
	changed <-chan struct{}
	release func()
}

func (s *Server) await(session store.Session) *opened {
	changed, release := s.cfg.Store.Await(session)
	return &opened{changed, release}
}

// hold waits for a message and returns the first ones, or none when the hold is
// over, the server stops or the client is gone. It leaves in open the call of
// Await that came before the last reading.
func (s *Server) hold(ctx context.Context, session store.Session, d time.Duration, open *opened) ([]store.Message, error) {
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
	for ended := false; ; {
		select {
		case <-open.changed:
		case <-over:
			ended = true // The timer delivers only once.
		case <-s.stopped:
		case <-ctx.Done():
		}
		// A message that came first is handed over, whatever else has happened.
		select {
		case <-open.changed:
		default:
			return nil, nil
		}
		// Another wait may have confirmed the message already, and then this one
		// goes on, unless its hold is over. The next call of Await comes before the
		// release, so that the wait counts as open all the while.
		next := s.await(session)
		open.release()
		*open = *next
		messages, err := s.cfg.Store.Unconfirmed(ctx, session, 0)
		if err != nil || len(messages) > 0 || ended {
			return messages, err
		}
	}
}

// handOver writes the messages and every further one, a batch at a time. When the
// next batch cannot be read or the session has ended it leaves the JSON open, so
// that no client takes the answer for a whole one. The channel changed is of a
// call of Await before the first reading.
func (s *Server) handOver(w http.ResponseWriter, r *http.Request, session store.Session, messages []store.Message, changed <-chan struct{}) {
	w.Header().Set("Content-Type", "application/json")
	before := `{"messages":[`
	for {
		for _, m := range messages {
			message, err := json.Marshal(letter(m))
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
		last := messages[len(messages)-1].Number
		var err error
		messages, err = s.cfg.Store.Unconfirmed(r.Context(), session, last)
		if err != nil {
			return
		}
		select {
		case <-changed:
			// A message came or the session ended, and may be registered again. If the
			// last message is gone it ended. Another wait may have confirmed it instead,
			// and then the answer breaks off needlessly and the client waits again.
			still, err := s.cfg.Store.Unconfirmed(r.Context(), session, last-1)
			if err != nil || len(still) == 0 || still[0].Number != last {
				return
			}
		default:
		}
	}
	if before != "," {
		_, _ = w.Write([]byte(before))
	}
	_, _ = w.Write([]byte("]}"))
}

// signal is the member that an exit signal has and no other message.
type signal struct {
	Address string `json:"address"`
	Session string `json:"session,omitempty"`
}

// letter is a message as it is handed over.
func letter(m store.Message) any {
	return struct {
		Number int64   `json:"number"`
		From   string  `json:"from"`
		Sent   string  `json:"sent"`
		Text   string  `json:"text"`
		Exit   *signal `json:"exit,omitempty"`
	}{m.Number, m.From, stamp(m.Sent), m.Text, (*signal)(m.Exit)}
}
