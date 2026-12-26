# D07-calls

The engine: what holding, confirming and cancelling do, in which order, and the pass that runs behind them. The pages and the tools call it; it calls the store, Google and the mail.

## Holding a time

A visitor's request is counted and checked against the limits, then the calendar is asked live whether the hour is free and the sending account's connection is checked, since a hold nobody can be told about is useless, and then the store decides in one transaction (`D04-store`). If Google cannot be asked, nothing is held and the visitor sees every time taken.

## Confirming

1. The booking is found by its link. Anything but a standing hold is returned as it is, and the page shows that state.
2. The calendar is asked live about the hour. A conflict means the time is blocked: nothing is scheduled, and the hold is given up, so that the visitor can do what the page asks and pick another time with the same address.
3. The booking is marked as one that may have an event, if it is still held, and the event is inserted under the booking's own id.
4. The booking becomes scheduled, and the owner's email is queued with it.

Google failing at 2 or 3 leaves the hold as it was and the visitor is told to press again. A crash or a lost answer after 3 leaves a hold with a mark: pressing again finds the event already there and goes on to 4, and a hold that ends instead has its event removed by the pass. A hold that ends between 1 and 4 is not scheduled, and its event is removed the same way.

A visitor who leaves the page does not stop what they started: closing a tab must not lose a call Google has already put on the calendar, nor read as Google failing.

One lock covers every change to the calendar, confirming and removing alike, so an event is never removed while it is being confirmed. The wait it can cause is a few exchanges, each of at most ten seconds, for an app whose calls are a handful a day.

## Cancelling

The cancellation stands at once in the store, whoever makes it, and removing the event follows in the background, tried again at each pass until Google says it is gone or the call's time has come. Until then the hour stays taken.

## The pass

Every two minutes, and once at the start:

1. **The old counts.** Requests and emails counted longer ago than their window are removed (`D04-store`). It comes first and needs neither account, so a client address goes on time even when Google cannot be reached or nobody has signed in yet.
2. **The calendar.** The busy times from now to the end of the last day that can be opened are read and kept in memory. Every scheduled call to come whose event is not among them is asked about by id, and one that is gone was deleted by the owner: the call is cancelled as his. Being in the list, or anywhere else on the calendar, is enough to stand: an event he moved is left alone, and the call keeps its first time.
3. **The sending account.** Its connection is checked.
4. **The errands.** Events of cancelled and ended bookings are removed, reminders that have come due are queued, and due mail is sent, one at a time.

The errands also run as soon as anything queues mail or cancels, so a visitor waits seconds for the confirmation, not minutes.

An event of the scheduler's own never blocks an hour; its booking does.

## Which account is broken

The engine remembers how the last contact with each account went, whoever made it. While either failed, or the calendar has not been read for ten minutes, the calendar shows visitors no open time; the owner's screen names the account. Before the first pass ends nothing is known: no time is open and nothing is named. A message Gmail refuses for what it is, such as an address it will not take, is a failure of that message, not of the account, or a stranger could close the calendar with a bad address.

## Recorded decisions

- **The busy times are kept in memory, not in the database.** A start reads them again within seconds, and stale ones must not be trusted anyway.
- **A closed hour keeps the hold or call it has**, and does not reopen when that ends.
- **A guest who declines Google's invitation cancels nothing.** Only the cancel link or the owner does.
- **The user ids arrive with requests** (`D03-serve`), and are kept in the store, so they are learned once.

## REQUIREMENTS

- R-7292-CUOI: The `internal/calls` package MUST export the duration constants `Every = 2 * time.Minute`, `Fresh = 10 * time.Minute` and `RemindBefore = 24 * time.Hour`; the string constants `Open = "open"`, `Soon = "soon"`, `Held = "held"`, `Scheduled = "scheduled"` and `Blocked = "blocked"`; and the distinct non-nil errors `ErrBlocked` and `ErrUnavailable`.
- R-IQW3-V0OJ: The `internal/calls` package MUST export `type Config struct { Store *store.Store; Google *google.Client; Settings settings.Settings; ServicesPath string; Telemetry *telemetry.Writer; Now func() time.Time; After func(d time.Duration) <-chan time.Time }`, `type Engine`, `func New(cfg Config) *Engine` and `type Hour struct { Start time.Time; State string; Opened bool; Booking *store.Booking }`, each struct with exactly these fields in this order.
- R-IS40-8SF8: `*calls.Engine` MUST have the methods `Start(ctx context.Context)`, `Stop(ctx context.Context)`, `Learn(ctx context.Context, c identity.Caller) error`, `Ready() bool`, `Broken() []string`, `Hours(ctx context.Context, from time.Time) ([]Hour, error)`, `OpenTimes(ctx context.Context, starts []time.Time) (int, error)`, `CloseTimes(ctx context.Context, starts []time.Time) (int, error)`, `Request(ctx context.Context, address string, r store.Request) (store.Booking, error)`, `Find(ctx context.Context, link string) (store.Booking, error)`, `Confirm(ctx context.Context, link string) (store.Booking, error)`, `CancelLink(ctx context.Context, link string) (store.Booking, error)` and `CancelCall(ctx context.Context, id string) (store.Booking, error)`.
- R-ITBW-MK5X: Every error of the store's that a call of an engine method meets MUST be returned so that `errors.Is` still matches it.
- R-D0KP-8MJO: `Start` MUST return at once, begin a pass, and begin another each time the channel `After(Every)` returned at the end of the one before delivers, until `ctx` is done or `Stop` is called; `Stop` MUST begin no new pass, errands or call, let a call already begun finish all its steps and any other exchange in progress end and its outcome be recorded until its own context is done, then abandon them, and return once no goroutine of the engine is left.
- R-IVRP-E3NB: `Learn` MUST record `c.UserID` in the store as the user id of `c.Email` when the email equals, without regard to case, `Settings.CalendarAccount` or `Settings.SendingAccount` and the user id is not empty and not the one recorded, and otherwise write nothing. Every call to Google for the calendar MUST act as the `google.Account` of `Settings.CalendarAccount` and its recorded user id, and every email be sent as that of `Settings.SendingAccount`.
- R-IWZL-RVE0: An hour from `s` **conflicts** with a `google.Busy` `b` exactly when `b.Start` is before `s` plus one hour, `b.End` is after `s`, and `b.ID` is the id of no booking the store returned from `Marked` before the list was asked for, nor of the booking being confirmed; so that an event from 10:00 to 11:00 takes away neither 9:00 nor 11:00, one from 10:30 to 10:45 takes 10:00, and the scheduler's own events take nothing.
- R-66XF-3S8Y: Every pass MUST remove the old counts as `Store.Forget` does before it makes any contact, whether or not the accounts' user ids are recorded and whatever connections and Google answer, and MUST go on with the rest of the pass when that fails; so that, with no request sent, the count of a client address is gone once the first pass to begin `store.RequestWindow` or more after it has made its first contact.
- R-IY7I-5N4P: A pass MUST read the busy times (`google.Client.Busy`, in the owner's zone) from now to midnight at the end of the date `when.AheadDays` days after today in the owner's zone, and keep them until a later pass has read them again; so that an hour with a new conflict is blocked after the next pass, and open again after the pass that finds the conflict gone.
- R-IZFE-JEVE: `Hours` MUST return one `Hour` for each hour the store's `Hours(ctx, from)` returns, with its `Start`, `Opened` and `Booking`, except one that is not after now and is not occupied by a `Scheduled` booking; `State` being the first that applies of `Scheduled` and `Held` when the booking occupying it has that state now; `Blocked` when another booking occupies it, and then `Booking` nil, or when it conflicts with a busy time kept; `Soon` when it is not more than `store.Notice` after now; and `Open`.
- R-BPWZ-IONA: `Ready` MUST be true exactly when a pass has read the busy times in the last `Fresh`, the last contact with the calendar account succeeded and the last with the sending account did. A **contact** is a call of `google.Client`, whoever made it, and it succeeded when it returned no error, or, for a method other than `Busy` and `Check`, one matching `google.ErrRefused`.
- R-J1V7-AYCS: `Broken` MUST return the email of the calendar account when the last contact with it failed, or it has succeeded before and no pass has read the busy times in the last `Fresh`, followed by that of the sending account when the last contact with it failed, each once and spelled as the settings spell it, and an empty slice otherwise and before any contact; so that with no user id recorded for the sending account it names that account once the first pass has ended, and stops naming it in the pass after the account's owner has opened the scheduler.
- R-M21P-3LIW: `Request` MUST return `store.ErrLimit` when `Store.Admit` does, making no contact; then `store.ErrTaken`, making none either, when the hour is not opened or not more than `store.Notice` after now; then ask `google.Client.Busy` for the hour asked and `google.Client.Check` for the sending account with `google.MailScope`, returning `ErrUnavailable` when either fails and `store.ErrTaken` when the hour conflicts; and then return what `Store.Hold` returns; so that a time blocked on the calendar since the last pass is refused.
- R-LX63-KIK4: `Confirm` MUST return `store.ErrNotFound` for an unknown link, and a booking whose state now is not `store.Held` as it is, making no contact. For a held one it MUST ask `google.Client.Busy` for its hour, and when it conflicts cancel the hold as `CancelLink` does and return the booking and `ErrBlocked`; then `Store.Mark` it, returning the booking `Mark` returns, with nothing inserted, when its state now is no longer `store.Held`; then `google.Client.Insert` its event; then `Store.Schedule` it and return what that returns. When Google's list or insert fails it MUST return the booking and `ErrUnavailable`, leaving the hold as it was but for its mark, so that a second `Confirm` once Google answers schedules it, a hold cancelled while Google is being asked about its hour has no event inserted, and an address whose hold was blocked can hold another hour at once.
- R-BJTH-LTXT: `Request`, `Confirm`, `CancelLink` and `CancelCall`, once called, MUST do all they do whether or not the context they were given is cancelled, until the context given to `Stop` is done, and a cancelled context MUST never make a contact count as failed; so that a visitor who closes the page while Google is adding the event still has the call scheduled, and one who does so while Google is being asked about an hour does not close the calendar to everyone else.
- R-J6QS-U1BK: Two `Confirm` calls of one hold, at the same time or one after the other, a first one whose insert Google performed but whose answer was lost among them, MUST leave one event on a fake calendar that answers 409 to an id it has, one booking scheduled and one owner's email queued.
- R-774N-VXNA: The event `Confirm` inserts MUST have the `ID` of the booking; `Start` its start and `End` an hour later; `GuestName` and `GuestEmail` its name and email; `Location` `Settings.MeetURL`; and `Summary` and `Description` the title and the description `mails.Event` (`D08-mails`) returns for the booking, given `urls.Own` of the services file as `Base`. When `mails.Event` returns an error `Confirm` MUST return the booking and `ErrUnavailable` before it marks anything.
- R-J96L-LKSY: `CancelLink` MUST cancel the link's booking as `Store.Cancel` does for the visitor, and `CancelCall` the booking with that id as it does for the owner, returning what it returns and making no contact before they return; so that a cancellation stands while Google cannot be reached.
- R-JAEH-ZCJN: The errands MUST call `google.Client.Delete` for each booking `Store.Marked` returns whose state now is `Cancelled` or `Expired`, and `Store.Unmark` it when that succeeds; so that the hour of a cancelled call, `Blocked` until then, is open once the event is gone, and a failed removal is tried again at the next pass. No removal of an event MUST overlap a `Confirm` between its reading of the booking and its return.
- R-JBME-D4AC: A pass MUST, for each booking `Store.Marked` returned before the busy times were read whose state now is `Scheduled` and whose id is not that of a `google.Busy` read, ask `google.Client.Stands`, and when that answers false cancel it as `CancelCall` does and `Store.Unmark` it; one whose answer is true or an error it MUST leave alone; so that a call whose event the owner deleted is cancelled by the next pass and its visitor told, and one whose event he moved to another hour stays scheduled at its first.
- R-JCUA-QW11: The errands MUST call `Store.Remind` for each scheduled booking whose start is after now, at most `RemindBefore` away, and tomorrow (`when.Tomorrow`) in the booking's zone; so that one reminder is queued at the first errands 24 hours before the call, and none on the day of the call when none ran before it.
- R-JE27-4NRQ: The errands MUST take each due email in turn (`Store.NextMail`), at most one being sent at a time: one `mails.Wanted` (`D08-mails`) says is not wanted is removed unsent; otherwise it is built by `mails.Build` and handed to `google.Client.Send`, and is `Store.MailDone` when that succeeds and `Store.MailFailed` when it, or the building, fails. A failure MUST not keep the next email from being tried.
- R-JFA3-IFIF: The errands MUST run in every pass after the calendar and the sending account have been contacted, whether or not they answered, and once more, without waiting for `After`, after each `Request`, `Confirm`, `CancelLink` or `CancelCall` that queued an email or cancelled a booking; so that, `After` never delivering, a hold's confirmation is still sent, and a `Run` started over a database holding a due email sends it.
