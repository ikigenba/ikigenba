package calls

import (
	"context"

	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
)

// Trackings returns what campaigns says those of codes stand for that it knows.
func (e *Engine) Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error) {
	return e.cfg.Campaigns.Find(ctx, codes)
}

// tellCampaigns tells campaigns what it is owed, now and each time a call is
// scheduled, moved or cancelled, until ctx is done or Stop is called.
func (e *Engine) tellCampaigns(ctx context.Context) {
	for {
		e.tellOwed(e.life)
		select {
		case <-ctx.Done():
			return
		case <-e.halt:
			return
		case <-e.untold:
		}
	}
}

// tellOwed tells campaigns of each call it is still to be told of. One it gives
// no answer about is left for the next run, and keeps no other waiting. What a
// stop breaks off is told again after the next start.
func (e *Engine) tellOwed(ctx context.Context) {
	for last := ""; !e.halted(); {
		t, untold, err := e.cfg.Store.NextTelling(ctx, last)
		if err != nil {
			e.failed(ctx, stepTracking, err)
			return
		}
		if !untold || e.halted() {
			return
		}
		last = t.Booking
		known, err := e.cfg.Campaigns.Tell(e.talk, t)
		if err != nil {
			continue
		}
		if err := e.cfg.Store.Told(ctx, t, known); err != nil {
			e.failed(ctx, stepTracking, err)
			return
		}
	}
}
