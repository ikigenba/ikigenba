# D14-calls

What the scheduler tells campaigns of calls and asks it about codes. campaigns keeps a call against the tracking id it came from, told by an event on the bus or by a request over campaigns' socket on the host, and says over that socket what codes stand for. `internal/calls` answers all of it; `D11-tracking-ids` keeps the calls.

| call | body | answer |
| --- | --- | --- |
| `POST /calls` | `{"call","code","start","confirmed","cancelled"}` | `{"known":true}` or `{"known":false}` |
| `POST /tracking` | `{"codes":["…"]}`, 1 to 100 | `{"tracking":[{"code","id","candidate","label"}]}` |

`call` is the scheduler's id for its booking. `start`, when the call is for, and `confirmed` are RFC 3339 texts, and so is `cancelled`, or it is null. The caller tells the whole call each time, and may tell it again, so a call told twice is held once. `known` false says that the code stands for nothing and never will, so there is no use in telling it again. Any other failure is told by the status, and may be tried again.

A code matches in any letter case. One that matches nothing isn't added to the unknown codes: it was, when the visitor opened the link.

Neither asks who is calling. A visitor confirms a call without signing in, so the scheduler has no user to name. nginx answers both paths 404 at the public name (`D10-on-a-space`), as connections' does for its tokens, so only a service on the host reaches them. No name, email, phone or message is asked for, and any other member is passed over, unread.

## By events

campaigns accepts three events, each by its exact name: `call.scheduled`, `call.moved` and `call.cancelled`. All three carry the same attributes, every one always there and a string: `call`, `code`, `start`, `confirmed` and `cancelled`, in the forms `/calls` takes, `code` empty for a call that came from no code and `cancelled` empty for one not cancelled. Each tells the whole call as it then stands, so one handler serves all three, a later event makes up for a lost one and the same event twice in a row changes nothing.

An event is recorded as a `/calls` body with its attributes as members would be, through the one way both share. Only the outcome differs:

- `ok`: the call is recorded.
- `skip`: the event is nothing to campaigns. It has no code, or one that stands for nothing, or it is malformed.
- `error`: the store can't be used, and the events app delivers it again, until it has failed too often and campaigns' deliveries pause. `AGENTS.md`, Deploy, says how to bring them back.

The scheduler tells of every call, and most may have no code. The events app pauses a subscriber that goes on failing, so a call that is nothing to campaigns must never be a failure: one without a code is skipped before the store is asked, and a malformed event, which a second delivery wouldn't mend, is skipped too.

A delivery leaves nothing on the bus and in the trail only its request pair (`D09-trail`), so no code reaches either. The routes are `D03-serve`'s, and what `/events` and `/declarations` answer is `D05-events`'.

## What it holds

One body of at most 64 KB, or one delivery, which appkit bounds at 128 KB, and at most 100 ids for the answer.

## Recorded decisions

- **Not a tool**: appkit's MCP server refuses a caller without a user.
- **Calls come by the bus.** Inside a service a database transaction, between services an event. This replaces the decision against the bus, made because its emitter doesn't say that an event was lost. A lost event leaves the count slightly off until a later one for the same call puts it right, and that is accepted.
- **`/calls` stays as it is beside the events.** The scheduler tells by the events alone; the release before it told by `/calls`, and campaigns accepted the events a release before anyone sent them. So a scheduler that goes back a release is still heard. A later release may drop `/calls`.
- **Known limit: an old start can come back for a while.** After the scheduler goes back a release, an event still queued can arrive after a newer telling by `/calls` and put back an older start. Nothing compares times, since neither form says when it was told, and adding that would take a migration for a case this rare and this small: a cancellation is never undone (`D11-tracking-ids`), and the next telling of the call corrects its start.
- **An unknown code is a 200.** It is an answer, not a failure, and must not look like an older campaigns, whose page handler answers these paths with a redirect.

## REQUIREMENTS

- R-063I-IV4Z: The `internal/calls` package, imported from the path `github.com/ikigenba/ikigenba/campaigns/internal/calls` with the package name `calls`, MUST export `const MaxBody = 65536` and `func Handler(st *store.Store) http.Handler`.
- R-07BE-WMVO: A `POST` of `/calls` whose body is a JSON object with a non-empty string `call` of at most 200 bytes, a string `code`, RFC 3339 strings `start` and `confirmed`, and a `cancelled` that is such a string, null, empty or absent MUST be answered `{"known":k}`, `k` being what `st.RecordCall` returns for the code in lower case and that call; so that the same body sent twice leaves one call, and one that never was a code is answered `{"known":false}`.
- R-JYZA-D2IQ: The `internal/calls` package MUST export `func Handlers(st *store.Store) events.Handlers`, where `events` is appkit's package `github.com/ikigenba/ikigenba/appkit/events`.
- R-K076-QU9F: For an event named `call.scheduled`, `call.moved` or `call.cancelled` whose attributes, as the members of a `POST /calls` body, would be answered `{"known":true}` (R-07BE-WMVO), the handler of that name in `Handlers(st)` MUST return `events.OK()` and leave in the store what that `POST` would, whichever of the three names the event has; so that a call told by `call.scheduled`, then by `call.moved` with another `start`, then by `call.cancelled`, is held once, with the second `start` and cancelled, each of them delivered twice in a row changes nothing more, and a `call.moved` with an empty `cancelled` after them leaves it cancelled.
- R-K1F3-4M04: For an event of one of those names, the handler of that name in `Handlers(st)` MUST return `events.Skip()` and change nothing when its `code` is empty, whatever its other attributes and whether or not the store can be reached, and when its attributes, as the members of a `POST /calls` body, would be answered `{"known":false}` or 400 (R-07BE-WMVO, R-09R7-O6D2); so that a call with no code, one whose code stands for nothing and an event with no `code`, no `call` or a `start` that is no RFC 3339 text are each skipped, the first and the last also while the store can't be reached.
- R-K2MZ-IDQT: For an event of one of those names whose `code` is not empty and whose attributes, as the members of a `POST /calls` body, would be answered 503 (R-09R7-O6D2), the handler of that name in `Handlers(st)` MUST return `events.Fail(store.Unreachable)` and change nothing; so that the same event delivered again once the store can be reached is answered `events.OK()` and its call is held.
- R-08JB-AEMD: A `POST` of `/tracking` whose body is a JSON object whose `codes` is an array of 1 to `store.MaxLookup` strings MUST be answered `{"tracking":[…]}` with one object for each different string that in lower case is a tracking id's code, in the order given, whose members are exactly `code`, the string as given, and `id`, `candidate` and `label`, the id's, each a string; and `[]` when there is none.
- R-09R7-O6D2: Each answer R-07BE-WMVO and R-08JB-AEMD state MUST have status 200, `Content-Type` `application/json` and `Cache-Control` `no-store`. Any other request MUST be answered with an empty body and change nothing: 404 for another path, 405 with `Allow: POST` for another method, 400 for another body, one above `MaxBody` bytes included, of which at most `MaxBody + 1` are read, and 503 when the store can't be reached. Its headers make no difference, an identity's included, and a member not named above, such as `email`, is ignored and reaches no record, answer or event.
