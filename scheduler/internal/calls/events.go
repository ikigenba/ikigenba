package calls

import (
	"context"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// tell puts an event on the bus about the call b, as it stands after a change made
// at that moment. The caller holds changes, so that the bus has the events in the
// order of the changes. The event does not say who made the change: a visitor is
// nobody the suite knows, and the others are treated alike.
func (e *Engine) tell(name string, b store.Booking, at time.Time) {
	if e.cfg.Events == nil {
		return
	}
	confirmed := b.Confirmed
	if confirmed.IsZero() {
		// An earlier release stored no time of it. It was before its hold ended.
		if confirmed = b.HoldEnds; at.Before(confirmed) {
			confirmed = at
		}
	}
	cancelled := ""
	if !b.Cancelled.IsZero() {
		cancelled = spell(b.Cancelled)
	}
	e.cfg.Events.Emit(context.Background(), name, events.Attrs{
		"call": b.ID, "code": b.Tracking, "start": spell(b.Start), "confirmed": spell(confirmed), "cancelled": cancelled,
	})
}

func spell(t time.Time) string { return t.UTC().Format(time.RFC3339) }
