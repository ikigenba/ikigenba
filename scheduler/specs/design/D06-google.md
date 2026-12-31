# D06-google

The one place that speaks to Google: for a token, for the calendar and for sending mail, all as the one account the settings name, over the standard library alone.

## Tokens

The scheduler holds the key of a Google service account that the owner's Workspace domain allows to act for its users, within two scopes. It signs a short statement with the key, naming the service account, the user it acts for and the two scopes, and exchanges it at Google's token endpoint for an access token that lasts an hour. Nobody signs in, so there is no sign-in to end. The key is given as the file Google hands over, or as an object of the three members used here.

The flow is the one Google documents in "Using OAuth 2.0 for Server to Server Applications" (read 2026-12-27). The token endpoint's address is fixed here: Google's key file names one too, and it is ignored, so a changed file cannot send a signed statement elsewhere. No redirect is followed, for the same reason. A refused exchange answers a 4xx with `error` and `error_description`, seen on 2026-12-27 with a made-up key: 400, `invalid_grant`.

The statement is dated a minute early, because Google refuses one from the future and the host's clock may run ahead. A token is shared by every call for its hour, less the last five minutes. One Google has denied is thrown away, so access that is given back works again at the next call.

The scopes are the two narrowest that serve, by Google's discovery documents (read 2026-12-27): `calendar.events.owned` for everything done on the calendar, and `gmail.send`, which can send mail and read none. One token carries both. If either is not allowed, neither is given: the scheduler needs both, and one refusal is easier to see than half of one.

## When Google does not do it

Five kinds of failure, because different things follow (`D07-calls`). The first three can come of any call, the last two only of adding an event:

- **Denied**: Google refuses the scheduler itself: it gives no token, or answers 401 or 403. A person has to act. The error carries what Google said, for the agent who will look into it.
- **Refused**: Google refuses this one request, such as an email to an address it will not take.
- **Unavailable**: no usable answer came, which may pass by itself. Google's four 403s for too many requests are of this kind; its error guides for Calendar and Gmail name them.
- **No link**: Google answered, but the event has no Meet link yet. It concerns that one call and says nothing against the access.
- **Gone**: the event was there and has been deleted, and its id can't be inserted again. Either the owner took the hour back, or the scheduler took the event off itself because Google refused the email of a Confirm. The caller knows which (`D07-calls`), and only in the second case asks for the event to be brought back.

A refusal or an outage is never taken for a deleted event, since a deleted event cancels a call.

What Google said when it denied is kept apart from the error's text, in two fields that only the owner's agent is shown (`D10-tools`), because Google's answers can quote the request. It is cut short, to 64 characters for the reason and 300 for the message, and shows nothing that would tell a signed statement or a token. The key is never sent, so no answer can quote it, and a key text that is refused is refused without quoting it.

No failed request is retried here. A visitor's request fails and says so; the background pass comes round again. Only a link that is not there yet is looked for and asked for again, within limits.

Of an email one thing more is asked: whether it may have gone out all the same. It may have when no answer came back, unless the attempt to connect is known to have failed or to have been still under way, or when a gateway in front of Gmail answered 502 or 504, which says that it does not know what became of the request. These are outages too. In every other failure nothing was sent: Gmail said so, or no token was to be had, or the message is known never to have had a connection. Only the email 15 minutes before a call goes by the difference (`D07-calls`).

Each message goes over a connection of its own, and so does each request for a token, without which there is no message. Over HTTP/2 the standard library goes on using a connection on which an answer never came, seen on 2026-12-30 with a server of our own. After the network has failed, a second attempt over the dead connection would again have no answer, and count as an email that may have gone out, where a new connection is simply not made.

## The calls

Paths, parameters and scopes are from Google's discovery documents for Calendar v3 and Gmail v1, read 2026-12-26, and its error guide for the Calendar API.

- **Busy times**: the events that overlap the time between two moments, each occurrence of a repeating one by itself. An event takes time away unless it is free, cancelled, or declined by the calendar's owner. An all-day event has dates in place of times and runs from midnight to midnight in the owner's zone.
- **Whether an event still stands, and where it starts**: a deleted event answers 404, 410, or 200 with the status `cancelled`. The start tells that the owner moved it. An all-day event has dates and no start, so none is given for it.
- **Adding the call**: with an id of our choosing, no guest, no place, and `sendUpdates=none`, so Google writes to nobody (its reference for `events.insert`, read 2026-12-27). An id that exists answers 409, which here means an earlier attempt got through or the event was deleted since.
- **Bringing it back**: a deleted event keeps its id, so the same event is put back with the title, the text and the times of the call, and nobody is told. Only the caller can ask for it, and an event that is not deleted is then left as the owner has it.
- **Removing it**: an event has no guest to tell, but one inserted before the scheduler sent its own scheduled email has the visitor. The caller says whether Google tells them. 404 and 410 mean it is gone already.
- **Sending**: the whole message goes to Gmail unchanged. Mail goes from here and not through the suite's `gmail`, which as built cannot send this kind of mail for another service.

## A link for each call

Each call has a Meet link of its own, made by Google with the event. Adding a call returns only once it has that link, or says why there is none, so nobody is sent an email without it. No link is a failure, not a call with the standing link: that would send the visitor one that another visitor may have, and the event would get another later. A second Confirm carries on with the same event.

What Google documents (its reference for `events.insert` and `events.patch` and its discovery document for Calendar v3, read 2026-12-29): both take `conferenceDataVersion=1`, without which conference data is ignored, and answer with the event. A conference is made after the answer, its `createRequest` having the status `pending`, then `success` or `failure`, and has no entry points until it is made. A request with the id of the one before is ignored, so a failed one needs a new id. A patch leaves a field it does not name as it is and deletes one set to null. The link is given as `hangoutLink` and among `conferenceData.entryPoints`, where at most one is of the type `video`. A deleted event is still read, with the status `cancelled`, and its id still answers 409.

What our own tests on the real calendar showed (2026-12-29): the scope the scheduler has is enough; a patch repeated once with the same request id keeps the link; a new request id on an event that has a link replaces it; moving the event keeps it; a patch that asks for a link and sets the location to null does both; a deleted event is still read, `cancelled` and with its old link; and a read can lack the `createRequest` though the link is there.

Tests on 2026-12-31 showed more. A second repeat of a request id makes another link, so a repeat is safe only once. A deleted event is brought back by a patch with `sendUpdates=none`, the status `confirmed`, the title, the text, the start and the end, without `conferenceDataVersion`. It keeps its link, and doing it twice, or deleting the event and bringing it back again, works too. With `"date": null` in the start and the end it works as well, and gives an event that was made an all-day one its times again, so that is what is sent. One brought back without a link can then be asked for one under a new request id. No meeting was opened from the link of an event brought back. An all-day event is listed as taking its day.

So an event that has a link is never asked for another, since that could replace a link somebody has. A link is asked for under a new request id only after Google said that making one failed, or for an event brought back without one, when there is nothing to replace; otherwise under the id last known, which Google ignores as a repeat the first time. Asking a second time may replace a link that was made and not yet shown, which nobody has been sent. What stays open is a later Confirm that is shown neither a link nor the request last made: it asks with the first id, and closing that would take a stored id.

An event of a release that made no link for each call holds the standing link in its description and its place. Asking for its own link takes the standing one out of both. The title and the times are sent again only to bring a deleted event back, because the owner may have moved one that stands.

Adding a call is bounded in time, because a visitor is waiting for the page, and nginx gives up on an answer after 60 seconds by default. A request to Google lasts at most ten seconds, and `Insert` begins nothing more for the link 15 seconds after it was called; it gives up sooner when Google keeps saying that there is none. Getting a token, adding the event, reading one that is there already and bringing a deleted one back are outside that limit. With a token at hand it ends within 30 seconds, and a Confirm, which asks for a token and usually one page of busy times first, has its link or its failure within 50. The email that follows has a limit of its own, which keeps the whole Confirm inside nginx's 60 (`D07-calls`). A visitor who meets the limit can press Confirm again, which finds the event and goes on from there.

## Bounds

A list is read for at most 10 pages of at most 250 events and 4 MiB each, asking Google for only the fields used. Three weeks of one person's calendar is far below that; one that exceeds it is an error, never a shortened answer, since a missed event would let a visitor book over it. Every other answer that is read is read to at most 1 MiB, and a longer one is not used: a refusal stays a refusal, without Google's words, and anything else counts as no usable answer.

## REQUIREMENTS

- R-Z8I0-V4K3: The `internal/google` package MUST export the string constants `CalendarURL = "https://www.googleapis.com/calendar/v3"`, `GmailURL = "https://gmail.googleapis.com/gmail/v1"`, `AccessURL = "https://oauth2.googleapis.com/token"`, `CalendarScope = "https://www.googleapis.com/auth/calendar.events.owned"` and `MailScope = "https://www.googleapis.com/auth/gmail.send"`.
- R-C8JH-OYZD: The `internal/google` package MUST export the distinct non-nil errors `ErrUnavailable`, `ErrRefused`, `ErrNoLink`, `ErrGone` and `ErrMaybeSent`; `type DeniedError struct { Operation string; Status int; Code, Description string }`, whose pointer has the method `Error() string`; `type Key struct { Email, ID string; Private *rsa.PrivateKey }`, `rsa` being the standard library's; `type Config struct { HTTP *http.Client; Key Key; Account string; Telemetry *telemetry.Writer; Now func() time.Time; After func(d time.Duration) <-chan time.Time }`, `type Client`, `func New(cfg Config) *Client`, `type Busy struct { ID string; Start, End time.Time }` and `type Event struct { ID, Summary, Description string; Start, End time.Time }`, each struct with exactly these fields in this order and `telemetry` being appkit's package.
- R-SIAE-TSHQ: `*google.Client` MUST have the methods `Busy(ctx context.Context, from, to time.Time, zone *time.Location) ([]Busy, error)`, `Stands(ctx context.Context, id string) (start time.Time, stands bool, err error)`, `Insert(ctx context.Context, e Event, restore bool) (link string, err error)`, `Delete(ctx context.Context, id string, tell bool) error` and `Send(ctx context.Context, raw []byte) error`.
- R-ZHLH-PORR: The `internal/google` package MUST export `func ParseKey(text string) (Key, error)`, which accepts one JSON object with a `client_email`, a `private_key_id` and, as `private_key`, an RSA key of at least 2048 bits in PKCS #8 PEM, returns those three as the `Key` and ignores every other member, and which refuses anything else with an error that quotes none of it.
- R-ZITE-3GIG: Whoever's request led to it, a running scheduler MUST ask for every token at `AccessURL` alone, by Google's flow for a service account: with a statement signed `RS256` with the key `SCHEDULER_GOOGLE_KEY` holds, for the user `SCHEDULER_GOOGLE_ACCOUNT` names and for exactly the scopes `CalendarScope` and `MailScope`.
- R-ZK1A-H895: A method of `Client` MUST report a failed request to Google, which an answer that an event is deleted or that an inserted id is already on the calendar is not, as one of three kinds. It is a `*DeniedError`, the scheduler itself being refused, for a token request answered any 4xx but 408 and 429, and for any other request answered 401, or 403 unless Google's reason is `rateLimitExceeded`, `userRateLimitExceeded`, `quotaExceeded` or `dailyLimitExceeded`. It matches `ErrRefused`, this one request being refused, for any other 4xx but 408 and 429. It matches `ErrUnavailable`, an outage, for everything else: those 403s, a 408, a 429, a 5xx and no usable answer.
- R-ZL96-UZZU: A `*DeniedError` MUST hold which request Google denied, the status it answered, and Google's own reason and message as `Code` and `Description`, each made one line and shortened when long, with `[secret]` in place of every word that quotes the token or signed statement the request carried.
- R-ZNOZ-MJH8: `Busy` MUST return the id, start and end of every event on the owner's calendar that overlaps the time asked for but those that are cancelled, marked free or declined by the owner, an all-day event running from midnight to midnight in `zone`, and return an error rather than a list cut short.
- R-SJIB-7K8F: An event MUST count as deleted exactly when Google answers a request about that event 404 or 410 or shows it with the status `cancelled`: `Stands` then reports that it does not stand, and `Insert` returns an error matching `ErrGone`, whatever link the event still shows, unless `restore` is true and it brings the event back.
- R-SKQ7-LBZ4: `Stands` MUST return the time an event that stands starts on the owner's calendar, and the zero time for an all-day event.
- R-ZQ4S-E2YM: `Insert` MUST put a new event on the owner's calendar with the id, title, description and times given and with no guest and no place, asking for a Meet link with it and, as in every change it makes, having Google write to nobody (`sendUpdates=none`).
- R-ZRCO-RUPB: `Insert` MUST return the event's own Meet link, and for an id already on the calendar go on with the event there: a link that event has is returned unchanged, and when it has none and none is being made, `Insert` asks for one, setting the description to the one given and clearing the place but leaving the title and the times as the owner may have made them.
- R-SLY3-Z3PT: With `restore` true, `Insert` MUST put an event of the given id that was deleted back on the owner's calendar, with the title, description and times given.
- R-W8D5-7WRY: `Insert` MUST return the Meet link that an event it brings back already had, and ask for one under a new request id when it had none.
- R-ZSKL-5MG0: When Google answers but the event still has no Meet link, `Insert` MUST return an error matching `ErrNoLink`, beginning nothing more for the link once 15 seconds have passed since it was called.
- R-6D22-7E0K: `Delete` MUST send `DELETE` to `CalendarURL + "/calendars/primary/events/" + id + "?sendUpdates="` followed by `all` when `tell` is true and by `none` when it is false, and return nil for any status from 200 to 299 and for 404 and 410.
- R-IN8E-PPGG: `Send` MUST send `POST` to `GmailURL + "/users/me/messages/send"` with a JSON object whose one member `raw` is `raw` in the standard library's `base64.URLEncoding`, and return nil for 200.
- R-ZTSH-JE6P: An error of `Send` MUST match `ErrMaybeSent` exactly when Gmail may have taken the message all the same: when the request that carried it was answered 502 or 504, or got no answer, unless it is known that no connection was made for it.
