package calls

import (
	"context"
	"errors"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

// The steps of a pass, as the trail tells a store failure in one.
const (
	stepCounts   = "counts"
	stepCalendar = "calendar"
	stepRemoval  = "removal"
	stepReminder = "reminder"
	stepMail     = "mail"
)

// What became of an email, as the trail tells it.
const (
	mailSent    = "sent"
	mailFailed  = "failed"
	mailDropped = "dropped"
)

// pass removes the old counts, reads the calendar, checks the sending account
// and runs the errands. The counts come first, so that the client addresses in
// them never wait on Google. It is done for nobody, so it carries no caller. Once Stop is called it ends
// after the exchange it is in, whose outcome is still recorded.
func (e *Engine) pass() {
	if e.halted() {
		return
	}
	e.failed(e.life, stepCounts, e.cfg.Store.Forget(e.life))
	if e.halted() {
		return
	}
	e.readCalendar(e.life)
	if e.halted() {
		return
	}
	e.failed(e.life, stepMail, e.check(e.life))
	e.errands(e.life)
}

// failed records err when it is the store's, and says whether it is. What
// fails because the engine abandoned it is no failure of the store.
func (e *Engine) failed(ctx context.Context, step string, err error) bool {
	if !errors.Is(err, store.ErrUnreachable) {
		return false
	}
	if ctx.Err() == nil {
		e.cfg.Telemetry.Emit(ctx, trail.WorkFailed, telemetry.Attrs{"step": step})
	}
	return true
}

// readCalendar keeps the busy times and cancels the calls whose events the
// owner deleted.
func (e *Engine) readCalendar(ctx context.Context) {
	now := e.cfg.Now()
	l, err := e.list(ctx, now, lastDay(now, e.zone), true)
	if err != nil {
		e.failed(ctx, stepCalendar, err)
		return
	}
	for _, m := range l.marked {
		if l.events[m.ID] {
			continue
		}
		if e.halted() {
			return
		}
		e.askAfter(ctx, m.ID)
	}
}

// askAfter asks about the event of one booking that was not listed, and
// cancels the call as the owner's when it is gone.
func (e *Engine) askAfter(ctx context.Context, id string) {
	b, err := e.cfg.Store.ByID(ctx, id)
	if err != nil {
		e.failed(ctx, stepCalendar, err)
		return
	}
	if b.State != store.Scheduled {
		return
	}
	stands := true
	err = e.ask(ctx, calendarAccount, func(a google.Account) (err error) {
		stands, err = e.cfg.Google.Stands(ctx, a, id)
		return err
	})
	if err != nil {
		e.failed(ctx, stepCalendar, err)
		return
	}
	if stands {
		return
	}
	// One the visitor cancelled meanwhile is cancelled already, and its event
	// is gone all the same.
	if _, err := e.cancel(ctx, id, byCalendar); e.failed(ctx, stepCalendar, err) {
		return
	}
	e.failed(ctx, stepCalendar, e.cfg.Store.Unmark(ctx, id))
}

// prompt has the errands run once more, in the background.
func (e *Engine) prompt() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return
	}
	e.prompted = true
	if e.running {
		return
	}
	e.running = true
	e.work.Add(1)
	go func() {
		defer e.work.Done()
		for e.takePrompt() {
			e.errands(e.life)
		}
	}()
}

// takePrompt takes up what prompt asked for. When there is nothing, or Stop
// was called, the goroutine that asks is done.
func (e *Engine) takePrompt() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.prompted || e.stopped {
		e.running = false
		return false
	}
	e.prompted = false
	return true
}

// errands removes the events of ended bookings, queues the reminders that are
// due and sends the mail that is, one run at a time.
func (e *Engine) errands(ctx context.Context) {
	e.errand.Lock()
	defer e.errand.Unlock()
	e.removeEvents(ctx)
	e.queueReminders(ctx)
	e.sendMail(ctx)
}

func (e *Engine) removeEvents(ctx context.Context) {
	if e.halted() {
		return
	}
	marked, err := e.cfg.Store.Marked(ctx)
	if err != nil {
		e.failed(ctx, stepRemoval, err)
		return
	}
	for _, b := range marked {
		// Neither state ever changes again, so what was read still holds
		// once the calendar is ours.
		if b.State == store.Cancelled || b.State == store.Expired {
			e.removeEvent(ctx, b.ID)
		}
	}
}

func (e *Engine) removeEvent(ctx context.Context, id string) {
	e.calendar.Lock()
	defer e.calendar.Unlock()
	if e.halted() {
		return
	}
	err := e.ask(ctx, calendarAccount, func(a google.Account) error {
		return e.cfg.Google.Delete(ctx, a, id)
	})
	if err == nil {
		err = e.cfg.Store.Unmark(ctx, id)
	}
	e.failed(ctx, stepRemoval, err)
}

func (e *Engine) queueReminders(ctx context.Context) {
	if e.halted() {
		return
	}
	now := e.cfg.Now()
	hours, err := e.cfg.Store.Hours(ctx, now)
	if err != nil {
		e.failed(ctx, stepReminder, err)
		return
	}
	for _, h := range hours {
		if h.Start.After(now.Add(RemindBefore)) {
			return
		}
		b := h.Booking
		if b == nil || b.State != store.Scheduled || !b.Start.After(now) {
			continue
		}
		zone, ok := when.Zone(b.Zone)
		if !ok {
			zone = time.UTC // as the emails read such a zone
		}
		if !when.Tomorrow(b.Start, now, zone) {
			continue
		}
		_, err := e.cfg.Store.Remind(ctx, b.ID)
		e.failed(ctx, stepReminder, err)
	}
}

func (e *Engine) sendMail(ctx context.Context) {
	for !e.halted() {
		m, due, err := e.cfg.Store.NextMail(ctx)
		if err != nil {
			e.failed(ctx, stepMail, err)
			return
		}
		if !due {
			return
		}
		// An email the store could not settle is still the next one due, so
		// the rest wait for the next errands rather than it going round.
		if err := e.settle(ctx, m); err != nil {
			e.failed(ctx, stepMail, err)
			return
		}
	}
}

// settle sends, drops or puts off one email. Its error is the store's.
func (e *Engine) settle(ctx context.Context, m store.Mail) error {
	if e.sent[m.ID] {
		return e.mailDone(ctx, m.ID)
	}
	b, err := e.cfg.Store.ByID(ctx, m.Booking)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	now := e.cfg.Now()
	if err != nil || !mails.Wanted(m.Kind, b, now) {
		if err := e.mailDone(ctx, m.ID); err != nil {
			return err
		}
		e.recordMail(ctx, m, mailDropped, m.Attempts)
		return nil
	}

	raw, err := mails.Build(e.mails(), m.Kind, b, now)
	if err == nil {
		err = e.ask(ctx, sendingAccount, func(a google.Account) error {
			return e.cfg.Google.Send(ctx, a, raw)
		})
	}
	if errors.Is(err, store.ErrUnreachable) {
		return err // the account could not be read, so nothing was attempted
	}
	if err != nil {
		e.recordMail(ctx, m, mailFailed, m.Attempts+1)
		return e.cfg.Store.MailFailed(ctx, m.ID)
	}
	e.recordMail(ctx, m, mailSent, m.Attempts+1)
	// Until its row is gone it must not be sent again.
	e.sent[m.ID] = true
	return e.mailDone(ctx, m.ID)
}

// mailDone removes an email for good. Its id may then name another.
func (e *Engine) mailDone(ctx context.Context, id int64) error {
	err := e.cfg.Store.MailDone(ctx, id)
	if err == nil {
		delete(e.sent, id)
	}
	return err
}

func (e *Engine) recordMail(ctx context.Context, m store.Mail, result string, attempts int) {
	e.cfg.Telemetry.Emit(ctx, trail.MailFinished, telemetry.Attrs{
		"booking":  m.Booking,
		"kind":     m.Kind,
		"result":   result,
		"attempts": int64(attempts),
	})
}
