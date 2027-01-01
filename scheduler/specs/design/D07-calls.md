# D07-calls

The engine behind every door: what opening, holding, confirming, moving and cancelling do to a booking, its hours, its event on the owner's calendar and the emails. The visitor's calls, the owner's screen and the tools all act through it. What a caller is answered is said where that caller's door is designed, what becomes of an email once it is handed over in `D16-sender`, and what the bus is told of a call in `D17-call-events`.

The scheduler works from its own records: the hours the owner opened, and the holds and calls on them. Everything it does is started by a request, by something falling due or by its own start. One timer, set to the earliest due moment, is enough for that, and with nothing due it does nothing.

## The owner's calendar

The calendar is read when the owner acts or looks: when he opens hours, moves a call or makes one longer, and when his screen or an agent shows him the hours. Something is in the way there when it takes time on his calendar; what he marked as free or declined does not. Nothing a visitor does reads it. An hour he opened is taken to be free until he says otherwise through the scheduler, so an appointment added later shows on his screen and keeps no visitor from the hour.

What he changes in Google Calendar has no effect here. He does everything to a call through the scheduler.

The event of a cancelled call, or of a hold that ended after a failed Confirm, can stand a little longer when Google can't be reached. Visitors can have its hour meanwhile, but the owner can't open that hour or move a call to it until the event is gone.

His screen marks what fills the hours of the three weeks he can open. A call moved further ahead is listed without such a mark.

How the last contact with Calendar and with Gmail went is kept for the owner and his agents, each by itself, because one can go on answering while the other refuses.

## Holding a time

A hold puts nothing on the owner's calendar, since many are never confirmed.

An address that already has a time gets no second one, whichever hour it asks for, unless the request corrects that very hold. The email it had is sent again, so that a person who lost it is helped, while whoever typed the address learns nothing.

A correction replaces the hold, whatever was corrected. So the email that went to a mistyped address opens a page that says cancelled, and its link confirms nothing. Midnight may have made an hour too soon since it was held, and that takes nothing from a visitor halfway through.

Closing an hour is no way to cancel: the hold or the call on it stays, and the hour does not come back when that ends.

A visitor who leaves the page does not stop what they started. Closing a tab must not lose a call Google has already put on the calendar.

## Confirming

Confirming puts the event on the owner's calendar, gets it a Meet link of its own, sends the visitor the email with the link, and only then schedules the call and sends the owner's notice. No link, no call: another link in its place would not be the one on the owner's calendar. When the calendar fails, the hold and its email stay good and pressing again is enough. The event is found again by the booking's id, so there is never a second one.

A clear refusal of the visitor's email fails the confirmation too: nobody should have a call whose link cannot reach them. The event is taken off again, and the next Confirm puts it back with the link it had. No answer is no refusal: the email may have gone out, so the call is scheduled. Gmail has until 45 seconds after the Confirm began, because the visitor is waiting and the event may have to be taken off before nginx gives up at 60.

Two narrow cases are left so. When the scheduler dies after Gmail took the email and before the call is recorded, the visitor has an email for a time that is only held until they press Confirm again. And when the answer to an insert is lost, the hold ends and only then Google applies the insert, the event stays on the calendar with no booking behind it.

## Moving a call and changing its length

The owner can move a call that hasn't begun to any whole hour to come, opened or not, and give it another length. Of an hour the clock shows twice, only the first will do. The change counts at once and there is nothing to undo: the calendar is asked first, and the records follow when it has taken the change. A move brings the visitor an email with the new time. A new length brings none.

A call of 90 minutes takes two hours. Only the time itself is looked up on the calendar, so an appointment in the unused half of its last hour is not in the way.

When Google's answer to a change is lost, the calendar may show it while the scheduler does not. Doing it again puts both in step, and so does moving the call to the time it has. Either also puts back an event the owner deleted. An event Google does not know at all can't be put back, and the change is then refused.

## The reminder and the email 15 minutes before

Each has a trigger of its own, which goes by the call's start and looks at no other email. The reminder is due `store.RemindBefore` before the start, whatever day that is for the visitor. A call confirmed after that moment gets it at once. `store.MailStarting` brings the link once more when the visitor looks for it. A call confirmed after its moment gets none, since its scheduled email has just brought the link. When both are due, both go out. A call that gets a new start gets both anew.

## Cancelling

A cancellation stands at once, whoever makes it, and does not wait for Google. Its hour is free at once too. Only the cancel link and the owner cancel a call, and nothing does once it has begun. `CancelCall` returns `store.ErrNotCancellable` for a booking that is no call to come and `store.ErrNotFound` for an id no booking has (`D10-tools`). The event of a call that took place stays as its record. An event from an early release may have the visitor as a guest, whom Google tells of its removal only while the call is still to come.

A visitor who cancels while Gmail is taking the email of their Confirm still gets that email, though the call is off: its links show it as cancelled.

## REQUIREMENTS

- R-X6CJ-WRK4: The `internal/calls` package MUST export the duration constant `ConfirmWithin = 45 * time.Second`; the integer constants `LengthStep = 30` and `MaxLength = 1440`, both in minutes, and `SendAtOnce = 4`; the string constants `Empty = "empty"`, `Open = "open"`, `Soon = "soon"`, `Held = "held"`, `Scheduled = "scheduled"`, `GoogleUnknown = "unknown"`, `GoogleWorking = "working"`, `GoogleRefusing = "refusing"` and `GoogleUnavailable = "unavailable"`; and the distinct non-nil errors `ErrUnavailable`, `ErrBusy`, `ErrPast`, `ErrBegun`, `ErrGone`, `ErrUnread`, `ErrRefused` and `ErrUnsure`.
- R-3CH1-VAZJ: The `internal/calls` package MUST export `type Config struct { Store *store.Store; Google *google.Client; Campaigns *campaigns.Client; Settings settings.Settings; Telemetry *telemetry.Writer; Events *events.Emitter; Now func() time.Time; After func(d time.Duration) <-chan time.Time }`, `type Engine`, `func New(cfg Config) *Engine`, `type Hour struct { Start time.Time; State string; Opened, Busy bool; Booking *store.Booking }`, `type Contact struct { State string; Denied *google.DeniedError }` and `type Google struct { Calendar, Gmail Contact }`, each struct with exactly these fields in this order, `campaigns` being `internal/campaigns` (`D15-tracking`) and `events` appkit's package.
- R-BAUR-MR47: `*calls.Engine` MUST have the methods `Start(ctx context.Context)`, `Stop(ctx context.Context)`, `Hours(ctx context.Context, from time.Time) ([]Hour, error)`, `Look(ctx context.Context, from time.Time) ([]Hour, Google, error)`, `OpenTimes(ctx context.Context, starts []time.Time) (opened int, refused []time.Time, err error)`, `CloseTimes(ctx context.Context, starts []time.Time) (int, error)`, `Request(ctx context.Context, address string, r store.Request) (store.Booking, error)`, `Find(ctx context.Context, link string) (store.Booking, error)`, `FindFix(ctx context.Context, secret string) (store.Booking, error)`, `FindID(ctx context.Context, id string) (store.Booking, error)`, `Confirm(ctx context.Context, link string) (store.Booking, error)`, `Move(ctx context.Context, id string, start time.Time) (store.Booking, error)`, `SetLength(ctx context.Context, id string, minutes int) (store.Booking, error)`, `CancelLink(ctx context.Context, link string) (store.Booking, error)`, `CancelCall(ctx context.Context, id string) (store.Booking, error)` and `Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)`.
- R-BC2O-0IUW: `Engine.Hours` MUST return in order, from the time given on, every whole hour that is opened or that a call or a hold that stands takes, one that has begun only when a call is on it, each with the first of these states that applies: `Scheduled` with a call on it, `Held` with a hold, `Soon` when `SCHEDULER_NOTICE_DAYS` keeps it from being booked, and `Open`. `Booking` is the call or the hold, and nil in the other states, and `Busy` is false.
- R-BDAK-EALL: `Engine.Look` MUST return what `Hours` returns and, when Google answers what `google.Client.Busy` asks for the time from now to the end of the day `when.AheadDays` after today in the owner's zone, set `Busy` on each hour that one of those events overlaps, the event of that hour's own `Booking` left out, and add in its place, with the state `Empty` and `Busy` true, each hour that `when.Grid.CanOpen` allows, that is neither opened nor taken and that one of them overlaps.
- R-BEIG-S2CA: The `Calendar` and the `Gmail` of the `Google` that `Engine.Look` returns MUST each tell how the scheduler's last contact with that service went, its own reading and a request for a token the service needed included: `GoogleRefusing`, with the refusal as `Denied`, when Google refused the scheduler itself, `GoogleUnavailable` when no usable answer came, `GoogleUnknown` before the first contact of a run, and otherwise `GoogleWorking`, also when Google refused one email or one event alone.
- R-XB85-FUIW: An event that is added, changed, moved or deleted on the owner's calendar, that of a call among them, MUST leave every booking, opened hour and email as it would be without that, through a `Look`, the scheduler's next start and the moments the call's emails are due, and a visitor can still hold and confirm an opened hour it covers.
- R-BGY9-JLTO: Only `Look`, `OpenTimes`, `Move` and a `SetLength` that makes a call longer MUST ask Google what is on the owner's calendar, the operation `events.list` of `D11-trail`.
- R-XA09-22S7: With a call to come, nothing failed and nothing, that call's emails included, coming due within the next 12 hours, a running scheduler that nobody asks anything MUST, from its start on, begin no wait with `Config.After` that ends within those 12 hours and send no request to Google or campaigns.
- R-Z8GB-ACBD: Closing an hour MUST leave the hold or the call on it as it was, and the hold can still be confirmed.
- R-X8SC-OB1I: `Engine.OpenTimes` MUST open each of the hours given that is not open yet, that no call or hold takes and that no event `google.Client.Busy` returns, asked at that moment, overlaps, and return how many it opened and, as `refused` and in order of start, the others that were not open before; when Google refuses that reading or gives no usable answer, it opens none and returns `ErrUnread`.
- R-Z9O7-O422: A request that gets its hour MUST hold it with the visitor's details as `visitor.Clean` returns them and the zone the visitor was shown, send one `store.MailConfirm` to the address they typed, and put nothing on the owner's calendar.
- R-ZC40-FNJG: A request that holds nothing because its address already has another hold or a call to come MUST bring that booking's email again, `store.MailConfirm` for a hold and `store.MailAlready` for a call, and leave the booking as it was, the end of the hold included.
- R-ZDBW-TFA5: A **correction**, which is a request with the `Fix` of a hold that stands, MUST, when it gets its hour, replace that hold by a new one with a new `Link`, a new `Fix` and its two hours starting again, the old link then showing the booking as cancelled and confirming nothing; one that gets none leaves the hold as it was.
- R-ZEJT-770U: A hold MUST NOT lose its hour because midnight has since made that hour too soon: it can still be confirmed and its details corrected, while a correction that asks for another hour has to meet the notice.
- R-30V9-MY86: Confirming a hold that stands MUST, when Google does its part, make it a call with an event on the owner's calendar from its `Start` to its `End` and a Meet link of the event's own, which is the call's and is made then, not while the time was held.
- R-XG3Q-YXHO: When the owner's calendar refuses a confirmation or gives no usable answer, or Google makes no Meet link for the event, the confirmation MUST return `ErrUnavailable`, schedule nothing, send no email and leave the hold as it was, so that confirming again while it stands schedules the call once Google does its part.
- R-XHBN-CP8D: When Gmail refuses the `store.MailScheduled` of a hold being confirmed, for what the message is or because Google refuses the scheduler itself, the confirmation MUST return `ErrUnavailable`, schedule nothing, send the owner no email, take the event off the calendar at once and leave the hold as it was.
- R-BN1R-GGJ5: When Gmail gives no usable answer to the `store.MailScheduled` of a hold being confirmed, or none by `ConfirmWithin` after the confirmation began, timed by `Config.After`, the confirmation MUST schedule the call all the same and leave the email to the sender as one tried once.
- R-XEVU-L5QZ: A hold confirmed more than once, at the same time, after a confirmation that failed, after a restart or after the event an earlier try made was deleted, by the scheduler or the owner, MUST become one call with one event that stands, the one Meet link that event had from the first, one `store.MailScheduled` that Gmail answered with success for the visitor and one `store.MailOwnerScheduled` for the owner.
- R-EAB0-LJI4: A hold, a confirmation or a cancellation that a visitor has asked for MUST be carried through whether or not they close the page before the answer.
- R-BPHK-800J: `Engine.Move` MUST give a call to come the start given, also when that is the start it has, with the length and the Meet link it had, and return it: its event, put back when it was deleted, stands at the new time with the title and description `mails.Event` returns, the hours the call left are free, and it takes those of its new time, opened or not.
- R-BQPG-LRR8: Each `Move` that changes a call's start MUST bring the visitor one `store.MailMoved` with the new time and the owner no email, while a `Move` to the start the call has and a `SetLength` bring nobody one.
- R-BRXC-ZJHX: `Engine.SetLength` MUST give a call to come the length `minutes`, with the start and the Meet link it had, and return it: its event, put back when it was deleted, stands from that start to the new end with the title and description `mails.Event` returns, and the call takes the hours of that time and no other.
- R-X7KG-AJAT: `Move` and `SetLength` MUST leave the call and its event as they were, send no email and return the first of these that applies: `store.ErrNotFound` for an id no booking has; `ErrGone` for a booking that is no scheduled call; `ErrBegun` for a call that has begun; `ErrPast` for a start that is not to come or is no moment `when.Grid.Hour` returns in the owner's zone; `store.ErrTaken` when `Store.Change` would (`D04-store`); `ErrUnread` when Google refuses the reading of the calendar or gives no usable answer to it; and `ErrBusy` when an event that `google.Client.Busy` returns, other than the call's own, overlaps the time the call would have, for `SetLength` only the time it gains.
- R-33B2-EHPK: When Google does not take the change a `Move` or a `SetLength` makes to the event, the call MUST stay as it was, no email go out, and the method return `ErrRefused` when Google refused the change or the scheduler itself and `ErrUnsure` for every failure that matches `google.ErrUnavailable`.
- R-XCG1-TM9L: A visitor's request for a time or confirmation that comes while Google is being asked about a `Move` or a `SetLength` MUST be answered by the hours the call has once that `Move` or `SetLength` has ended.
- R-36YF-Q1XO: At the moment `store.RemindBefore` before its start, or once confirmed when that is later, a call to come MUST bring its visitor one `store.MailReminder`.
- R-34IY-S9G9: At the moment `store.StartingBefore` before its start, a call to come that was confirmed before then MUST bring its visitor one `store.MailStarting`.
- R-BZ8R-A5Y3: A `Move` that changes a call's start MUST bring its `store.MailReminder` and its `store.MailStarting` by the new start and not by the old, each also when one had gone out for the old start.
- R-386C-3TOD: When the moment of a call's `store.MailReminder` or `store.MailStarting` passed while the scheduler was stopped, or had passed for the new start when the call was moved, the email MUST go out once, at the scheduler's start or the move, but only until the call starts.
- R-35QV-616Y: A cancellation, by the visitor or the owner, of a call to come, or by the visitor of a hold, MUST stand at once, whether or not Google answers, and the event of a cancelled call, or of a hold that ended in any way but as a call, be taken off the owner's calendar as soon as the booking has ended and, while that fails, be tried again after the sender's delays (`D16-sender`) and at each start of the scheduler, with no limit of time, until it is gone.
- R-KFLJ-PZQU: Google MUST be asked to tell the guests of an event of its removal exactly while the booking's own `Start` is to come.
- R-RYD0-O4DK: A call that is cancelled MUST bring the owner one `store.MailOwnerCancelled`, and the visitor one `store.MailCancelled` when the owner cancelled it and no email when they did so themselves, while a hold the visitor gives up brings no email to anyone but the `store.MailScheduled` that a confirmation of it may be sending at that moment.
