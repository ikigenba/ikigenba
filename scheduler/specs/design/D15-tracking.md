# D15-tracking

What ties a call to the tracking link that brought the visitor. A tracking link stands for something the owner put out, a letter, an email or an ad, and campaigns keeps what each stands for. The scheduler keeps the link's code with the booking, tells campaigns what becomes of the call, and shows the owner's agents where a call came from (`D10-tools`).

It never gets in the way of scheduling. Nothing a visitor does waits for campaigns or can fail because of it, and neither does an email or the calendar.

## The code

The site's page sends the code with the visitor's details. It comes from a browser, so it can be anything: what is not spelled as a code counts as none, and the visitor is never told. A correction keeps the code of the hold it corrects, since that is the link that brought the visitor; when that hold has none, the code sent with the correction counts. One made in place of a hold that has ended is a new booking and has the code sent with it.

The code and what it stands for are the owner's business. His agents see them. No email, calendar or page shows them, his own screen included.

## What campaigns is told

A call counts once it is confirmed. Campaigns is then told its booking's id, the code, when the call is for and when it was confirmed; again when the owner has moved its event, with the new start, as soon as the scheduler finds it moved; and again when it is cancelled, by anyone, with when. Each time it is told the whole, so the last word is enough and saying it twice does no harm, as happens when an answer is lost or could not be recorded. An event he puts back is told as a move too, even when the start is the one campaigns last answered about: it may have taken the other start and its answer been lost, and would then keep the wrong one. The call itself follows its event a little later (`D07-calls`), which gives campaigns nothing new, so it is not told again then. A move the owner makes once the call's own time has come, or to a start already past, is not followed, so it is not told; an event he makes an all-day one has no start, so that is no move either. Campaigns is never told who the visitor is, nor who made the change. A time only held is nothing to it.

Campaigns answers whether it knows the code. When it doesn't, that call is never told again: codes are neither changed nor given out twice, so an unknown one stays unknown. Any other outcome, no answer included, leaves the call to be told, and the scheduler tries again every two minutes, after the call has taken place too. There is no other delay between tries, since a handful of small requests costs nothing.

An earlier release may have scheduled or cancelled a call with a code and not recorded when. The call is told all the same, with the nearest times that can be known, and those are then kept, so that campaigns is not told a different time at each try. The cancellation is then the time this release first found it, and the confirmation the earliest of that time, the end of the hold and the cancellation. A release from before cancelled calls were told apart from holds given up leaves no trace that such a booking was a call. After a rollback to one, a call it cancels is never told as cancelled, and campaigns goes on counting it as scheduled if it was told of it before.

## Asking what a code stands for

`list_times` and `cancel_call` ask for the codes they show, all at once, and give campaigns two seconds, since an agent is waiting. An answer that is only partly usable counts as none, so an agent is told that campaigns could not be asked and never that a code is unknown when it may not be. The hours of three weeks, and the few calls the owner moved further ahead, bound how many codes there are.

## The two calls

Both go over campaigns' socket on the host, as connectors ask connections for a token, and no address outside reaches them. An answer may have members the scheduler does not know, so campaigns can add one in a release of its own. An answer is at most 1 MiB, far more than 100 codes need, so a campaigns gone wrong can't fill the scheduler's memory. Telling holds one call and one answer at a time, however many calls wait to be told. Each `list_times` or `cancel_call` holds the codes of the calls it shows, at most those of the hours of three weeks and of the few calls the owner moved further ahead, what campaigns said of them, and one answer at a time.

## Recorded decisions

- **A plain call over the socket, not a tool of campaigns' and not the bus.** A tool needs a signed-in user, which a visitor is not. The bus drops an event it can't deliver for some minutes and doesn't say so, and a call lost that way would never be counted.
- **The scheduler uses campaigns' two calls in the release that brings them** (departure from the repository's rule that callers use an addition in the next release). Every mix works: an older campaigns has no such call, so the calls wait to be told until it does, and an older scheduler sends nothing. Nothing a visitor meets depends on either.
- **Some calls are not counted, and that is accepted.** The site's page remembers a code for 90 days, in the visitor's browser alone. Safari may forget it after about 7 days without a visit to the site, and a visitor who schedules in another browser brings none. Such a call goes as any other, without a code.
- **Telling waits for nothing else, and nothing waits for it**, so a campaigns that hangs holds up no email and no removal of an event, and a Google that hangs doesn't keep campaigns from being told.
- **A failure ends only that call's turn.** One that campaigns can't take must not keep the others from being told.
- **A stop doesn't wait for campaigns.** The call stays to be told and the next start tells it, so a restart is no slower for it.
- **The services file is read for each use**, as the pages read it, so an entry that comes later is found without a restart.
- **A code campaigns once did not know is not asked about again to tell it**, even if a restored database of campaigns' would know it later. `list_times` does ask, and shows what it then knows.

## REQUIREMENTS

- R-I5FO-WL1Z: The `internal/campaigns` package MUST export `type Config struct { ServicesPath string; Telemetry *telemetry.Writer; After func(d time.Duration) <-chan time.Time }`, `type Client`, `func New(cfg Config) *Client` and `type Tracking struct { ID, Candidate, Label string }`, each struct with exactly these fields in this order; the methods `Tell(ctx context.Context, t store.Telling) (known bool, err error)` and `Find(ctx context.Context, codes []string) (map[string]Tracking, error)` of `*Client`, `store` being `internal/store` (`D04-store`); the constants `TellWithin = 10 * time.Second`, `FindWithin = 2 * time.Second`, `MaxCodes = 100` and `MaxAnswer = 1 << 20`; and the non-nil error `ErrUnavailable`.
- R-24D5-EOGH: `Tell` MUST tell campaigns of a call with `POST /calls` over the socket the services file gives for `campaigns`, the body a JSON object of exactly `call`, the booking's id, `code`, `start`, `confirmed` and `cancelled`, the times in UTC in the layout `time.RFC3339` and the last null for a call not cancelled, and return the `known` of the answer, a boolean.
- R-25L1-SG76: `Find` MUST ask campaigns with `POST /tracking` over the same socket, the body a JSON object of exactly `codes`, an array that names each different code once and at most `MaxCodes` in one request, and return by code the `id`, `candidate` and `label` of each code asked about that has an object in the answer's array `tracking`, where `code` names it.
- R-26SY-67XV: When `Tell` or `Find` asks campaigns and gets no usable answer, it MUST return an error matching `ErrUnavailable`: the services file gives no socket for campaigns, the whole answer is not there within `TellWithin` or `FindWithin`, a status is not 200, or a body is longer than `MaxAnswer` bytes or is no JSON object with the boolean `known`, or with the array `tracking` whose every object has a `code` and an `id`.
- R-TPAK-31O8: A booking MUST keep the `tracking` sent with its details as its code, in lower case, when that is 26 characters, each a letter from `a` to `z` in either case or a digit from `2` to `7`, and have no code otherwise, but a correction of a hold that has a code keeps that code, and nothing the visitor typed is changed by any of it.
- R-TQIG-GTEX: Campaigns MUST be told of a call with a code when it is confirmed, when the scheduler finds that the owner has moved its event while the call is still to come, then with the new start, and when it is cancelled, by anyone, each time without waiting for the next pass, but never of a hold or of a call without a code, nor again of a call once campaigns has answered that it does not know the code.
- R-KCXW-PZZY: A call campaigns is to be told of MUST be told again at every pass until campaigns has given a usable answer about it as it now stands.
- R-KE5T-3RQN: A call campaigns is still to be told of when the scheduler stops MUST be told by the first pass of the next run.
- R-KFDP-HJHC: A call campaigns is still to be told of once it has taken place MUST be told at every pass then too.
- R-WB6C-Z75Z: A call campaigns gives no usable answer about MUST NOT keep any other call that is to be told from being told at the same pass.
- R-GS5I-CXZ9: A call that changes while campaigns has yet to answer about it MUST be told again as it then stands when that answer says that campaigns knows the code.
- R-WDM5-QQND: A call campaigns has given a usable answer about, as the call now stands, MUST NOT be told again until the owner moves its event again or the call is cancelled, so not when the call follows a move that campaigns was told of.
- R-2CWG-32NC: A `POST /calls` MUST NOT carry anything the visitor typed, nor who scheduled, moved or cancelled the call.
- R-2E4C-GUE1: Every answer to a visitor, the owner's screen, the emails and the calendar MUST be the same, and as soon, whether the code sent with the details is known, unknown, malformed or missing, and whether campaigns answers, fails or never answers.
- R-XULW-SPIW: No email, no event on the owner's calendar, no calendar file or link that adds the call to a calendar, no `/visitor/` answer and no page of the owner's screen MUST hold a call's code or anything campaigns answered.
