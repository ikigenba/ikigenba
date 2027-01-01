package calls

import (
	"context"
	"errors"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// Who or what cancelled a booking, as the trail tells it.
const (
	byVisitor    = "visitor"
	byOwner      = "owner"
	byCorrection = "correction"
)

// Request holds the hour r asks for, for the client at address. It waits while
// Google is asked about a change that may take or free that hour.
func (e *Engine) Request(ctx context.Context, address string, r store.Request) (store.Booking, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return store.Booking{}, err
	}
	defer done()
	if err := e.cfg.Store.Admit(ctx, address); err != nil {
		return store.Booking{}, err
	}

	e.changes.Lock()
	defer e.changes.Unlock()
	for e.moving != nil && e.moving.concerns(r) {
		e.settled.Wait()
	}
	fixed, err := e.cfg.Store.ByFix(ctx, r.Fix)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Booking{}, err
	}
	held, err := e.cfg.Store.Hold(ctx, r)
	if err != nil {
		return held, err
	}
	e.record(ctx, trail.BookingHeld, held)
	if fixed.State == store.Held && e.replaced(ctx, fixed) {
		e.recordCancelled(ctx, fixed, byCorrection)
	}
	return held, nil
}

// replaced says whether the hold just made took the place of b, which stood
// before it. Nothing else cancels while changes is held, so b is cancelled now
// exactly when it had not ended by itself first. When the store cannot be read
// the clock decides: the new hold stands, whatever becomes of its record.
func (e *Engine) replaced(ctx context.Context, b store.Booking) bool {
	now, err := e.cfg.Store.ByID(ctx, b.ID)
	if err != nil {
		return b.HoldEnds.After(e.cfg.Now())
	}
	return now.State == store.Cancelled
}

// Confirm puts the held booking with that link on the calendar, sends its visitor
// the scheduled email and then schedules it. Any other booking is returned as it
// is. A hold that stands as it begins stands until it returns, unless its hour
// starts or it is cancelled.
func (e *Engine) Confirm(ctx context.Context, link string) (store.Booking, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return store.Booking{}, err
	}
	defer done()
	b, err := e.cfg.Store.ByLink(ctx, link)
	if err != nil {
		return b, err
	}
	// The mark keeps the hold until ctx ends, so it comes before any wait, for
	// another Confirm or for Google.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	b, err = e.cfg.Store.Mark(ctx, b.ID)
	if err != nil {
		return b, err
	}
	var late <-chan time.Time
	if b.State == store.Held {
		late = e.cfg.After(ConfirmWithin)
	}
	e.occupy(b.ID)
	defer e.vacate(b.ID)
	defer cancel() // before the next has the event, which is to find the hold ended
	// Another Confirm may have taken the event and the mark away.
	b, err = e.cfg.Store.Mark(ctx, b.ID)
	if err != nil || b.State != store.Held {
		return b, err
	}

	meetURL, err := e.cfg.Google.Insert(ctx, eventOf(b))
	if e.reached(ctx, &e.calendar, err) != nil {
		return b, ErrUnavailable
	}
	placed, err := e.cfg.Store.ByID(ctx, b.ID)
	if err != nil || placed.State != store.Held {
		return placed, err // it has ended meanwhile
	}
	placed.MeetURL = meetURL
	message, err := mails.Build(e.cfg.Settings, store.MailScheduled, placed, e.cfg.Now())
	if err != nil {
		return b, err
	}
	result, err := e.send(ctx, message, late)
	e.recordMail(ctx, store.Mail{Kind: store.MailScheduled, Booking: b.ID, Attempts: 1}, string(result))
	if err != nil && !errors.Is(err, google.ErrUnavailable) {
		// An event that cannot be taken off stays for the next Confirm, or goes
		// when the hold ends.
		_ = e.takeOff(ctx, b)
		return b, ErrUnavailable
	}
	return e.schedule(ctx, b.ID, meetURL, result)
}

// schedule turns a hold into a call, records it and tells the bus, unless it has
// ended.
func (e *Engine) schedule(ctx context.Context, id, meetURL string, r store.Result) (store.Booking, error) {
	e.changes.Lock()
	defer e.changes.Unlock()
	b, err := e.cfg.Store.Schedule(ctx, id, meetURL, r)
	if err == nil && b.State == store.Scheduled {
		e.record(ctx, trail.BookingScheduled, b)
		e.tell(trail.CallScheduled, b, b.Confirmed)
	}
	return b, err
}

// eventOf is the event of a booking as the owner's calendar is to have it.
func eventOf(b store.Booking) google.Event {
	title, description := mails.Event(b)
	return google.Event{ID: b.ID, Summary: title, Description: description, Start: b.Start, End: b.End()}
}

// takeOff takes the event of a booking off the calendar and its mark away. Google
// tells a guest only while the call is still to come. The caller occupies it.
func (e *Engine) takeOff(ctx context.Context, b store.Booking) error {
	err := e.cfg.Google.Delete(ctx, b.ID, b.Start.After(e.cfg.Now()))
	if e.reached(ctx, &e.calendar, err) != nil {
		return err
	}
	return e.cfg.Store.Unmark(ctx, b.ID)
}

// CancelLink cancels the booking with that link as its visitor.
func (e *Engine) CancelLink(ctx context.Context, link string) (store.Booking, error) {
	return e.cancel(ctx, byVisitor, func(ctx context.Context) (store.Booking, error) { return e.cfg.Store.ByLink(ctx, link) })
}

// CancelCall cancels the scheduled booking with that id as the owner.
func (e *Engine) CancelCall(ctx context.Context, id string) (store.Booking, error) {
	return e.cancel(ctx, byOwner, func(ctx context.Context) (store.Booking, error) { return e.cfg.Store.ByID(ctx, id) })
}

// cancel cancels the booking find finds and records it, and tells the bus when it
// was a call. Google is not waited for: the alarm has its event removed.
func (e *Engine) cancel(ctx context.Context, by string, find func(context.Context) (store.Booking, error)) (store.Booking, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return store.Booking{}, err
	}
	defer done()
	e.changes.Lock()
	defer e.changes.Unlock()
	before, err := find(ctx)
	if err != nil {
		return before, err
	}
	b, err := e.cfg.Store.Cancel(ctx, before.ID, by == byOwner)
	if err != nil {
		return b, err
	}
	e.recordCancelled(ctx, b, by)
	if before.State == store.Scheduled {
		e.tell(trail.CallCancelled, b, b.Cancelled)
	}
	return b, nil
}

func (e *Engine) record(ctx context.Context, name string, b store.Booking) {
	e.cfg.Telemetry.Emit(ctx, name, telemetry.Attrs{"booking": b.ID, "start": when.ID(b.Start)})
}

func (e *Engine) recordCancelled(ctx context.Context, b store.Booking, by string) {
	e.cfg.Telemetry.Emit(ctx, trail.BookingCancelled, telemetry.Attrs{"booking": b.ID, "start": when.ID(b.Start), "by": by})
}
