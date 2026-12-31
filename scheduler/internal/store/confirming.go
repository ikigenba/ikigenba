package store

import (
	"context"
	"maps"
	"slices"
	"sync"
	"time"
)

// confirmations are those under way, by the id of their booking. They are kept in
// memory only, so that one cut off by the end of the process extends no hold after
// it. Whether one is under way is asked of its context whenever a hold is judged,
// so that the hold ends with it and nothing has to run for that.
type confirmations struct {
	mu   sync.Mutex
	byID map[string][]confirmation
}

// confirmation is one that began at a time in milliseconds and is under way until
// ended returns an error.
type confirmation struct {
	began int64
	ended func() error
}

func (c confirmation) over() bool { return c.ended() != nil }

// note adds a confirmation that is under way until ctx has ended, and forgets
// those that are over. The clock is read under the lock: whoever has judged a hold
// as ended finds no confirmation noted later that began before that end.
func (c *confirmations) note(ctx context.Context, id string, now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil {
		c.byID = map[string][]confirmation{}
	}
	maps.DeleteFunc(c.byID, func(id string, all []confirmation) bool {
		c.byID[id] = slices.DeleteFunc(all, confirmation.over)
		return len(c.byID[id]) == 0
	})
	c.byID[id] = append(c.byID[id], confirmation{began: now().UnixMilli(), ended: ctx.Err})
}

// outlasts says whether a confirmation of that booking is under way that began
// before the time ends.
func (c *confirmations) outlasts(id string, ends int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.ContainsFunc(c.byID[id], func(one confirmation) bool { return one.began < ends && !one.over() })
}
