package calls

import (
	"context"

	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
)

// Trackings returns what campaigns says those of codes stand for that it knows.
func (e *Engine) Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error) {
	return e.cfg.Campaigns.Find(ctx, codes)
}
