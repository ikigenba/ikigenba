// Package calls is the engine: what opening, holding, confirming, moving and
// cancelling do, and, behind them, one alarm for all that falls due, the sender of
// every email and the telling of campaigns.
package calls

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/ikigenba/ikigenba/appkit/telemetry"

	"github.com/ikigenba/ikigenba/scheduler/internal/campaigns"
	"github.com/ikigenba/ikigenba/scheduler/internal/google"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	// ConfirmWithin is how long after a Confirm began Gmail has to answer.
	ConfirmWithin = 45 * time.Second
	// LengthStep is what the minutes of a call's length are a multiple of.
	LengthStep = 30
	// MaxLength is the most minutes a call can have.
	MaxLength = 1440
	// SendAtOnce is how many waiting emails are tried at the same time.
	SendAtOnce = 4
)

// The states of an hour.
const (
	Empty     = "empty"
	Open      = "open"
	Soon      = "soon"
	Held      = "held"
	Scheduled = "scheduled"
)

// The states of a contact with one of Google's services.
const (
	GoogleUnknown     = "unknown"
	GoogleWorking     = "working"
	GoogleRefusing    = "refusing"
	GoogleUnavailable = "unavailable"
)

var (
	// ErrUnavailable says that Google did not do its part of a confirmation, or
	// that the engine has stopped.
	ErrUnavailable = errors.New("calls: unavailable")
	// ErrBusy says that the owner's calendar has something at that time.
	ErrBusy = errors.New("calls: busy on the calendar")
	// ErrPast says that a start is no whole hour still to come.
	ErrPast = errors.New("calls: no hour to come")
	// ErrBegun says that the call has begun.
	ErrBegun = errors.New("calls: call has begun")
	// ErrGone says that the booking is no scheduled call.
	ErrGone = errors.New("calls: no scheduled call")
	// ErrUnread says that the owner's calendar could not be read.
	ErrUnread = errors.New("calls: calendar not read")
	// ErrRefused says that Google refused to change the event.
	ErrRefused = errors.New("calls: change refused")
	// ErrUnsure says that the event may have been changed all the same.
	ErrUnsure = errors.New("calls: change unanswered")
)

// Config is what an engine works with. Without Campaigns it is as if there were
// none on the host.
type Config struct {
	Store     *store.Store
	Google    *google.Client
	Campaigns *campaigns.Client
	Settings  settings.Settings
	Telemetry *telemetry.Writer
	Now       func() time.Time
	After     func(d time.Duration) <-chan time.Time
}

// Engine opens hours and holds, confirms, moves and cancels calls, and does the
// work behind them. It is safe for concurrent use. Of its locks changes is taken
// before mu.
type Engine struct {
	cfg  Config
	zone *time.Location

	// life ends when Stop gives up waiting: everything under way is then
	// abandoned. halt is closed as soon as Stop is called, and talk, which the
	// requests that tell campaigns go by, ends with it.
	life    context.Context
	abandon context.CancelFunc
	halt    chan struct{}
	talk    context.Context
	hush    context.CancelFunc
	work    sync.WaitGroup

	// woken has the alarm look again at what is due, and untold has campaigns
	// told of what is owed.
	woken, untold chan struct{}

	// changes is held over every change to a booking and its record, so that the
	// trail tells them in the order they happened and the engine knows what each
	// one ended. It guards what follows, and settled tells that some of it ended:
	// at, the bookings whose event is being put, changed or removed, and moving,
	// the change to a call that Google is being asked about, nil for none.
	changes sync.Mutex
	settled *sync.Cond
	at      map[string]bool
	moving  *move

	// mu guards what follows.
	mu              sync.Mutex
	stopped         bool
	calendar, gmail contact
	tries           map[int64]*try     // the emails being tried, and those whose end the store was not told
	removals        map[string]removal // the events that could not be removed
}

// New returns an engine that does nothing by itself until Start.
func New(cfg Config) *Engine {
	life, abandon := context.WithCancel(context.Background())
	talk, hush := context.WithCancel(life)
	if cfg.Campaigns == nil {
		cfg.Campaigns = campaigns.New(campaigns.Config{})
	}
	e := &Engine{
		cfg:      cfg,
		zone:     cfg.Settings.Location(),
		life:     life,
		abandon:  abandon,
		halt:     make(chan struct{}),
		talk:     talk,
		hush:     hush,
		woken:    make(chan struct{}, 1),
		untold:   make(chan struct{}, 1),
		at:       map[string]bool{},
		calendar: contact{service: "calendar", last: Contact{State: GoogleUnknown}},
		gmail:    contact{service: "gmail", last: Contact{State: GoogleUnknown}},
		tries:    map[int64]*try{},
		removals: map[string]removal{},
	}
	e.settled = sync.NewCond(&e.changes)
	return e
}

// Start takes up what came due or was left undone, and from then on does what
// falls due, until ctx is done or Stop is called.
func (e *Engine) Start(ctx context.Context) {
	for _, run := range []func(context.Context){e.watch, e.tellCampaigns} {
		if !e.begin() {
			return
		}
		go func() {
			defer e.work.Done()
			run(ctx)
		}()
	}
}

// Stop begins nothing new, breaks off telling campaigns, which the next start
// takes up again, lets what else is under way finish until ctx is done, then
// abandons it, and returns when nothing of the engine runs any more and the store
// was told what became of every try at an email.
func (e *Engine) Stop(ctx context.Context) {
	e.mu.Lock()
	if !e.stopped {
		e.stopped = true
		close(e.halt)
		e.hush()
	}
	e.mu.Unlock()

	unhook := context.AfterFunc(ctx, e.abandon)
	e.work.Wait()
	unhook()
	e.abandon()
	_ = e.settleMail(true)
}

// begin counts a piece of work Stop waits for, and is false once Stop was
// called. The caller ends it with work.Done.
func (e *Engine) begin() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stopped {
		return false
	}
	e.work.Add(1)
	return true
}

// enter begins what somebody asked for. Its context has ctx's values and ends
// only with done or when the engine abandons its work, whatever becomes of ctx,
// so that nobody who leaves stops what they started. done also has the alarm look
// at what has come due.
func (e *Engine) enter(ctx context.Context) (inner context.Context, done func(), err error) {
	if !e.begin() {
		return nil, nil, ErrUnavailable
	}
	inner, cancel := context.WithCancel(context.WithoutCancel(ctx))
	unhook := context.AfterFunc(e.life, cancel)
	return inner, func() {
		unhook()
		cancel()
		prompt(e.woken)
		e.work.Done()
	}, nil
}

// prompt has whoever waits for c run once more, now or after the run there is.
func prompt(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}

func (e *Engine) halted() bool {
	select {
	case <-e.halt:
		return true
	default:
		return false
	}
}

// occupy waits until nothing else is done to the event of a booking.
func (e *Engine) occupy(id string) {
	e.changes.Lock()
	defer e.changes.Unlock()
	for e.at[id] {
		e.settled.Wait()
	}
	e.at[id] = true
}

// vacate ends occupy.
func (e *Engine) vacate(id string) {
	e.changes.Lock()
	defer e.changes.Unlock()
	delete(e.at, id)
	e.settled.Broadcast()
}

// Find returns the booking with that link.
func (e *Engine) Find(ctx context.Context, link string) (store.Booking, error) {
	return e.cfg.Store.ByLink(ctx, link)
}

// FindFix returns the booking that secret corrects.
func (e *Engine) FindFix(ctx context.Context, secret string) (store.Booking, error) {
	return e.cfg.Store.ByFix(ctx, secret)
}

// FindID returns the booking with that id.
func (e *Engine) FindID(ctx context.Context, id string) (store.Booking, error) {
	return e.cfg.Store.ByID(ctx, id)
}

// overlap says whether two spans of time have a moment in common.
func overlap(start, end, otherStart, otherEnd time.Time) bool {
	return start.Before(otherEnd) && otherStart.Before(end)
}

// inTheWay says whether an event of busy, other than the one with the id own,
// takes some of the time from start to end.
func inTheWay(busy []google.Busy, start, end time.Time, own string) bool {
	for _, b := range busy {
		if b.ID != own && overlap(b.Start, b.End, start, end) {
			return true
		}
	}
	return false
}

// lastDay is the midnight that ends the last day that can be opened.
func lastDay(now time.Time, zone *time.Location) time.Time {
	y, m, d := now.In(zone).Date()
	return time.Date(y, m, d+when.AheadDays+1, 0, 0, 0, 0, zone)
}
