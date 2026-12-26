package calls

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// account is one of the two Google accounts.
type account int

const (
	calendarAccount account = iota
	sendingAccount
)

// contact is how the contacts with one account went.
type contact struct {
	made      bool // there was one
	working   bool // the last one succeeded
	succeeded bool // one succeeded, whenever it was
}

// Ready says whether visitors can be shown open hours.
func (e *Engine) Ready() bool {
	now := e.cfg.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.fresh(now) && e.contacts[calendarAccount].working && e.contacts[sendingAccount].working
}

// Broken returns the emails of the accounts the scheduler cannot work with.
func (e *Engine) Broken() []string {
	now := e.cfg.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	broken := []string{}
	calendar, sending := e.contacts[calendarAccount], e.contacts[sendingAccount]
	if calendar.made && !calendar.working || calendar.succeeded && !e.fresh(now) {
		broken = append(broken, e.email(calendarAccount))
	}
	if sending.made && !sending.working &&
		(len(broken) == 0 || !strings.EqualFold(broken[0], e.email(sendingAccount))) {
		broken = append(broken, e.email(sendingAccount))
	}
	return broken
}

// fresh says whether a pass has read the busy times lately. mu is held.
func (e *Engine) fresh(now time.Time) bool {
	return !e.read.IsZero() && now.Sub(e.read) < Fresh
}

func (e *Engine) email(who account) string {
	if who == calendarAccount {
		return e.cfg.Settings.CalendarAccount
	}
	return e.cfg.Settings.SendingAccount
}

// as returns the account to act as. Its user id is empty until it is learned,
// and Google's client then says the account is broken.
func (e *Engine) as(ctx context.Context, who account) (google.Account, error) {
	id, err := e.cfg.Store.UserID(ctx, e.email(who))
	if err != nil {
		return google.Account{}, err
	}
	return google.Account{UserID: id, Email: e.email(who)}, nil
}

// ask makes a contact other than Busy and Check: a refusal of what was asked
// says nothing against the account.
func (e *Engine) ask(ctx context.Context, who account, call func(google.Account) error) error {
	a, err := e.as(ctx, who)
	if err != nil {
		return err
	}
	err = call(a)
	if err == nil || ctx.Err() == nil {
		e.mu.Lock()
		e.note(ctx, who, err == nil || errors.Is(err, google.ErrRefused))
		e.mu.Unlock()
	}
	return err
}

// check asks whether the sending account can send.
func (e *Engine) check(ctx context.Context) error {
	a, err := e.as(ctx, sendingAccount)
	if err != nil {
		return err
	}
	err = e.cfg.Google.Check(ctx, a, google.MailScope)
	if err == nil || ctx.Err() == nil {
		e.mu.Lock()
		e.note(ctx, sendingAccount, err == nil)
		e.mu.Unlock()
	}
	return err
}

// list is what the calendar held between two moments.
type list struct {
	marked []store.Booking // those Google may have had an event for
	events map[string]bool // the ids of all it listed
	busy   []google.Busy   // those that are not the scheduler's own
}

// list asks the calendar for its busy times. The marked bookings are read
// before it is asked: an event of one marked later is not known as ours, and
// one missing from the list was missing while its booking was marked. With
// keep, which is the pass's, the answer is what Hours judges by from then on,
// in one step with the contact that brought it.
func (e *Engine) list(ctx context.Context, from, to time.Time, keep bool) (list, error) {
	marked, err := e.cfg.Store.Marked(ctx)
	if err != nil {
		return list{}, err
	}
	a, err := e.as(ctx, calendarAccount)
	if err != nil {
		return list{}, err
	}
	all, err := e.cfg.Google.Busy(ctx, a, from, to, e.zone)
	if err != nil {
		if ctx.Err() == nil {
			e.mu.Lock()
			e.note(ctx, calendarAccount, false)
			e.mu.Unlock()
		}
		return list{}, err
	}

	own := make(map[string]bool, len(marked))
	for _, b := range marked {
		own[b.ID] = true
	}
	l := list{marked: marked, events: make(map[string]bool, len(all))}
	for _, b := range all {
		l.events[b.ID] = true
		if !own[b.ID] {
			l.busy = append(l.busy, b)
		}
	}
	now := e.cfg.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	if keep {
		e.busy, e.read = l.busy, now
	}
	e.note(ctx, calendarAccount, true)
	return l, nil
}

// note keeps how a contact went and records a change. mu is held, so that the
// trail tells the changes in the order they happened; Emit only queues.
func (e *Engine) note(ctx context.Context, who account, working bool) {
	c := &e.contacts[who]
	// An account never contacted counts as working: only its failure is news.
	changed := working != (c.working || !c.made)
	c.made, c.working = true, working
	c.succeeded = c.succeeded || working
	if !changed {
		return
	}
	name := "calendar"
	if who == sendingAccount {
		name = "sending"
	}
	e.cfg.Telemetry.Emit(ctx, trail.AccountChanged, telemetry.Attrs{"account": name, "working": working})
}

// unavailable is what a call returns when a contact failed: the store's error
// when it was the store that did, and ErrUnavailable otherwise.
func unavailable(err error) error {
	if errors.Is(err, store.ErrUnreachable) {
		return err
	}
	return ErrUnavailable
}
