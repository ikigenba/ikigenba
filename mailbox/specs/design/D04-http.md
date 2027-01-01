# D04-http

mailbox's whole HTTP interface: five calls under `/api/`, with which a session takes a name, says it is over, sees who there is, sends a text and waits for its own. `internal/api` answers them over the records of `D03-store`. A client can be written from this document alone.

## Signing in

A client sends every call to `https://mailbox.<host>` with a personal access token from auth, as `Authorization: Bearer <token>`. nginx checks it before mailbox sees the request and answers 401 when it is missing and 403 when auth refuses it, never a redirect. The token says which user is calling, and everything belongs to that user: another user's `reviewer@ld01` is another mailbox, and neither can see or reach the other's.

## Sessions, names and addresses

A session is whatever reads one mailbox, an agent's session or a person's terminal. Three values name it, and the client gives them on every call it makes for that session: `host`, the machine; `session`, the session's id; and `process`, the process it runs in. The last two are texts of the client's choosing, 1 to 255 bytes each, which mailbox only compares. A process id alone is a poor `process`, since the system uses it again; one with the process's start time beside it is not.

The address is `name@host`. A name is 1 to 64 characters and a host 1 to 255, each an ASCII letter, a digit, `.`, `_` or `-`, and they are compared exactly, capitals included.

A session holds one name at a time, and a name is held by one session at a time. All three values must match the registration that holds the name, which is what keeps a late call from a dead process from acting for the session that was resumed in its place. A session that is not the holder is one of two things, and a client is told which:

- **Taken over**: another session registered its name since, or the same session id did from another process.
- **Holding none**: it never registered, was ended, or its session id went on to another name.

## The form of a call

`register`, `end`, `send` and `wait` are `POST`s whose body is one JSON object in UTF-8 of at most 512 KiB, which holds the longest text even with every byte of it escaped. `list` is a `GET` with query parameters. The `Content-Type` of a request is not looked at, a member mailbox doesn't know is ignored, and one that is `null` counts as left out. A member that is there is always checked: an empty `session` is refused and never read as none.

An answer of 200 is JSON, whole but for a wait's that breaks off (see Writing a client), and 204 has no body. A refusal is plain text, one line for a person to read; only an ambiguous send has more. A program goes by the status alone. Times are RFC 3339 in UTC, to the second.

## Register

`POST /api/register` with `host`, `session`, `process` and, optionally, `name`. The answer is `address`.

The newest to register takes the name, whoever holds it. Without a `name` the session gets the one its host and session id last had, even from another process, after an end, or when somebody else holds it now; that is how a resumed session finds its mailbox again. When there is none the answer is 410, and the client has to give one.

Registering another name gives up the first, whose address is then ended. Registering the name already held changes nothing but the time it was last heard from, which ends a silence, so a client that got no answer simply repeats the call.

## End

`POST /api/end` with `host`, `process` and, optionally, `session`. With `session` it ends that one; without, every session of that process, for a client that sees the process die. The answer is always 204, also when there was nothing to end, so it can be repeated, and a late one harms nobody.

Ending gives up the name. The address stays, its messages with it, and new ones are kept for whoever registers the name next.

## List

`GET /api/list` answers `addresses`, each with its `address`, `state` and `last_heard`, by name and then host, ended ones included. `state` and `host` keep those that are equal to them. `name` may hold `*`, which stands for any run of characters, none included; there is no other pattern. An empty parameter is one left out.

It pages as the suite's lists do: `limit` is 1 to 500, 25 when left out, and `next` is there when more follow. `next` goes back as `page`, with the same filters.

| State | Since |
|---|---|
| `registered` | a session registered the name and has not waited yet |
| `listening` | it waited |
| `silent` | nothing was heard from it for `MAILBOX_SILENT_SECONDS`, an hour by default |
| `ended` | nobody holds the name |

A session is heard from when it registers, sends or waits, and all the while a wait of its own is open, up to the moment it closes; a wait refused with 503 because too many are open counts too. A silent one still holds its name, and its next call brings it back to what it was. Silence is worked out when somebody asks.

## Send

`POST /api/send` with `host`, `session`, `process`, `to` and `text`. The answer is the `address` it went to and the message's `number`. The sender must hold a name, since that is the address the message comes from.

`to` is an address, or a name alone when only one address has that name, ended ones counted. When several have it the answer is 422: its first line is the refusal and each line after it one of the addresses, and the client sends again to one of them. An address nobody ever registered is 404. An ended one is not refused.

`text` is plain text of 1 to 65,536 bytes of UTF-8, handed over as it was sent. The message is stored before the send is answered and before anyone is told of it. A send whose answer was lost may have arrived, and sending it again makes a second message.

## Wait

`POST /api/wait` with `host`, `session`, `process` and, optionally, `confirm` and `hold`. The answer is `messages`, each with its `number`, `from`, `sent` and `text`, by number.

Every message not yet confirmed is handed over, all of them in one answer and at once when there are any. Otherwise the call is held, and answered the moment a message arrives. `hold` is the longest it is held, in whole seconds: 0 is not at all, to read what is there, and left out, or above the service's own, it is the service's own, `MAILBOX_HOLD_SECONDS`, 30 minutes by default. A hold that runs out is answered 200 with no messages.

`confirm` is the last number the client has seen, and it is the only confirmation there is: messages up to it are not handed over again, and any other is, as often as it takes. A number lower than one confirmed before changes nothing. One that is not the number of a message to this address is refused with 400 and confirms nothing, because a session that went on to another name could otherwise confirm, with its old number, messages nobody has seen yet.

Two races are accepted, because neither loses a message and no permitted test can force either. When a session has two waits open and one hands a message over and the client confirms it before the other has read the records, the other finds nothing and stays held. And a session that loses its name and takes it back before its held wait wakes keeps that wait, which is not answered 409 or 410.

Confirmation belongs to the address, not the session, so whoever takes a name is handed what the one before left unconfirmed. Numbers only go up and no two messages share one, whatever their addresses, so those of one address skip.

## Writing a client

1. Register, and keep the address.
2. Wait without `confirm`.
3. On 200 with messages, deliver them, then wait again with `confirm` at the highest number delivered. Confirm nothing that is not delivered: until then it is safe with mailbox, and afterwards it is not handed over again.
4. On 200 without messages, wait again with the same `confirm`, or none. When the answer came well before the hold was over, the service is stopping: pause a second first.
5. After registering again, leave `confirm` out of the first wait, because the name may be another one, and a number from the old one is refused.
6. End when the session is over.

A wait's answer is for one address. One with more messages than mailbox reads at a time breaks off when the database fails midway, or when the session loses or changes its name midway, and the status is 200 by then. Its JSON is then incomplete, so a client reads the whole answer before it uses any of it, and treats one that does not parse as a 503: it confirms nothing and waits again, and that answer says when the name is gone.

A held request carries no bytes until it is answered, so a client sends its own `hold` and sets its HTTP timeout above it, and turns on TCP keepalive, without which it may not notice that the connection is gone, and mailbox may keep a vanished client's wait open until its hold ends.

| Status | What it means | What a client does |
|---|---|---|
| 200, 204 | done | goes on |
| 400 | a member or parameter is missing or wrong, or `confirm` is no message of this address | doesn't repeat it; after a `confirm`, waits without one |
| 401 | nginx: no token | stops, and asks the person for a token |
| 403 | nginx: a token auth refuses | stops, and asks the person for a new token |
| 404 | the address was never registered | tells the sender |
| 405 | another method than the call's | is a fault in the client |
| 409 | the session's name was taken over | stops waiting, and doesn't register again by itself, or two sessions would take the name from each other for ever |
| 410 | the session holds no name, or a register without one found none | on an open wait, stops it, since the session ended or took another name; on any other call, registers again, with a name, only if the session is to go on |
| 413 | the text or the body is too long | tells the sender |
| 422 | several addresses have the name | sends to one of those listed |
| 503 | too many waits are open, or the database failed | pauses and repeats |
| any other 5xx, or no answer | mailbox is restarting or away | pauses and repeats, but see Send |

## Bounds

A held wait holds its connection's buffers and a few values, and no message. At most `MAILBOX_MAX_WAITS` are held at once; one more is answered 503 without waiting, and what it confirmed stands. An answer that needs no holding is never refused for it. A request body is at most `MaxBody`. A wait's messages are read `store.BatchSize` at a time and each batch, 256 KiB of text at most, is written before the next is read, so a long backlog takes time and not memory; the addresses of an ambiguous send are written the same way. A page of the list is at most 500 entries and one more. Nothing runs for a wait while nothing happens.

Stopping lets every held wait go at once, as a hold that ran out, so a release never waits for them.

## Recorded decisions

- **No MCP tools.** MCP gave no way to wake an idle agent on every client without losing something, so mailbox is reached over HTTP alone.
- **A hold that runs out and a service that stops are both a success with no messages**, because the client does the same after either: it waits again.
- **An ended address counts when a send leaves out the host.** It is an address like any other and keeps what is sent to it, so passing over it would be a guess at which one was meant.
- **An address nobody registered is refused and an ended one is not.** The first is most likely a mistake; the second has a mailbox that its next session reads.
- **A sender must hold a name**, because the address a message comes from is the one its session registered.
- **A refusal is one plain line**, as artifacts answers programs, and the status says which it is. An ambiguous send alone carries more, since the client needs the addresses.
- **The refusal of a bad `page` is appkit's shared sentence**, which speaks of a tool although mailbox has none. One word is not worth a release of appkit.
- **The wait is not paged**, as the suite's Listing would have it. An agent gets everything that is there in one turn, and reading it in batches keeps memory bounded.
- **The hold is long**, so that an idle agent asks rarely. It is under nginx's limit for this service. The time that makes a session silent may be shorter, since an open wait counts as contact.
- **Taken over and holding none are told apart**, because the one should stop and the other register.
- **An end is never refused.** Whoever sends it can do nothing about the answer.
- **A message may be seen twice and is never lost.** A client that fails between delivering and confirming is handed the same messages again.
- **The sender is not proved.** `from` is the name its sender registered, and every agent of a user holds the same token.
- **Not there**: threads, groups, broadcast, attachments, priorities, receipts, deletion, and sharing between users.

## REQUIREMENTS

- R-B3TP-B57I: The `internal/api` package MUST export `type Config struct { Store *store.Store; After func(d time.Duration) <-chan time.Time; Hold time.Duration; MaxWaits int }`, with exactly these fields in this order, `store` being `internal/store` (`D03-store`), `type Server`, `func New(cfg Config) *Server`, and on `*Server` the methods `ServeHTTP(w http.ResponseWriter, r *http.Request)` and `Stop()`.
- R-B51L-OWY7: The `internal/api` package MUST export the constants `MaxText = 65536` and `MaxBody = 512 << 10`, and the string copy constants `BadRequest`, `NotAllowed`, `TooLarge`, `NoName`, `Taken`, `NoAddress`, `Ambiguous`, `BadConfirm` and `Busy`, each non-empty, holding no newline, and distinct from the others and from `store.Unreachable`.
- R-B69I-2OOW: A `*Server` MUST answer `POST` at `/api/register`, `/api/end`, `/api/send` and `/api/wait` and `GET` at `/api/list`, and any other method at one of these paths with 405, `NotAllowed` and an `Allow` header naming the one it answers.
- R-B7HE-GGFL: Every call MUST act for the user whose id is the `UserID` of the request's appkit `identity.Caller`, so that two users who register the same address have two mailboxes, and neither lists, sends to or is handed anything of the other's.
- R-B8PA-U86A: A `POST` MUST read its body as one JSON object whatever the request's `Content-Type`, ignore members it does not know, take a member that is `null` as absent, and answer 400 with `BadRequest` when the body is anything else or a member is missing or of another type than its call states.
- R-B9X7-7ZWZ: A body of more than `MaxBody` bytes MUST be answered 413 with `TooLarge`, and a send of `MaxText` bytes of text, each escaped in six characters, MUST be accepted.
- R-WV0C-357K: In the body of a `POST`, a `host` that is not 1 to 255 characters, a `name` that is not 1 to 64 characters, either with a character other than an ASCII letter, a digit, `.`, `_` or `-`, and a `session` or `process` that is not 1 to 255 bytes MUST each be answered 400 with `BadRequest`, an empty optional one included.
- R-EQY7-LLVP: Every answer of 200 MUST have the `Content-Type` `application/json` and a JSON object as its body, except that the body of a wait's answer that breaks off is not valid JSON.
- R-BDKW-DB52: Every refusal MUST have the `Content-Type` `text/plain; charset=utf-8` and as its body the text its requirement names and a newline.
- R-WTSF-PDGV: A call answered with a status from 400 to 499 MUST change no address, message, confirmation or time last heard, except that an open wait answered so because its session lost its name later keeps what it confirmed and its contact.
- R-BG0P-4UMG: A call whose records cannot be read or written MUST be answered 503 with `store.Unreachable` when nothing of its answer has been written yet.
- R-BH8L-IMD5: `POST /api/register` with `host`, `session`, `process` and `name` MUST make that session the holder of `name@host`, whoever held it before, and answer 200 with the member `address`, that address; unless the session held it already, its state is then `registered`.
- R-BJOE-A5UJ: A register without `name` MUST act as one with the name that the user's `host` and `session` last held, whatever process held it and whether it has since ended or been taken over, and MUST be answered 410 with `NoName` when they never held one.
- R-WXG4-UOOY: Registering a name MUST end every other address that the same `host` and `session` still holds, from whatever process, so that its state is `ended`.
- R-WYO1-8GFN: Registering the name the session already holds MUST leave its open wait as it is, and its state too, except that it is no longer `silent`.
- R-BNC3-FH2M: `POST /api/end` with `host`, `process` and `session` MUST end the address that session holds, and without `session` every address held by a session of that `host` and `process` and no other, and be answered 204 with an empty body.
- R-BOJZ-T8TB: An end for a session that holds no name, one whose name was taken over by the same session id from another process included, MUST be answered 204 and change nothing.
- R-BPRW-70K0: `GET /api/list` MUST answer 200 with the member `addresses`, an array, empty when there are none, of objects with exactly the members `address`, `state` and `last_heard`, one for each address of the user that was ever registered and passes the filters, by name and then host, each in byte order.
- R-BQZS-KSAP: The query parameters of a list MUST filter it when they are not empty: `state` and `host` to the addresses whose own is equal, and `name` to those whose name it matches, `*` standing for any run of characters, the empty one included, and every other character for itself.
- R-BS7O-YK1E: A list MUST hold at most `limit` addresses, `paging.DefaultLimit` of appkit when `limit` is absent or empty, and have the member `next`, a string, exactly when more follow; the same list with `next` as its `page` goes on after the last address, and an empty `page` is the first.
- R-BTFL-CBS3: A list MUST be answered 400 with `paging.BadPage` for a `page` no list issued, with the text of `paging.Window`'s error for a whole `limit` outside 1 to `paging.MaxLimit`, and with `BadRequest` for a `limit` that is no whole number, a `state` other than the four of `D03-store`, a `host` no address can have, or a `name` that is not 1 to 64 of the characters of a name and `*`.
- R-BUNH-Q3IS: An address MUST be listed as `registered` from when a session takes it until that session first waits, `listening` from then on, and `ended` from when its session ends or registers another name until a session registers it again.
- R-BVVE-3V9H: An address that is not ended MUST be listed as `silent` once its session was last heard from as long ago as the store's `Config.Silent` or longer, and, when the session is heard from again, as what it was before, or as `listening` when that was by a wait.
- R-WW88-GWY9: `last_heard` MUST be the time of the last register, send or wait by the session holding the address that was not refused, a wait answered 503 with `Busy` counting as one that was not; a wait's time is the time of the list itself while it is open, so that the address is not listed as `silent` however long that is, and the time it closed from then on.
- R-OYRK-OTFK: `POST /api/send` with `host`, `session`, `process`, `to` and `text` MUST keep `text` as a message for the address `to` names, from the address the session holds, and answer 200 with exactly the members `address`, the one it went to, and `number`, a whole number from 1 that is higher than that of every earlier message, whatever its address or user.
- R-BZJ3-96HK: A `to` that is a name without `@` MUST name the one address of the user that has that name, an ended one counted.
- R-C1YW-0PYY: When several addresses have the name that a `to` without `@` gives, the send MUST be answered 422 with `Ambiguous` and, after it, each of those addresses on a line of its own, by host, ended ones included.
- R-C36S-EHPN: A send to an address, or a name, that was never registered MUST be answered 404 with `NoAddress`.
- R-C4EO-S9GC: A `to` that is neither a name nor a name, `@` and a host, each as a register takes them, and an empty `text` MUST be answered 400 with `BadRequest`, and a `text` of more than `MaxText` bytes of UTF-8 413 with `TooLarge`.
- R-C5ML-6171: A message sent to an address whose state is `ended` or `silent` MUST be handed to the next wait of the session that then holds the address.
- R-C6UH-JSXQ: `POST /api/wait` with `host`, `session` and `process` MUST answer 200 with exactly the member `messages`, an array, at once when the address the session holds has unconfirmed messages: every one of them, by number, each an object with exactly the members `number`, `from`, the sender's address, `sent`, the time it was sent, and `text`, exactly the text that was sent.
- R-C82D-XKOF: Every time in an answer MUST be by the clock the store was given, in RFC 3339, in UTC and to the second, such as `2027-01-01T09:30:00Z`.
- R-ES63-ZDME: A wait MUST hand over messages of one address alone, so that when the address has more than `store.BatchSize` unconfirmed messages and, from the answer's first write on, the records can no longer be read, or the session no longer holds that address, also when it holds another by then, the answer holds only messages of the first `store.BatchSize` and its body is not valid JSON.
- R-CAI6-P45T: A wait of a session whose address has no unconfirmed message MUST be held, and every open wait of the session MUST be answered with the message as soon as one is sent to the address.
- R-CBQ3-2VWI: A held wait MUST be answered 200 with an empty `messages` when the channel that `Config.After` returned for its hold delivers.
- R-CCXZ-GNN7: The hold of a wait MUST be its `hold` in seconds, or `Config.Hold` when `hold` is absent or longer; a `hold` of 0 is answered at once, with an empty `messages` when there is none, and one that is negative or no whole number 400 with `BadRequest`.
- R-P17D-GCWY: A wait whose `confirm` is the number of a message sent to the address the session holds MUST confirm every message of that address up to it, so that no later wait hands it over, whoever holds the address by then, while every message above the highest number confirmed is handed over by each wait; a `confirm` of 0, or of such a message no higher than an earlier one, changes nothing.
- R-P2F9-U4NN: A `confirm` above 0 that is not the number of a message sent to the address the session holds, one above the newest and one of another address's message included, MUST be answered 400 with `BadConfirm` and confirm nothing, and one that is negative or no whole number 400 with `BadRequest`.
- R-CGLO-LYVA: A send or a wait by a session whose name was taken over, by another session or by the same session id from another process, MUST be answered 409 with `Taken`, and one by a session that holds none for any other reason 410 with `NoName`.
- R-CHTK-ZQLZ: An open wait MUST be answered at once, 409 with `Taken` when the session's name is taken over, and 410 with `NoName` when the session ends or its session id registers another name.
- R-CJ1H-DICO: While `Config.MaxWaits` waits are held, a further one that would be held MUST be answered 503 with `Busy` at once, its `confirm` standing, and one that has messages to hand over or a `hold` of 0 MUST be answered as ever.
- R-CK9D-RA3D: A held wait whose request's context is done MUST end and no longer count as held or as contact.
- R-CMP6-ITKR: `Stop` MUST have every held wait, and every later one that would be held, answered at once 200 with an empty `messages`, leave every other call answered as before, and be safe to call more than once and while requests are served.
