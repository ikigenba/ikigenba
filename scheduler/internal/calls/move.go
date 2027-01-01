package calls

import (
	"context"
	"errors"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// move is a change to a call that Google is being asked about: the call as it is
// and as it would be.
type move struct{ from, to store.Booking }

// concerns says whether the answer to r depends on what becomes of the change:
// r asks for an hour the call has or would have, or comes from its visitor, whose
// email tells the call's time.
func (m *move) concerns(r store.Request) bool {
	end := r.Start.Add(time.Hour)
	return overlap(r.Start, end, m.from.Start, m.from.End()) || overlap(r.Start, end, m.to.Start, m.to.End()) ||
		store.SameAddress(r.Email, m.from.Email)
}

// Move gives a call to come another start, or puts its event back at the one it
// has.
func (e *Engine) Move(ctx context.Context, id string, start time.Time) (store.Booking, error) {
	return e.change(ctx, id, func(b store.Booking) (to store.Booking, from, until time.Time, err error) {
		local := start.In(e.zone)
		whole, ok := when.Grid{Zone: e.zone}.Hour(local, local.Hour())
		if !start.After(e.cfg.Now()) || !ok || !whole.Equal(start) {
			return b, from, until, ErrPast
		}
		b.Start = start
		return b, b.Start, b.End(), nil
	})
}

// SetLength gives a call to come another length, in minutes.
func (e *Engine) SetLength(ctx context.Context, id string, minutes int) (store.Booking, error) {
	return e.change(ctx, id, func(b store.Booking) (to store.Booking, from, until time.Time, err error) {
		end := b.End()
		b.Minutes = minutes
		return b, end, b.End(), nil
	})
}

// change makes a call what to returns for it, unless something is in the way. to
// says also from when until when the owner's calendar has to be free, which is
// read only when that is some time. The calendar is changed first, and the records
// and the bus follow once it has taken the change.
func (e *Engine) change(ctx context.Context, id string, to func(store.Booking) (store.Booking, time.Time, time.Time, error)) (store.Booking, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return store.Booking{}, err
	}
	defer done()

	e.changes.Lock()
	defer e.changes.Unlock()
	for e.at[id] || e.moving != nil {
		e.settled.Wait()
	}
	b, err := e.cfg.Store.ByID(ctx, id)
	switch {
	case err != nil:
		return b, err
	case b.State != store.Scheduled:
		return b, ErrGone
	case !b.Start.After(e.cfg.Now()):
		return b, ErrBegun
	}
	changed, from, until, err := to(b)
	if err != nil {
		return b, err
	}
	if err := e.cfg.Store.Free(ctx, changed); err != nil {
		return b, err
	}

	// From here on nobody gets an hour the call may have.
	e.at[id], e.moving = true, &move{from: b, to: changed}
	e.changes.Unlock()
	err = e.changeEvent(ctx, changed, from, until)
	e.changes.Lock()
	defer func() {
		delete(e.at, id)
		e.moving = nil
		e.settled.Broadcast()
	}()
	if err != nil {
		return b, err
	}
	after, err := e.cfg.Store.Change(ctx, id, changed.Start, changed.Minutes)
	switch {
	case err != nil:
		return b, err
	case after.State != store.Scheduled:
		return after, ErrGone // cancelled meanwhile, and its event goes again
	case !after.Start.Equal(b.Start):
		e.tell(trail.CallMoved, after, e.cfg.Now())
	}
	return after, nil
}

// changeEvent has the event of b stand as b says, once the calendar was seen to
// be free between two moments.
func (e *Engine) changeEvent(ctx context.Context, b store.Booking, from, until time.Time) error {
	if from.Before(until) {
		busy, err := e.cfg.Google.Busy(ctx, from, until, e.zone)
		if e.reached(ctx, &e.calendar, err) != nil {
			return ErrUnread
		}
		if inTheWay(busy, from, until, b.ID) {
			return ErrBusy
		}
	}
	err := e.cfg.Google.Put(ctx, eventOf(b))
	switch {
	case e.reached(ctx, &e.calendar, err) == nil:
		return nil
	case errors.Is(err, google.ErrUnavailable):
		return ErrUnsure
	}
	return ErrRefused
}
