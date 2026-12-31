# D04-store

scheduler's records, in SQLite through appkit's `db`: the hours the owner opened and the bookings on them, which are the core, and beside them the outgoing mail and the counts behind the limits. They are in one file, `state/scheduler.db`, and `internal/store` is the only package that reads or writes them. A change that fails leaves them as they were. What becomes of a booking, its event and its emails, whoever asked for it, is `D07-calls`'s to say; this document declares the methods the engine does it with.

## A booking

A booking is one person's hold on one hour, and what became of it. Its state is `held`, `scheduled`, `cancelled` or `expired`. A hold ends two hours after it was made, or when its hour starts if that is sooner. It ends by the clock alone, so a scheduler that was busy or stopped at that moment gives nobody a longer hold. Its hour is free again at once, unless a Confirm was tried and may have put an event on the calendar: then the hour stays taken until that event is known to be gone, also when Google never made it (`D07-calls`).

A booking has three secrets of a sort. Its id is also the id of its Google event, so it is spelled in the characters Google allows for one (`a` to `v` and `0` to `9`, 5 to 1024 of them: the Calendar API's reference, `events`, `id`) and a retry of the same booking can never make a second event. Its link is the secret its emails carry, 128 random bits spelled as campaigns spells a tracking token. One link serves the confirm page, the cancel page and the calendar file of its booking, and no other booking. Its fix, the correcting secret, is what the browser that made the hold is given, so that the visitor can correct what they typed; 128 random bits too. The two never stand in for each other (`D14-visitor-calls`): whoever reads the email can confirm and cancel, and only the browser that typed the details can change them.

The link is kept as it is, not hashed, because later emails have to spell it again. Whoever can read the database can read the bookings anyway.

Three things a booking tells beside its state are `D07-calls`'s: that Google may hold an event for it, that Gmail refused the email with its link, and where the owner moved its event, and when it was first found there, until the call follows it. So is the mark that the calendar took its time, which keeps a time that was taken apart from a hold that was given up. Following gives the call the event's start as its own, off the hour or outside the opened hours as it may be, and from then on that is its time in everything this document says.

## Two people never get the same time

The database itself refuses a second booking of an hour, and a second standing booking of an address. The code's own checks only choose which answer the visitor gets, so a fault in them can give a wrong answer but not one hour to two people. The same holds for the start a moved call takes over: when another call has it, the move waits. The hours that a call merely overlaps are kept free by its event on the calendar, not by the database (`D07-calls`).

An address has one time at once, so that nobody fills the owner's week. It is free again when its hold ends, when either side cancels, and when its call starts, at the call's own start, which is the new one once the call has followed its event.

## Limits

They keep a script from taking every time or making the owner's account send junk to strangers. Their numbers are settings. They stop only a request for a time: with every limit reached, confirming and cancelling go on as before.

A request for a time is a form sent with a time, a name and a usable email address; one sent back for a missing name or a wrong address (`D14-visitor-calls`) asks for nothing yet and is not counted. Requests are counted for each client address over the last hour. A request past that limit is not itself counted, so someone who waits an hour is let back in; one that found its hour gone is counted, or a script could go on asking for nothing. Unconfirmed holds are counted as they stand, and a correction's own hold is left out, because the new one takes its place.

Emails are counted over the last 24 hours, and only those a stranger's request causes directly: the confirmation, first or again, and the scheduled email sent again to an address that already has a call. The owner's emails and the visitors' scheduled, new-time, reminder, 15-minute and cancellation ones are never counted or stopped, because they follow from something already agreed.

The client address is kept only to count by. While scheduler runs and can write its database, an address outlives its hour by no more than one round of the background work and the wait that follows it, whatever Google answers. One left behind when scheduler stops goes at the next start, and a backup holds the addresses that were there when it was taken.

## Outgoing mail

A waiting email is recorded together with the change that causes it, so neither exists without the other. The scheduled email is sent while the visitor confirms, before the call is recorded, and waits only when Gmail gave no usable answer. Its text is made when it is sent (`D08-mails`). When it is tried again, when it stops being wanted, the reminder and the mark that a visitor was not sent the link are in `D07-calls`.

An email is no longer waiting once Gmail has accepted it. A crash, or an answer lost, between the two sends that one email twice. Gmail's send has no key that would prevent it, and the other order would lose the email instead.

The email 15 minutes before a call is no waiting email. Whether it is due is seen from the booking itself, so a call scheduled before there was such an email gets it too, and nothing is queued that a cancellation or an older release would have to drop. Its rules, and the few cases in which one arrives twice or for a call just cancelled, are in `D07-calls`. What campaigns is still to be told is seen from the booking in the same way (`D15-tracking`).

## Memory

Nothing here grows in memory with the records. Opened hours and future bookings are bounded by the three weeks that can be opened, but for the calls the owner moved further ahead, which are few; past bookings are read together only for the owner's screen, which shows this week's calls already gone by, and while an event of theirs may still have to be removed, and both are few; waiting emails, the emails 15 minutes before a call and what campaigns is still to be told are read one at a time. Bookings are kept without end, the visitors' details included: no limit was asked for, nothing deletes one, and no page or tool lists those of earlier weeks. That is also why an old link always has an answer.

## Upgrades and rollbacks

A release and the one before it can run on the same database, in either order, so a deploy can be undone without repairing the records. Every change of the schema so far adds something an earlier release can leave alone, but for one removal, of the user ids of two accounts, which the release before it no longer used. The migrations that have run on a space are frozen.

What an earlier release already did is not done again: a call it reminded gets no second reminder for the same start, and what it told campaigns is not told again. What it could not know, its bookings lack:

- A hold with no fix can't be corrected. Its visitor confirms or cancels it by its link, or lets it end, which it does within two hours.
- A call with no Meet link of its own has the standing one, the setting `SCHEDULER_MEET_URL` (`D08-mails`). A call that has its own keeps it, whichever release scheduled it.
- A hold with no code is never told to campaigns.
- A time that was taken, under a release that did not mark it so, goes on reading as cancelled.
- A move that an earlier release noted has no record of when it was found. It counts as first found by the first pass of this one.
- A call with no record of when it was confirmed is not taken for one confirmed late, and gets the email 15 minutes before it. When it came from a tracking link, the time made up for campaigns counts (`D15-tracking`).

A waiting email that asks the owner to move a call back, which only earlier releases send, is dropped by this one (`D07-calls`).

After a rollback an earlier release drops a waiting email of a kind it does not know, the new-time email among them: that call has its new time, but its visitor is not told of it by that email. That is why the scheduled email sent again keeps the kind `already-booked`, which earlier releases know as their own email for the same moment: it is then sent as that one, which has the cancel link.

## Recorded decisions

- **The notice is a setting handed to the store**, no constant: the owner may change it, and a check on a space needs it lower. The rule itself is `D05-when`'s, and when it is asked is `D07-calls`'s.
- **A hold never outlasts the start of its hour.** Only a notice of less than two days, or a hold corrected again and again, can bring it that far.
- **A correction starts a new two hours.** Correcting again and again keeps an hour longer; the limits on requests and emails bound that.
- **A replaced hold is a cancelled one.** The mistyped address's link then says the video call is cancelled.

## REQUIREMENTS

- R-JR72-R0D9: The `internal/store` package MUST export the string constants `Held = "held"`, `Scheduled = "scheduled"`, `Cancelled = "cancelled"` and `Expired = "expired"`; the duration constants `HoldFor = 2 * time.Hour`, `RequestWindow = time.Hour`, `EmailWindow = 24 * time.Hour` and `StartingBefore = 15 * time.Minute`; the integer constant `MaxUnknown = 2`; and the string constants `MailConfirm = "confirm"`, `MailAlready = "already-booked"`, `MailScheduled = "scheduled"`, `MailMoved = "moved"`, `MailReminder = "reminder"`, `MailStarting = "starting"`, `MailCancelled = "cancelled"`, `MailOwnerScheduled = "owner-scheduled"` and `MailOwnerCancelled = "owner-cancelled"`.
- R-VSIK-0XM8: The `internal/store` package MUST export the distinct non-nil errors `ErrUnreachable`, `ErrLimit`, `ErrTaken`, `ErrAlready`, `ErrHeld`, `ErrNotFound` and `ErrNotCancellable`, and `const Unreachable string`, a non-empty copy constant holding no newline.
- R-JSEZ-4S3Y: The `internal/store` package MUST export `type Config struct { Now func() time.Time; Rand io.Reader; Notice when.Notice; RequestsPerHour, MaxHolds, EmailsPerDay int }`, `type Store`, `func New(d *db.DB, cfg Config) *Store`, `type Booking struct { ID, Link, Fix string; Start time.Time; State string; HoldEnds time.Time; Name, Email, Phone, Note, Zone string; Event, Taken, NotSent bool; Moved, MovedAt time.Time; MeetURL, Tracking string }`, `type Request struct { Start time.Time; Name, Email, Phone, Note, Zone, Fix, Tracking string }`, `type Hour struct { Start time.Time; Opened bool; Booking *Booking }`, `type Mail struct { ID int64; Kind, Booking string; Attempts int }`, `type Starting struct { Booking Booking; Attempts int }` and `type Telling struct { Booking, Code string; Start, Confirmed, Cancelled time.Time }`, each struct with exactly these fields in this order, `db` being appkit's package and `when` `internal/when` (`D05-when`).
- R-JTMV-IJUN: `*store.Store` MUST have the methods `Open(ctx context.Context, starts []time.Time) (int, error)`, `Close(ctx context.Context, starts []time.Time) (int, error)`, `Hours(ctx context.Context, from time.Time) ([]Hour, error)`, `Admit(ctx context.Context, address string) error`, `Forget(ctx context.Context) error`, `Hold(ctx context.Context, r Request) (Booking, error)`, `ByLink(ctx context.Context, link string) (Booking, error)`, `ByFix(ctx context.Context, secret string) (Booking, error)`, `ByID(ctx context.Context, id string) (Booking, error)`, `Mark(ctx context.Context, id string) (Booking, error)`, `Schedule(ctx context.Context, id, meetURL string, sent bool) (Booking, error)`, `Cancel(ctx context.Context, id string, byOwner bool) (Booking, error)`, `MarkTaken(ctx context.Context, id string) (Booking, error)`, `Marked(ctx context.Context) ([]Booking, error)`, `Unmark(ctx context.Context, id string) error`, `Remind(ctx context.Context, id string) (bool, error)`, `Move(ctx context.Context, id string, start time.Time) error`, `Follow(ctx context.Context, id string) (followed bool, ended *Booking, err error)`, `NextMail(ctx context.Context) (Mail, bool, error)`, `MailDone(ctx context.Context, m Mail, sent bool) error`, `MailFailed(ctx context.Context, m Mail, refused bool) error`, `TakeStarting(ctx context.Context, after time.Time) (Starting, bool, error)`, `StartingDone(ctx context.Context, s Starting, sent bool) error`, `NextTelling(ctx context.Context, after string) (Telling, bool, error)` and `Told(ctx context.Context, t Telling, known bool) error`.
- R-IJV1-CU37: The `internal/store` package MUST export `func IsSecret(text string) bool`, true exactly when `text` is 26 bytes, each one of `a` to `z` and `2` to `7`.
- R-JUUR-WBLC: Every booking that is made MUST get a `Link`, the secret its emails carry, and a `Fix`, its **correcting secret**, each accepted by `IsSecret`.
- R-JW2O-A3C1: The `Link` and the `Fix` of a booking MUST each spell 16 random bytes read from `Config.Rand`.
- R-JXAK-NV2Q: The random bytes that a `Link` or a `Fix` spells MUST serve nothing else, neither another booking nor the `ID` or the other secret of its own.
- R-AC8D-TLL4: Of two `POST /visitor/hold` made at the same time from two email addresses for one hour that either would get alone, exactly one MUST hold it and the other be given the taken answer, while no limit is reached.
- R-INIQ-I5BA: `POST /visitor/hold` MUST hold no second hour, of two requests made at once either, for an email address, compared without regard to case or surrounding space, that has a standing hold or a call to come, except in place of the hold the request corrects; once that hold has ended or was cancelled, or that call was cancelled or has started, the address is as one that never had a booking.
- R-DGHA-LBEX: A hold neither confirmed nor cancelled MUST end `HoldFor` after it was made, or when its hour starts if that is sooner, with nothing having to run for it: from then on the booking's **state now**, which is the `State` of every `Booking` a `Store` returns, is `Expired`, and its hour is no longer taken by it, once any event a tried Confirm may have put on the calendar is known to be gone.
- R-1NYV-5EDH: When `SCHEDULER_REQUESTS_PER_HOUR` **requests for a time**, each a `POST /visitor/hold` with a time `when.Parse` reads, a name, and an address `settings.ValidEmail` accepts, the last two as `visitor.Clean` returns them, were counted from one client address within the last `RequestWindow`, the next from that address MUST be answered `visitor.StateTooMany`, and one from another address not for that reason; a request counts whether or not it gets an hour, unless it finds this limit or `SCHEDULER_EMAILS_PER_DAY` already reached.
- R-IR6F-NGJD: While `SCHEDULER_MAX_HOLDS` holds stand, whoever made them and the one the request corrects left out, `POST /visitor/hold` MUST answer `visitor.StateTooMany` to a request that would otherwise be given its hour; a hold that was confirmed, was cancelled or has ended stands no longer.
- R-AEO6-L52I: Once requests for a time have caused `SCHEDULER_EMAILS_PER_DAY` emails within the last `EmailWindow`, each `MailConfirm` and each `MailAlready` counting, first or again, every further request for a time MUST be answered `visitor.StateTooMany` and cause no email; no email of another kind counts or is held back.
- R-ZYIG-ELJJ: The count of a request for a time, its client address with it, MUST be gone once `RequestWindow` has passed, as soon as another request for a time comes or the background work of every `calls.Every` begins again, whether Google answers or not.
- R-AFW2-YWT7: The records MUST be kept in `state/scheduler.db` under `cli.Process.Dir`, and a run of `cli.Run` with the `Dir` of an earlier one go on from them: the hours opened, the bookings, the emails still waiting and what was counted towards the limits.
- R-IOP2-E8QC: The opened hours, bookings, waiting emails and counts that an earlier release recorded, before an upgrade to this one or after going back from it, MUST be used by this release as its own, except a waiting email of a kind this release does not have, and a call that has a Meet link of its own keep it.
