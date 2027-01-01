package calls

import (
	"context"
	"errors"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// Contact is how the last contact with one of Google's services went. Denied is
// what Google refused the scheduler with, nil unless State is GoogleRefusing.
type Contact struct {
	State  string
	Denied *google.DeniedError
}

// Google is how the last contact with each of Google's services went.
type Google struct{ Calendar, Gmail Contact }

// contact is a service, the last contact with it and the state the trail was
// last told of it, empty for none.
type contact struct {
	service string
	last    Contact
	told    string
}

func (e *Engine) google() Google {
	e.mu.Lock()
	defer e.mu.Unlock()
	return Google{Calendar: e.calendar.last, Gmail: e.gmail.last}
}

// reached keeps how a contact ended, records a change of its state, and returns
// err. That a service works is no news before anything else was told. Google
// refusing one request says nothing against the service, and one the engine
// abandoned tells nothing of Google.
func (e *Engine) reached(ctx context.Context, c *contact, err error) error {
	if err != nil && ctx.Err() != nil {
		return err
	}
	now := Contact{State: GoogleWorking}
	switch {
	case errors.As(err, &now.Denied):
		now.State = GoogleRefusing
	case errors.Is(err, google.ErrUnavailable):
		now.State = GoogleUnavailable
	}
	// Emit only queues, so the trail tells the changes in their order.
	e.mu.Lock()
	defer e.mu.Unlock()
	c.last = now
	if now.State == c.told || c.told == "" && now.State == GoogleWorking {
		return err
	}
	c.told = now.State
	attrs := telemetry.Attrs{"service": c.service, "state": now.State}
	if now.Denied != nil {
		attrs["operation"], attrs["status"] = now.Denied.Operation, int64(now.Denied.Status)
	}
	e.cfg.Telemetry.Emit(ctx, trail.AccountChanged, attrs)
	return err
}
