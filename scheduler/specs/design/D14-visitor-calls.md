# D14-visitor-calls

What the pages on the owner's own site ask of the scheduler: the open times, holding one, how a booking stands, confirming, cancelling and the calendar file. It is the visitor's only way in to the engine of `D07-calls`, which decides what each of these does to a booking, its hour, its event and its emails; this document says what the page that asked is answered. The words, the look and the addresses a visitor sees are the site's: an answer holds a state and data, never a sentence.

Dates, times and the names of zones are data here. The scheduler spells them, in the visitor's zone, as it does in its emails, so that a visitor reads one spelling everywhere.

## The calls

| call | what it does |
| --- | --- |
| `GET /visitor/calendar` | the calendar in a zone |
| `POST /visitor/details` | whether one time can still be had, and what a hold being corrected was made with |
| `POST /visitor/hold` | holds a time, or corrects a hold |
| `POST /visitor/booking` | how the booking of an emailed link stands |
| `POST /visitor/confirm` | confirms it |
| `POST /visitor/cancel` | cancels it |
| `GET /visitor/video-call.ics` | the scheduled call as a file |

Holding, confirming and cancelling change something; the rest change nothing, so a mail program that opens a link ahead of its reader schedules nothing. No call changes the time of a scheduled call: the visitor cancels and schedules again. Nor is there a puzzle to solve before a time is held; the limits do that work.

The paths are under `/visitor/` because nginx asks for a sign-in at every `/api/`. The preflight a browser sends first is nginx's to answer, and so is what tells the browser that the site may read an answer (`D12-on-a-space`).

## What the calendar carries

Only the hours a visitor can book. A week with none is left out, wherever it falls, and with none at all the answer is a state of its own, whether every hour is gone or none was opened, so that a page can tell it from a failure. A kept week still has every weekday, one with nothing to book having no times: pages already published and tabs already open read that shape. What a page does with an empty day is the page's affair.

## Secrets

A link's secret comes in a body, never in an address, where nginx would write it in its log. The file is the exception: a browser fetches it by going there. A booking has two secrets. Its link comes only by its email, so whoever confirms has read mail at that address. The other is given to the browser that made the hold, and only corrects: with it the form comes back filled in, and a new hold takes the place of the old. Neither stands in for the other. The site keeps what was typed itself, so there is no cookie here.

Someone who types another person's address learns that it has a hold or a call, and nothing else of it. The email that goes to the address tells its owner the rest.

An answer that gets lost loses the correcting secret with it. The hold stands and its email is on its way; sent again, the form is answered without a new secret.

## The tracking code

`tracking` is optional: the code of the last tracking link opened in the visitor's browser, which the site's page remembers. It never makes a difference to the visitor, so it is the one member whose type is not judged. What is kept of it and whom it is told to is in `D15-tracking`.

## Who may call

Nobody signs in, and an identity or a cookie that comes along counts for nothing. A `POST` that says it comes from another site is refused. One without an `Origin` is taken: a browser always sends one with a `POST` to another site, so it comes from no other site's page. The check keeps other sites' pages from spending a visitor's requests; a script outside a browser can say what it likes, and the limits hold it (`D04-store`).

## Recorded decisions

- **A problem is a state with status 200.** Only an address or a secret that names nothing, a time that cannot be read, a failure on our side, a body that cannot be read and another site's request have a status of their own. A caller judges by the state.
- **The calendar goes by the last reading of Google, a hold by a new question.** While Google is not known to work, as before the first reading, no calendar or form is shown, since its hours may be wrong. A hold asks about its one hour anyway, so it can succeed before the first reading or just after an outage. Showing how a booking stands, giving the file and cancelling need no Google and go on without it.
- **A reached limit on a client address's requests or on the day's emails is told even while Google is down**: it is judged before Google is asked, since pressing again would not help. The limit on holds is judged after. All three give one state, so a visitor is never told which it was.
- **A form sent with a problem is judged against its time too**, so a visitor whose time went meanwhile hears that first.
- **A visitor who corrects a hold and keeps its hour is given the form however near that hour has come.**
- **A Confirm that gets no Meet link has gone wrong**; it does not schedule a call without one. The hold stands and the visitor presses again; one whose event the owner has deleted meanwhile is told that the time was taken, and picks another. Google can take a while to make a link, so a Confirm can take most of a minute.
- **One call tells how a booking stands**, and the page decides what its address shows for it: the confirm page asks for a held one what the cancel page would ask to cancel. A call under way is a state of its own because the two pages treat it unlike one still to come. Bookings are kept without end, so an old link always has an answer.
- **The file's address never shows an error.** For a call that is not scheduled or is over, or a link that names none, it sends the browser to the site's page for the calendar link, which asks how the booking stands and shows it. A failure on our side sends it there without the secret: with it, a page that then finds the call scheduled would send the browser back to the file, and round without end. A text that cannot be a secret is left out too, since a stranger chooses how long it is, and nginx fails an answer whose header does not fit its buffer.
- **How fields are cleaned, how weeks are laid out and what state a booking is in are functions of their own**, so that each rule is stated and proved by itself, apart from the calls that use it.
- **Bytes in a body that are no UTF-8 are read as the replacement character**, as Go's JSON decoder reads them. No browser sends any.
- **Members are only added.** The site's pages and the scheduler are released apart, so a member the other side does not know is ignored on both.

## Memory

A body is read whole, up to `MaxBody`; beyond it a call holds at most the hours from now on that are opened or taken, the bookings its secret or address names, and, when it asks Google about an hour, the calendar's events at that hour and the bookings whose event is still to come or to be removed.

## REQUIREMENTS

- R-XY2I-ARUG: The `internal/visitor` package MUST export `type Config struct { Calls *calls.Engine; Settings settings.Settings; Now func() time.Time }`, with exactly these fields in this order, `func New(cfg Config) http.Handler`, `const MaxBody = 65536` and the string constants `StateCalendar = "calendar"`, `StateCalendarTaken = "calendar-taken"`, `StateCalendarFull = "calendar-full"`, `StateDetails = "details"`, `StateCheckEmail = "check-email"`, `StateAlreadyBooked = "already-booked"`, `StateTooMany = "too-many"`, `StateHeld = "held"`, `StateScheduled = "scheduled"`, `StateUnderWay = "under-way"`, `StateCallOver = "call-over"`, `StateCancelled = "cancelled"`, `StateExpired = "expired"`, `StateTimeTaken = "time-taken"`, `StateNotFound = "not-found"`, `StateWentWrong = "went-wrong"`, `StateBadRequest = "bad-request"` and `StateRefused = "refused"`.
- R-XZAE-OJL5: The `internal/visitor` package MUST export `type Fields struct { Name, Email, Phone, Note string }`, `type Slot struct { Time, ID string }`, `type Day struct { Weekday, Date string; Slots []Slot }` and `type Week struct { Days []Day }`, each with exactly these fields in this order and each field's JSON name its own in lower case, `func Clean(f Fields) Fields`, `func Weeks(hours []calls.Hour, now time.Time, zone *time.Location, gone time.Time) (weekdays []string, weeks []Week, bookable bool)` and `func State(b store.Booking, now time.Time) string`.
- R-YPMJ-GUZD: The handler `visitor.New` returns MUST serve `GET /visitor/calendar` with the query parameter `zone`, `GET /visitor/video-call.ics` with `k`, and `POST` of a JSON object with the string members `time`, `zone` and `fix` at `/visitor/details`, those and `name`, `email`, `phone`, `note` and `tracking` at `/visitor/hold`, and `secret` at `/visitor/booking`, `/visitor/confirm` and `/visitor/cancel`, and answer any other path or method, but `HEAD` for `GET`, `StateNotFound`.
- R-Y5DW-LEAM: Every answer of the handler `visitor.New` returns, but the calendar file and the redirect in its place, MUST be one JSON object with the string member `state` and exactly the members this document names for that answer, no list among them being null, with `Content-Type` `application/json` and `Cache-Control` `no-store`; its status being 404 for `StateNotFound`, 503 for `StateWentWrong`, 400 for `StateBadRequest`, 403 for `StateRefused` and 200 for every other state; `state` being the only member with those four. `HEAD` MUST be answered as `GET` without the body.
- R-Y0FU-418E: A `POST` of one of these calls MUST be answered `StateRefused`, whatever its body and changing nothing, exactly when it carries an `Origin`, `null` too, that is not `Settings.SiteOrigin()`; one without an `Origin` is taken.
- R-YQUF-UMQ2: A `POST` that is not refused MUST be answered `StateBadRequest`, changing nothing, when its body is longer than `MaxBody` bytes, is not exactly one JSON object, or gives a member of that call other than `tracking` a value that is neither a string nor null; a member that is absent or null is as an empty string, and one the call does not have is ignored.
- R-YS2C-8EGR: No answer of the handler MUST depend on a cookie, a sign-in or an identity sent along, in `Cookie`, `Authorization`, `X-User-Id` or `X-User-Email`, and no answer of the scheduler, on any path, sets a cookie.
- R-Y8Z4-SFF9: No call of `/visitor/calendar`, `/visitor/details`, `/visitor/booking` or `/visitor/video-call.ics` MUST change a booking, an opened hour, the emails still to be sent or a count behind a limit, or send a request to Google.
- R-YUI4-ZXY5: `StateWentWrong` MUST be the answer when something fails on the scheduler's side: to any call but `/visitor/video-call.ics` that needs the store, when the store fails; to a `/visitor/hold` that no limit stops, when Google Calendar, asked about the hour, refuses or does not answer, or Gmail refuses the scheduler; and to a `/visitor/confirm` of a hold that stands, when the calendar refuses or does not answer or Google makes no Meet link.
- R-YVQ1-DPOU: `GET /visitor/calendar` MUST answer the **calendar answer** in the call's **zone**, the one `when.Zone` gives for its `zone` or else the owner's: while `Engine.Google` says `calls.GoogleWorking`, `StateCalendar`, or `StateCalendarFull` when no hour is `calls.Open`, with the members `zone`, the zone's IANA name, `zones`, an object of `id`, `name` and the boolean `selected` for each of `when.Choices` of it, and `weekdays` and `weeks`, what `visitor.Weeks` returns for every hour still to come; and otherwise `StateWentWrong`.
- R-YWXX-RHFJ: `visitor.Weeks` MUST show the hours that are `Opened`, after `now`, `calls.Open` and not `gone`, and no other, each as a `Slot` of `when.At`'s `Time` and its `when.ID` on the day it starts in `zone`: `weeks` has, in order, each week from Monday to Sunday with such an hour, and in it a `Day` for each of `weekdays`, with or without hours, its `Date` in the layout `January 2`; `weekdays` are Monday to Friday, and Saturday and Sunday each only when an hour shown starts on one; and `bookable` says whether any is shown.
- R-YY5U-5968: The **taken answer** to a call MUST be its calendar answer without the hour its `time` names, even when the last reading of Google still has that hour open, and with `StateCalendarTaken` in place of `StateCalendar`; when no other hour is left it is `StateCalendarFull`.
- R-YZDQ-J0WX: While Google works, `POST /visitor/details` MUST answer `StateDetails` when the hour its `time` names is `calls.Open` or is that of its **corrected hold**, the hold that still stands whose `Fix` is the call's `fix`, and otherwise the taken answer; and `StateWentWrong` while it does not. `StateDetails` has the members `fix`, `name`, `email`, `phone` and `note`, the corrected hold's own or all empty without one, and the booleans `name_missing` and `email_invalid`, here both false.
- R-Z0LM-WSNM: A `POST /visitor/hold` whose fields after `visitor.Clean` have an empty `Name` or an `Email` for which `settings.ValidEmail` is false MUST hold nothing and be answered as `/visitor/details` would be, but with the clean fields in `StateDetails`, and `name_missing` and `email_invalid` each true exactly when its field is the problem.
- R-Y0IB-2BBU: `visitor.Clean` MUST return each field as its text with invalid UTF-8 and every character `unicode.IsControl` reports removed, each run of white space made one space first and the ends trimmed; for `Note` line breaks are kept, as single line feeds, and other white space is left inside a line; and `Name`, `Phone` and `Note` then cut to their first 100, 40 and 2000 characters.
- R-Z1TJ-AKEB: Any other `POST /visitor/hold` MUST be answered by what stands in its way: `StateTooMany` for the limit on a client address's requests, on standing holds or on the day's emails; the taken answer for an hour that is not opened, too soon to book, blocked on the owner's calendar, asked at that moment, or taken by another booking, the corrected hold's own hour being neither too soon nor taken; `StateAlreadyBooked` for an address with a call to come; and `StateCheckEmail` for an address with another hold, with the members `email`, that address, and `fix`, the corrected hold's or empty. Only when nothing does is the hour held, and the answer `StateCheckEmail` with the new hold's `Email` and `Fix`.
- R-Z31F-OC50: The answer to a `/visitor/hold` whose address already has a hold or a call MUST tell nothing of that booking but that it is there and which of the two it is, and no answer of the handler gives a booking's `Link` that the request did not itself carry.
- R-Z49C-23VP: The client address whose requests for a time are counted MUST be the first `X-Real-IP` value of the `/visitor/hold`, the visitor's own internet address as nginx sets it.
- R-Q3QT-MMST: A booking's two secrets MUST never stand in for each other, whatever its state: its `Link` as the `fix` of `/visitor/details` or `/visitor/hold`, and its `Fix` as the `secret` of `/visitor/booking`, `/visitor/confirm` or `/visitor/cancel` or the `k` of `/visitor/video-call.ics`, are each treated as one that names no booking.
- R-Z5H8-FVME: `/visitor/details` and `/visitor/hold` with a `time` that `when.Parse` does not read, and `/visitor/confirm` and `/visitor/cancel` with a `secret` that is no booking's `Link`, MUST be answered `StateNotFound`.
- R-Z6P4-TND3: `POST /visitor/booking` MUST answer the **booking answer** for the booking whose `Link` is its `secret`, whether or not Google answers and however old the booking is, and `StateNotFound` when there is none; that answer is the state `visitor.State` returns for the booking at now, with the member `zone`, its `Zone`, and, for `StateHeld`, `StateScheduled` and `StateUnderWay` alone, `when`, an object of `date`, `time`, `start` and `zone`, the fields of `when.At` of its `Start` in that zone.
- R-Y460-7MJX: `visitor.State` MUST return, by the `State` of `b`: for `store.Held` `StateHeld`; for `store.Expired` `StateExpired`; for `store.Cancelled` `StateTimeTaken` when it is `Taken` and `StateCancelled` when not; and for `store.Scheduled` `StateScheduled` while `now` is before its start, `StateUnderWay` from its start until an hour after it, and `StateCallOver` from then on.
- R-EJ1Q-AN31: `POST /visitor/confirm` MUST answer the booking answer for the booking as it then stands: `StateScheduled` for a hold it schedules, `StateTimeTaken` for a hold whose hour the owner's calendar has taken or whose event the owner has deleted, and for any other booking the state it already had, changing nothing.
- R-Z94X-L6UH: `POST /visitor/cancel` MUST give up a hold that stands or cancel a call to come at once, whether or not Google answers, and answer the booking answer for it, `StateCancelled`; any other booking, a call under way or over among them, it leaves as it is and answers the state it has.
- R-0SFL-H81C: `GET /visitor/video-call.ics` with the `Link` of a booking for which `visitor.State` is `StateScheduled` or `StateUnderWay` MUST answer 200 with the bytes of `entry.File` of `mails.Entry` of that booking at now, `Content-Type` `text/calendar; charset=utf-8` and no `Content-Disposition`.
- R-ZACT-YYL6: `GET /visitor/video-call.ics` with any other `k` MUST answer 302 to `urls.SiteEntry` of `Settings.SiteURL` and `k`, or an empty link when `store.IsSecret` is false for `k`; and when the store cannot be read, for any `k` that `store.IsSecret` accepts, 302 to `urls.SiteFailed` of `Settings.SiteURL`, `k` nowhere in the answer.
