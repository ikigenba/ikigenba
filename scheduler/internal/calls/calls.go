// Package calls is the engine: what holding, confirming and cancelling a call
// do and in which order, the pass that runs behind them, and the run that sends
// the email shortly before a call.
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
	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
	"github.com/ikigenba/ikigenba/scheduler/internal/when"
)

const (
	// Every is the wait between two passes.
	Every = 2 * time.Minute
	// StartingEvery is the wait between two starting runs.
	StartingEvery = 30 * time.Second
	// Fresh is how long the busy times a pass read are trusted.
	Fresh = 10 * time.Minute
	// RemindBefore is how long before a call its reminder may go out.
	RemindBefore = 24 * time.Hour
	// MoveAfter is how long a move waits before the call follows it, and how near
	// a start is for which there is no such wait.
	MoveAfter = 15 * time.Minute
	// ConfirmWithin is how long after a Confirm began Gmail has to answer.
	ConfirmWithin = 45 * time.Second
)

// The states of an hour.
const (
	Open      = "open"
	Soon      = "soon"
	Held      = "held"
	Scheduled = "scheduled"
	Blocked   = "blocked"
)

// The states of the scheduler's access to Google.
const (
	GoogleUnknown     = "unknown"
	GoogleWorking     = "working"
	GoogleRefusing    = "refusing"
	GoogleUnavailable = "unavailable"
)

// ErrUnavailable says that Google could not be asked, or that the engine has
// stopped.
var ErrUnavailable = errors.New("calls: unavailable")

// slot is how long a call lasts.
const slot = time.Hour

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

// Hour is an hour that is opened or occupied, and what it is to a visitor.
type Hour struct {
	Start   time.Time
	State   string
	Opened  bool
	Booking *store.Booking
}

// Engine holds, confirms and cancels calls, and does the work behind them. It is
// safe for concurrent use. Locks are taken in the order errand, calendar,
// changes, mu; starting is taken with mu inside it, and inside errand only when
// it is free.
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

	// errand is held by the one run of the errands there is at a time, and
	// while calls follow their events, so that no call is given another start in
	// the middle of an email about it. It guards sent, the email Gmail
	// accepted whose row could not be removed, empty for none.
	errand sync.Mutex
	sent   store.Mail

	// starting is held by the one starting run there is at a time, by Stop after
	// it, and by the errands while they tell the store what is owed, unless a run
	// has it: no such email waits for other work, nor other work for it. It guards
	// owed, what became of a starting email when the store could not be told, empty
	// for none.
	starting sync.Mutex
	owed     outcome

	// calendar is held over every change to the calendar: a whole Confirm, and
	// the removal of one event.
	calendar sync.Mutex

	// changes is held over every hold, scheduling, cancellation and following of
	// a move and its record, so that the engine knows which call ended a booking and the
	// trail tells the changes in the order they happened. It is also held over the
	// marks that Google may hold an event for a hold.
	// It also guards sending, the hold whose scheduled email a Confirm is having
	// Gmail take, nil for none. A correction or a followed move that would end it
	// waits for emailed first, and lets changes go meanwhile.
	changes sync.Mutex
	sending *store.Booking
	emailed *sync.Cond

	// mu guards what follows.
	mu      sync.Mutex
	stopped bool
	mailing prompted            // the errands
	telling prompted            // the telling runs
	busy    []google.Busy       // of the last pass that read them
	read    time.Time           // when it had, zero before the first
	removed []string            // the events taken off the calendar since a pass last asked for them
	fault   error               // of the last calendar contact, nil when it succeeded
	refusal *google.DeniedError // Gmail's, while a mail refusal stands
	refused map[string]bool     // the bookings whose starting email is left refused
	told    string              // the state the last account.changed told
}

// prompted is work that runs in the background when it is asked for, one run at
// a time.
type prompted struct {
	wanted  bool // it is to run once more
	running bool // a goroutine is seeing to wanted
}

// New returns an engine that does nothing by itself until Start.
func New(cfg Config) *Engine {
	life, abandon := context.WithCancel(context.Background())
	talk, hush := context.WithCancel(life)
	if cfg.Campaigns == nil {
		cfg.Campaigns = campaigns.New(campaigns.Config{})
	}
	e := &Engine{
		cfg:     cfg,
		refused: map[string]bool{},
		zone:    cfg.Settings.Location(),
		life:    life,
		abandon: abandon,
		halt:    make(chan struct{}),
		talk:    talk,
		hush:    hush,
	}
	e.emailed = sync.NewCond(&e.changes)
	return e
}

// Start begins a pass and a starting run, and another of each Every and
// StartingEvery after the end of the one before, until ctx is done or Stop is
// called.
func (e *Engine) Start(ctx context.Context) {
	e.repeat(ctx, Every, e.pass)
	e.repeat(ctx, StartingEvery, e.sendStarting)
}

// repeat has run run in the background, and once more each time wait has gone by
// since it ended.
func (e *Engine) repeat(ctx context.Context, wait time.Duration, run func()) {
	if !e.begin() {
		return
	}
	go func() {
		defer e.work.Done()
		for ctx.Err() == nil && !e.halted() {
			run()
			select {
			case <-ctx.Done():
			case <-e.halt:
			case <-e.cfg.After(wait):
			}
		}
	}()
}

// Stop begins nothing new, breaks off telling campaigns, which the next start
// takes up again, lets what else is under way finish until ctx is done, then
// abandons it, and returns when nothing of the engine runs any more. The store is
// told once more what became of a starting email when it could not be told before,
// so that the next start does not send it again.
func (e *Engine) Stop(ctx context.Context) {
	e.mu.Lock()
	if !e.stopped {
		e.stopped = true
		close(e.halt)
		e.hush()
	}
	e.mu.Unlock()

	unhook := context.AfterFunc(ctx, e.abandon)
	e.starting.Lock()
	e.tellOwed(e.life)
	e.starting.Unlock()
	e.work.Wait()
	unhook()
	e.abandon()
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

func (e *Engine) halted() bool {
	select {
	case <-e.halt:
		return true
	default:
		return false
	}
}

// outlive returns a context with ctx's values that ends only when the engine
// abandons its work, whatever becomes of ctx.
func (e *Engine) outlive(ctx context.Context) (context.Context, context.CancelFunc) {
	return e.within(context.WithoutCancel(ctx))
}

// within returns a context that ends with ctx, or when the engine abandons its
// work.
func (e *Engine) within(ctx context.Context) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(ctx)
	unhook := context.AfterFunc(e.life, cancel)
	return out, func() {
		unhook()
		cancel()
	}
}

// Hours returns the hours not before from that are opened or occupied, but
// for those gone by without a call.
func (e *Engine) Hours(ctx context.Context, from time.Time) ([]Hour, error) {
	stored, err := e.cfg.Store.Hours(ctx, from)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	busy := e.busy
	e.mu.Unlock()
	now := e.cfg.Now()

	hours := make([]Hour, 0, len(stored))
	for _, s := range stored {
		h := Hour{Start: s.Start, Opened: s.Opened, Booking: s.Booking}
		switch {
		case s.Booking != nil && s.Booking.State == store.Scheduled:
			h.State = Scheduled
		case !s.Start.After(now):
			continue
		case s.Booking != nil && s.Booking.State == store.Held:
			h.State = Held
		case s.Booking != nil:
			h.State, h.Booking = Blocked, nil
		case conflicts(s.Start, busy):
			h.State = Blocked
		case !e.cfg.Settings.Notice().Met(s.Start, now):
			h.State = Soon
		default:
			h.State = Open
		}
		hours = append(hours, h)
	}
	return hours, nil
}

// OpenTimes opens the hours that start then and returns how many were not.
func (e *Engine) OpenTimes(ctx context.Context, starts []time.Time) (int, error) {
	return e.change(ctx, "opened", starts, e.cfg.Store.Open)
}

// CloseTimes closes the hours that start then and returns how many were open.
func (e *Engine) CloseTimes(ctx context.Context, starts []time.Time) (int, error) {
	return e.change(ctx, "closed", starts, e.cfg.Store.Close)
}

func (e *Engine) change(ctx context.Context, how string, starts []time.Time, apply func(context.Context, []time.Time) (int, error)) (int, error) {
	if !e.begin() {
		return 0, ErrUnavailable
	}
	defer e.work.Done()
	ctx, cancel := e.within(ctx)
	defer cancel()
	n, err := apply(ctx, starts)
	if err != nil {
		return n, err
	}
	if n > 0 {
		e.cfg.Telemetry.Emit(ctx, trail.TimesChanged, telemetry.Attrs{"change": how, "hours": int64(n)})
	}
	return n, nil
}

// Find returns the booking with that link.
func (e *Engine) Find(ctx context.Context, link string) (store.Booking, error) {
	return e.cfg.Store.ByLink(ctx, link)
}

// FindFix returns the booking that secret corrects.
func (e *Engine) FindFix(ctx context.Context, secret string) (store.Booking, error) {
	return e.cfg.Store.ByFix(ctx, secret)
}

// conflicts says whether one of busy takes away the hour from start.
func conflicts(start time.Time, busy []google.Busy) bool {
	end := start.Add(slot)
	for _, b := range busy {
		if b.Start.Before(end) && b.End.After(start) {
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
