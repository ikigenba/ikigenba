# D07-calls

The engine behind every door: what holding, confirming and cancelling a call do to the booking, its hour, the event on the owner's calendar and the emails. The visitor's calls, the owner's screen and the tools all act through it. It also does the work nobody asks for: reading the calendar, removing events, the reminder and the email 15 minutes before a call. What a caller is answered is said where that caller's door is designed.

## Hours

An hour is what the owner opened, or what a visitor has taken. The owner's calendar has a say in it: what he puts there takes away the hours it overlaps, and gives them back when it goes. One he marked as free or declined takes nothing. It never touches a call already scheduled, because the visitor has been promised that one. The scheduler's own event takes no other hour away when the owner moves it. Only once the booking's own hour has begun does an event he moved to later count as any other. That includes one a cancelled call or an ended hold has left behind while Google has yet to remove it: it still stands on his calendar, so its hour is not offered.

Closing an hour is no way to cancel: the hold or the call on it stays, and the hour does not come back when that ends.

## Holding a time

The calendar is asked again at the moment a visitor asks for an hour, and once more when they confirm, since a conflict may be newer than the last reading. A hold puts nothing on the owner's calendar and brings him no email, and neither does its end: many are never confirmed. He is not told either when no opened time is left.

While the calendar gives no answer nothing is held, and while Gmail refuses the scheduler neither, since nobody could be told of the hold.

An address that already has a time gets no second one, whichever hour it asks for, unless the request corrects that very hold. The email it had is sent again, so that a person who lost it is helped, while whoever typed the address learns nothing.

A correction replaces the hold, whatever was corrected. So the email that went to a mistyped address opens a page that says cancelled, and its link confirms nothing. Midnight may have made an hour too soon since it was held, and that takes nothing from a visitor halfway through: the correction may keep the hour, and the hold can still be confirmed. A correction that asks for another hour is a new wish and has to meet the notice.

A visitor who leaves the page does not stop what they started. Closing a tab must not lose a call Google has already put on the calendar, nor read as Google failing.

## Confirming

Confirming puts the event on the owner's calendar, gets it a Meet link of its own and sends two emails, the visitor's with the link and the owner's notice. No link, no call: another link in its place would not be the one on the owner's calendar. Gmail has no say in it: the visitor has the hold and is there to press the button, so the call is scheduled and its emails go out once Gmail takes them. When Google fails, the hold and its email stay good and pressing again is enough. An event an earlier try put there is found again by the booking's id, so there is never a second one.

When the calendar took the hour before the visitor confirmed, the hold ends and is marked so, and its links go on saying that the time was taken. The owner deleting the event of an earlier try means the same: he does not want that time. The visitor can pick another at once with the same address.

An event can outlive its hold in one narrow case, which is left so. When the answer to an insert is lost, the hold ends, its event is removed as not there, and only then Google applies the insert, the event stays on the owner's calendar with no booking behind it. He can delete it, and no visitor is told anything wrong.

## Cancelling

A cancellation stands at once, whoever makes it, and does not wait for Google. The event is taken off the calendar right after, usually within seconds, and otherwise tried again until it is gone, however long that takes. The hour stays taken until then. Once the hour has begun Google is asked to tell nobody: an old event may have the visitor as a guest, who needs no word about a call gone by. The event of a call that took place stays as its record.

Only the cancel link and the owner cancel a call, and nothing does once it has begun, the owner deleting its event included. What a visitor does in a calendar of their own cancels nothing.

## When the owner changes the event

Deleting a call's event cancels the call as his. Only Google saying that the event is gone counts; a refusal or an outage says nothing about it.

Moving it changes nothing for the visitor, who was promised the first time. The scheduler neither moves the event back nor changes the call: it tells the owner once of each start a pass finds it moved to, and he does one or the other. While a notice of a move still waits there is no second one: it names the last start when it goes out. A changed length alone is no move. The event keeps its Meet link, and so does the call.

## The pass

The calendar is read, as far ahead as hours can be opened, when the scheduler starts and every two minutes after that, and the work that waits is done with it. An email a person's action causes does not wait for it, so a visitor has the confirmation in seconds. What was read is trusted for ten minutes only and is not kept over a restart, since old busy times must not be believed and a start reads them again within seconds.

The busy times up to the last day hours can be opened are all that is kept of the calendar between readings, and each new reading replaces them. Waiting emails are made and sent one at a time, and so are those of the round 15 minutes before a call.

## Emails that wait

An email that fails is tried again after a delay that grows to an hour, until it is sent or has no point any more. What has a point is judged when it is sent, not when it was caused: nobody is asked to confirm a hold that has ended or reminded of a call that was cancelled. The owner's notice of a new call goes out even when the call was cancelled meanwhile, so that the notice of the cancellation makes sense to him.

An email Gmail took may be sent twice when the scheduler dies before it has noted so, or when the answer was lost. Gmail's send has no key that would prevent it, and the other order would lose the email instead.

When Gmail refuses the scheduled email for what it is, such as an address it will not take, the owner is shown on that call that the visitor was not sent the link, so that he can call or write. The email is still tried again, in case Gmail changes its mind. The mark goes as soon as any email with the link was sent.

An address that asks again and has a call is sent the scheduled email as a kind of its own, `store.MailAlready`, because it must neither hold back the reminder nor set that mark. Once it went out, a first scheduled email still waiting is needless and is dropped, and so is one Gmail refused once the reminder went out.

The reminder goes out the day before, by the visitor's own calendar, and after the scheduled email, so that a visitor who confirms late gets them in order. A call confirmed on its own day gets none. It does not wait for a scheduled email Gmail refused: the reminder may be the first to bring the link.

## The email 15 minutes before a call

`store.MailStarting` brings the link once more when the visitor looks for it. It is of use for 15 minutes only, so it has a round of its own every 30 seconds, waits for nothing else, and is tried whatever Gmail said a moment ago, without a growing delay. A late one serves as well, one after the start would not. The time that counts is the visitor's own, also when the owner moved the event. The calendar has no part in it, so an event the owner deleted in the last two minutes may still bring its visitor the email.

A call confirmed later than 15 minutes before its start gets none, since its scheduled email has just brought the link. One that an earlier release confirmed without recording when is not taken for a late one.

When nobody knows whether one went out it is tried once more and then left: two are better than none, and more would only trouble the visitor. One that surely did not go counts for nothing, so an outage, however long, uses up none of the two. An ordinary restart sends none twice, because an email Google is taking when the scheduler stops is seen through; only a crash, or a stop that cuts the sending off, leaves its fate unknown.

Once it was sent, the visitor has the link and has been reminded, so a scheduled email or a reminder still waiting is dropped. One already on its way at that moment may still arrive, because making the one wait for the other could hold up the one that matters more. The scheduled email sent again stays, because the visitor asked for it. A call cancelled in the seconds in which the email is being sent still gets it.

## When Google refuses

The state of Google is one word for the owner and his agents, and decides whether visitors are offered hours. Gmail needs a memory of its own, because the calendar can go on answering while Gmail refuses, as when the Gmail API is turned off. The scheduler's access allows no question that would test Gmail without sending something, so the refused email is the test: it is tried again and again, and the refusal ends when Gmail takes one. If the email stops being wanted first, nothing is left to test with, the refusal is taken to have ended within two passes, and the next email finds out. Another email that is due and gets no answer keeps it standing meanwhile.

A refusal changes nothing that was agreed. Emails and removals wait without a growing delay, because every one of them is stopped alike and each should go as soon as it stops. Nobody has to restart anything.

An outage of Gmail alone does not close the calendar: the email is late and its own retries send it. Neither does a message Gmail refuses for what it is, or a stranger could close the calendar with a bad address, nor a Meet link Google does not make, which concerns that one call.

## REQUIREMENTS

- R-CC76-UA7G: The `internal/calls` package MUST export the duration constants `Every = 2 * time.Minute`, `StartingEvery = 30 * time.Second`, `Fresh = 10 * time.Minute` and `RemindBefore = 24 * time.Hour`; the string constants `Open = "open"`, `Soon = "soon"`, `Held = "held"`, `Scheduled = "scheduled"`, `Blocked = "blocked"`, `GoogleUnknown = "unknown"`, `GoogleWorking = "working"`, `GoogleRefusing = "refusing"` and `GoogleUnavailable = "unavailable"`; and the non-nil error `ErrUnavailable`.
- R-HOD3-JSO9: The `internal/calls` package MUST export `type Config struct { Store *store.Store; Google *google.Client; Campaigns *campaigns.Client; Settings settings.Settings; Telemetry *telemetry.Writer; Now func() time.Time; After func(d time.Duration) <-chan time.Time }`, `type Engine`, `func New(cfg Config) *Engine` and `type Hour struct { Start time.Time; State string; Opened bool; Booking *store.Booking }`, each struct with exactly these fields in this order, `campaigns` being `internal/campaigns` (`D15-tracking`).
- R-HPKZ-XKEY: The `internal/calls` package MUST export `type Google struct { State string; Denied *google.DeniedError }`, with exactly these fields in this order, and `*calls.Engine` MUST have the methods `Start(ctx context.Context)`, `Stop(ctx context.Context)`, `Ready() bool`, `Google() Google`, `Hours(ctx context.Context, from time.Time) ([]Hour, error)`, `OpenTimes(ctx context.Context, starts []time.Time) (int, error)`, `CloseTimes(ctx context.Context, starts []time.Time) (int, error)`, `Request(ctx context.Context, address string, r store.Request) (store.Booking, error)`, `Find(ctx context.Context, link string) (store.Booking, error)`, `FindFix(ctx context.Context, secret string) (store.Booking, error)`, `Confirm(ctx context.Context, link string) (store.Booking, error)`, `CancelLink(ctx context.Context, link string) (store.Booking, error)`, `CancelCall(ctx context.Context, id string) (store.Booking, error)` and `Trackings(ctx context.Context, codes []string) (map[string]campaigns.Tracking, error)`.
- R-JDSN-V3RB: Scheduler's design defines a **pass** as one reading of the owner's calendar, from now to the end of the day `when.AheadDays` after today in his zone, and the work that follows it; one MUST begin when the scheduler starts and another `Every` after each has ended, whatever Google answers.
- R-Z4SM-513A: `Engine.Hours` MUST return in order, from the time given on, every hour that is opened or taken, one that has begun only when a call is on it, each with the first of these states that applies: `Scheduled` with a call on it; `Held` with a hold that stands; `Blocked` while an event on the owner's calendar blocks it or the event of a booking that has ended is still to be removed; `Soon` when `SCHEDULER_NOTICE_DAYS` keeps it from being booked; and `Open`. `Booking` is the call or the hold, and nil in every other state.
- R-Z78E-WKKO: An event on the owner's calendar that takes time MUST block every hour it overlaps, from the first pass that finds it until the first that finds it gone, but the event the scheduler itself put there for a booking whose hour is still to come blocks none, wherever the owner has moved it.
- R-Z8GB-ACBD: Closing an hour MUST leave the hold or the call on it as it was, and the hold can still be confirmed.
- R-Z9O7-O422: A request that gets its hour MUST hold it with the visitor's details as `visitor.Clean` returns them and the zone the visitor was shown, send one `store.MailConfirm` to the address they typed, and put nothing on the owner's calendar.
- R-ZAW4-1VSR: The owner MUST get no email when a time is held, when a hold ends in any way but as a call, or when no opened time is left.
- R-ZC40-FNJG: A request that holds nothing because its address already has another hold or a call to come MUST bring that booking's email again, `store.MailConfirm` for a hold and `store.MailAlready` for a call, and leave the booking as it was, the end of the hold included.
- R-ZDBW-TFA5: A **correction**, which is a request with the `Fix` of a hold that stands, MUST, when it gets its hour, replace that hold by a new one with a new `Link`, a new `Fix` and its two hours starting again, the old link then showing the booking as cancelled and confirming nothing; one that gets none leaves the hold as it was.
- R-ZEJT-770U: A hold MUST NOT lose its hour because midnight has since made that hour too soon: it can still be confirmed and its details corrected, while a correction that asks for another hour has to meet the notice.
- R-ZFRP-KYRJ: Confirming a hold whose hour nothing on the owner's calendar, asked at that moment, blocks MUST, when Google does its part, make it a call with an event on that calendar for its hour and a Meet link of the event's own, which is the call's and is made then, not while the time was held.
- R-G282-9N43: Confirming a hold whose hour an event blocks on the calendar, asked at that moment, or whose own event an earlier try made and the owner deleted, MUST schedule nothing, send no email, leave the address free to hold another hour at once and end the hold with `Booking.Taken` true, which its link goes on showing after the hour and after a restart too.
- R-JTNC-U4EC: When the owner's calendar refuses a confirmation or gives no usable answer, or Google makes no Meet link for the event, the confirmation MUST schedule nothing, send no email and leave the hold as it was, so that confirming again while it stands schedules the call once Google does its part.
- R-ZGZL-YQI8: While Gmail alone refuses the scheduler or gives no answer, confirming a hold MUST schedule the call all the same, and its emails wait.
- R-CZMG-W6GR: A hold that becomes a call, however often it is confirmed, at the same time, after a restart or after an answer about the calendar was lost, MUST have one event with one Meet link and bring the visitor one `store.MailScheduled` and the owner one `store.MailOwnerScheduled`.
- R-EAB0-LJI4: A hold, a confirmation or a cancellation that a visitor has asked for MUST be carried through whether or not they close the page before the answer.
- R-ZI7I-CI8X: An email that a hold, a confirmation, a cancellation or a request from an address that already has a booking causes MUST go out at once, waiting neither for the next pass nor for anybody's approval.
- R-ZJFE-Q9ZM: An email other than `store.MailStarting` that Gmail does not take, without refusing the scheduler itself, MUST be tried again after a delay that doubles from 2 minutes up to an hour, after a restart too, until it is sent or dropped, and meanwhile keeps no other email that is due from being sent.
- R-ZKNB-41QB: Google refusing the scheduler itself MUST undo nothing that was agreed: it makes no call cancelled and no email that is still wanted dropped or put off, and the first pass after it stops sends the emails it held up and removes the events still to be removed, with nobody restarting anything.
- R-ZLV7-HTH0: A waiting email that has lost its point MUST be dropped unsent: any once its hour has begun; a `store.MailConfirm` once its hold has ended; a `store.MailScheduled`, `store.MailAlready`, `store.MailReminder` or `store.MailOwnerMoved` once its call is cancelled; a `store.MailReminder` once the call is no longer tomorrow in the visitor's zone; and a `store.MailOwnerMoved` once the event is back at the call's own time.
- R-ZOB0-9CYE: A call to come MUST bring its visitor one `store.MailReminder`, by the first pass that finds it at most `RemindBefore` ahead, on the day after today in the visitor's zone, and with no `store.MailScheduled` of it still waiting but one that Gmail has refused for what the message is.
- R-ZPIW-N4P3: A call MUST bring its visitor a `store.MailStarting` within a minute after the moment `store.StartingBefore` before its own start, while the scheduler runs and Gmail takes it, whatever release scheduled the call and whatever became of its other emails; a call cancelled before then, or known to have been confirmed after that moment, brings none, and an ordinary restart brings no second.
- R-FVGT-K4WF: A `store.MailStarting` that is known not to have been sent MUST be tried again at least every minute until the call starts, however often it failed and while Gmail refuses the scheduler too, and never after the start.
- R-ZQQT-0WFS: A `store.MailStarting` of which it is not known whether it went out, after a crash too, MUST be tried again while the call is still to come, but no more once that has happened twice, so that a visitor gets two at most.
- R-ZRYP-EO6H: Once the `store.MailStarting` of a call was sent, its `store.MailScheduled` and its `store.MailReminder` MUST NOT go out any more, unless one was already on its way.
- R-ZT6L-SFX6: `Booking.NotSent` MUST be true of a call from the time Gmail refuses its `store.MailScheduled` for what the message is until an email with the call's Meet link was sent to its visitor, and neither an outage, a refusal of the scheduler itself nor a `store.MailAlready` that fails sets it.
- R-G2S7-URCL: A cancellation, by the visitor or the owner, of a call to come, or by the visitor of a hold, MUST stand at once, whether or not Google answers.
- R-JA6W-JJBA: The event of a cancelled call, or of a hold that ended in any way but as a call, MUST be taken off the owner's calendar, right after a cancellation and otherwise by the next pass, and its removal tried again at each pass until it is gone, after its hour has begun too; until then the hour stays taken.
- R-KFLJ-PZQU: Google MUST be asked to tell the guests of an event of its removal exactly while the booking's own `Start` is to come.
- R-KD5Q-YG9G: A call that is cancelled MUST bring the owner one `store.MailOwnerCancelled`, and the visitor one `store.MailCancelled` when the owner cancelled it and no email when they did so themselves, while a hold the visitor gives up brings no email to anyone.
- R-KGTG-3RHJ: A call to come whose event the owner deleted MUST be cancelled by the next pass that reads the calendar, with the emails of a call he cancels.
- R-KI1C-HJ88: A call MUST NOT be cancelled because another event comes to its hour, because Google refuses the scheduler or gives no usable answer about its event, or because the owner marked the event as free or moved it to any other time.
- R-ZVME-JZEK: A call whose event the owner has moved MUST keep its own time, for its hour and in every email to the visitor, who is told nothing of the move, and the event is left where he put it and keeps its Meet link, which stays the call's.
- R-ZWUA-XR59: The owner MUST get one `store.MailOwnerMoved` for each new start at which a pass finds the event of a call to come, however many passes find it there, and none for a move back to the call's own time, after which a move away brings another; while one still waits it stands for every later move too, and it names the start last found.
- R-E934-7RRF: `Engine.Google` MUST give the first of these states that applies: `GoogleRefusing`, with the refusal as `Denied`, while Google refuses the scheduler itself, for the calendar or for Gmail; `GoogleUnavailable` while the calendar gives no usable answer; `GoogleUnknown` before a pass has read it; `GoogleUnavailable` when no pass has within `Fresh`; and `GoogleWorking`, which neither an outage of Gmail nor anything that concerns one email or one event alone ends. `Engine.Ready` is true exactly while the state is `GoogleWorking`.
