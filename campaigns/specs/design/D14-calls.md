# D14-calls

What the scheduler asks of campaigns, over campaigns' socket on the host: to keep a call against the tracking id it came from, and to say what codes stand for. `internal/calls` answers both; `D11-tracking-ids` keeps the calls.

| call | body | answer |
| --- | --- | --- |
| `POST /calls` | `{"call","code","start","confirmed","cancelled"}` | `{"known":true}` or `{"known":false}` |
| `POST /tracking` | `{"codes":["…"]}`, 1 to 100 | `{"tracking":[{"code","id","candidate","label"}]}` |

`call` is the scheduler's id for its booking. `start`, when the call is for, and `confirmed` are RFC 3339 texts, and so is `cancelled`, or it is null. The scheduler tells the whole call each time something changes and again until it gets an answer, so a call told twice is held once. `known` false says that the code stands for nothing and never will, and the scheduler asks no more. Any other failure is told by the status, and it tries again.

A code matches in any letter case. One that matches nothing isn't added to the unknown codes: it was, when the visitor opened the link.

Neither asks who is calling. A visitor confirms a call without signing in, so the scheduler has no user to name. nginx answers both paths 404 at the public name (`D10-on-a-space`), as connections' does for its tokens, so only a service on the host reaches them. No name, email, phone or message is asked for, and any other member is passed over, unread.

## What it holds

One body of at most 64 KB, and at most 100 ids for the answer.

## Recorded decisions

- **Not a tool**: appkit's MCP server refuses a caller without a user. **Not the bus**: its emitter doesn't say that an event was lost, and a call would be missing.
- **An unknown code is a 200.** It is an answer, not a failure, and must not look like an older campaigns, whose page handler answers these paths with a redirect.

## REQUIREMENTS

- R-063I-IV4Z: The `internal/calls` package, imported from the path `github.com/ikigenba/ikigenba/campaigns/internal/calls` with the package name `calls`, MUST export `const MaxBody = 65536` and `func Handler(st *store.Store) http.Handler`.
- R-07BE-WMVO: A `POST` of `/calls` whose body is a JSON object with a non-empty string `call` of at most 200 bytes, a string `code`, RFC 3339 strings `start` and `confirmed`, and a `cancelled` that is such a string, null, empty or absent MUST be answered `{"known":k}`, `k` being what `st.RecordCall` returns for the code in lower case and that call; so that the same body sent twice leaves one call, and one that never was a code is answered `{"known":false}`.
- R-08JB-AEMD: A `POST` of `/tracking` whose body is a JSON object whose `codes` is an array of 1 to `store.MaxLookup` strings MUST be answered `{"tracking":[…]}` with one object for each different string that in lower case is a tracking id's code, in the order given, whose members are exactly `code`, the string as given, and `id`, `candidate` and `label`, the id's, each a string; and `[]` when there is none.
- R-09R7-O6D2: Each answer R-07BE-WMVO and R-08JB-AEMD state MUST have status 200, `Content-Type` `application/json` and `Cache-Control` `no-store`. Any other request MUST be answered with an empty body and change nothing: 404 for another path, 405 with `Allow: POST` for another method, 400 for another body, one above `MaxBody` bytes included, of which at most `MaxBody + 1` are read, and 503 when the store can't be reached. Its headers make no difference, an identity's included, and a member not named above, such as `email`, is ignored and reaches no record, answer or event.
