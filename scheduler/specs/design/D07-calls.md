# D07-calls

The engine behind every door: what holding, confirming and cancelling a call do to the booking, its hour, the event on the owner's calendar and the emails. The visitor's calls, the owner's screen and the tools all act through it. It also does the work nobody asks for: reading the calendar, removing events, the reminder, following a call the owner moved, and the email 15 minutes before a call. What a caller is answered is said where that caller's door is designed.

## Hours

An hour is what the owner opened, or what a visitor has taken. The owner's calendar has a say in it: what he puts there takes away the hours it overlaps, and gives them back when it goes. One he marked as free or declined takes nothing. It never touches a call already scheduled, because the visitor has been promised that one. A call's own event counts as any other: moved or made longer, it takes the hours it covers where it stands now, from the first reading that finds it there, and no others. So does one a cancelled call or an ended hold has left behind while Google has yet to remove it: it still stands on his calendar, so its hour is not offered. Only the event of a hold takes nothing, since the hold has the hour already and its visitor may still correct their details.

A call the owner moved may stand off the hour or outside the hours he opened. It then takes every hour it touches. The tools list it, while his screen, which draws whole hours, does not show it.

Closing an hour is no way to cancel: the hold or the call on it stays, and the hour does not come back when that ends.

## Holding a time

The calendar is asked again at the moment a visitor asks for an hour, and once more when they confirm, since a conflict may be newer than the last reading. A hold puts nothing on the owner's calendar and brings him no email, and neither does its end: many are never confirmed. He is not told either when no opened time is left.

While the calendar gives no answer nothing is held, and while Gmail refuses the scheduler neither, since nobody could be told of the hold.

An address that already has a time gets no second one, whichever hour it asks for, unless the request corrects that very hold. The email it had is sent again, so that a person who lost it is helped, while whoever typed the address learns nothing.

A correction replaces the hold, whatever was corrected. So the email that went to a mistyped address opens a page that says cancelled, and its link confirms nothing. Midnight may have made an hour too soon since it was held, and that takes nothing from a visitor halfway through: the correction may keep the hour, and the hold can still be confirmed. A correction that asks for another hour is a new wish and has to meet the notice.

A visitor who leaves the page does not stop what they started. Closing a tab must not lose a call Google has already put on the calendar, nor read as Google failing.

## Confirming

Confirming puts the event on the owner's calendar, gets it a Meet link of its own, sends the visitor the email with the link, and only then schedules the call and sends the owner's notice. No link, no call: another link in its place would not be the one on the owner's calendar. When the calendar fails, the hold and its email stay good and pressing again is enough. An event an earlier try put there is found again by the booking's id, so there is never a second one.

A clear refusal of the visitor's email, whether Google refuses the message or the scheduler itself, fails the confirmation too: nobody should have a call whose link cannot reach them. The event is taken off the calendar at once, and nobody else is told of a call. The hold stands, so the visitor can press again: the same event is put back with the link it had, and the call is scheduled once Gmail takes the email. A Confirm is always tried, also while Gmail is known to refuse. If the event cannot be taken off at once, it goes when the hold ends, or serves the next Confirm.

No answer is no refusal. The email may have gone out, so the call is scheduled and the email waits and is tried again. Gmail has until 45 seconds after the Confirm began, because the visitor is waiting for the page and, after a refusal, the event has to be taken off before nginx gives up at 60.

A Confirm begun in time is seen through. When the hold's two hours run out meanwhile, the hold stands until the Confirm is answered, or the visitor could have the email for a call that was never scheduled. If nothing was scheduled, the hold ends with that answer. The start of its hour still ends a hold, so a visitor whose hour starts during the Confirm can have the email without a call. That is left so: with a notice of two days it hardly comes up outside a test. A Confirm that the scheduler's own end cut off makes none last longer.

While Gmail is taking that email, only the visitor's cancelling or the start of its hour ends the hold. A move onto its start waits for what comes of the email, no longer than Gmail has, and other waiting emails can wait with it for up to 45 seconds; the one 15 minutes before a call does not. A correction waits too. Once the call is scheduled there is no hold left to correct, so it counts as a new request: one with another address, for another hour, gets a hold beside the call. Both are left so, being seconds wide. So is a third: a hold past its two hours, whose Confirm ends at the very moment a move comes onto its start, can be recorded as taken though it had ended by itself.

When the calendar took the hour before the visitor confirmed, the hold ends and is marked so, and its links go on saying that the time was taken. The owner deleting the event of an earlier try means the same: he does not want that time. The visitor can pick another at once with the same address. An event the scheduler itself took off is told apart from that, but not when the answer to its removal was lost: the next Confirm then takes the hour for one the owner took back. That is left so.

So is another narrow case. When the scheduler dies after Gmail took the email and before the call is recorded, the visitor has an email for a time that is only held until they press Confirm again.

An event can outlive its hold in one narrow case, which is left so. When the answer to an insert is lost, the hold ends, its event is removed as not there, and only then Google applies the insert, the event stays on the owner's calendar with no booking behind it. He can delete it, and no visitor is told anything wrong.

## Cancelling

A cancellation stands at once, whoever makes it, and does not wait for Google. The event is taken off the calendar right after, usually within seconds, and otherwise tried again until it is gone, however long that takes. The hour stays taken until then. Once the hour has begun Google is asked to tell nobody: an old event may have the visitor as a guest, who needs no word about a call gone by. The event of a call that took place stays as its record.

A visitor who cancels while Gmail is taking the email of their Confirm still gets that one email, though the call is off: its links show it as cancelled, no call is scheduled and the event is taken off. That is left so. It is a matter of seconds, and recording a cancelled call instead would send the owner two emails about nothing.

Only the cancel link and the owner cancel a call, and nothing does once it has begun, the owner deleting its event included. What a visitor does in a calendar of their own cancels nothing.

## When the owner changes the event

Deleting a call's event cancels the call as his, at the next pass and without the wait a move has. Only Google saying that the event is gone counts; a refusal or an outage says nothing about it.

Moving it moves the call. The visitor is emailed the new time, and from then on it is the call's time everywhere: on the visitor's pages, behind the cancel link, in the calendar links, in the tools and in every email. The hour the call had is free again. The event keeps its Meet link, and so does the call. The owner gets no email about what he did himself.

A move is followed 15 minutes after it was first seen, so that a slip can be undone: moved back within that time, it brings nobody an email. Another move begins the 15 minutes again, and a restart does not. The new time is blocked from the first reading that finds it, while the call keeps its old time, and the emails due for it still go, until the move is followed. There is no wait when either start is 15 minutes away or less, since the visitor would be told too late. A call moved again later brings another email, but while one still waits there is no second: it tells the latest time.

The event may go anywhere to come, also outside the open hours, off the hour or beyond the days that can be opened. A move to a time gone by, or after the call's own start, is not followed. Neither is an event made an all-day one: it has no start to tell the visitor, though it blocks its day. A changed length alone changes only what is blocked. The calendar links and the time a call counts as under way stay one hour, since the length is not kept.

Two calls cannot start at the same time, so a move to the start of another call waits until that one is gone. Two calls swapped for one another never settle by themselves; the owner has to move one of them elsewhere first. A hold gives way: it ends as one whose time was taken.

## The pass

The calendar is read, as far ahead as hours can be opened, when the scheduler starts and every two minutes after that, and the work that waits is done with it. An email a person's action causes does not wait for it, so a visitor has the confirmation in seconds. What was read is trusted for ten minutes only and is not kept over a restart, since old busy times must not be believed and a start reads them again within seconds.

The busy times up to the last day hours can be opened are all that is kept of the calendar between readings, and each new reading replaces them. Waiting emails are made and sent one at a time, and so are those of the round 15 minutes before a call.

## Emails that wait

An email that fails is tried again after a delay that grows to an hour, until it is sent or has no point any more. What has a point is judged when it is sent, not when it was caused: nobody is asked to confirm a hold that has ended or reminded of a call that was cancelled. The owner's notice of a new call goes out even when the call was cancelled meanwhile, so that the notice of the cancellation makes sense to him.

An email Gmail took may be sent twice when the scheduler dies before it has noted so, or when the answer was lost. Gmail's send has no key that would prevent it, and the other order would lose the email instead.

When Gmail refuses a waiting scheduled email or one with a new time for what it is, such as an address it will not take, the owner is shown on that call that the visitor was not sent it, so that he can call or write. The email is still tried again, in case Gmail changes its mind. The mark goes as soon as any email with the call's time and link was sent.

A waiting email of a kind this release does not know, left by another one, is dropped.

An address that asks again and has a call is sent the scheduled email as a kind of its own, `store.MailAlready`, because it must neither hold back the reminder nor set that mark. Once it went out, a first scheduled email or one with a new time still waiting is needless and is dropped, and so is one Gmail refused once the reminder went out.

The reminder goes out the day before, by the visitor's own calendar, and after the scheduled email and any with a new time, so that a visitor gets them in order. A call confirmed on its own day gets none. It does not wait for one of these that Gmail refused: the reminder may be the first to bring the link. A call that got a new time gets a reminder for that one too, even if it had one for the old.

## The email 15 minutes before a call

`store.MailStarting` brings the link once more when the visitor looks for it. It is of use for 15 minutes only, so it has a round of its own every 30 seconds, waits for nothing else, and is tried whatever Gmail said a moment ago, without a growing delay. A late one serves as well, one after the start would not. The time that counts is the call's own, which an event the owner moved changes only once the move is followed. The new start then gets an email of its own, even if one went out for the old. The calendar has no part in it, so an event the owner deleted in the last two minutes may still bring its visitor the email.

A call confirmed later than 15 minutes before its start gets none, since its scheduled email has just brought the link. One that an earlier release confirmed without recording when is not taken for a late one.

When nobody knows whether one went out it is tried once more and then left: two are better than none, and more would only trouble the visitor. One that surely did not go counts for nothing, so an outage, however long, uses up none of the two. Each start a call is given has two of its own. An ordinary restart sends none twice, because an email Google is taking when the scheduler stops is seen through; only a crash, or a stop that cuts the sending off, leaves its fate unknown.

Once it was sent, the visitor has the link and has been reminded, so a scheduled email, one with a new time or a reminder still waiting is dropped. One already on its way at that moment may still arrive, because making the one wait for the other could hold up the one that matters more. The scheduled email sent again stays, because the visitor asked for it. A call cancelled in the seconds in which the email is being sent still gets it.

## When Google refuses

The state of Google is one word for the owner and his agents, and decides whether visitors are offered hours. Gmail needs a memory of its own, because the calendar can go on answering while Gmail refuses, as when the Gmail API is turned off. The scheduler's access allows no question that would test Gmail without sending something, so the refused email is the test: it is tried again and again, and the refusal ends when Gmail takes one. If the email stops being wanted first, or was that of a Confirm, which then does not wait, nothing is left to test with, the refusal is taken to have ended within two passes, and the next email finds out. Another email that is due and gets no answer keeps it standing meanwhile.

A refusal changes nothing that was agreed. Emails and removals wait without a growing delay, because every one of them is stopped alike and each should go as soon as it stops. Nobody has to restart anything.

An outage of Gmail alone does not close the calendar: the email is late and its own retries send it. Neither does a message Gmail refuses for what it is, or a stranger could close the calendar with a bad address, nor a Meet link Google does not make, which concerns that one call.

## REQUIREMENTS

- R-LUK6-PW3J: The `internal/calls` package MUST export the duration constants `Every = 2 * time.Minute`, `StartingEvery = 30 * time.Second`, `Fresh = 10 * time.Minute`, `RemindBefore = 24 * time.Hour`, `MoveAfter = 15 * time.Minute` and `ConfirmWithin = 45 * time.Second`; the string constants `Open = "open"`, `Soon = "soon"`, `Held = "held"`, `Scheduled = "scheduled"`, `Blocked = "blocked"`, `GoogleUnknown = "unknown"`, `GoogleWorking = "working"`, `GoogleRefusing = "refusing"` and `GoogleUnavailable = "unavailable"`; and the non-nil error `ErrUnavailable`.
- R-HOD3-JSO9: The `internal/calls` package MUST export `type Config struct { Store *store.Store; Google *google.Client; Campaigns *campaigns.Client; Settings settings.Settings; Telemetry *telemetry.Writer; Now func() time.Time; After func(d time.Duration) <-chan time.Time }`, `type Engine`, `func New(cfg Config) *Engine` and `type Hour struct { Start time.Time; State string; Opened bool; Booking *store.Booking }`, each struct with exactly these fields in this order, `campaigns` being `internal/campaigns` (`D15-tracking`).
- R-HPKZ-XKEY: The `internal/calls` package MUST export `type Google struct { State string; Denied *google.DeniedError }`, with exactly these fields in this order, and `*calls.Engine` MUST have the methods `Start(ctx context.Context)`, `Stop(ctx context.Context)`, `Ready() bool`, `Google() Google`, `Hours(ctx context.Context, from time.Time) ([]Hour, error)`, `OpenTimes(ctx context.Context, starts []time.Time) (int, error)`, `CloseTimes(ctx context.Context, starts []time.Time) (int, error)`, `Request(ctx context.Context, address string, r store.Request) (store.Booking, error)`, `Find(ctx context.Context, link string) (store.Booking, error)`, `FindFix(ctx context.Context, secret string) (store.Booking, error)`, `Confirm(ctx context.Context, link string) (store.Booking, error)`, `CancelLink(ctx context.Context, link string) (store.Booking, error)`, `CancelCall(ctx context.Context, id string) (store.Booking, error)` and `Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)`.
- R-JDSN-V3RB: Scheduler's design defines a **pass** as one reading of the owner's calendar, from now to the end of the day `when.AheadDays` after today in his zone, and the work that follows it; one MUST begin when the scheduler starts and another `Every` after each has ended, whatever Google answers.
- R-Z4SM-513A: `Engine.Hours` MUST return in order, from the time given on, every hour that is opened or taken, one that has begun only when a call is on it, each with the first of these states that applies: `Scheduled` with a call on it; `Held` with a hold that stands; `Blocked` while an event on the owner's calendar blocks it or the event of a booking that has ended is still to be removed; `Soon` when `SCHEDULER_NOTICE_DAYS` keeps it from being booked; and `Open`. `Booking` is the call or the hold, and nil in every other state.
- R-IZZD-5A12: An event on the owner's calendar that takes time, but for that of a hold that stands, MUST block every hour it overlaps where it stands now, the event of a call and that of a booking that has ended among them, from the first pass that finds it so until the first that finds it so no more or until the scheduler has taken it off the calendar itself.
- R-PX8Y-N1BU: The event of a hold that stands MUST block no hour.
- R-PYGV-0T2J: The event of a hold that a correction replaced MUST NOT keep the new hold from being made or confirmed.
- R-Z8GB-ACBD: Closing an hour MUST leave the hold or the call on it as it was, and the hold can still be confirmed.
- R-Z9O7-O422: A request that gets its hour MUST hold it with the visitor's details as `visitor.Clean` returns them and the zone the visitor was shown, send one `store.MailConfirm` to the address they typed, and put nothing on the owner's calendar.
- R-ZAW4-1VSR: The owner MUST get no email when a time is held, when a hold ends in any way but as a call, or when no opened time is left.
- R-ZC40-FNJG: A request that holds nothing because its address already has another hold or a call to come MUST bring that booking's email again, `store.MailConfirm` for a hold and `store.MailAlready` for a call, and leave the booking as it was, the end of the hold included.
- R-ZDBW-TFA5: A **correction**, which is a request with the `Fix` of a hold that stands, MUST, when it gets its hour, replace that hold by a new one with a new `Link`, a new `Fix` and its two hours starting again, the old link then showing the booking as cancelled and confirming nothing; one that gets none leaves the hold as it was.
- R-ZEJT-770U: A hold MUST NOT lose its hour because midnight has since made that hour too soon: it can still be confirmed and its details corrected, while a correction that asks for another hour has to meet the notice.
- R-ZFRP-KYRJ: Confirming a hold whose hour nothing on the owner's calendar, asked at that moment, blocks MUST, when Google does its part, make it a call with an event on that calendar for its hour and a Meet link of the event's own, which is the call's and is made then, not while the time was held.
- R-G282-9N43: Confirming a hold whose hour an event blocks on the calendar, asked at that moment, or whose own event an earlier try made and the owner deleted, MUST schedule nothing, send no email, leave the address free to hold another hour at once and end the hold with `Booking.Taken` true, which its link goes on showing after the hour and after a restart too.
- R-JTNC-U4EC: When the owner's calendar refuses a confirmation or gives no usable answer, or Google makes no Meet link for the event, the confirmation MUST schedule nothing, send no email and leave the hold as it was, so that confirming again while it stands schedules the call once Google does its part.
- R-N18O-3V1U: When Gmail refuses the `store.MailScheduled` of a hold being confirmed, for what the message is or because Google refuses the scheduler itself, the confirmation MUST schedule nothing, send the owner no email, take the event off the calendar at once and leave the hold as it was.
- R-N2GK-HMSJ: Confirming a hold again after such a refusal, while it stands and nothing blocks its hour, MUST put the same event back on the calendar with the one Meet link it had and, once Gmail takes the `store.MailScheduled`, schedule the call.
- R-J3N2-AL95: When Gmail gives no usable answer to the `store.MailScheduled` of a hold being confirmed, the confirmation MUST schedule the call all the same, and the email waits as one that has failed once.
- R-M1VL-0IJP: Gmail not having answered `ConfirmWithin` after a confirmation began, timed by `Config.After`, MUST count for that confirmation as no usable answer.
- R-PYQA-AMGP: A confirmation begun while its hold stands MUST be carried through as that of a hold that stands, scheduling the call when Google does its part, although `store.HoldFor` after the hold was made comes before the confirmation is answered, unless the hold is cancelled or its hour starts meanwhile.
- R-CZMG-W6GR: A hold that becomes a call, however often it is confirmed, at the same time, after a restart or after an answer about the calendar was lost, MUST have one event with one Meet link and bring the visitor one `store.MailScheduled` and the owner one `store.MailOwnerScheduled`.
- R-EAB0-LJI4: A hold, a confirmation or a cancellation that a visitor has asked for MUST be carried through whether or not they close the page before the answer.
- R-ZI7I-CI8X: An email that a hold, a confirmation, a cancellation or a request from an address that already has a booking causes MUST go out at once, waiting neither for the next pass nor for anybody's approval.
- R-M33H-EAAE: A waiting email, which a `store.MailStarting` never is and the `store.MailScheduled` of a confirmation is only once the call is scheduled, that Gmail does not take, without refusing the scheduler itself, MUST be tried again after a delay that doubles from 2 minutes up to an hour, after a restart too, until it is sent or dropped, and meanwhile keeps no other email that is due from being sent.
- R-ZKNB-41QB: Google refusing the scheduler itself MUST undo nothing that was agreed: it makes no call cancelled and no email that is still wanted dropped or put off, and the first pass after it stops sends the emails it held up and removes the events still to be removed, with nobody restarting anything.
- R-M4BD-S213: A waiting email MUST be dropped unsent once the hour of its booking has begun.
- R-M5JA-5TRS: A waiting `store.MailConfirm` MUST be dropped unsent once its hold has ended.
- R-M6R6-JLIH: A waiting `store.MailScheduled`, `store.MailMoved`, `store.MailAlready` or `store.MailReminder` MUST be dropped unsent once its call is cancelled.
- R-M7Z2-XD96: A waiting `store.MailReminder` MUST be dropped unsent once the call is no longer tomorrow in the visitor's zone.
- R-M96Z-B4ZV: A waiting email of a kind this release does not have MUST be dropped unsent.
- R-MAEV-OWQK: A call to come MUST bring its visitor one `store.MailReminder` for its start, and one for each start that following a move gives it, by the first pass that finds that start at most `RemindBefore` ahead, on the day after today in the visitor's zone, and with no `store.MailScheduled` or `store.MailMoved` of the call still waiting but one that Gmail has refused for what the message is.
- R-MBMS-2OH9: A call MUST bring its visitor a `store.MailStarting` for its own start, and one for each start that following a move gives it, within a minute after the moment `store.StartingBefore` before that start, or after the move was followed when that is later, while the scheduler runs and Gmail takes it, whatever release scheduled the call and whatever became of its other emails; a call cancelled before then, or known to have been confirmed after that moment, brings none, and an ordinary restart brings no second.
- R-FVGT-K4WF: A `store.MailStarting` that is known not to have been sent MUST be tried again at least every minute until the call starts, however often it failed and while Gmail refuses the scheduler too, and never after the start.
- R-MCUO-GG7Y: A `store.MailStarting` of which it is not known whether it went out, after a crash too, MUST be tried again while the call is still to come, but no more once that has happened twice for the same start, so that a visitor gets two at most for each start.
- R-ME2K-U7YN: Once the `store.MailStarting` for the start a call has was sent, its `store.MailScheduled`, its `store.MailMoved` and its `store.MailReminder` MUST NOT go out any more while it keeps that start, unless one was already on its way.
- R-MFAH-7ZPC: `Booking.NotSent` MUST be true of a call from the time Gmail refuses its `store.MailScheduled` or its `store.MailMoved` for what the message is until an email with the call's time and Meet link was sent to its visitor, and neither an outage, a refusal of the scheduler itself nor a `store.MailAlready` that fails sets it.
- R-G2S7-URCL: A cancellation, by the visitor or the owner, of a call to come, or by the visitor of a hold, MUST stand at once, whether or not Google answers.
- R-JA6W-JJBA: The event of a cancelled call, or of a hold that ended in any way but as a call, MUST be taken off the owner's calendar, right after a cancellation and otherwise by the next pass, and its removal tried again at each pass until it is gone, after its hour has begun too; until then the hour stays taken.
- R-KFLJ-PZQU: Google MUST be asked to tell the guests of an event of its removal exactly while the booking's own `Start` is to come.
- R-RYD0-O4DK: A call that is cancelled MUST bring the owner one `store.MailOwnerCancelled`, and the visitor one `store.MailCancelled` when the owner cancelled it and no email when they did so themselves, while a hold the visitor gives up brings no email to anyone but the `store.MailScheduled` that a confirmation of it may be sending at that moment.
- R-KGTG-3RHJ: A call to come whose event the owner deleted MUST be cancelled by the next pass that reads the calendar, with the emails of a call he cancels.
- R-KI1C-HJ88: A call MUST NOT be cancelled because another event comes to its hour, because Google refuses the scheduler or gives no usable answer about its event, or because the owner marked the event as free or moved it to any other time.
- R-N3OG-VEJ8: Scheduler's design defines a **move** as the event of a call to come standing at a start that is not the call's own and is still to come, and **following** it as making that start the call's own; a move MUST be followed by the first pass at least `MoveAfter` after the first pass that found the event at that start, a restart in between or not, and by none before, when both starts are further ahead than that and no other call has the new one; found elsewhere in between, the event begins the wait anew.
- R-J179-J1RR: A move to a start no other call has MUST be followed, without that wait, by the first pass that finds the call's own start or the event's at most `MoveAfter` ahead.
- R-N649-MY0M: Until its move is followed a call MUST keep its own `Start`, for the hour it takes and in every email.
- R-N7C6-0PRB: Following a move MUST make the event's start the call's `Start` for everything that comes after, and free the hour the call had.
- R-N8K2-EHI0: Following a move MUST leave the event where the owner put it and the call's Meet link as it was.
- R-MLDZ-4UET: An event found back at the call's own start before its move was followed MUST leave the call as it was and bring nobody an email.
- R-PZOR-EKT8: A call whose event only got another length MUST keep its `Start`, and nobody gets an email of it.
- R-Q0WN-SCJX: A call whose event became an all-day one MUST keep its `Start`, and nobody gets an email of it.
- R-Q24K-64AM: A call whose event was moved to a start gone by, or was moved once the call had begun, MUST keep its `Start`, and nobody gets an email of it.
- R-SU5M-DBMJ: A move to the start of another call MUST NOT be followed while that call stands, but by the first pass that finds it gone and the wait over.
- R-SVDI-R3D8: A move MUST be followed as any other when the event overlaps another call's hour without having its start.
- R-MP1O-A5MW: Following a move to the start of a hold MUST end that hold with `Booking.Taken` true and send its visitor no email.
- R-Q3CG-JW1B: Following a move MUST bring the visitor one `store.MailMoved` and the owner no email.
- R-Q5S9-BFIP: While a `store.MailMoved` of a call still waits, following a further move MUST bring no second one, and the one that waits tells the time the call has when it is sent.
- R-MRHH-1P4A: `Engine.Google` MUST give `GoogleRefusing`, with the refusal as `Denied`, while Google refuses the scheduler itself for the calendar, before a pass has read it too.
- R-MSPD-FGUZ: `Engine.Google` MUST give `GoogleRefusing`, with the refusal as `Denied`, while Google refuses the scheduler itself for Gmail, whether the calendar answers or not.
- R-MTX9-T8LO: `Engine.Google` MUST give `GoogleUnavailable` while the calendar gives no usable answer and Google does not refuse the scheduler, before a pass has read the calendar too.
- R-MV56-70CD: `Engine.Google` MUST give `GoogleUnknown` from the start of the scheduler until a pass has read the calendar, while Google neither refuses the scheduler nor leaves the calendar without a usable answer.
- R-MWD2-KS32: `Engine.Google` MUST give `GoogleUnavailable` when a pass has read the calendar but none within `Fresh`, while Google does not refuse the scheduler.
- R-MXKY-YJTR: `Engine.Google` MUST give `GoogleWorking` when a pass has read the calendar within `Fresh`, the calendar has not failed to answer since and Google does not refuse the scheduler, and neither an outage of Gmail nor anything that concerns one email or one event alone ends it.
- R-N00R-Q3B5: `Engine.Ready` MUST be true exactly while the state `Engine.Google` gives is `GoogleWorking`.
