package calls

import (
	"context"
	"slices"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// Hour is an hour that is opened or taken, or that only the owner's calendar
// fills, and Busy whether something other than its own call does.
type Hour struct {
	Start        time.Time
	State        string
	Opened, Busy bool
	Booking      *store.Booking
}

// Hours returns the hours not before from that are opened or taken, but for those
// gone by without a call.
func (e *Engine) Hours(ctx context.Context, from time.Time) ([]Hour, error) {
	stored, err := e.cfg.Store.Hours(ctx, from)
	if err != nil {
		return nil, err
	}
	now := e.cfg.Now()
	hours := make([]Hour, 0, len(stored))
	for _, s := range stored {
		h := Hour{Start: s.Start, Opened: s.Opened, Booking: s.Booking}
		switch {
		case s.Booking != nil && s.Booking.State == store.Scheduled:
			h.State = Scheduled
		case !s.Start.After(now):
			continue
		case s.Booking != nil:
			h.State = Held
		case !e.cfg.Settings.Notice().Met(s.Start, now):
			h.State = Soon
		default:
			h.State = Open
		}
		hours = append(hours, h)
	}
	return hours, nil
}

// Look returns what Hours does with what is on the owner's calendar beside it,
// and how the last contact with Google went. When the calendar cannot be read the
// hours are the scheduler's own record alone.
func (e *Engine) Look(ctx context.Context, from time.Time) ([]Hour, Google, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return nil, Google{}, err
	}
	defer done()
	now := e.cfg.Now()
	// The calendar comes first, so that a call confirmed meanwhile is known by
	// its hour when its event was listed.
	busy, unread := e.cfg.Google.Busy(ctx, now, lastDay(now, e.zone), e.zone)
	hours, err := e.Hours(ctx, from)
	if err != nil {
		return nil, Google{}, err
	}
	if e.reached(ctx, &e.calendar, unread) != nil {
		return hours, e.google(), nil
	}
	known := make(map[int64]bool, len(hours))
	for i := range hours {
		h := &hours[i]
		known[h.Start.Unix()] = true
		own := ""
		if h.Booking != nil {
			own = h.Booking.ID
		}
		h.Busy = inTheWay(busy, h.Start, h.Start.Add(time.Hour), own)
	}
	s := e.cfg.Settings
	grid := when.Grid{Open: s.OpenHour, Close: s.CloseHour, First: s.FirstDay, Last: s.LastDay, Zone: e.zone}
	for _, day := range grid.Days(now) {
		for n := grid.Open; n < grid.Close; n++ {
			start, ok := grid.Hour(day, n)
			if !ok || known[start.Unix()] || start.Before(from) || !inTheWay(busy, start, start.Add(time.Hour), "") || !grid.CanOpen(start, now) {
				continue
			}
			hours = append(hours, Hour{Start: start.UTC(), State: Empty, Busy: true})
		}
	}
	slices.SortFunc(hours, func(a, b Hour) int { return a.Start.Compare(b.Start) })
	return hours, e.google(), nil
}

// OpenTimes opens the hours that start then and that nothing takes. It returns
// how many it opened, and those something is in the way of.
func (e *Engine) OpenTimes(ctx context.Context, starts []time.Time) (opened int, refused []time.Time, err error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return 0, nil, err
	}
	defer done()
	starts = slices.Clone(starts)
	slices.SortFunc(starts, time.Time.Compare)
	starts = slices.CompactFunc(starts, time.Time.Equal)
	if len(starts) == 0 {
		return 0, nil, nil
	}
	hours, err := e.cfg.Store.Hours(ctx, starts[0])
	if err != nil {
		return 0, nil, err
	}
	known := make(map[int64]store.Hour, len(hours))
	for _, h := range hours {
		known[h.Start.Unix()] = h
	}
	starts = slices.DeleteFunc(starts, func(t time.Time) bool { return known[t.Unix()].Opened })
	if len(starts) == 0 {
		return 0, nil, nil
	}
	busy, err := e.cfg.Google.Busy(ctx, starts[0], starts[len(starts)-1].Add(time.Hour), e.zone)
	if e.reached(ctx, &e.calendar, err) != nil {
		return 0, nil, ErrUnread
	}
	var free []time.Time
	for _, t := range starts {
		if known[t.Unix()].Booking != nil || inTheWay(busy, t, t.Add(time.Hour), "") {
			refused = append(refused, t)
		} else {
			free = append(free, t)
		}
	}
	opened, err = e.cfg.Store.Open(ctx, free)
	if err != nil {
		return 0, nil, err
	}
	e.recordTimes(ctx, "opened", opened)
	return opened, refused, nil
}

// CloseTimes closes the hours that start then and returns how many were open.
func (e *Engine) CloseTimes(ctx context.Context, starts []time.Time) (int, error) {
	ctx, done, err := e.enter(ctx)
	if err != nil {
		return 0, err
	}
	defer done()
	closed, err := e.cfg.Store.Close(ctx, starts)
	if err != nil {
		return 0, err
	}
	e.recordTimes(ctx, "closed", closed)
	return closed, nil
}

func (e *Engine) recordTimes(ctx context.Context, how string, hours int) {
	if hours > 0 {
		e.cfg.Telemetry.Emit(ctx, trail.TimesChanged, telemetry.Attrs{"change": how, "hours": int64(hours)})
	}
}
