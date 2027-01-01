package tools

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// Register adds the six tools to srv.
func Register(srv *mcp.Server, cfg Config) {
	h := handlers{cfg}
	mcp.AddTool(srv, mcp.Tool[NoArgs, TimesResult]{Name: "list_times", Description: DescribeListTimes, Effect: mcp.Read, Handler: owned(cfg, h.list)})
	mcp.AddTool(srv, mcp.Tool[TimesArgs, OpenResult]{Name: "open_times", Description: DescribeOpenTimes, Effect: mcp.Additive, Handler: owned(cfg, h.open)})
	mcp.AddTool(srv, mcp.Tool[TimesArgs, ChangeResult]{Name: "close_times", Description: DescribeCloseTimes, Effect: mcp.Destructive, Handler: owned(cfg, h.closeTimes)})
	mcp.AddTool(srv, mcp.Tool[CallArgs, CancelResult]{Name: "cancel_call", Description: DescribeCancelCall, Effect: mcp.Destructive, Handler: owned(cfg, h.cancel)})
	mcp.AddTool(srv, mcp.Tool[MoveArgs, CallResult]{Name: "move_call", Description: DescribeMoveCall, Effect: mcp.Destructive, Handler: owned(cfg, h.move)})
	mcp.AddTool(srv, mcp.Tool[LengthArgs, CallResult]{Name: "set_call_length", Description: DescribeSetCallLength, Effect: mcp.Destructive, Handler: owned(cfg, h.setLength)})
}

// owned refuses every caller but the owner before next runs.
func owned[In, Out any](cfg Config, next func(context.Context, In) (Out, error)) func(context.Context, identity.Caller, In) (Out, error) {
	return func(ctx context.Context, c identity.Caller, in In) (Out, error) {
		if !cfg.Settings.IsOwner(c) {
			var none Out
			return none, refusal(RefusalNotOwner, RefuseNotOwner)
		}
		out, err := next(ctx, in)
		return out, answerError(err)
	}
}

// refused is an answer that refuses the call, a word and a text.
type refused struct{ word, text string }

func (r refused) Error() string { return r.word + ": " + r.text }

func refusal(word, text string) error { return refused{word, text} }

// answerError turns a failure of the engine's into the refusal that tells it.
func answerError(err error) error {
	var already refused
	switch {
	case err == nil:
		return nil
	case errors.As(err, &already):
		return already
	}
	for _, one := range []struct{ err, refusal error }{
		{store.ErrNotFound, refusal(RefusalNotFound, RefuseCall)},
		{store.ErrNotCancellable, refusal(RefusalInvalid, RefuseNotCancellable)},
		{store.ErrTaken, refusal(RefusalInvalid, RefuseTaken)},
		{calls.ErrBusy, refusal(RefusalInvalid, RefuseBusy)},
		{calls.ErrPast, refusal(RefusalInvalid, RefusePast)},
		{calls.ErrBegun, refusal(RefusalInvalid, RefuseBegun)},
		{calls.ErrGone, refusal(RefusalInvalid, RefuseGone)},
		{calls.ErrUnread, refusal(RefusalUnavailable, RefuseUnread)},
		{calls.ErrRefused, refusal(RefusalUnavailable, RefuseGoogle)},
		{calls.ErrUnsure, refusal(RefusalUnavailable, RefuseUnsure)},
	} {
		if errors.Is(err, one.err) {
			return one.refusal
		}
	}
	return refusal(RefusalUnavailable, store.Unreachable)
}

type handlers struct{ cfg Config }

func (h handlers) list(ctx context.Context, _ NoArgs) (TimesResult, error) {
	hours, google, err := h.cfg.Calls.Look(ctx, h.cfg.Now())
	if err != nil {
		return TimesResult{}, err
	}
	var codes []string
	for _, hour := range hours {
		if hour.Booking != nil {
			codes = append(codes, hour.Booking.Tracking)
		}
	}
	tracked := h.trackings(ctx, codes...)
	out := TimesResult{Zone: h.cfg.Settings.TimeZone, Times: make([]Time, 0, len(hours)), Calendar: contact(google.Calendar), Gmail: contact(google.Gmail)}
	for _, hour := range hours {
		at := when.At(hour.Start, hour.Start.Add(time.Hour), h.cfg.Settings.Location())
		t := Time{Time: when.ID(hour.Start), Date: at.Date, Hours: at.Time, State: hour.State, Opened: hour.Opened, Busy: hour.Busy}
		if b := hour.Booking; b != nil {
			p := h.person(*b, tracked)
			t.Call = &p
		}
		out.Times = append(out.Times, t)
	}
	return out, nil
}

// person gives a booking's details, its time in the owner's zone.
func (h handlers) person(b store.Booking, tracked func(code string) *Tracking) Person {
	at := when.At(b.Start, b.End(), h.cfg.Settings.Location())
	p := Person{
		ID: b.ID, Name: b.Name, Email: b.Email, Phone: b.Phone, Note: b.Note, Zone: b.Zone,
		Time: when.ID(b.Start), Date: at.Date, Hours: at.Time, Minutes: b.Minutes,
		LinkNotSent: b.NotSent, Tracking: tracked(b.Tracking),
	}
	if b.State == store.Held {
		ends := b.HoldEnds.UTC().Format(time.RFC3339)
		p.HoldEnds = &ends
	}
	return p
}

// trackings asks campaigns, once, about codes, and returns what gives the tracking
// answer of each.
func (h handlers) trackings(ctx context.Context, codes ...string) func(code string) *Tracking {
	found, err := h.cfg.Calls.Trackings(ctx, codes)
	return func(code string) *Tracking {
		if code == "" {
			return nil
		}
		t, known := found[code]
		switch {
		case err != nil:
			return &Tracking{State: TrackingUnavailable, Code: code}
		case !known:
			return &Tracking{State: TrackingUnknown, Code: code}
		}
		return &Tracking{State: TrackingKnown, Code: code, ID: &t.ID, Candidate: given(t.Candidate), Label: given(t.Label)}
	}
}

// given is nil for a text there is none of.
func given(text string) *string {
	if text == "" {
		return nil
	}
	return &text
}

func contact(c calls.Contact) Contact {
	out := Contact{State: c.State}
	if d := c.Denied; d != nil {
		out.Refusal = &Refusal{Operation: d.Operation, Status: d.Status, Error: d.Code, Description: d.Description}
	}
	return out
}

func (h handlers) open(ctx context.Context, a TimesArgs) (OpenResult, error) {
	starts, err := h.starts(a)
	if err != nil {
		return OpenResult{}, err
	}
	opened, refused, err := h.cfg.Calls.OpenTimes(ctx, starts)
	if err != nil {
		return OpenResult{}, err
	}
	return OpenResult{Zone: h.cfg.Settings.TimeZone, Times: ids(starts), Changed: opened, Refused: ids(refused)}, nil
}

func (h handlers) closeTimes(ctx context.Context, a TimesArgs) (ChangeResult, error) {
	starts, err := h.starts(a)
	if err != nil {
		return ChangeResult{}, err
	}
	closed, err := h.cfg.Calls.CloseTimes(ctx, starts)
	if err != nil {
		return ChangeResult{}, err
	}
	return ChangeResult{Zone: h.cfg.Settings.TimeZone, Times: ids(starts), Changed: closed}, nil
}

func ids(starts []time.Time) []string {
	out := make([]string, 0, len(starts))
	for _, start := range starts {
		out = append(out, when.ID(start))
	}
	return out
}

func (h handlers) cancel(ctx context.Context, a CallArgs) (CancelResult, error) {
	b, err := h.cfg.Calls.CancelCall(ctx, a.Call)
	if err != nil {
		return CancelResult{}, err
	}
	p := h.person(b, h.trackings(ctx, b.Tracking))
	return CancelResult{Call: p.ID, Time: p.Time, Date: p.Date, Hours: p.Hours, Tracking: p.Tracking}, nil
}

func (h handlers) move(ctx context.Context, a MoveArgs) (CallResult, error) {
	start, ok := when.Parse(a.Time)
	if !ok {
		return CallResult{}, refusal(RefusalInvalid, RefusePast)
	}
	b, err := h.cfg.Calls.Move(ctx, a.Call, start)
	return h.changed(ctx, b, err)
}

func (h handlers) setLength(ctx context.Context, a LengthArgs) (CallResult, error) {
	if a.Minutes < calls.LengthStep || a.Minutes > calls.MaxLength || a.Minutes%calls.LengthStep != 0 {
		return CallResult{}, refusal(RefusalInvalid, RefuseLength)
	}
	b, err := h.cfg.Calls.SetLength(ctx, a.Call, a.Minutes)
	return h.changed(ctx, b, err)
}

// changed answers a call that the engine changed.
func (h handlers) changed(ctx context.Context, b store.Booking, err error) (CallResult, error) {
	if err != nil {
		return CallResult{}, err
	}
	return CallResult{Zone: h.cfg.Settings.TimeZone, Call: h.person(b, h.trackings(ctx, b.Tracking))}, nil
}

// starts returns the hours a names that can be opened now, in order, or the
// refusal of what it names.
func (h handlers) starts(a TimesArgs) ([]time.Time, error) {
	s := h.cfg.Settings
	now := h.cfg.Now()
	year, month, day := now.In(s.Location()).Date()
	today := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	from, fromErr := time.Parse(time.DateOnly, a.From)
	to, toErr := time.Parse(time.DateOnly, a.To)
	if fromErr != nil || toErr != nil || to.Before(from) || from.Before(today) || to.After(today.AddDate(0, 0, when.AheadDays)) {
		return nil, refusal(RefusalInvalid, RefuseDates)
	}
	if len(a.Days) == 0 {
		return nil, refusal(RefusalInvalid, RefuseDays)
	}
	if a.StartHour < s.OpenHour || a.StartHour >= a.EndHour || a.EndHour > s.CloseHour {
		return nil, refusal(RefusalInvalid, RefuseHours)
	}
	chosen := make(map[string]bool, len(a.Days))
	for _, d := range a.Days {
		chosen[string(d)] = true
	}
	grid := when.Grid{Open: s.OpenHour, Close: s.CloseHour, First: s.FirstDay, Last: s.LastDay, Zone: s.Location()}
	var starts []time.Time
	for _, d := range grid.Days(now) {
		// Dates of one form compare as text.
		date := d.Format(time.DateOnly)
		if date < a.From || date > a.To || !chosen[strings.ToLower(d.Weekday().String())] {
			continue
		}
		for hour := a.StartHour; hour < a.EndHour; hour++ {
			if start, ok := grid.Hour(d, hour); ok && grid.CanOpen(start, now) {
				starts = append(starts, start)
			}
		}
	}
	return starts, nil
}
