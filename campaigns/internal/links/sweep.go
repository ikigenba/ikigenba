package links

import (
	"context"
	"io"
	"strings"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
	"github.com/ikigenba/ikigenba/campaigns/internal/trail"
)

// SweepBatchSize bounds each page's queued trail and bus events.
const SweepBatchSize = 500

// StartSweep asynchronously tells every first open the bus has not taken.
func StartSweep(ctx context.Context, cfg Config, stderr io.Writer) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if line := sweep(ctx, cfg); line != "" && stderr != nil {
			_, _ = stderr.Write([]byte(line))
		}
	}()
	return done
}

// sweep walks the members and then the tracking ids and answers the line it
// leaves, which is empty when it told nothing or was cut off.
func sweep(ctx context.Context, cfg Config) string {
	sctx := identity.NewContext(context.WithoutCancel(ctx), identity.Caller{})
	told := false
	for after := (store.MemberKey{}); ; {
		if ctx.Err() != nil {
			return ""
		}
		next, opened, err := cfg.Store.MarkOpened(ctx, after, SweepBatchSize)
		if err != nil {
			return sweepFailure(ctx, err)
		}
		// What is marked is told even when ctx ends meanwhile, or it would
		// wait for a later sweep.
		for _, o := range opened {
			trail.MemberOpened(sctx, cfg.Telemetry, cfg.Events, o.Campaign, o.Candidate, o.First)
			told = true
		}
		if !flushPage(ctx, cfg) {
			return ""
		}
		if next == (store.MemberKey{}) {
			break
		}
		after = next
	}
	for after := ""; ; {
		next, opened, err := cfg.Store.MarkTrackingOpened(ctx, after, SweepBatchSize)
		if err != nil {
			return sweepFailure(ctx, err)
		}
		for _, o := range opened {
			trail.TrackingOpened(sctx, cfg.Telemetry, cfg.Events, o.ID, o.Candidate, o.First)
			told = true
		}
		if !flushPage(ctx, cfg) {
			return ""
		}
		if next == "" {
			break
		}
		after = next
	}
	if !told {
		return ""
	}
	return "campaigns: opened events sent\n"
}

// flushPage hands a page's events to both sinks before the next page is
// marked, and reports whether the sweep goes on.
func flushPage(ctx context.Context, cfg Config) bool {
	_ = cfg.Telemetry.Flush(ctx)
	_ = cfg.Events.Flush(ctx)
	return ctx.Err() == nil
}

func sweepFailure(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return ""
	}
	return "campaigns: opened events failed\n\n" + strings.ReplaceAll(err.Error(), "\n", " ") + "\n"
}
