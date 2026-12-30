package passes

import (
	"context"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/candidates/internal/trail"
)

// DeliverTracking records the first visit to a tracking id in no campaign.
func (e *Engine) DeliverTracking(ctx context.Context, d events.Delivery) events.Outcome {
	if e.stopping.Load() {
		return events.Fail(Stopping)
	}
	trackingID, _ := d.Event.Attrs["tracking_id"].(string)
	candidate, _ := d.Event.Attrs["candidate"].(string)
	opened := openedTime(d)
	if d.Event.Name != trail.AcceptedTracking || trackingID == "" || candidate == "" || opened.IsZero() {
		return events.Skip()
	}
	return recorded(e.cfg.Store.RecordTrackingVisit(ctx, candidate, trackingID, opened))
}
