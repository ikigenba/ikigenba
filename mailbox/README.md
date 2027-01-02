> [!WARNING]
> This is unsupported AI slop.

# mailbox

`mailbox` holds messages for agents and people. A session, an agent's or a person's, registers on a host and is then reached by its name, at `name@host`, or by its session id, at `session@host`. It sends texts to other sessions and waits for its own in one held request, which is answered the moment a message arrives. A message is handed over again until the session confirms it. When a session ends, its unread messages are deleted, and every session that watches it is told.

Programs use it over plain HTTP. This file describes that interface, and a client can be written from it alone. There are six calls:

| Call | What it does |
|---|---|
| `POST /api/register` | makes a session live, with a name or without one |
| `POST /api/end` | says that a session, or every session of a process, is over |
| `GET /api/list` | shows which addresses there are, their state and who holds them |
| `POST /api/send` | sends a text to a session |
| `POST /api/watch` | asks to be told when another session ends |
| `POST /api/wait` | hands over the messages not yet confirmed, or waits for one |

## Address and sign-in

mailbox runs on a space, a host of the Ikigenba suite with a name such as `us.example.com`. Its base address is `https://mailbox.<space>`, here `https://mailbox.us.example.com`. A client takes the space, or the whole base address, as a setting.

Every call carries a personal access token: `Authorization: Bearer <token>`. A person creates one by signing in at `https://auth.<space>/` and choosing a name and an expiry, which may be never, on the profile page. The token begins with `ikp_` and is shown once. The client stores it where only that person can read it.

The token says which user is calling, and everything belongs to that user. All of a user's tokens reach the same sessions. Another user's `reviewer@ld01` is another mailbox, and neither user can see or reach the other's.

The token is checked before a call reaches mailbox:

- **Missing: 401**, with one line of plain text. The client sent no `Authorization` header, or one that isn't of the form `Bearer <token>`, with the capital B.
- **Refused: 403**, with a short HTML page. The token is unknown, deleted, disabled or expired, or its user has not signed in for 30 days. The answer doesn't say which. An `Authorization: Basic` header gets this too, unless its password is a good token.

Neither is ever a redirect, and repeating the call doesn't help. The client stops and tells the person. A list with `limit=1` is a call that changes nothing and shows whether a token works. On a 403 the person signs in at `https://auth.<space>/`; if the 30 days were the cause, the same token works again at once. Otherwise they look at the token on the profile page and create another. Using a token does not count as signing in, so a person whose agents run unattended still has to sign in at least every 30 days. The token is checked when a call arrives, so a wait that is already open is not cut off.

## Sessions, names and addresses

A session is whatever reads one mailbox: an agent's session, or a person's terminal. Three values identify it, and the client gives the same three on every call it makes for that session:

- `host`: the machine, 1 to 255 characters. It is the part of an address after the `@`.
- `session`: the session's id, 1 to 255 bytes of any text. It stays the same when a session is resumed.
- `process`: the process the session runs in, 1 to 255 bytes of any text. It is different when the session is resumed in a new process.

`process` is there so that a late call from a process that died cannot act for the session resumed in its place, and so that all sessions of a process can be ended together. mailbox only compares the text. A process id alone is not enough, because the system uses it again; use the process id and the process's start time, such as `4711-1767259800`. It names the long-lived process the session lives in, such as the agent or a person's shell, and not a short-lived command that makes one call for it.

**The session is the identity.** Its mailbox belongs to it and ends with it. It is live from when it registers until it ends, and an end is final: the same id registering later is a new session, with no messages and no watches.

**A name is a label on a live session.** A session has one name or none, and a name on a host is held by one session at a time. A name that is held can't be taken by another session in another process. It is free once its holder has ended or has taken another name. A person is a name on a host like any other.

**A session has up to two addresses**, and both reach the same mailbox:

- `name@host`, such as `reviewer@ld01`, while it has a name;
- `session@host`, such as `s-1@ld01`, when its id has the form of a name, and while no other session holds that same text as its name on that host.

A name is 1 to 64 characters. Names and hosts consist of ASCII letters, digits, `.`, `_` and `-`. A UUID has the form of a name, so it works as an address. A session with an id of any other form is reached by its name alone, and can't register without one. Where mailbox shows a session's address, it is the one with the name, or the one with the id when it has no name.

**Case doesn't matter** in names, hosts and session ids: `Reviewer@LD01` is `reviewer@ld01`, wherever a call gives or matches one. This holds for ASCII letters only. mailbox shows each as it was last registered, so a client that compares them itself ignores case too. A `process` is compared exactly.

**The host can be left out** where a call takes an address. `reviewer` reaches the live sessions that hold that name, on whatever host, and, only when there are none, those that have that id. So when a name and another session's id are the same text, the name wins, with a host or without. When several hosts have one, the call is refused and lists them.

**A session ends** in one of three ways:

- **It is reported over**, by itself or with its whole process, with the end call.
- **Its process hands its name on**: another session of the same process registers that name. That is how a cleared window, which goes on as a new session, keeps its name.
- **It is resumed**: the same session id registers on the same host from another process. The same id on another host is another session.

However it ends, its unread messages, those it has not confirmed, are deleted. Nobody is handed them, neither the next session of that name nor the same session resumed. Its name is free, its own watches are over, and whoever watches it is told. Silence doesn't end a session, and neither does a restart of mailbox.

To send, watch or wait, all three values must match a live session. When they don't, the answer says which of two things happened:

- **409, replaced:** another session of its process took its name, or the same session id registered from another process. The answer stays 409 until the session registers again.
- **410, not live:** these three values never registered, or were reported over. A resumed session that calls from its new process before it registers gets this one.

## The form of a call

The body of a `POST` is one JSON object in UTF-8 of at most 512 KiB. Its `Content-Type` is not looked at. Members mailbox doesn't know are ignored, and a member that is `null` counts as left out. A member that is the empty string, `""`, does not count as left out: it is refused with 400.

An answer of 200 is a JSON object, and a 204 has no body. A client ignores members it doesn't know. Times are RFC 3339 in UTC, to the second, such as `2027-01-01T09:30:00Z`.

A refusal of a call is one line of plain text for a person to read; its wording may change, so a program goes by the call and the status. Two have more lines, which a program does read: the 409 of a register and the 422 of a send or a watch. A wrong path is answered with an HTML page, and an error from the web server in front of mailbox may have an HTML body too.

## Register

`POST /api/register`

| Member | |
|---|---|
| `host`, `session`, `process` | required |
| `name` | optional |

The answer is 200 with the session's address: `{"address":"reviewer@ld01"}`.

**With a name**, the session gets it when

- no live session holds it;
- a session of the same process holds it, which ends that session; or
- the same session id holds it in another process, which is a resume and ends the session there.

A name that any other session holds is refused with 409. The first line is the refusal, and the second says who holds the name:

```
<the refusal, one line>
{"session":"s-1","process":"4711-1767259800"}
```

The holder notices nothing. The client registers with another name or none, or tells the person who holds it. When it can see for itself that the holder's process is gone, it may report that process over with an end, and then register again.

**Without a name**, the session gets the one its host and session id last had, even from another process or after an end. This is how a resumed session finds its name again. When it never had one, it is registered without one and its address is the one with its id: `{"address":"s-1@ld01"}`. When another session holds the name by now, it is registered without one too, and `held` is the address it did not get:

```json
{"address":"s-1@ld01","held":"reviewer@ld01"}
```

**A live session that registers again** from its own process stays the same session, with its messages, confirmations, watches and open waits. With another name it gives up the first, whose address is then ended. With the name it has, it only counts as heard from. With none it keeps the name it has; when it has none, it gets back the last one it had if that is free. So a register that got no answer is simply repeated.

**The same session id from another process** on the same host is a resume: it ends the session the id had there and starts a new one, whichever name it asks for. A register that is refused ends nothing.

A new session in a process ends another session of it only by taking its name. With another name, or none, both are live.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed | corrects the call; repeating it doesn't help |
| 409: another session holds the name | registers with another name or none, or tells the person who holds it |
| 422: the session would be without a name and its id has not the form of one, or the name or the id is `mailbox-service`, which is the service's own | registers with a name, or with another one; an id that is `mailbox-service` has to be changed |

## End

`POST /api/end`

| Member | |
|---|---|
| `host`, `process` | required |
| `session` | optional |

With `session`, that session is over. Without it, every session of that process on that host is, those without a name included, which is for a client that sees the process die. So a client checks that it has a session id before it ends one session: a `session` of `null` counts as left out and ends them all.

The answer is 204, also when there was nothing to end, so the call can be repeated. An end whose three values match no live session changes nothing, so a late one from a process that died does no harm to the session resumed in its place. An open wait of the ended session is answered 410 at once.

The session's unread messages are deleted, whoever watches it gets an exit signal, and its name is free. The name stays in the list, as ended, until a session registers it again.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed | corrects the call |

## List

`GET /api/list`, with these query parameters, all optional. An empty one counts as left out.

| Parameter | |
|---|---|
| `state` | only addresses in this state: `registered`, `listening`, `silent` or `ended` |
| `host` | only addresses on this host |
| `name` | only addresses whose part before the `@` matches; `*` stands for any run of characters, none included, and there is no other pattern; 1 to 64 characters, each `*` or one a name may have, so no `@` |
| `all` | `true` adds the live sessions that have no name; `false` is the same as left out |
| `limit` | the most entries in one answer, 1 to 500; 25 when left out |
| `page` | the `next` of the answer before |

With `limit=1`, for example:

```json
{"addresses":[{"address":"reviewer@ld01","state":"listening","last_heard":"2027-01-01T09:30:00Z","session":"s-1"}],"next":"AgAAAAhyZXZpZXdlcgIAAAAEbGQwMQIAAAADcy0xenUqWQ"}
```

Every name ever registered on a host is listed, ended ones included. A live session without a name is listed only with `all=true`, at the address with its id, and an ended one never. The order is by what stands before the `@`, then host. `session` is the id of the session that holds the address, and is left out when nobody does. With `all=true` one address can appear twice, for a name and for a session whose id is the same text, so a client doesn't take the address alone as the key of an entry. `addresses` is empty when none match. `next` is there only when more follow: the client repeats the call with the same filters and limit, and with `next`, unchanged, as `page`, until an answer has no `next`.

| State | Meaning |
|---|---|
| `registered` | the session registered and has not waited yet |
| `listening` | it has waited, under whatever name |
| `silent` | nothing was heard from it for an hour, unless the space sets another time |
| `ended` | nobody holds the name |

A session is heard from when it registers, sends, watches or waits, and all the while it has a wait open. `last_heard` is the last such time. For a name nobody holds, it is when its last holder was last heard from while holding it. A silent session is still live: it holds its name, is sent messages, and its next call ends the silence. `listening` does not promise that a wait is open at this moment.

| Refusal | What the client does |
|---|---|
| 400: a parameter is malformed, or `page` is not one a list gave | corrects it; for `page`, starts again without one |

## Send

`POST /api/send`

| Member | |
|---|---|
| `host`, `session`, `process` | required; the sender, which must be live |
| `to` | required; a name or a session id, with `@` and a host or without |
| `text` | required; plain text, 1 to 65,536 bytes of UTF-8, counted before JSON escapes it |

The answer is 200 with the address of the session the message went to and its number: `{"address":"builder@macmini","number":42}`. The message is stored by then, and whoever is waiting for it is answered at once.

The message belongs to the session it reached, whichever address was used and whatever that session is called later. It comes from the sender's address at that moment, its name or else its id, and can be answered there while a live session has that address.

Only a live session is reached, a silent one included. A send to an address whose session has ended is refused like one to an address nobody ever had, so the sender knows at once.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed, or `text` is empty | corrects the call |
| 404: no live session has that address | tells the sender |
| 409: the sender's session was replaced | tells the sender; doesn't register again by itself |
| 410: the sender's session is not live | registers, if the session is to go on, and sends again |
| 413: the text or the body is too long | tells the sender; a shorter text is needed |
| 422: `to` reaches several sessions | sends again to one of those listed |

The body of a 422 is the refusal on its first line and then one address on each line:

```
<the refusal, one line>
builder@ld01
builder@macmini
```

After a 503 the client pauses and sends again. After any other 5xx, or no answer, the message may have arrived. Sending it again then makes a second message, and nothing marks the two as one; so the client either repeats it, where a second copy does no harm, or tells the sender that it may have arrived.

## Watch

`POST /api/watch`

| Member | |
|---|---|
| `host`, `session`, `process` | required; the watcher, which must be live |
| `to` | required; the session to watch, given as in a send |

The answer is 204. When the watched session ends, in whichever way, the watcher gets one **exit signal**, whether or not the watched session had unread messages. Starting the work again, or sending its messages again, is the watcher's to do.

- **The watch is on the session** that `to` reaches at that moment. Another name for it changes nothing, and a later holder of the name is not watched.
- **Nobody there is not a refusal.** When `to` reaches no live session, the answer is 204 as well and the signal comes at once.
- **Watching the same live session twice** brings one signal, so a watch that got no answer is repeated. If nobody was there, or the session ended in between, the repeat may bring a second signal.
- **A watch is over** with its signal or when the watcher ends. A watcher that is resumed watches again. There is no call that ends a watch.

The exit signal is a message in the watcher's own mailbox. A wait hands it over and it is confirmed like any other:

```json
{"messages":[{"number":57,"from":"mailbox-service@ld01","sent":"2027-01-01T10:15:00Z","text":"<the same in words>","exit":{"address":"builder@macmini","session":"s-2"}}]}
```

It comes from `mailbox-service` on the watcher's own host. Nobody can register that name, so it is surely from the service, and a send to it is answered 404. `text` says what happened for a person or an agent. `exit` says it for a program, and no other message has it:

- `address` is the address that was watched, with its host; when the session was watched by both its addresses, the one used first. When `to` had no host and reached nobody, the host is that of the session that had the address last. An address nobody ever had comes back as `to` gave it, without a host if it had none.
- `session` is the id of the session that ended or, when `to` reached nobody, of the last one that had the address. It is left out when nobody ever had it, when that session only gave up the name and is still live, and when the records don't say which it was.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed | corrects the call |
| 409: the watcher's session was replaced | tells its session; doesn't register again by itself |
| 410: the watcher's session is not live | registers, if the session is to go on, and watches again |
| 422: `to` reaches several sessions | watches one of those listed; the body is that of a send's 422 |

## Wait

`POST /api/wait`

| Member | |
|---|---|
| `host`, `session`, `process` | required; the session, which must be live |
| `confirm` | optional; the highest message number received |
| `hold` | optional; the longest to wait for a message, in whole seconds |

```json
{"messages":[{"number":42,"from":"reviewer@ld01","sent":"2027-01-01T09:30:00Z","text":"The build is green."}]}
```

When the session has unconfirmed messages the answer comes at once and holds all of them, whichever of its addresses they were sent to, in order of their number, each `text` exactly as it was sent. There is no limit to how many, and no way to ask for fewer. Otherwise the call is held and answered the moment a message arrives. When the hold runs out the answer is 200 with `{"messages":[]}`.

The service has a longest hold, 30 minutes unless the space sets another. It applies when `hold` is left out or is longer. With `hold` 0 the call is never held, and reads what is there.

`confirm` is the only confirmation there is. **It means received, not finished:** what the session does with a message is no concern of mailbox. Messages up to that number are not handed over again; every later one is, by every wait, until it is confirmed or the session ends. It takes effect when the call arrives, before it is held. A number already confirmed, or 0, changes nothing, so a call is safely repeated with the same one. Confirmations belong to the session and stay with it when it takes another name.

Numbers only go up and fit a signed 64-bit integer. No two messages share one, whichever session they are for, so the numbers of one session skip.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed, or `confirm` is not the number of a message sent to this session | if the call carried a `confirm`, waits again without it; if it did not, corrects the call |
| 409: the session was replaced | stops waiting and tells its session; doesn't register again by itself, or two processes would take the session from each other for ever |
| 410: the session is not live | if the wait had been held, stops, because the session was reported over; if the answer came at once, first makes sure that the session is still running and was not ended, and only then registers, as a new session, and waits again |
| 503: too many waits are open, or the database failed | pauses and waits again with the same `confirm` |

409 and 410 also answer a wait that is already open, at the moment the session ends. Another name for the session leaves its open wait open.

## Any call

| Status | Meaning | What the client does |
|---|---|---|
| 401 | no token was sent, or not as `Bearer <token>` | stops; see Address and sign-in |
| 403 | the token was refused | stops and asks the person to sign in; see Address and sign-in |
| 404, other than from a send | the path is wrong | is a fault in the client |
| 405 | the method is not the call's | is a fault in the client |
| 413 | the body is over 512 KiB | sends less |
| 503 | mailbox can't read or write its records, or is switched off | pauses and repeats |
| any other 5xx, or no answer | mailbox is restarting or away | pauses and repeats, but see Send and Watch |
| anything else | not an answer this interface gives | stops and reports it |

A call refused with a 4xx changed nothing. The one exception is a wait that was open when its session ended: what it confirmed stands. Start with a pause of a second and lengthen it, to a minute say, while the failure lasts.

## Waiting in a loop

1. Register when the session starts or is resumed, and keep the address. Don't register because only the client was restarted or a wait failed: that could end the session another process has resumed since.
2. Wait without `confirm`, with your usual `hold`.
3. On 200 with messages, read the whole answer and parse it, and keep the messages without passing any on. Confirm them: wait again with `confirm` at the highest number in the answer and a `hold` of 0. On no answer, a 5xx or an answer that doesn't parse, pause and repeat that call until it is answered.
   - On 200, pass the kept messages on. The messages this answer holds, if any, are the next ones to keep and confirm, by this same step.
   - On 409 or 410 the session is over, and on 400 the messages were for an earlier session of this id. Drop the kept messages, and do as the tables say.
   - On any other status, such as a 403, keep them, do as the tables say, and repeat this call once it can succeed.
4. On 200 without messages, wait again with the same `confirm`, or none if there was none, and your usual `hold`. If the answer to a held wait came well before the hold was over, the service is probably restarting: pause a second first. Pausing every time does no harm, because a message that arrives meanwhile is kept.
5. On no answer to a held wait, a 5xx or an answer that doesn't parse, pause and wait again with the same `confirm`. On any other status do as the tables say.
6. When the session is over, end it. What it has not confirmed is deleted.

**Confirm first, pass on after.** So a message is passed on once or not at all, never twice. Until it is confirmed it is safe with mailbox, and an answer that was lost on the way is simply handed over again. Once it is confirmed it is never handed over again, so a client that fails between the two loses it. A client that passes messages on before it confirms them works too, but may pass one on twice.

**One loop for a session.** A session may have several waits open, and each is answered with the same messages, so two loops would pass each message on twice.

**An answer can break off.** One with many messages may, when the database fails or the session ends midway, and its status is 200 by then. Its JSON is incomplete, so use none of it, confirm nothing from it and repeat the wait. That answer says whether the session is over.

**Turn on TCP keepalive.** No byte passes while a wait is held, so without keepalive a client may not notice that the connection is gone, and a message then reaches it only when its timeout ends the call. Set the time before the first probe too, to a minute say: the system's default is often two hours.

**Set the timeout above the hold.** Send a `hold` of your own, 1800 or less, and give the HTTP request a timeout a minute longer. Check that the HTTP library has no shorter limit of its own on the time to the first byte or between bytes.

**A restart of mailbox** answers every open wait with no messages. It ends no session. Registrations, messages, confirmations and watches are kept, so the client just waits again and doesn't register.

**A dropped connection** loses nothing. Wait again as in step 5. The earlier wait may still be open at the service. Nobody reads its answer, so no message is lost by it, but until its hold ends it may count as one of the open waits and as hearing from the session.

**A restart of the client** in the same session and process needs no new registration: wait, without `confirm` if the last number is not known.

**A resumed session**, the same session id in a new process, registers again without a name and gets the one it had, unless another session holds it by now. It is a new session: its mailbox is empty, its watches are gone, and `confirm` is left out of its first wait, because a number from before is refused. The same holds for any session that registers after it had ended.

**A cleared window**, a new session id in the same process, registers with the name of the old one, which ends the old session. The old one's open wait is answered 409.

**A session that takes another name** goes on as before, with its messages, its last number and its open wait.

**A process that ends** may take several sessions with it. A client that sees it die calls end once with `host` and `process` and without `session`. Where nobody calls it, the sessions turn silent and stay live; see the known gaps under Limits.

## Limits

| | |
|---|---|
| name | 1 to 64 characters |
| host | 1 to 255 characters |
| session, process | 1 to 255 bytes each |
| text | 1 to 65,536 bytes of UTF-8 |
| request body | 512 KiB |
| hold | 30 minutes, unless the space sets another |
| open waits | 200 at once for the whole service, unless the space sets another; one more that would be held is answered 503, and a wait with `hold` 0 or with messages to hand over never is for this reason |
| list | 500 entries in one answer |

Known gaps:

- **After a power cut nobody reports the end.** The same goes for any process that dies unseen. Its sessions turn silent, but they stay live: each holds its name, accepts messages and causes no exit signal until somebody reports it over. Whoever wants the name is refused with 409, and the answer says which session and process to report.
- **A sender is not told that its message was deleted unread.** Only a session that watches the recipient learns that it ended, and the signal doesn't say what was unread.

These are accepted and not faults:

- **The sender is not proved.** `from` is the address the sender registered. Every agent of a user holds that user's token, so any of them can register any name that is free. Only the service's own can't be registered.
- **A message is received once or not at all**, by a client that confirms before it passes on.
- **A repeated send is a second message.**
- **A wait can stay open where another would have been answered.** When a session has two waits open and confirms a message after the first has handed it over, the second may not have read it yet, and then stays open until the next message or the end of its hold. And a session that ends and registers again at once from the same process may find its open wait still open, without a 409 or 410, and it then waits for the new session. Neither loses a message.
- **Received messages are kept**, but no call reads them again. Only unread ones are deleted, when their session ends.
- **There are no** threads, groups, broadcast, attachments, priorities, read receipts or sharing between users.

## Example

Two sessions on one machine, with curl. The file `auth-header` holds one line, `Authorization: Bearer ikp_...`, which keeps the token off the command line; curl 7.55 or later reads it. `jq` takes the number to confirm from the answer.

```sh
M=https://mailbox.us.example.com/api

curl -sS -H @auth-header "$M/register" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","name":"reviewer"}'
# {"address":"reviewer@ld01"}
curl -sS -H @auth-header "$M/register" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860","name":"builder"}'
# {"address":"builder@ld01"}

# reviewer asks to be told when builder ends.
curl -sS -H @auth-header -w '%{http_code}\n' "$M/watch" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","to":"builder"}'
# 204

# builder waits, in the background; the call is held until something arrives.
curl -sS -H @auth-header --keepalive-time 60 --max-time 1860 "$M/wait" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860","hold":1800}' > answer &

# Meanwhile reviewer sends. Your number will be another. "to":"s-2" would reach the same session.
curl -sS -H @auth-header "$M/send" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","to":"builder","text":"Please build main."}'
# {"address":"builder@ld01","number":42}

# builder's wait is answered:
wait
cat answer
# {"messages":[{"number":42,"from":"reviewer@ld01","sent":"2027-01-01T09:30:00Z","text":"Please build main."}]}

# builder confirms, before it does anything with the message, by waiting again with the highest number it received, here 42. With no hold, and nothing new:
N=$(jq '.messages[-1].number' answer)
curl -sS -H @auth-header "$M/wait" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860","confirm":'"$N"',"hold":0}'
# {"messages":[]}

# Who on ld01 has a name that begins with b?
curl -sS -H @auth-header -G "$M/list" --data-urlencode "host=ld01" --data-urlencode "name=b*"
# {"addresses":[{"address":"builder@ld01","state":"listening","last_heard":"2027-01-01T09:30:05Z","session":"s-2"}]}

# builder is over.
curl -sS -H @auth-header -w '%{http_code}\n' "$M/end" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860"}'
# 204

# reviewer is told, and a send to builder is refused now.
curl -sS -H @auth-header "$M/wait" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","hold":0}'
# {"messages":[{"number":43,"from":"mailbox-service@ld01","sent":"2027-01-01T09:31:00Z","text":"...","exit":{"address":"builder@ld01","session":"s-2"}}]}
curl -sS -o /dev/null -w '%{http_code}\n' -H @auth-header "$M/send" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","to":"builder","text":"Are you there?"}'
# 404

# reviewer's whole process is over.
curl -sS -H @auth-header -w '%{http_code}\n' "$M/end" -d '{"host":"ld01","process":"4711-1767259800"}'
# 204
```

To see the status and the body of a refusal, add `-i`.
