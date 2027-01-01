# D15-tracking

What ties a call to the tracking link that brought the visitor. A tracking link stands for something the owner put out, a letter, an email or an ad, and campaigns keeps what each stands for. The scheduler keeps the link's code with the booking, tells campaigns what becomes of the call, and shows the owner's agents where a call came from (`D10-tools`).

It never gets in the way of scheduling. Nothing a visitor does waits for campaigns or can fail because of it, and neither does an email or the calendar.

## The code

The site's page sends the code with the visitor's details. It comes from a browser, so it can be anything: what is not spelled as a code counts as none, and the visitor is never told. A correction keeps the code of the hold it corrects, since that is the link that brought the visitor; when that hold has none, the code sent with the correction counts. One made in place of a hold that has ended is a new booking and has the code sent with it.

The code and what it stands for are the owner's business. His agents see them. No email, calendar or page shows them, his own screen included.

## What campaigns is told

A call counts once it is confirmed. Campaigns is then told its booking's id, the code, when the call is for and when it was confirmed; again when the owner moves it, with the new start; and again when it is cancelled, by anyone, with when. Each time it is told the whole, so the last word is enough and saying it twice does no harm. Any move is told, one back to the start campaigns last answered about too: it may have taken the other start and its answer been lost. A new length is not told. Campaigns is never told who the visitor is, nor who made the change. A time only held is nothing to it.

Campaigns answers whether it knows the code. When it doesn't, that call is never told again: codes are neither changed nor given out twice, so an unknown one stays unknown. Any other outcome, no answer included, leaves the call owed. Owed calls are told again when any call is next scheduled, moved or cancelled, and when the scheduler starts. No timer runs for them, so after a campaigns that was down its count can be behind until the next such moment, which is accepted.

## Asking what a code stands for

The tools that show a call, `list_times`, `cancel_call`, `move_call` and `set_call_length`, ask for the codes they show, all at once, and give campaigns two seconds, since an agent is waiting. An answer that is only partly usable counts as none, so an agent is told that campaigns could not be asked and never that a code is unknown when it may not be. The hours of three weeks, and the few calls moved further ahead, bound how many codes there are.

## The two calls

Both go over campaigns' socket on the host, as connectors ask connections for a token, and no address outside reaches them. An answer may have members the scheduler does not know, so campaigns can add one in a release of its own. An answer is at most 1 MiB, far more than 100 codes need, so a campaigns gone wrong can't fill the scheduler's memory. Telling holds one call and one answer at a time, however many calls wait to be told. Each use of a tool that shows calls holds the codes of the calls it shows, at most those of the hours of three weeks and of the few calls moved further ahead, what campaigns said of them, and one answer at a time.

## Recorded decisions

- **A plain call over the socket, not a tool of campaigns' and not an event on the bus.** A tool needs a signed-in user, which a visitor is not. The suite's services tell each other things by events, and this call departs from that: campaigns accepts no such event, and would have to a release before the scheduler sent one.
- **Some calls are not counted, and that is accepted.** The site's page remembers a code for 90 days, in the visitor's browser alone. Safari may forget it after about 7 days without a visit to the site, and a visitor who schedules in another browser brings none. Such a call goes as any other, without a code.
- **Telling waits for nothing else, and nothing waits for it**, so a campaigns that hangs holds up no email and no change to the calendar, and a Google that hangs doesn't keep campaigns from being told.
- **A failure ends only that call's turn.** One that campaigns can't take must not keep the others from being told.
- **A stop doesn't wait for campaigns.** The call stays owed and the next start tells it, so a restart is no slower for it.
- **The services file is read for each use**, as the pages read it, so an entry that comes later is found without a restart.
- **A code campaigns once did not know is not asked about again to tell it**, even if a restored database of campaigns' would know it later. `list_times` does ask, and shows what it then knows.

## REQUIREMENTS

- R-I5FO-WL1Z: The `internal/campaigns` package MUST export `type Config struct { ServicesPath string; Telemetry *telemetry.Writer; After func(d time.Duration) <-chan time.Time }`, `type Client`, `func New(cfg Config) *Client` and `type Tracking struct { ID, Candidate, Label string }`, each struct with exactly these fields in this order; the methods `Tell(ctx context.Context, t store.Telling) (known bool, err error)` and `Find(ctx context.Context, codes []string) (map[string]Tracking, error)` of `*Client`, `store` being `internal/store` (`D04-store`); the constants `TellWithin = 10 * time.Second`, `FindWithin = 2 * time.Second`, `MaxCodes = 100` and `MaxAnswer = 1 << 20`; and the non-nil error `ErrUnavailable`.
- R-24D5-EOGH: `Tell` MUST tell campaigns of a call with `POST /calls` over the socket the services file gives for `campaigns`, the body a JSON object of exactly `call`, the booking's id, `code`, `start`, `confirmed` and `cancelled`, the times in UTC in the layout `time.RFC3339` and the last null for a call not cancelled, and return the `known` of the answer, a boolean.
- R-25L1-SG76: `Find` MUST ask campaigns with `POST /tracking` over the same socket, the body a JSON object of exactly `codes`, an array that names each different code once and at most `MaxCodes` in one request, and return by code the `id`, `candidate` and `label` of each code asked about that has an object in the answer's array `tracking`, where `code` names it.
- R-26SY-67XV: When `Tell` or `Find` asks campaigns and gets no usable answer, it MUST return an error matching `ErrUnavailable`: the services file gives no socket for campaigns, the whole answer is not there within `TellWithin` or `FindWithin`, a status is not 200, or a body is longer than `MaxAnswer` bytes or is no JSON object with the boolean `known`, or with the array `tracking` whose every object has a `code` and an `id`.
- R-TPAK-31O8: A booking MUST keep the `tracking` sent with its details as its code, in lower case, when that is 26 characters, each a letter from `a` to `z` in either case or a digit from `2` to `7`, and have no code otherwise, but a correction of a hold that has a code keeps that code, and nothing the visitor typed is changed by any of it.
- R-YGMP-R3C8: Campaigns MUST be told of a call with a code at once when it is scheduled, when the owner moves it to another start, then with the new one, and when it is cancelled, by anyone, and, once it has given a usable answer about the call as it now stands, not again until the next such change of that call, which a new length is not; but never of a hold or of a call without a code, nor again of a call once campaigns has answered that it does not know the code.
- R-ZV11-HPR1: A call campaigns is to be told of and has given no usable answer about, as the call now stands, MUST be told again when any call, with a code or without, is next scheduled, moved to another start or cancelled and when the scheduler next starts, after the call has taken place too, and not because time passes.
- R-2CWG-32NC: A `POST /calls` MUST NOT carry anything the visitor typed, nor who scheduled, moved or cancelled the call.
- R-2E4C-GUE1: Every answer to a visitor, the owner's screen, the emails and the calendar MUST be the same, and as soon, whether the code sent with the details is known, unknown, malformed or missing, and whether campaigns answers, fails or never answers.
- R-XULW-SPIW: No email, no event on the owner's calendar, no calendar file or link that adds the call to a calendar, no `/visitor/` answer and no page of the owner's screen MUST hold a call's code or anything campaigns answered.
