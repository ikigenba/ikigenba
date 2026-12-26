# D06-google

The one place that speaks to Google: four Calendar calls as the calendar account and one Gmail call as the sending account, over the standard library alone, as `gmail`'s client is. Only this package reads or writes Google's JSON.

## Tokens

Every call takes the account it acts as, its suite user id and email. It asks connections for that user's Google token with appkit's client, the user put in the context as the caller, as gmail's background work does; checks the grant holds the one scope the call needs; and sends the request. A connection that is missing, needs reconnecting, lacks the scope or whose token Google refuses is **broken**: a person has to act. Anything else that keeps an answer from arriving is **unavailable** and may pass by itself. appkit's client sets no time limit of its own, so this package gives connections ten seconds.

The scopes are the two narrowest that serve: `https://www.googleapis.com/auth/calendar.events.owned` and `https://www.googleapis.com/auth/gmail.compose`, both of which connections requests.

## The calls

Paths, parameters and scopes are from Google's discovery documents for Calendar v3 and Gmail v1, read 2026-12-26, and its error guide for the Calendar API.

- **Busy times**: `events.list` on `primary`, recurring events expanded (`singleEvents`), between two moments: `timeMin` bounds an event's end and `timeMax` its start, both exclusively, so what comes back is what overlaps. An event takes time away unless it is free (`transparency` `transparent`), cancelled, or declined by the calendar's owner (his attendee entry, marked `self`, has `responseStatus` `declined`). An all-day event has dates in place of times and runs from midnight to midnight in the owner's zone.
- **Whether an event still stands**: `events.get`. A deleted event answers 404, 410, or 200 with status `cancelled`.
- **Adding the call**: `events.insert` with an id of our choosing, the visitor as attendee and `sendUpdates=all`, so Google sends the invitation. An id that exists answers 409, which here means an earlier attempt succeeded.
- **Removing it**: `events.delete` with `sendUpdates=all`, so Google tells the guest. 404 and 410 mean it is gone already.
- **Sending**: Gmail's `messages.send` on `me`, with the whole message base64url-encoded in `raw`.

The Calendar event has no conference: every call uses the owner's one standing Meet link, which goes in the location and the description.

## Memory

A list is read a page at a time, at most 10 pages of at most 250 events and 4 MiB each, asking Google for only the fields used, and kept as start, end and id. Three weeks of one person's calendar is far below that; one that exceeds it is an error, never a shortened answer, since a missed event would let a visitor book over it. Every other answer is read to at most 1 MiB.

## Recorded decisions

- **Mail goes to Gmail from here, not through the suite's `gmail`**, which as built cannot send this kind of mail for another service.
- **An error names the call and the status and nothing else.** Google's answers can quote the request, which holds the Meet link and a visitor's details.
- **Nothing is retried here.** A visitor's request fails and says so; the background pass comes round again.

## REQUIREMENTS

- R-MHWE-2M5X: The `internal/google` package MUST export the string constants `CalendarURL = "https://www.googleapis.com/calendar/v3"`, `GmailURL = "https://gmail.googleapis.com/gmail/v1"`, `CalendarScope = "https://www.googleapis.com/auth/calendar.events.owned"`, `MailScope = "https://www.googleapis.com/auth/gmail.compose"` and `Provider = "google"`, the duration constant `DefaultTokenWait = 10 * time.Second`, and the integer constants `MaxPages = 10`, `MaxPage = 4 << 20` and `MaxAnswer = 1 << 20`.
- R-MBSW-5RGG: The `internal/google` package MUST export the distinct non-nil errors `ErrBroken`, `ErrUnavailable` and `ErrRefused`, `type Config struct { HTTP *http.Client; Connections *connections.Client; Telemetry *telemetry.Writer; TokenWait time.Duration }`, `type Client`, `func New(cfg Config) *Client`, `type Account struct { UserID, Email string }`, `type Busy struct { ID string; Start, End time.Time }` and `type Event struct { ID, Summary, Description, Location string; Start, End time.Time; GuestName, GuestEmail string }`, each struct with exactly these fields in this order and `connections` and `telemetry` being appkit's packages.
- R-IB1E-W01I: `*google.Client` MUST have the methods `Check(ctx context.Context, a Account, scope string) error`, `Busy(ctx context.Context, a Account, from, to time.Time, zone *time.Location) ([]Busy, error)`, `Stands(ctx context.Context, a Account, id string) (bool, error)`, `Insert(ctx context.Context, a Account, e Event) error`, `Delete(ctx context.Context, a Account, id string) error` and `Send(ctx context.Context, a Account, raw []byte) error`.
- R-MFGL-B2OJ: `Check` MUST ask `cfg.Connections` for the `Provider` token of the caller whose `UserID` and `Email` are `a`'s, whatever caller `ctx` carries; send no request to Google; and return nil exactly when the token's `Scopes` hold `scope`. It MUST return an error matching `ErrBroken` when `a.UserID` is empty, when they do not, and when connections answers `ErrNotConnected` or a `*ReconnectError`; and one matching `ErrUnavailable` for any other failure, and when connections has not answered within `cfg.TokenWait`, or within `DefaultTokenWait` when that is zero; so that a connections that accepts a request and never answers holds up neither a visitor nor the pass.
- R-IDH7-NJIW: Every other method MUST first do what `Check` does, with `MailScope` for `Send` and `CalendarScope` for the rest, returning its error without a request to Google; and MUST send each request through `cfg.HTTP` with the header `Authorization` `Bearer ` and the token.
- R-IEP4-1B9L: An answer of Google's with a status none of this document's requirements names MUST make the method return an error matching `ErrBroken` for 401 and 403, `ErrRefused` for any other status from 400 to 499 but 408 and 429, and `ErrUnavailable` for the rest; and a request that gets no answer, or an answer that cannot be read as its requirement says, one matching `ErrUnavailable`. The text of every error the package returns MUST hold no token, no part of an answer's body, and nothing of the `Event` or the message being sent.
- R-IFX0-F30A: `Busy` MUST send `GET` to `CalendarURL + "/calendars/primary/events"` with `singleEvents` `true`, `timeMin` and `timeMax` `from` and `to` in RFC 3339, `maxResults` `250`, `maxAttendees` `1` and a `fields` naming `nextPageToken` and, for `items`, `id`, `status`, `transparency`, `start`, `end` and `attendees`, and again with `pageToken` the `nextPageToken` for as long as an answer has one; and MUST return an error matching `ErrUnavailable` when an answer's body is longer than `MaxPage` or a page after the `MaxPages`th is announced.
- R-IH4W-SUQZ: `Busy` MUST return one `Busy` for each event listed whose `status` is not `cancelled`, whose `transparency` is not `transparent` and none of whose `attendees` has both `self` true and `responseStatus` `declined`, `Start` and `End` being its `start.dateTime` and `end.dateTime`, or, for one with `start.date` and `end.date`, midnight of those dates in `zone`; so that an all-day event of 2027-01-05 in `America/Chicago`, whose `end.date` is `2027-01-06`, is busy from 06:00 UTC on the one to 06:00 UTC on the other, and an event with no `transparency` is busy.
- R-IICT-6MHO: `Stands` MUST send `GET` to `CalendarURL + "/calendars/primary/events/" + id` and return false for 404, 410 and a 200 whose `status` is `cancelled`, and true for any other 200.
- R-IJKP-KE8D: `Insert` MUST send `POST` to `CalendarURL + "/calendars/primary/events?sendUpdates=all"` with a JSON object of exactly `id`, `summary`, `description`, `location`, `start` and `end`, each an object whose `dateTime` is the time in RFC 3339 UTC, and `attendees`, one object with `email` and `displayName` from `GuestEmail` and `GuestName`; and MUST return nil for 200 and for 409; so that no conference is asked for, and the same event inserted twice is no error.
- R-IM0I-BXPR: `Delete` MUST send `DELETE` to `CalendarURL + "/calendars/primary/events/" + id + "?sendUpdates=all"` and return nil for any status from 200 to 299 and for 404 and 410.
- R-IN8E-PPGG: `Send` MUST send `POST` to `GmailURL + "/users/me/messages/send"` with a JSON object whose one member `raw` is `raw` in the standard library's `base64.URLEncoding`, and return nil for 200.
- R-IOGB-3H75: Every request the package sends to Google MUST record exactly one event through `cfg.Telemetry`, named `google.called`, with `Attrs` exactly `operation`, one of `events.list`, `events.get`, `events.insert`, `events.delete` and `messages.send`; `status`, the answer's as an `int64`, 0 when none came; and `duration_us`, an `int64` not negative.
