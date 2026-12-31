package calls

import (
	"context"
	"errors"
	"slices"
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
	byCalendar   = "calendar"
	byConflict   = "conflict"
	byCorrection = "correction"
)

// Request holds the hour r asks for, for the client at address.
func (e *Engine) Request(ctx context.Context, address string, r store.Request) (store.Booking, error) {
	if !e.begin() {
		return store.Booking{}, ErrUnavailable
	}
	defer e.work.Done()
	ctx, cancel := e.outlive(ctx)
	defer cancel()

	if err := e.cfg.Store.Admit(ctx, address); err != nil {
		return store.Booking{}, err
	}
	offered, err := e.offered(ctx, r)
	if err != nil {
		return store.Booking{}, err
	}
	if !offered {
		return store.Booking{}, store.ErrTaken
	}
	// Nobody could be told of the hold.
	if e.mailRefused() {
		return store.Booking{}, ErrUnavailable
	}
	l, err := e.list(ctx, r.Start, r.Start.Add(slot), false)
	if err != nil {
		return store.Booking{}, unavailable(err)
	}
	fixed, err := e.cfg.Store.ByFix(ctx, r.Fix)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return store.Booking{}, err
	}
	// The event of a call the address has is not in the way, so that the store
	// comes to send that call's email again.
	var theirs []string
	for _, b := range l.marked {
		if b.State == store.Scheduled && store.SameAddress(b.Email, r.Email) {
			theirs = append(theirs, b.ID)
		}
	}
	switch taken, err := e.taken(ctx, r.Start, without(l.busy, theirs...), fixed); {
	case err != nil:
		return store.Booking{}, err
	case taken:
		return store.Booking{}, store.ErrTaken
	}

	held, err := e.hold(ctx, r)
	if err == nil || errors.Is(err, store.ErrHeld) || errors.Is(err, store.ErrAlready) {
		e.prompt()
	}
	return held, err
}

// taken says whether one of busy takes away the hour from start, but for the
// events of hold, while it stands, and of those it took the place of.
func (e *Engine) taken(ctx context.Context, start time.Time, busy []google.Busy, hold store.Booking) (bool, error) {
	if hold.State != store.Held || !conflicts(start, busy) {
		return conflicts(start, busy), nil
	}
	replaced, err := e.cfg.Store.Replaced(ctx, hold.ID)
	return conflicts(start, without(busy, append(replaced, hold.ID)...)), err
}

// offered says whether the hour r asks for is opened and far enough ahead, which
// the hour of the hold r corrects always is.
func (e *Engine) offered(ctx context.Context, r store.Request) (bool, error) {
	if !e.cfg.Settings.Notice().Met(r.Start, e.cfg.Now()) {
		b, err := e.cfg.Store.ByFix(ctx, r.Fix)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return false, err
		}
		if b.State != store.Held || !b.Start.Equal(r.Start) {
			return false, nil
		}
	}
	hours, err := e.cfg.Store.Hours(ctx, r.Start)
	if err != nil {
		return false, err
	}
	return len(hours) > 0 && hours[0].Start.Equal(r.Start) && hours[0].Opened, nil
}

// lockTaking takes changes for a correction or a followed move, which may end a
// hold for another booking. While a Confirm has the scheduled email of one sent
// that ends says it may be, it waits for what comes of that. What the hold has
// become is to be read afterwards.
func (e *Engine) lockTaking(ends func(hold store.Booking) bool) {
	e.changes.Lock()
	for e.sending != nil && ends(*e.sending) {
		e.emailed.Wait()
	}
}

// stopSending lets go of those that wait to end the hold. changes is held.
func (e *Engine) stopSending() {
	e.sending = nil
	e.emailed.Broadcast()
}

// hold makes the hold and records it, and the end of the one it replaced.
func (e *Engine) hold(ctx context.Context, r store.Request) (store.Booking, error) {
	e.lockTaking(func(hold store.Booking) bool { return hold.Fix == r.Fix })
	defer e.changes.Unlock()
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
	if !e.begin() {
		return store.Booking{}, ErrUnavailable
	}
	defer e.work.Done()
	ctx, cancel := e.outlive(ctx)
	defer cancel()
	// This comes before any wait, for another Confirm or for Google.
	b, err := e.keep(ctx, link)
	if err != nil || b.State != store.Held {
		return b, err
	}
	late := e.cfg.After(ConfirmWithin)
	e.calendar.Lock()
	defer e.calendar.Unlock()
	defer cancel() // before the next has the calendar, which is to find the hold ended

	b, err = e.cfg.Store.ByLink(ctx, link)
	if err != nil || b.State != store.Held {
		return b, err
	}
	l, err := e.list(ctx, b.Start, b.Start.Add(slot), false)
	if err != nil {
		return b, unavailable(err)
	}
	switch taken, err := e.taken(ctx, b.Start, l.busy, b); {
	case err != nil:
		return b, err
	case taken:
		return e.giveUp(ctx, b.ID, byConflict)
	}

	placed, err := e.place(ctx, b)
	switch {
	case errors.Is(err, google.ErrGone):
		// An earlier try put the event there and the owner deleted it since.
		return e.giveUp(ctx, b.ID, byCalendar)
	case err != nil:
		return b, unavailable(err)
	case placed.State != store.Held:
		return placed, nil // it has ended meanwhile
	}
	sent, err := e.sendScheduled(ctx, placed, late)
	if err != nil {
		e.withdraw(ctx, placed)
		return b, ErrUnavailable
	}
	scheduled, err := e.schedule(ctx, b.ID, placed.MeetURL, sent)
	if err != nil {
		return b, err
	}
	if scheduled.State == store.Scheduled {
		e.prompt()
		e.promptTelling()
	}
	return scheduled, nil
}

// keep has the store keep the hold with that link standing until ctx ends, and
// returns the booking. Mark does that, and says that there may be an event as
// well, which is not so yet: a Confirm that comes to no event must not leave the
// hour of the ended hold taken. Marks are set and taken away under changes, so
// that the one of another Confirm, which has the calendar, is left alone.
func (e *Engine) keep(ctx context.Context, link string) (store.Booking, error) {
	e.changes.Lock()
	defer e.changes.Unlock()
	b, err := e.cfg.Store.ByLink(ctx, link)
	if err != nil || b.State != store.Held {
		return b, err
	}
	marked, err := e.cfg.Store.Mark(ctx, b.ID)
	if err != nil {
		return b, err
	}
	if marked.State == store.Held && !b.Event {
		err = e.cfg.Store.Unmark(ctx, b.ID)
	}
	return marked, err
}

// place puts the event of a hold on the calendar, or back when the scheduler took
// it off itself, and returns the hold with its Meet link, or as it is when it has
// ended. One that is returned held is sending, which schedule and withdraw end.
func (e *Engine) place(ctx context.Context, b store.Booking) (store.Booking, error) {
	restore, err := e.cfg.Store.Withdrawn(ctx, b.ID)
	if err != nil {
		return b, err
	}
	// The mark comes before the event, so that whatever happens in between
	// the pass knows there may be one to remove.
	e.changes.Lock()
	marked, err := e.cfg.Store.Mark(ctx, b.ID)
	e.changes.Unlock()
	if err != nil || marked.State != store.Held {
		return marked, err
	}
	title, description := mails.Event(b)
	meetURL, placing := e.cfg.Google.Insert(ctx, google.Event{
		ID:          b.ID,
		Summary:     title,
		Description: description,
		Start:       b.Start,
		End:         b.Start.Add(slot),
	}, restore)
	if e.reached(ctx, placing) != nil && !errors.Is(placing, google.ErrNoLink) {
		return marked, placing
	}
	// It stands now, with a link or without: when it is gone the next time, that
	// was the owner.
	e.changes.Lock()
	defer e.changes.Unlock()
	placed, err := e.cfg.Store.SetWithdrawn(ctx, b.ID, false)
	if err != nil {
		return marked, err
	}
	placed.MeetURL = meetURL
	if placing == nil && placed.State == store.Held {
		e.sending = &placed
	}
	return placed, placing
}

// sendScheduled sends the visitor of a hold being confirmed the scheduled email
// and says whether Gmail took it. When that is not known, or late delivers
// first, it was not. Its error is a refusal, of the email or the scheduler.
func (e *Engine) sendScheduled(ctx context.Context, b store.Booking, late <-chan time.Time) (sent bool, err error) {
	raw, err := mails.Build(e.cfg.Settings, store.MailScheduled, b, e.cfg.Now())
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	select {
	case <-late:
		cancel() // before Gmail is asked, so that it surely takes nothing
	default:
	}
	go func() {
		select {
		case <-late:
			cancel()
		case <-ctx.Done():
		}
	}()
	refusing, err := e.send(ctx, raw, "")
	if !refusing {
		result := mailSent
		if err != nil {
			result = mailFailed
		}
		e.recordMail(ctx, store.Mail{Kind: store.MailScheduled, Booking: b.ID}, result, 1)
	}
	if errors.Is(err, google.ErrUnavailable) {
		return false, nil
	}
	return err == nil, err
}

// withdraw takes the event of a hold that could not be confirmed off the calendar
// again. That is recorded first, so that no failure in between leaves an event
// that seems deleted by the owner. One that cannot be taken off stays for the
// next Confirm, or goes when the hold ends.
func (e *Engine) withdraw(ctx context.Context, b store.Booking) {
	e.changes.Lock()
	e.stopSending()
	e.changes.Unlock()
	if _, err := e.cfg.Store.SetWithdrawn(ctx, b.ID, true); err != nil {
		return
	}
	if err := e.takeOff(ctx, b); err != nil && !errors.Is(err, store.ErrUnreachable) {
		_, _ = e.cfg.Store.SetWithdrawn(ctx, b.ID, false)
	}
}

// schedule turns a hold that Confirm found into a call, with the Meet link its
// event has of its own, and records it, unless it has ended. sent says whether
// Gmail took its scheduled email. Only Confirm schedules, one at a time.
func (e *Engine) schedule(ctx context.Context, id, meetURL string, sent bool) (store.Booking, error) {
	e.changes.Lock()
	defer e.changes.Unlock()
	e.stopSending()
	b, err := e.cfg.Store.Schedule(ctx, id, meetURL, sent)
	if err == nil && b.State == store.Scheduled {
		e.record(ctx, trail.BookingScheduled, b)
	}
	return b, err
}

// giveUp ends a hold whose hour the calendar has taken, by a conflict or by the
// owner deleting its event, and records it, unless it has ended by itself. Only
// Confirm gives up, one at a time.
func (e *Engine) giveUp(ctx context.Context, id, by string) (store.Booking, error) {
	e.changes.Lock()
	defer e.changes.Unlock()
	b, err := e.cfg.Store.MarkTaken(ctx, id)
	if err == nil && b.Taken {
		e.recordCancelled(ctx, b, by)
		e.prompt()
	}
	return b, err
}

// CancelLink cancels the booking with that link as its visitor.
func (e *Engine) CancelLink(ctx context.Context, link string) (store.Booking, error) {
	if !e.begin() {
		return store.Booking{}, ErrUnavailable
	}
	defer e.work.Done()
	ctx, cancel := e.outlive(ctx)
	defer cancel()

	b, err := e.cfg.Store.ByLink(ctx, link)
	if err != nil {
		return b, err
	}
	b, err = e.cancel(ctx, b.ID, byVisitor)
	if err == nil {
		e.prompt()
	}
	return b, err
}

// CancelCall cancels the scheduled booking with that id as the owner.
func (e *Engine) CancelCall(ctx context.Context, id string) (store.Booking, error) {
	if !e.begin() {
		return store.Booking{}, ErrUnavailable
	}
	defer e.work.Done()
	ctx, cancel := e.outlive(ctx)
	defer cancel()

	b, err := e.cancel(ctx, id, byOwner)
	if err == nil {
		e.prompt()
	}
	return b, err
}

// cancel cancels a booking in the store and records it, and has campaigns told
// when it was a call. Nothing else schedules or cancels while changes is held,
// so what the booking is before is what it is cancelled as.
func (e *Engine) cancel(ctx context.Context, id, by string) (store.Booking, error) {
	e.changes.Lock()
	defer e.changes.Unlock()
	before, err := e.cfg.Store.ByID(ctx, id)
	if err != nil {
		return before, err
	}
	b, err := e.cfg.Store.Cancel(ctx, id, by == byOwner || by == byCalendar)
	if err == nil {
		e.recordCancelled(ctx, b, by)
		if before.State == store.Scheduled {
			e.promptTelling()
		}
	}
	return b, err
}

func (e *Engine) record(ctx context.Context, name string, b store.Booking) {
	e.cfg.Telemetry.Emit(ctx, name, telemetry.Attrs{"booking": b.ID, "start": when.ID(b.Start)})
}

func (e *Engine) recordCancelled(ctx context.Context, b store.Booking, by string) {
	e.cfg.Telemetry.Emit(ctx, trail.BookingCancelled, telemetry.Attrs{"booking": b.ID, "start": when.ID(b.Start), "by": by})
}

// without returns the busy times but the events with those ids.
func without(busy []google.Busy, ids ...string) []google.Busy {
	var rest []google.Busy
	for _, b := range busy {
		if !slices.Contains(ids, b.ID) {
			rest = append(rest, b)
		}
	}
	return rest
}
