package links

import (
	"context"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

type sink struct {
	inner events.Sink
	st    *store.Store
}

// Sink delivers through inner and marks each opened event inner took as told,
// so that only the lost ones are sent again.
func Sink(inner events.Sink, st *store.Store) events.Sink {
	return sink{inner: inner, st: st}
}

func (s sink) Deliver(ctx context.Context, e events.Event) error {
	if err := s.inner.Deliver(ctx, e); err != nil {
		return err
	}
	text := func(key string) string {
		value, _ := e.Attrs[key].(string)
		return value
	}
	// The bus has the event, so it is marked even when ctx has ended; a mark
	// that fails only has the event sent twice.
	ctx = context.WithoutCancel(ctx)
	switch e.Name {
	case trail.EventMemberOpened:
		_ = s.st.MemberTold(ctx, store.MemberKey{Campaign: text("campaign"), Candidate: text("candidate")})
	case trail.EventTrackingOpened:
		_ = s.st.TrackingTold(ctx, text("tracking_id"))
	}
	return nil
}
