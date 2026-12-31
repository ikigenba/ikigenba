package calls

import (
	"context"
	"errors"
	"slices"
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
	stepStarting = "starting"
	stepTracking = "tracking"
)

// What became of an email, as the trail tells it.
const (
	mailSent    = "sent"
	mailFailed  = "failed"
	mailDropped = "dropped"
	mailUnknown = "unknown"
)

// pass has campaigns told, which nothing waits for, removes the old counts,
// reads the calendar and runs the errands. The counts come before Google, so
// that the client addresses in them never wait on it. It is done for nobody, so
// it carries no caller. Once Stop is called it ends after the exchange it is
// in, whose outcome is still recorded.
func (e *Engine) pass() {
	if e.halted() {
		return
	}
	e.promptTelling()
	e.failed(e.life, stepCounts, e.cfg.Store.Forget(e.life))
	if e.halted() {
		return
	}
	e.readCalendar(e.life)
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

// moved is where the event of a booking starts, on the calendar's word, and
// where the store last had it moved to.
type moved struct {
	id         string
	start, was time.Time
}

// readCalendar keeps the busy times, cancels the calls whose events the owner
// deleted and has the others follow theirs. A start that is not the call's own
// may be the midnight an all-day event is listed from, so it is asked for.
func (e *Engine) readCalendar(ctx context.Context) {
	now := e.cfg.Now()
	l, err := e.list(ctx, now, lastDay(now, e.zone), true)
	if err != nil {
		e.failed(ctx, stepCalendar, err)
		return
	}
	var found []moved
	for _, m := range l.marked {
		if over(m) {
			continue
		}
		start, known := l.events[m.ID]
		if known = known && start.Equal(m.Start); !known && !e.halted() {
			start, known = e.askAfter(ctx, m.ID)
		}
		if known {
			found = append(found, moved{id: m.ID, start: start, was: m.Moved})
		}
	}
	e.follow(ctx, e.move(ctx, found))
}

// over says whether a booking has ended, which it stays for good.
func over(b store.Booking) bool {
	return b.State == store.Cancelled || b.State == store.Expired
}

// askAfter asks about the event of one booking that was not listed at its own
// start. It returns where the event of a call stands, the zero time for an
// all-day one, or cancels the call as the owner's when the event is gone.
func (e *Engine) askAfter(ctx context.Context, id string) (start time.Time, stands bool) {
	b, err := e.cfg.Store.ByID(ctx, id)
	if err != nil {
		e.failed(ctx, stepCalendar, err)
		return time.Time{}, false
	}
	if b.State != store.Scheduled {
		return time.Time{}, false
	}
	start, stands, err = e.cfg.Google.Stands(ctx, id)
	if e.reached(ctx, err) != nil {
		return time.Time{}, false
	}
	if stands {
		return start, true
	}
	e.offCalendar(id)
	// One the visitor cancelled meanwhile is cancelled already, and its event
	// is gone all the same.
	if _, err := e.cancel(ctx, id, byCalendar); e.failed(ctx, stepCalendar, err) {
		return time.Time{}, false
	}
	e.failed(ctx, stepCalendar, e.cfg.Store.Unmark(ctx, id))
	return time.Time{}, false
}

// move tells the store where events start, has campaigns told of what changed,
// and returns the calls whose move has waited long enough.
func (e *Engine) move(ctx context.Context, found []moved) []string {
	var due []string
	stored := false
	for _, m := range found {
		if e.failed(ctx, stepCalendar, e.cfg.Store.Move(ctx, m.id, m.start)) {
			continue
		}
		b, err := e.cfg.Store.ByID(ctx, m.id)
		if err != nil {
			e.failed(ctx, stepCalendar, err)
			continue
		}
		stored = stored || !b.Moved.Equal(m.was)
		if !b.Moved.IsZero() && waited(b, e.cfg.Now()) {
			due = append(due, m.id)
		}
	}
	if stored {
		e.promptTelling()
	}
	return due
}

// waited says whether a move is to be followed at now: it was first found
// MoveAfter ago, or one of the two starts is too near to wait.
func waited(b store.Booking, now time.Time) bool {
	near := now.Add(MoveAfter)
	return now.Sub(b.MovedAt) >= MoveAfter || !b.Start.After(near) || !b.Moved.After(near)
}

// follow has calls follow their events. The store queues no email with a new
// time while one is queued, so this waits for the errands: an email Gmail is
// taking or has taken tells the time before, and must be gone first. Until it
// is, the moves wait for the next pass, which finds them again. One call may
// wait for the start another leaves, so they are gone through until none
// follows any more.
func (e *Engine) follow(ctx context.Context, due []string) {
	if len(due) == 0 {
		return
	}
	e.errand.Lock()
	defer e.errand.Unlock()
	if err := e.removeSent(ctx); err != nil {
		e.failed(ctx, stepMail, err)
		return
	}
	for before := len(due) + 1; len(due) < before; {
		before = len(due)
		due = slices.DeleteFunc(due, func(id string) bool { return e.followOne(ctx, id) })
	}
}

// followOne has one call follow its event, unless another has that start, and
// records the end of a hold that had it.
func (e *Engine) followOne(ctx context.Context, id string) bool {
	e.lockTaking(func(hold store.Booking) bool {
		b, err := e.cfg.Store.ByID(ctx, id)
		return err != nil || b.Moved.Equal(hold.Start)
	})
	defer e.changes.Unlock()
	followed, ended, err := e.cfg.Store.Follow(ctx, id)
	e.failed(ctx, stepCalendar, err)
	if ended != nil {
		e.recordCancelled(ctx, *ended, byConflict)
	}
	return followed
}

// prompt has the errands run once more, in the background.
func (e *Engine) prompt() { e.again(&e.mailing, e.errands) }

// promptTelling has campaigns told once more, in the background.
func (e *Engine) promptTelling() { e.again(&e.telling, e.tellCampaigns) }

// again has run run once more, in the background, after the run there is.
func (e *Engine) again(p *prompted, run func(ctx context.Context)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return
	}
	p.wanted = true
	if p.running {
		return
	}
	p.running = true
	e.work.Add(1)
	go func() {
		defer e.work.Done()
		for e.take(p) {
			run(e.life)
		}
	}()
}

// take takes up what again asked for. When there is nothing, or Stop was called,
// the goroutine that asks is done.
func (e *Engine) take(p *prompted) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !p.wanted || e.stopped {
		p.running = false
		return false
	}
	p.wanted = false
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
		// What was read still holds once the calendar is ours.
		if over(b) {
			e.removeEvent(ctx, b)
		}
	}
}

func (e *Engine) removeEvent(ctx context.Context, b store.Booking) {
	e.calendar.Lock()
	defer e.calendar.Unlock()
	if !e.halted() {
		e.failed(ctx, stepRemoval, e.takeOff(ctx, b))
	}
}

// takeOff takes the event of a booking off the calendar and its mark away. Google
// tells a guest only while the call is still to come. calendar is held.
func (e *Engine) takeOff(ctx context.Context, b store.Booking) error {
	tell := b.Start.After(e.cfg.Now())
	if err := e.reached(ctx, e.cfg.Google.Delete(ctx, b.ID, tell)); err != nil {
		return err
	}
	e.offCalendar(b.ID)
	e.changes.Lock()
	defer e.changes.Unlock()
	return e.cfg.Store.Unmark(ctx, b.ID)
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
	for !e.halted() && e.tellOwedFirst(ctx) {
		if err := e.removeSent(ctx); err != nil {
			e.failed(ctx, stepMail, err)
			return
		}
		m, due, err := e.cfg.Store.NextMail(ctx)
		if err != nil {
			e.failed(ctx, stepMail, err)
			return
		}
		if !due {
			e.noMail(ctx)
			return
		}
		// An email the store could not settle is still the next one due, so
		// the rest wait for the next errands rather than it going round.
		refusing, err := e.settle(ctx, m)
		if err != nil {
			e.failed(ctx, stepMail, err)
		}
		if err != nil || refusing {
			return
		}
	}
}

// settle sends, drops or puts off one email, or leaves it as it was when Gmail
// refuses the scheduler, which stops every email alike. Its error is the
// store's.
func (e *Engine) settle(ctx context.Context, m store.Mail) (refusing bool, err error) {
	b, err := e.cfg.Store.ByID(ctx, m.Booking)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	now := e.cfg.Now()
	if err != nil || !mails.Wanted(m.Kind, b, now) {
		if err := e.cfg.Store.MailDone(ctx, m, false); err != nil {
			return false, err
		}
		e.recordMail(ctx, m, mailDropped, m.Attempts)
		return false, nil
	}

	raw, err := mails.Build(e.cfg.Settings, m.Kind, b, now)
	if err == nil {
		if refusing, err = e.send(ctx, raw, ""); refusing {
			return true, nil
		}
	}
	if err != nil {
		e.recordMail(ctx, m, mailFailed, m.Attempts+1)
		return false, e.cfg.Store.MailFailed(ctx, m, errors.Is(err, google.ErrRefused))
	}
	e.recordMail(ctx, m, mailSent, m.Attempts+1)
	e.sent = m
	return false, e.removeSent(ctx)
}

// removeSent removes the email Gmail accepted last, if it is still there. Until
// it is gone it must not be sent again, so no other is taken up before.
func (e *Engine) removeSent(ctx context.Context) error {
	if e.sent == (store.Mail{}) {
		return nil
	}
	err := e.cfg.Store.MailDone(ctx, e.sent, true)
	if err == nil {
		e.sent = store.Mail{}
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
