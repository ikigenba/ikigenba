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

// Register adds the four tools to srv.
func Register(srv *mcp.Server, cfg Config) {
	h := handlers{cfg}
	mcp.AddTool(srv, mcp.Tool[NoArgs, TimesResult]{Name: "list_times", Description: DescribeListTimes, Effect: mcp.Read, Handler: owned(cfg, h.list)})
	mcp.AddTool(srv, mcp.Tool[TimesArgs, ChangeResult]{Name: "open_times", Description: DescribeOpenTimes, Effect: mcp.Additive, Handler: owned(cfg, h.open)})
	mcp.AddTool(srv, mcp.Tool[TimesArgs, ChangeResult]{Name: "close_times", Description: DescribeCloseTimes, Effect: mcp.Destructive, Handler: owned(cfg, h.closeTimes)})
	mcp.AddTool(srv, mcp.Tool[CallArgs, CancelResult]{Name: "cancel_call", Description: DescribeCancelCall, Effect: mcp.Destructive, Handler: owned(cfg, h.cancel)})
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
	case errors.Is(err, store.ErrNotFound):
		return refusal(RefusalNotFound, RefuseCall)
	case errors.Is(err, store.ErrNotCancellable):
		return refusal(RefusalInvalid, RefuseNotCancellable)
	default:
		return refusal(RefusalUnavailable, store.Unreachable)
	}
}

type handlers struct{ cfg Config }

func (h handlers) list(ctx context.Context, _ NoArgs) (TimesResult, error) {
	hours, err := h.cfg.Calls.Hours(ctx, h.cfg.Now())
	if err != nil {
		return TimesResult{}, err
	}
	tracked := h.trackings(ctx, hours)
	zone := h.cfg.Settings.Location()
	out := TimesResult{Zone: h.cfg.Settings.TimeZone, Times: make([]Time, 0, len(hours)), Google: access(h.cfg.Calls.Google())}
	for _, hour := range hours {
		at := when.At(hour.Start, zone)
		t := Time{Time: when.ID(hour.Start), Date: at.Date, Hours: at.Time, State: hour.State, Opened: hour.Opened}
		if b := hour.Booking; b != nil && (hour.State == calls.Held || hour.State == calls.Scheduled) {
			t.Call = &Person{ID: b.ID, Name: b.Name, Email: b.Email, Phone: b.Phone, Note: b.Note, Zone: b.Zone, LinkNotSent: b.NotSent, Tracking: tracked(b.Tracking)}
			if hour.State == calls.Held {
				ends := b.HoldEnds.UTC().Format(time.RFC3339)
				t.Call.HoldEnds = &ends
			}
		}
		out.Times = append(out.Times, t)
	}
	return out, nil
}

// trackings asks campaigns, once, about the codes of the calls on hours, and
// returns what gives the tracking answer of each.
func (h handlers) trackings(ctx context.Context, hours []calls.Hour) func(code string) *Tracking {
	var codes []string
	for _, hour := range hours {
		if hour.Booking != nil {
			codes = append(codes, hour.Booking.Tracking)
		}
	}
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

func access(g calls.Google) Google {
	out := Google{State: g.State}
	if d := g.Denied; d != nil {
		out.Refusal = &Refusal{Operation: d.Operation, Status: d.Status, Error: d.Code, Description: d.Description}
	}
	return out
}

func (h handlers) open(ctx context.Context, a TimesArgs) (ChangeResult, error) {
	return h.change(ctx, a, h.cfg.Calls.OpenTimes)
}

func (h handlers) closeTimes(ctx context.Context, a TimesArgs) (ChangeResult, error) {
	return h.change(ctx, a, h.cfg.Calls.CloseTimes)
}

func (h handlers) change(ctx context.Context, a TimesArgs, apply func(context.Context, []time.Time) (int, error)) (ChangeResult, error) {
	starts, err := h.starts(a)
	if err != nil {
		return ChangeResult{}, err
	}
	changed, err := apply(ctx, starts)
	if err != nil {
		return ChangeResult{}, err
	}
	out := ChangeResult{Zone: h.cfg.Settings.TimeZone, Times: make([]string, 0, len(starts)), Changed: changed}
	for _, start := range starts {
		out.Times = append(out.Times, when.ID(start))
	}
	return out, nil
}

func (h handlers) cancel(ctx context.Context, a CallArgs) (CancelResult, error) {
	b, err := h.cfg.Calls.CancelCall(ctx, a.Call)
	if err != nil {
		return CancelResult{}, err
	}
	tracked := h.trackings(ctx, []calls.Hour{{Booking: &b}})
	at := when.At(b.Start, h.cfg.Settings.Location())
	return CancelResult{Call: b.ID, Time: when.ID(b.Start), Date: at.Date, Hours: at.Time, Tracking: tracked(b.Tracking)}, nil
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
