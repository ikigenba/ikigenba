# D04-http

mailbox's whole HTTP interface: six calls under `/api/`, with which a session registers, says it is over, sees who there is, sends a text, watches another session and waits for its own messages. `internal/api` answers them over the records of `D03-store`. A client can be written from this document alone.

## Signing in

A client sends every call to `https://mailbox.<host>` with a personal access token from auth, as `Authorization: Bearer <token>`. nginx checks it before mailbox sees the request and answers 401 when it is missing and 403 when auth refuses it, never a redirect. The token says which user is calling, and everything belongs to that user: another user's `reviewer@ld01` is another mailbox, and neither can see or reach the other's.

## Sessions, names and addresses

A session is whatever reads one mailbox, an agent's session or a person's terminal. Three values name it, and the client gives them on every call it makes for that session: `host`, the machine; `session`, the session's id; and `process`, the process it runs in. The last two are texts of the client's choosing, 1 to 255 bytes each. A process id alone is a poor `process`, since the system uses it again; one with the process's start time beside it is not.

The session is the identity. Its mailbox belongs to it and ends with it. It is live from when it registers until it ends, and an ended one never comes back: the same id registering later is a new session, which starts with no messages and no watches.

A name is a label on a live session. A session has one name or none, and a name is held by one session at a time. The session's address is `name@host`, or `session@host` when it has no name. A name is 1 to 64 characters and a host 1 to 255, each an ASCII letter, a digit, `.`, `_` or `-`. An id is usable as an address only when it has the form of a name; a session with any other id needs a name and is reached by that alone.

Names, hosts and session ids are compared without regard to the case of ASCII letters, and shown as they were last registered. A `process` is compared exactly.

A session ends in one of three ways:

- **It is reported over**, by itself or with its whole process.
- **Handover**: another session of the same process registers its name. That is how a cleared window keeps its name.
- **Resume**: its session id registers from another process.

All three values must match a live session, which is what keeps a late call from a dead process from acting for the session that was resumed in its place. A call for a session that ended by a handover or a resume is answered 409, and one for a session that is not live for any other reason 410.

## The form of a call

`register`, `end`, `send`, `watch` and `wait` are `POST`s whose body is one JSON object in UTF-8 of at most 512 KiB, which holds the longest text even with every byte of it escaped. `list` is a `GET` with query parameters. The `Content-Type` of a request is not looked at, a member mailbox doesn't know is ignored, and one that is `null` counts as left out. A member that is there is always checked: an empty `session` is refused and never read as none.

An answer of 200 is JSON, whole but for a wait's that breaks off (see Writing a client), and 204 has no body. A refusal is plain text, one line for a person to read; only an ambiguous address and a held name have more. A program goes by the call and the status. Times are RFC 3339 in UTC, to the second.

## Register

`POST /api/register` with `host`, `session`, `process` and, optionally, `name`. The answer is `address` and, in one case, `held`.

With a `name` the session gets it when no live session holds it, when a session of the same process does, which then ends, or when the holder is the same session id in another process, which ends as well. A name held by any other session is refused with 409. The line after the refusal is a JSON object with the holder's `session` and `process`, and the name is free once that session has ended or taken another name.

Without a `name` the session gets the one its host and session id last had, even from another process or after an end; that is how a resumed session finds its name again. When another session holds that name by now, the session is registered without one, and `held` is the address it did not get. When it never had a name, it is registered without one too. A session that would be left without a name, and whose id has not the form of one, is refused with 422 and has to give a name.

`mailbox-service` is the name the service itself writes under, so as a name or a session id it is refused with 422.

A live session that registers again from its own process stays the same session, with its messages, its watches and its open waits. With another name it gives up the first, whose address is then ended. With the one it has, it only counts as heard from. With none it keeps the name it has, or, when it has none, gets back the last one it had once no other session holds that. So a client that got no answer simply repeats the call.

## End

`POST /api/end` with `host`, `process` and, optionally, `session`. With `session` it ends that one; without, every session of that process, for a client that sees the process die. The answer is 204, also when there was nothing to end, so it can be repeated, and a late one harms nobody. Only a malformed call is refused, with 400, or 413 when its body is too long, and a failing database answers 503.

However a session ends, its name is free and stays listed as ended, its unread messages are deleted, and whoever watches it gets an exit signal. Unread means not confirmed.

## List

`GET /api/list` answers `addresses`, each with its `address`, `state` and `last_heard`, and with `session`, the id of the session that holds it, unless nobody does. It gives every name ever registered, ended ones included, and with `all=true` also the live sessions that have no name. They come by what stands before the `@`, and then host. `state` and `host` keep those that are equal to them. `name` goes by what stands before the `@` and may hold `*`, which stands for any run of characters, none included; there is no other pattern. An empty parameter is one left out.

It pages as the suite's lists do: `limit` is 1 to 500, 25 when left out, and `next` is there when more follow. `next` goes back as `page`, with the same filters.

| State | Since |
|---|---|
| `registered` | the session registered and has not waited yet |
| `listening` | it waited |
| `silent` | nothing was heard from it for `MAILBOX_SILENT_SECONDS`, an hour by default |
| `ended` | nobody holds the name |

A session is heard from when it registers, sends, watches or waits, and all the while a wait of its own is open, up to the moment it closes; a wait refused with 503 because too many are open counts too. A silent one is still live: it holds its name, gets what is sent to it, and its next call brings it back to what it was. For a name nobody holds, `last_heard` is when its last holder was last heard from while holding it. Silence is worked out when somebody asks.

## Send

`POST /api/send` with `host`, `session`, `process`, `to` and `text`. The answer is the `address` of the session it went to and the message's `number`. The message comes from the sender's address at that moment, its name or else its id, and either can be answered.

`to` is a name or a session id, with `@` and a host or without. It reaches live sessions only: those that hold the name, or, when there are none, those that have the id. So a name wins over an equal id. Without a host it can reach several sessions, on different hosts. The answer is then 422: its first line is the refusal and each line after it the address of one of them, and the client sends again to one of those. When it reaches nobody the answer is 404, whether the address has ended or was never registered.

The message belongs to the session it reached, whichever address was used and whatever that session is called later. `text` is plain text of 1 to 65,536 bytes of UTF-8, handed over as it was sent. The message is stored before the send is answered and before anyone is told of it. A send whose answer was lost may have arrived, and sending it again makes a second message.

## Watch

`POST /api/watch` with `host`, `session`, `process` and `to`, which reaches a session as a send's does and is refused with 422 in the same way. The answer is 204.

When the watched session ends, the watcher gets one exit signal, however often it watched that session and whatever either of them was called since. A `to` that reaches nobody is not refused: the signal comes at once. A watch is over with its signal or when the watcher ends, so a watcher that is resumed watches again.

An exit signal is a message in the watcher's own mailbox. It wakes a wait, is handed over and is confirmed as any other. It comes from `mailbox-service` on the watcher's host, so it can't be answered: a send there is 404. Its `text` says what happened, for a person or an agent, and its member `exit` says it for a program: `address` is the address that was watched, the first one when the session was watched by both its name and its id, and `session` is the id of the session that ended, or, when the watch reached nobody, of the one that lost the address last, by ending or by taking another name. Without a host in the watch, the address is given with that session's host. `session` is left out when that session is still live, as after it gave up the name, or when the records name none. An address nobody ever had is given back as the watch gave it, without a host when it had none.

## Wait

`POST /api/wait` with `host`, `session`, `process` and, optionally, `confirm` and `hold`. The answer is `messages`, each with its `number`, `from`, `sent` and `text`, by number. An exit signal has `exit` besides, and no other message does.

Every message not yet confirmed is handed over, all of them in one answer and at once when there are any. Otherwise the call is held, and answered the moment a message arrives. `hold` is the longest it is held, in whole seconds: 0 is not at all, to read what is there, and left out, or above the service's own, it is the service's own, `MAILBOX_HOLD_SECONDS`, 30 minutes by default. A hold that runs out is answered 200 with no messages.

`confirm` is the last number the client has received, and it is the only confirmation there is: messages up to it are not handed over again, and any other is, as often as it takes, while the session lives. It means received, not finished. A number lower than one confirmed before changes nothing. One that is not the number of a message to this session is refused with 400 and confirms nothing, because a number left from an earlier session of the same name or id could otherwise confirm messages nobody has seen yet.

Two races are accepted, because neither loses a message and no permitted test can force either. When a session has two waits open and one hands a message over and the client confirms it before the other has read the records, the other finds nothing and stays held. And when a session ends and registers again from the same process before its held wait wakes, that wait stays held for the new session and is not answered 409 or 410.

Numbers only go up and no two messages share one, whichever session they are for, so those of one session skip.

## Writing a client

1. Register, and keep the address.
2. Wait without `confirm`.
3. On 200 with messages, keep the answer and pass nothing on yet. Wait again with `confirm` at its highest number and a `hold` of 0, and repeat that until it is answered. On 200, pass the kept messages on; on 409 or 410 the session is over, so drop them; drop them on 400 too. What that wait hands over is the next batch, and goes through this step in turn.
4. On 200 without messages, wait again with the same `confirm`, or none, and the usual `hold`. When the answer to a held wait came well before the hold was over, the service is stopping: pause a second first.
5. After registering a session that had ended, leave `confirm` out of the first wait, because it is a new session, and a number from the old one is refused.
6. End when the session is over.

So a message is passed on once or not at all. A client that passes messages on before it confirms them works too, and may pass one on twice.

An answer with more messages than mailbox reads at a time breaks off when the database fails midway, or when the session ends midway, and the status is 200 by then. Its JSON is then incomplete, so a client reads the whole answer before it uses any of it, and treats one that does not parse as a 503: it uses nothing of it and repeats the wait, and that answer says when the session is over.

A held request carries no bytes until it is answered, so a client sends its own `hold` and sets its HTTP timeout above it, and turns on TCP keepalive, without which it may not notice that the connection is gone, and mailbox may keep a vanished client's wait open until its hold ends.

| Status | What it means | What a client does |
|---|---|---|
| 200, 204 | done | goes on |
| 400 | a member or parameter is missing or wrong, or `confirm` is no message of this session | doesn't repeat it; after a `confirm`, waits without one |
| 401 | nginx: no token | stops, and asks the person for a token |
| 403 | nginx: a token auth refuses | stops, and asks the person for a new token |
| 404 | a send reached no live session | tells the sender |
| 405 | another method than the call's | is a fault in the client |
| 409 on a register | another session holds the name | registers with another name or none, or tells the person who holds it |
| 409 on any other call | the session ended by a handover or a resume | stops, and doesn't register again by itself, or two processes would take the session from each other for ever |
| 410 | the session is not live: it was ended or never registered | on an open wait, stops it; on any other call, registers again only if the session is to go on, as a new one |
| 413 | the text or the body is too long | tells the sender |
| 422 on a register | the session needs a name, or the name or id is the service's own | registers with a name, or another one |
| 422 on a send or a watch | several live sessions are reached | repeats it with one of the addresses listed |
| 503 | too many waits are open, or the database failed | pauses and repeats |
| any other 5xx, or no answer | mailbox is restarting or away | pauses and repeats, but see Send |

## Bounds

A held wait holds its connection's buffers and a few values, and no message. At most `MAILBOX_MAX_WAITS` are held at once; one more is answered 503 without waiting, and what it confirmed stands. An answer that needs no holding is never refused for it. A request body is at most `MaxBody`. A wait's messages are read `store.BatchSize` at a time and each batch, 256 KiB of text at most, is written before the next is read, so a long backlog takes time and not memory; the addresses of an ambiguous send or watch are written the same way. A page of the list is at most 500 entries and one more. A watch is a record and holds nothing in memory. Nothing runs for a wait or a watch while nothing happens.

Stopping lets every held wait go at once, as a hold that ran out, so a release never waits for them.

## Recorded decisions

- **No MCP tools.** MCP gave no way to wake an idle agent on every client without losing something, so mailbox is reached over HTTP alone.
- **The session is the identity and a name a label**, after Erlang's processes and registered names. Every session can be reached, named or not, and a change of name moves no messages.
- **Case is ignored**, because one machine may spell its own name in two ways, and that made two addresses of one.
- **A name wins over an equal session id**, since a person chose it.
- **Every address in an answer has the form of a name on a host**, one without a name included, because the first release of the client program drops a whole answer over an address it can't read. That is why a session whose id has another form needs a name. For the same program an exit signal says in its `text` what `exit` says.
- **An unread message ends with its session.** An unrelated agent that acts on an old instruction does more harm than a lost one, which a watcher can send again. A resumed session starts clean for the same reason.
- **A held name is refused**, and the refusal says who holds it, so that no session loses its mailbox to a newcomer.
- **A resume replaces the process that had the session**, without asking whether that one is gone.
- **A process may hand its name on**, because a cleared window goes on as a new session of the same process and needs the name.
- **A send to an ended session is refused**, where Erlang lets it pass. The sender is there to be told.
- **An ended recipient is 404 and never 410**, since 410 speaks of the caller's own session.
- **The watch is on the session reached and not on the name**, so a change of name neither ends it nor sets it off.
- **Watching a session that has ended signals at once**, so a watch set a moment too late is not left waiting.
- **An exit signal is an ordinary message**, so that it wakes its watcher and survives a restart as any other.
- **Silence ends nothing.** An agent on a laptop that sleeps is silent and not over.
- **Senders are not told of a deleted message.** Who needs to know watches.
- **A hold that runs out and a service that stops are both a success with no messages**, because the client does the same after either: it waits again.
- **A refusal is one plain line**, as artifacts answers programs, and the status says which it is. An ambiguous address and a held name alone carry more, since the client needs the addresses or the holder. The holder is given as JSON because a session id and a process may hold any text.
- **The refusal of a bad `page` is appkit's shared sentence**, which speaks of a tool although mailbox has none. One word is not worth a release of appkit.
- **The wait is not paged**, as the suite's Listing would have it. An agent gets everything that is there in one turn, and reading it in batches keeps memory bounded.
- **The hold is long**, so that an idle agent asks rarely. It is under nginx's limit for this service. The time that makes a session silent may be shorter, since an open wait counts as contact.
- **Taken over and not live are told apart**, because the one should stop and the other may register.
- **An end with nothing to end is not refused.** Whoever sends it can do nothing about that.
- **A message is received once or not at all**, when the client confirms before it passes it on. mailbox hands it over again until it is confirmed, because an answer can be lost on the way.
- **The sender is not proved.** `from` is the address its sender registered, and every agent of a user holds the same token. Only the service's own name can't be registered.
- **A message that was received is kept**, and nothing deletes it.
- **Not there**: threads, groups, broadcast, attachments, priorities, receipts, deletion, and sharing between users; nor the calls `D01-layout-and-run-seam` lists under Left out on purpose.

## Known gaps

After a power cut nobody reports the end. The session counts as silent, holds its name, accepts messages and causes no exit signal until somebody reports it over. A client that is refused the name learns the holder's process from the refusal and can report it, once it sees that it is gone. The first release of the client program does not, so there a person makes that call by hand.

A sender that doesn't watch is not told that its message was deleted unread.

## REQUIREMENTS

- R-B3TP-B57I: The `internal/api` package MUST export `type Config struct { Store *store.Store; After func(d time.Duration) <-chan time.Time; Hold time.Duration; MaxWaits int }`, with exactly these fields in this order, `store` being `internal/store` (`D03-store`), `type Server`, `func New(cfg Config) *Server`, and on `*Server` the methods `ServeHTTP(w http.ResponseWriter, r *http.Request)` and `Stop()`.
- R-KVRC-FZVQ: The `internal/api` package MUST export the constants `MaxText = 65536` and `MaxBody = 512 << 10`, and the string copy constants `BadRequest`, `NotAllowed`, `TooLarge`, `NoSession`, `Taken`, `Held`, `NeedsName`, `Reserved`, `NoAddress`, `Ambiguous`, `BadConfirm` and `Busy`, each non-empty, holding no newline, and distinct from the others and from `store.Unreachable`.
- R-KWZ8-TRMF: A `*Server` MUST answer `POST` at `/api/register`, `/api/end`, `/api/send`, `/api/watch` and `/api/wait` and `GET` at `/api/list`, and any other method at one of these paths with 405, `NotAllowed` and an `Allow` header naming the one it answers.
- R-B7HE-GGFL: Every call MUST act for the user whose id is the `UserID` of the request's appkit `identity.Caller`, so that two users who register the same address have two mailboxes, and neither lists, sends to or is handed anything of the other's.
- R-B8PA-U86A: A `POST` MUST read its body as one JSON object whatever the request's `Content-Type`, ignore members it does not know, take a member that is `null` as absent, and answer 400 with `BadRequest` when the body is anything else or a member is missing or of another type than its call states.
- R-B9X7-7ZWZ: A body of more than `MaxBody` bytes MUST be answered 413 with `TooLarge`, and a send of `MaxText` bytes of text, each escaped in six characters, MUST be accepted.
- R-WV0C-357K: In the body of a `POST`, a `host` that is not 1 to 255 characters, a `name` that is not 1 to 64 characters, either with a character other than an ASCII letter, a digit, `.`, `_` or `-`, and a `session` or `process` that is not 1 to 255 bytes MUST each be answered 400 with `BadRequest`, an empty optional one included.
- R-EQY7-LLVP: Every answer of 200 MUST have the `Content-Type` `application/json` and a JSON object as its body, except that the body of a wait's answer that breaks off is not valid JSON.
- R-BDKW-DB52: Every refusal MUST have the `Content-Type` `text/plain; charset=utf-8` and as its body the text its requirement names and a newline.
- R-KY75-7JD4: A call answered with a status from 400 to 499 MUST change no session, address, watch, message, confirmation or time last heard, except that an open wait answered so because its session ended later keeps what it confirmed and its contact.
- R-BG0P-4UMG: A call whose records cannot be read or written MUST be answered 503 with `store.Unreachable` when nothing of its answer has been written yet.
- R-KZF1-LB3T: Names, hosts and session ids that differ only in the case of ASCII letters MUST be the same wherever a call gives or matches one, the filters of a list included, and be spelled as last registered where a register, a send, a watch or a list answers with them, while a `process` is compared exactly.
- R-JRGS-0H86: `POST /api/register` with `host`, `session`, `process` and a `name` that no live session of another session id holds on that host MUST make that session live and the holder of the name, and answer 200 with exactly the member `address`, which is `name@host`.
- R-L32Q-QMBW: A register with a `name` held by a live session of another session id and another process MUST be answered 409 with `Held` and, on one more line, a JSON object with exactly the members `session` and `process`, those of the holder.
- R-FBUB-5ZZA: A register with a `name` held by another session of the same process MUST be answered as one with a name nobody holds and end the session that held it, and no register ends any other session of its process.
- R-L5IJ-I5TA: A register answered 200 MUST end the live session that the same `host` and `session` had from another process.
- R-L6QF-VXJZ: A register without `name` MUST act as one with the name that the user's `host` and `session` last held, whatever process held it and whether or not that session has ended, and, when they never held one or a live session of another session id holds it, make the session live without a name and answer 200 with the member `address`, which is `session@host`, and, only when the name is held so, the member `held`, the address of that name.
- R-L7YC-9PAO: A register MUST be answered 422, with `NeedsName` when it gives no `name`, would leave the session without one and its `session` has not the form of a name, and with `Reserved` when its `name` or its `session` is `store.Service`, whatever the case of its letters.
- R-L968-NH1D: A live session that registers again from its own process, with whatever `name` or none, MUST stay the same session, with its unread messages, its confirmations, the watches it set and those set on it, its open waits, and its state except that it is no longer `silent`, and a name it gives up is listed as `ended`.
- R-LAE5-18S2: `POST /api/end` with `host`, `process` and `session` MUST end that session, and without `session` every live session of that `host` and `process`, those without a name included, and no other, and be answered 204 with an empty body.
- R-LBM1-F0IR: An end that names no live session, one whose session id is live from another process included, MUST be answered 204 and change nothing.
- R-LCTX-SS9G: `GET /api/list` MUST answer 200 with the member `addresses`, an array, empty when there are none, of objects with exactly the members `address`, `state`, `last_heard` and, unless nobody holds the address, `session`, the id of the session that does, one for each name on a host that the user ever registered and that passes the filters, by what stands before the `@`, then host, then session id, each in byte order.
- R-LE1U-6K05: A list whose parameter `all` is `true` MUST also hold, in the same order, an entry for each live session of the user that has no name and passes the filters, and one whose `all` is `false`, empty or absent no session without a name; an ended session without a name is in neither.
- R-LF9Q-KBQU: The query parameters of a list MUST filter it when they are not empty: `state` and `host` to the addresses whose own is equal, and `name` to those where it matches what stands before the `@`, `*` standing for any run of characters, the empty one included, and every other character for itself.
- R-BS7O-YK1E: A list MUST hold at most `limit` addresses, `paging.DefaultLimit` of appkit when `limit` is absent or empty, and have the member `next`, a string, exactly when more follow; the same list with `next` as its `page` goes on after the last address, and an empty `page` is the first.
- R-LGHM-Y3HJ: A list MUST be answered 400 with `paging.BadPage` for a `page` no list issued, with the text of `paging.Window`'s error for a whole `limit` outside 1 to `paging.MaxLimit`, and with `BadRequest` for a `limit` that is no whole number, a `state` other than the four of `D03-store`, a `host` no address can have, a `name` that is not 1 to 64 of the characters of a name and `*`, or an `all` other than `true` and `false`, none of these being refused when empty.
- R-LHPJ-BV88: A live session MUST be listed as `registered` from when it registers as a new one until it first waits and as `listening` from then on, whatever names it registers meanwhile, and an address nobody holds as `ended`.
- R-BVVE-3V9H: An address that is not ended MUST be listed as `silent` once its session was last heard from as long ago as the store's `Config.Silent` or longer, and, when the session is heard from again, as what it was before, or as `listening` when that was by a wait.
- R-KOLM-X2PR: `last_heard` MUST be the time of the last register, send, watch or wait that was not refused, a wait answered 503 with `Busy` counting as one that was not, by the session holding the address or, when nobody holds it, by its last holder while holding it; a wait's time is the time of the list itself while it is open and its session holds the address, so that the address is not listed as `silent` however long that is, and otherwise the time it closed or, for an address nobody holds, the time its session stopped holding it, if that is earlier.
- R-LK5C-3EPM: `POST /api/send` with `host`, `session`, `process`, `to` and `text` MUST keep `text` as a message for the live session `to` reaches and answer 200 with exactly the members `address`, the address of that session, and `number`, a whole number from 1 that is higher than that of every earlier message, whatever its session or user.
- R-LML4-UY70: A `to` MUST reach the live sessions of the user that hold the name it gives, or, when there are none, those whose session id it gives, on the host after its `@` or, without one, on every host.
- R-LNT1-8PXP: A send or a watch whose `to` reaches several sessions MUST be answered 422 with `Ambiguous` and, after it, the address of each of those sessions on a line of its own, by host in byte order.
- R-LP0X-MHOE: A send whose `to` reaches no live session MUST be answered 404 with `NoAddress`, whether or not a session ever had that address.
- R-C4EO-S9GC: A `to` that is neither a name nor a name, `@` and a host, each as a register takes them, and an empty `text` MUST be answered 400 with `BadRequest`, and a `text` of more than `MaxText` bytes of UTF-8 413 with `TooLarge`.
- R-LQ8U-09F3: A message sent to a session whose state is `silent` MUST be handed to its next wait.
- R-LRGQ-E15S: The messages a session has not confirmed when it ends, in whichever way, MUST be handed to no later wait, one of a session with the same name or the same session id included.
- R-LSOM-RSWH: `POST /api/watch` with `host`, `session`, `process` and a `to` that reaches one live session MUST be answered 204 with an empty body and bring the watcher exactly one exit signal when the session reached at that moment ends, in whichever way, however often the watcher watched it and whatever either was named since.
- R-LTWJ-5KN6: A watch whose `to` reaches no live session, one that was never registered included, MUST be answered 204 with an empty body and bring the watcher an exit signal at once.
- R-FD27-JRPZ: The member `exit` of an exit signal for a watch that reached a live session MUST be an object with exactly the members `address`, the name or session id by which the watcher first watched that session, as registered and with its host, and `session`, its id.
- R-FEA3-XJGO: The member `exit` of an exit signal for a watch that reached no live session MUST be an object with the member `address`, the address `to` gives, as registered and with the host of the session that lost it last, by ending or by taking another name, or `to` as given when nobody ever had it, and the member `session`, the id of that session, which is there only when that session has ended and the records name it, and with no other member.
- R-JTWK-S0PK: An exit signal MUST be a message of the watcher whose `from` is `store.Service`, `@` and the watcher's host, and whose `text` is `store.ExitText` filled in with the `address` and the `session` of its `exit`, or `store.ExitUnknown` with the `address` when that has no `session`.
- R-LWCB-X44K: A watch MUST end with the session that set it, so that the same session id registering later gets no exit signal from it.
- R-LXK8-AVV9: `POST /api/wait` with `host`, `session` and `process` MUST answer 200 with exactly the member `messages`, an array, at once when the session has unconfirmed messages: every one of them, by number, each an object with exactly the members `number`, `from`, the address the sender had when it sent it, `sent`, the time it was sent, `text`, exactly the text that was sent, and, on an exit signal alone, `exit`.
- R-C82D-XKOF: Every time in an answer MUST be by the clock the store was given, in RFC 3339, in UTC and to the second, such as `2027-01-01T09:30:00Z`.
- R-LYS4-ONLY: A wait MUST hand over messages of its own session alone, and when that has more than `store.BatchSize` unconfirmed messages and, from the answer's first write on, the records can no longer be read or the session ends, the answer holds only messages of the first `store.BatchSize` and its body is not valid JSON.
- R-M001-2FCN: A wait of a session that has no unconfirmed message MUST be held, and every open wait of the session MUST be answered with the message as soon as one is sent to the session, an exit signal included.
- R-CBQ3-2VWI: A held wait MUST be answered 200 with an empty `messages` when the channel that `Config.After` returned for its hold delivers.
- R-CCXZ-GNN7: The hold of a wait MUST be its `hold` in seconds, or `Config.Hold` when `hold` is absent or longer; a `hold` of 0 is answered at once, with an empty `messages` when there is none, and one that is negative or no whole number 400 with `BadRequest`.
- R-M17X-G73C: A wait whose `confirm` is the number of a message of its session MUST confirm every message of that session up to it, so that no later wait hands it over, while every message above the highest number confirmed is handed over by each wait of the session; a `confirm` of 0, or of such a message no higher than an earlier one, changes nothing.
- R-M2FT-TYU1: A `confirm` above 0 that is not the number of a message of the session, one above the newest and one of another session's message included, also when that session had the same name or session id before, MUST be answered 400 with `BadConfirm` and confirm nothing, and one that is negative or no whole number 400 with `BadRequest`.
- R-M3NQ-7QKQ: A send, a watch or a wait by a session that ended because another session of its process took its name, or because its session id registered from another process, MUST be answered 409 with `Taken`, and one by a session that is not live for any other reason 410 with `NoSession`.
- R-M4VM-LIBF: A held wait MUST be answered at once when its session ends, 409 with `Taken` when another session of its process took its name or its session id registered from another process, and 410 with `NoSession` when it ended in any other way.
- R-CJ1H-DICO: While `Config.MaxWaits` waits are held, a further one that would be held MUST be answered 503 with `Busy` at once, its `confirm` standing, and one that has messages to hand over or a `hold` of 0 MUST be answered as ever.
- R-CK9D-RA3D: A held wait whose request's context is done MUST end and no longer count as held or as contact.
- R-CMP6-ITKR: `Stop` MUST have every held wait, and every later one that would be held, answered at once 200 with an empty `messages`, leave every other call answered as before, and be safe to call more than once and while requests are served.
