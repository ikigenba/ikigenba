package calls

import (
	"context"
	"errors"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// The steps of the work no answer waits for, as the trail tells a store failure
// in one.
const (
	stepCounts   = "counts"
	stepRemoval  = "removal"
	stepTrigger  = "trigger"
	stepMail     = "mail"
	stepTracking = "tracking"
)

// mailGivenUp is the trail's result of the last try at an email that is given up;
// any other is a store.Result.
const mailGivenUp = "given-up"

// watch does what is due, and again at the next moment something is, which is the
// one alarm there is, or when prompted, until ctx is done or Stop is called. What
// it does is done for nobody, so it carries no caller.
func (e *Engine) watch(ctx context.Context) {
	e.failed(e.life, stepCounts, e.cfg.Store.Forget(e.life))
	var set time.Time
	var alarm <-chan time.Time
	for ctx.Err() == nil && !e.halted() {
		if next := e.doDue(); !next.Equal(set) {
			set, alarm = next, nil
			if !next.IsZero() {
				alarm = e.cfg.After(next.Sub(e.cfg.Now()))
			}
		}
		select {
		case <-ctx.Done():
		case <-e.halt:
		case <-e.woken:
		case <-alarm:
			set, alarm = time.Time{}, nil
		}
	}
}

// doDue begins all that is due and returns when something is next, the zero time
// for nothing. It waits for no answer but the store's. A step the store fails is
// due again after the sender's first delay.
func (e *Engine) doDue() (next time.Time) {
	for _, step := range []struct {
		name string
		do   func() (time.Time, error)
	}{
		{stepRemoval, e.removeEvents},
		{stepTrigger, func() (time.Time, error) { return e.cfg.Store.Trigger(e.life) }},
		{stepMail, e.sendMail},
	} {
		at, err := step.do()
		if err != nil {
			e.failed(e.life, step.name, err)
			at = e.cfg.Now().Add(store.Delay(1))
		}
		next = store.Earliest(next, at)
	}
	return next
}

// failed records err when it is the store's. What fails because the engine
// abandoned it is no failure of the store.
func (e *Engine) failed(ctx context.Context, step string, err error) {
	if errors.Is(err, store.ErrUnreachable) && ctx.Err() == nil {
		e.cfg.Telemetry.Emit(ctx, trail.WorkFailed, telemetry.Attrs{"step": step})
	}
}

// removal is an event that could not be taken off the calendar, after so many
// tries, and when the next one is due.
type removal struct {
	tries int
	due   time.Time
}

// removeEvents begins to take off the events of the bookings that have ended, and
// returns when the next one is to be: at another try, or when a hold ends. What a
// Confirm or a change is doing to an event comes first, and prompts once it ends.
func (e *Engine) removeEvents() (next time.Time, err error) {
	marked, err := e.cfg.Store.Marked(e.life)
	if err != nil {
		return time.Time{}, err
	}
	now := e.cfg.Now()
	for _, b := range marked {
		due := b.HoldEnds
		if b.State != store.Held {
			e.mu.Lock()
			due = e.removals[b.ID].due
			e.mu.Unlock()
		}
		switch {
		case due.After(now):
			next = store.Earliest(next, due)
		case b.State != store.Held:
			e.remove(b)
		}
	}
	return next, nil
}

// remove takes the event of an ended booking off in the background, unless
// something is being done to it.
func (e *Engine) remove(b store.Booking) {
	e.changes.Lock()
	defer e.changes.Unlock()
	if e.at[b.ID] || !e.begin() {
		return
	}
	e.at[b.ID] = true
	go func() {
		defer e.work.Done()
		defer prompt(e.woken)
		defer e.vacate(b.ID)
		// Since it was listed it may have been removed, and a hold listed as ended
		// while its Confirm came to an end may be a call.
		now, err := e.cfg.Store.ByID(e.life, b.ID)
		if err == nil && now.Event && now.State != store.Held && now.State != store.Scheduled {
			err = e.takeOff(e.life, b)
		}
		e.failed(e.life, stepRemoval, err)
		e.mu.Lock()
		defer e.mu.Unlock()
		if err == nil {
			delete(e.removals, b.ID)
			return
		}
		tries := e.removals[b.ID].tries + 1
		e.removals[b.ID] = removal{tries: tries, due: e.cfg.Now().Add(store.Delay(tries))}
	}()
}

// try is a waiting email being tried, or, once ended, one the store is still to be
// told the result of. It keeps no message.
type try struct {
	mail   store.Mail
	ended  bool
	result store.Result
}

// sendMail begins to try the emails that are due, at most SendAtOnce at a time,
// and returns when the next one is. A try that ends prompts, and the store is told
// its result before any other email is taken up.
func (e *Engine) sendMail() (next time.Time, err error) {
	if err := e.settleMail(false); err != nil {
		return time.Time{}, err
	}
	for {
		trying := e.trying()
		if len(trying) >= SendAtOnce || !e.begin() {
			return time.Time{}, nil
		}
		m, next, ok, err := e.cfg.Store.TakeMail(e.life, trying)
		if err != nil || !ok {
			e.work.Done()
			return next, err
		}
		message := m.Message
		m.Message = nil
		t := &try{mail: m}
		e.mu.Lock()
		e.tries[m.ID] = t
		e.mu.Unlock()
		go func() {
			defer e.work.Done()
			defer prompt(e.woken)
			result, _ := e.send(e.life, message, nil)
			e.mu.Lock()
			defer e.mu.Unlock()
			t.ended, t.result = true, result
		}()
	}
}

func (e *Engine) trying() []int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	ids := make([]int64, 0, len(e.tries))
	for id := range e.tries {
		ids = append(ids, id)
	}
	return ids
}

// settleMail tells the store what became of the tries that have ended, also once
// the engine has abandoned its work, or the next start would send again what was
// sent. One the store cannot be told of is kept, so that it is not tried again
// meanwhile; the last time it is recorded all the same.
func (e *Engine) settleMail(last bool) error {
	ctx := context.WithoutCancel(e.life)
	var ended []*try
	e.mu.Lock()
	for _, t := range e.tries {
		if t.ended {
			ended = append(ended, t)
		}
	}
	e.mu.Unlock()
	var failure error
	for _, t := range ended {
		gaveUp, err := e.cfg.Store.MailDone(ctx, t.mail, t.result)
		if err != nil {
			failure = err
			if !last {
				continue
			}
		}
		result := string(t.result)
		if gaveUp {
			result = mailGivenUp
		}
		e.recordMail(ctx, t.mail, result)
		e.mu.Lock()
		delete(e.tries, t.mail.ID)
		e.mu.Unlock()
	}
	if last {
		e.failed(ctx, stepMail, failure)
	}
	return failure
}

// send has Gmail take one message and says what became of it. When late delivers
// first it is broken off, or not begun. One that the end of a stop cut off may
// have gone out.
func (e *Engine) send(ctx context.Context, message []byte, late <-chan time.Time) (store.Result, error) {
	select {
	case <-late:
		return store.Failed, google.ErrUnavailable
	default:
	}
	asking, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-late:
			cancel()
		case <-asking.Done():
		}
	}()
	err := e.reached(ctx, &e.gmail, e.cfg.Google.Send(asking, message))
	switch {
	case err == nil:
		return store.Sent, nil
	case errors.Is(err, google.ErrMaybeSent) || ctx.Err() != nil:
		return store.Unknown, err
	case errors.Is(err, google.ErrRefused):
		return store.Refused, err
	}
	return store.Failed, err
}

// recordMail records a try that has ended. That Gmail refused the message is a
// failure like another in the trail.
func (e *Engine) recordMail(ctx context.Context, m store.Mail, result string) {
	if result == string(store.Refused) {
		result = string(store.Failed)
	}
	e.cfg.Telemetry.Emit(ctx, trail.MailFinished, telemetry.Attrs{
		"booking":  m.Booking,
		"kind":     m.Kind,
		"result":   result,
		"attempts": int64(m.Attempts),
	})
}
