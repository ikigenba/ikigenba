package calls

import (
	"context"
	"errors"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// outcome is whether an attempt at a starting email sent it.
type outcome struct {
	attempt store.Starting
	sent    bool
}

// sendStarting is a starting run: it tries each starting email that is due once,
// the earliest call's first. What the store could not be told by an earlier run
// comes before them, or an email that was sent would be sent again.
func (e *Engine) sendStarting() {
	e.starting.Lock()
	defer e.starting.Unlock()
	ctx := e.life
	if e.halted() || !e.tellOwed(ctx) {
		return
	}
	due := map[string]bool{}
	for after := (time.Time{}); !e.halted(); {
		s, found, err := e.cfg.Store.TakeStarting(ctx, after)
		if err != nil {
			e.failed(ctx, stepStarting, err)
			return
		}
		if !found {
			e.stillDue(due)
			return
		}
		after = s.Booking.Start
		due[s.Booking.ID] = true
		if !e.tryStarting(ctx, s) {
			return
		}
	}
}

// tryStarting sends one starting email and tells the store what became of it,
// unless nobody knows, which the store takes it for until it is told. It says
// whether the store could be told.
func (e *Engine) tryStarting(ctx context.Context, s store.Starting) bool {
	raw, err := mails.Build(e.cfg.Settings, store.MailStarting, s.Booking, e.cfg.Now())
	if err == nil {
		_, err = e.send(ctx, raw, s.Booking.ID)
	}
	m := store.Mail{Kind: store.MailStarting, Booking: s.Booking.ID}
	switch {
	case errors.Is(err, google.ErrMaybeSent):
		e.recordMail(ctx, m, mailUnknown, s.Attempts)
		return true
	case err != nil:
		e.recordMail(ctx, m, mailFailed, s.Attempts)
	default:
		e.recordMail(ctx, m, mailSent, s.Attempts)
	}
	e.owed = outcome{attempt: s, sent: err == nil}
	return e.tellOwed(ctx)
}

// tellOwedFirst is tellOwed for the errands, so that no email goes out that a
// starting email has made needless. They do not wait for a run under way, which
// has told what was owed before it sends anything.
func (e *Engine) tellOwedFirst(ctx context.Context) bool {
	if !e.starting.TryLock() {
		return true
	}
	defer e.starting.Unlock()
	return e.tellOwed(ctx)
}

// tellOwed tells the store what became of the last starting email, if it is
// still to be told, and says whether nothing is left to tell. starting is held.
func (e *Engine) tellOwed(ctx context.Context) bool {
	if e.owed == (outcome{}) {
		return true
	}
	if err := e.cfg.Store.StartingDone(ctx, e.owed.attempt, e.owed.sent); err != nil {
		e.failed(ctx, stepStarting, err)
		return false
	}
	e.owed = outcome{}
	return true
}
