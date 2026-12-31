package calls

import (
	"context"
	"errors"
	"maps"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// Google is how the scheduler's access to Google stands. Denied is what Google
// refused it with, nil unless State is GoogleRefusing.
type Google struct {
	State  string
	Denied *google.DeniedError
}

// Google says how the scheduler's access to Google stands.
func (e *Engine) Google() Google {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.access()
}

// Ready says whether visitors can be shown open hours.
func (e *Engine) Ready() bool { return e.Google().State == GoogleWorking }

// access is Google's answer. mu is held.
func (e *Engine) access() Google {
	var denied *google.DeniedError
	switch {
	case errors.As(e.fault, &denied):
		return Google{State: GoogleRefusing, Denied: denied}
	case e.refusal != nil:
		return Google{State: GoogleRefusing, Denied: e.refusal}
	case e.fault != nil:
		return Google{State: GoogleUnavailable}
	case e.read.IsZero():
		return Google{State: GoogleUnknown}
	case e.cfg.Now().Sub(e.read) >= Fresh:
		return Google{State: GoogleUnavailable}
	}
	return Google{State: GoogleWorking}
}

// tell records the state when it is not the one last told; that Google works
// is no news before anything else was told. mu is held over it and the change
// it follows, so that the trail tells the changes in the order they happened;
// Emit only queues.
func (e *Engine) tell(ctx context.Context) {
	now := e.access()
	if now.State == GoogleUnknown || now.State == e.told || e.told == "" && now.State == GoogleWorking {
		return
	}
	e.told = now.State
	attrs := telemetry.Attrs{"state": now.State}
	if now.Denied != nil {
		attrs["operation"], attrs["status"] = now.Denied.Operation, int64(now.Denied.Status)
	}
	e.cfg.Telemetry.Emit(ctx, trail.AccountChanged, attrs)
}

// noteCalendar keeps how a calendar contact ended. One that failed because the
// engine abandoned it tells nothing of Google. mu is held.
func (e *Engine) noteCalendar(ctx context.Context, err error) {
	if err != nil && ctx.Err() != nil {
		return
	}
	e.fault = err
	e.tell(ctx)
}

// reached keeps how a calendar contact other than Busy ended and returns err.
// Google refusing what was asked, making no link for an event or having none
// any more says nothing against the calendar.
func (e *Engine) reached(ctx context.Context, err error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if errors.Is(err, google.ErrRefused) || errors.Is(err, google.ErrNoLink) || errors.Is(err, google.ErrGone) {
		e.noteCalendar(ctx, nil)
	} else {
		e.noteCalendar(ctx, err)
	}
	return err
}

// send sends one email. It says whether Gmail refuses the scheduler, and then
// the email was not at fault and is to wait. No answer ends no refusal. A
// starting email names its booking, and any other none.
func (e *Engine) send(ctx context.Context, raw []byte, starting string) (refusing bool, err error) {
	err = e.cfg.Google.Send(ctx, raw)
	e.mu.Lock()
	defer e.mu.Unlock()
	var denied *google.DeniedError
	switch {
	case errors.As(err, &denied):
		if ctx.Err() != nil {
			return true, err // abandoned, which tells nothing of Google
		}
		e.refusal = denied
		if starting != "" {
			e.refused[starting] = true
		}
	case err == nil || errors.Is(err, google.ErrRefused):
		e.refusal = nil
	}
	e.tell(ctx)
	return e.refusal != nil, err
}

// noMail ends a refusal of Gmail's when no email is due that would find its end,
// a starting email left refused being one.
func (e *Engine) noMail(ctx context.Context) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.refused) == 0 {
		e.refusal = nil
	}
	e.tell(ctx)
}

// stillDue keeps as left refused only the starting emails a run found due.
func (e *Engine) stillDue(due map[string]bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	maps.DeleteFunc(e.refused, func(id string, _ bool) bool { return !due[id] })
}

// mailRefused says whether Gmail refuses the scheduler.
func (e *Engine) mailRefused() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.refusal != nil
}

// list is what the calendar held between two moments.
type list struct {
	marked []store.Booking      // those Google may have had an event for
	events map[string]time.Time // when each it listed starts, by id
	busy   []google.Busy        // but those of holds that stand
}

// list asks the calendar for its busy times. The marked bookings are read
// before it is asked: an event of one marked later is not known as ours, and
// one missing from the list was missing while its booking was marked. With
// keep, which is the pass's, the answer is what Hours judges by from then on,
// in one step with the contact that brought it.
func (e *Engine) list(ctx context.Context, from, to time.Time, keep bool) (list, error) {
	marked, err := e.cfg.Store.Marked(ctx)
	if err != nil {
		return list{}, err
	}
	holds := map[string]bool{}
	for _, b := range marked {
		holds[b.ID] = b.State == store.Held
	}
	if keep {
		e.mu.Lock()
		e.removed = nil
		e.mu.Unlock()
	}

	all, err := e.cfg.Google.Busy(ctx, from, to, e.zone)
	e.mu.Lock()
	defer e.mu.Unlock()
	if err != nil {
		e.noteCalendar(ctx, err)
		return list{}, err
	}
	l := list{marked: marked, events: make(map[string]time.Time, len(all))}
	for _, b := range all {
		l.events[b.ID] = b.Start
		if !holds[b.ID] {
			l.busy = append(l.busy, b)
		}
	}
	if keep {
		// What was taken off meanwhile may still have been listed.
		e.busy, e.read = without(l.busy, e.removed...), e.cfg.Now()
	}
	e.noteCalendar(ctx, nil)
	return l, nil
}

// offCalendar has the event with that id, which is gone, block nothing any more.
func (e *Engine) offCalendar(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.busy, e.removed = without(e.busy, id), append(e.removed, id)
}

// unavailable is what a call returns when list failed: the store's error when
// it was the store that did, and ErrUnavailable otherwise.
func unavailable(err error) error {
	if errors.Is(err, store.ErrUnreachable) {
		return err
	}
	return ErrUnavailable
}
