# D15-tracking

What ties a call to the tracking link that brought the visitor. A tracking link stands for something the owner put out, a letter, an email or an ad, and campaigns keeps what each stands for. The scheduler keeps the link's code with the booking, sends it with the events that tell of the call (`D17-call-events`), which campaigns accepts, and shows the owner's agents where a call came from (`D10-tools`).

It never gets in the way of scheduling. Nothing a visitor does waits for campaigns or can fail because of it, and neither does an email or the calendar.

## The code

The site's page sends the code with the visitor's details. It comes from a browser, so it can be anything: what is not spelled as a code counts as none, and the visitor is never told. A correction keeps the code of the hold it corrects, since that is the link that brought the visitor; when that hold has none, the code sent with the correction counts. One made in place of a hold that has ended is a new booking and has the code sent with it.

The code and what it stands for are the owner's business. His agents see them. No email, calendar or page shows them, his own screen included.

## Asking what a code stands for

The tools that show a call, `list_times`, `cancel_call`, `move_call` and `set_call_length`, ask for the codes they show, all at once, and give campaigns two seconds, since an agent is waiting. An answer that is only partly usable counts as none, so an agent is told that campaigns could not be asked and never that a code is unknown when it may not be. The hours of three weeks, and the few calls moved further ahead, bound how many codes there are.

## The call to campaigns

It goes over campaigns' socket on the host, as connectors ask connections for a token, and no address outside reaches it. An answer may have members the scheduler does not know, so campaigns can add one in a release of its own. An answer is at most 1 MiB, far more than 100 codes need, so a campaigns gone wrong can't fill the scheduler's memory. Each use of a tool that shows calls holds the codes of the calls it shows, at most those of the hours of three weeks and of the few calls moved further ahead, what campaigns said of them, and one answer at a time.

## Recorded decisions

- **Asking is a plain call over the socket, not a tool of campaigns' and not an event.** It is a question whose answer the agent waits for, not news. What becomes of a call is news, and goes by event.
- **Some calls are not counted, and that is accepted.** The site's page remembers a code for 90 days, in the visitor's browser alone. Safari may forget it after about 7 days without a visit to the site, and a visitor who schedules in another browser brings none. Such a call goes as any other, without a code.
- **The services file is read for each use**, as the pages read it, so an entry that comes later is found without a restart.

## REQUIREMENTS

- R-3G4R-0M7M: The `internal/campaigns` package MUST export `type Config struct { ServicesPath string; Telemetry *telemetry.Writer; After func(d time.Duration) <-chan time.Time }`, `type Client`, `func New(cfg Config) *Client` and `type Tracking struct { ID, Candidate, Label string }`, each struct with exactly these fields in this order; the method `Find(ctx context.Context, codes []string) (map[string]Tracking, error)` of `*Client`; the constants `FindWithin = 2 * time.Second`, `MaxCodes = 100` and `MaxAnswer = 1 << 20`; and the non-nil error `ErrUnavailable`.
- R-3NG5-B8NS: `Find` MUST ask campaigns with `POST /tracking` over the socket the services file gives for `campaigns`, the body a JSON object of exactly `codes`, an array that names each different code once and at most `MaxCodes` in one request, and return by code the `id`, `candidate` and `label` of each code asked about that has an object in the answer's array `tracking`, where `code` names it.
- R-3HCN-EDYB: When `Find` asks campaigns and gets no usable answer, it MUST return an error matching `ErrUnavailable`: the services file gives no socket for campaigns, the whole answer is not there within `FindWithin`, a status is not 200, or a body is longer than `MaxAnswer` bytes or is no JSON object with the array `tracking` whose every object has a `code` and an `id`.
- R-TPAK-31O8: A booking MUST keep the `tracking` sent with its details as its code, in lower case, when that is 26 characters, each a letter from `a` to `z` in either case or a digit from `2` to `7`, and have no code otherwise, but a correction of a hold that has a code keeps that code, and nothing the visitor typed is changed by any of it.
- R-3IKJ-S5P0: Every answer to a visitor, the owner's screen, the emails and the calendar MUST be the same, and as soon, whether the code sent with the details is known, unknown, malformed or missing, and whether campaigns or the events app answers, fails or never answers.
- R-XULW-SPIW: No email, no event on the owner's calendar, no calendar file or link that adds the call to a calendar, no `/visitor/` answer and no page of the owner's screen MUST hold a call's code or anything campaigns answered.
