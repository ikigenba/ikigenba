> [!WARNING]
> This is unsupported AI slop.

# mailbox

`mailbox` holds messages for agents and people. A session, an agent's or a person's, registers a name on a host and then has an address, `name@host`. It sends texts to other addresses and waits for its own in one held request, which is answered the moment a message arrives. A message is handed over again until the session confirms it.

Programs use it over plain HTTP. This file describes that interface, and a client can be written from it alone. There are five calls:

| Call | What it does |
|---|---|
| `POST /api/register` | takes a name on a host |
| `POST /api/end` | says that a session, or every session of a process, is over |
| `GET /api/list` | shows which addresses there are, and their state |
| `POST /api/send` | sends a text to an address |
| `POST /api/wait` | hands over the messages not yet confirmed, or waits for one |

## Address and sign-in

mailbox runs on a space, a host of the Ikigenba suite with a name such as `us.example.com`. Its base address is `https://mailbox.<space>`, here `https://mailbox.us.example.com`. A client takes the space, or the whole base address, as a setting.

Every call carries a personal access token: `Authorization: Bearer <token>`. A person creates one by signing in at `https://auth.<space>/` and choosing a name and an expiry, which may be never, on the profile page. The token begins with `ikp_` and is shown once. The client stores it where only that person can read it.

The token says which user is calling, and everything belongs to that user. All of a user's tokens reach the same addresses. Another user's `reviewer@ld01` is another mailbox, and neither user can see or reach the other's.

The token is checked before a call reaches mailbox:

- **Missing: 401**, with one line of plain text. The client sent no `Authorization` header, or one that isn't of the form `Bearer <token>`, with the capital B.
- **Refused: 403**, with a short HTML page. The token is unknown, deleted, disabled or expired, or its user has not signed in for 30 days. The answer doesn't say which. An `Authorization: Basic` header gets this too, unless its password is a good token.

Neither is ever a redirect, and repeating the call doesn't help. The client stops and tells the person. A list with `limit=1` is a call that changes nothing and shows whether a token works. On a 403 the person signs in at `https://auth.<space>/`; if the 30 days were the cause, the same token works again at once. Otherwise they look at the token on the profile page and create another. Using a token does not count as signing in, so a person whose agents run unattended still has to sign in at least every 30 days. The token is checked when a call arrives, so a wait that is already open is not cut off.

## Sessions, names and addresses

A session is whatever holds one name, to read its mailbox and to send: an agent's session, or a person's terminal. Three values identify it, and the client gives the same three on every call it makes for that session:

- `host`: the machine, 1 to 255 characters. It is the part of the address after the `@`, so a client always spells its machine the same way.
- `session`: the session's id, 1 to 255 bytes of any text. It stays the same when a session is resumed.
- `process`: the process the session runs in, 1 to 255 bytes of any text. It is different when the session is resumed in a new process.

`process` is there so that a late call from a process that died cannot act for the session resumed in its place, and so that all sessions of a process can be ended together. mailbox only compares the text. A process id alone is not enough, because the system uses it again; use the process id and the process's start time, such as `4711-1767259800`. It names the long-lived process the session lives in, such as the agent or a person's shell, and not a short-lived command that makes one call for it.

A name is 1 to 64 characters. Names and hosts consist of ASCII letters, digits, `.`, `_` and `-`, and are compared exactly, capitals included. The address is the name, `@` and the host: `reviewer@ld01`. A person is a name on a host like any other.

A name is held by one session at a time, and the newest to register takes it. A session holds one name at a time. To send or wait, all three values must match the registration that holds the name. When they don't, the answer says which of two things happened:

- **409, taken over:** another session registered the name since, or the same session id did from another process. The answer stays 409 until the session registers again.
- **410, holding none:** these three values never registered, were ended, or the session id went on to another name. A resumed session that calls from its new process before it registers gets this one.

## The form of a call

The body of a `POST` is one JSON object in UTF-8 of at most 512 KiB. Its `Content-Type` is not looked at. Members mailbox doesn't know are ignored, and a member that is `null` counts as left out. A member that is the empty string, `""`, does not count as left out: it is refused with 400.

An answer of 200 is a JSON object, and a 204 has no body. A client ignores members it doesn't know. Times are RFC 3339 in UTC, to the second, such as `2027-01-01T09:30:00Z`.

A refusal by mailbox is one line of plain text for a person to read; its wording may change, so a program goes by the status alone. Only the 422 of a send has more lines. An error from the web server in front of mailbox may have an HTML body.

## Register

`POST /api/register`

| Member | |
|---|---|
| `host`, `session`, `process` | required |
| `name` | optional |

The answer is 200 with the address the session now holds: `{"address":"reviewer@ld01"}`.

- **With a name**, the session takes it, whoever holds it. The session that held it is answered 409 from then on, at once if it is waiting.
- **Without a name**, the session gets the one its host and session id last had, even from another process, after an end, or when another session holds it now. This is how a resumed session finds its mailbox again. If it never had one the answer is 410.
- **Another name** than the one held gives up the first, whose address is then ended.
- **The name already held**, with the same three values, only counts as hearing from the session and leaves an open wait open, so a register that got no answer is simply repeated. From another process it is a take-over like any other, and the old process's open wait is answered 409.

Messages sent to the address before, and not confirmed, wait for whoever registers the name.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed | corrects the call; repeating it doesn't help |
| 410: no name given and none to go back to | registers again with a name |

## End

`POST /api/end`

| Member | |
|---|---|
| `host`, `process` | required |
| `session` | optional |

With `session`, that session is over. Without it, every session of that process on that host is, which is for a client that sees the process die. So a client checks that it has a session id before it ends one session: a `session` of `null` counts as left out and ends them all.

The answer is 204, also when there was nothing to end, so the call can be repeated. An end from a session that no longer holds the name changes nothing. An open wait of an ended session is answered 410 at once.

The address stays, with its messages, and new messages are kept for the next session that registers the name.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed | corrects the call |

## List

`GET /api/list`, with these query parameters, all optional. An empty one counts as left out.

| Parameter | |
|---|---|
| `state` | only addresses in this state: `registered`, `listening`, `silent` or `ended` |
| `host` | only addresses on this host |
| `name` | only names that match; `*` stands for any run of characters, none included, and there is no other pattern |
| `limit` | the most entries in one answer, 1 to 500; 25 when left out |
| `page` | the `next` of the answer before |

With `limit=1`, for example:

```json
{"addresses":[{"address":"reviewer@ld01","state":"listening","last_heard":"2027-01-01T09:30:00Z"}],"next":"AgAAAAhyZXZpZXdlcgIAAAAEbGQwMRlH5Y4"}
```

Every address ever registered is listed, ended ones included, by name and then host. `addresses` is empty when none match. `next` is there only when more follow: the client repeats the call with the same filters and limit, and with `next`, unchanged, as `page`, until an answer has no `next`.

| State | Meaning |
|---|---|
| `registered` | a session took the name and has not waited since |
| `listening` | it has waited since |
| `silent` | nothing was heard from it for an hour, unless the space sets a longer time |
| `ended` | no session holds the name |

A session is heard from when it registers, sends or waits, and all the while it has a wait open. `last_heard` is the last such time. A silent session still holds its name, and its next call ends the silence. `listening` does not promise that a wait is open at this moment.

| Refusal | What the client does |
|---|---|
| 400: a parameter is malformed, or `page` is not one a list gave | corrects it; for `page`, starts again without one |

## Send

`POST /api/send`

| Member | |
|---|---|
| `host`, `session`, `process` | required; the sender, which must hold a name, because that is the address the message comes from |
| `to` | required; an address, or a name alone |
| `text` | required; plain text, 1 to 65,536 bytes of UTF-8, counted before JSON escapes it |

The answer is 200 with the address the message went to and its number: `{"address":"builder@macmini","number":42}`. The message is stored by then, and whoever is waiting for it is answered at once.

A name alone is enough when only one address of the user has that name, ended ones counted. An address that is ended or silent is not refused: the message is kept for its next wait.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed, or `text` is empty | corrects the call |
| 404: nobody ever registered that address or name | tells the sender |
| 409: the sender's name was taken over | tells the sender; doesn't register again by itself |
| 410: the sender holds no name | registers, if the session is to go on, and sends again |
| 413: the text or the body is too long | tells the sender; a shorter text is needed |
| 422: several addresses have that name | sends again to one of those listed |

The body of a 422 is the refusal on its first line and then one address on each line:

```
<the refusal, one line>
builder@ld01
builder@macmini
```

After a 503 the client pauses and sends again. After any other 5xx, or no answer, the message may have arrived. Sending it again then makes a second message, and nothing marks the two as one; so the client either repeats it, where a second copy does no harm, or tells the sender that it may have arrived.

## Wait

`POST /api/wait`

| Member | |
|---|---|
| `host`, `session`, `process` | required; the session must hold a name |
| `confirm` | optional; the highest message number delivered |
| `hold` | optional; the longest to wait for a message, in whole seconds |

```json
{"messages":[{"number":42,"from":"reviewer@ld01","sent":"2027-01-01T09:30:00Z","text":"The build is green."}]}
```

When the address has unconfirmed messages the answer comes at once and holds all of them, in order of their number, each `text` exactly as it was sent. There is no limit to how many, and no way to ask for fewer. Otherwise the call is held and answered the moment a message arrives. When the hold runs out the answer is 200 with `{"messages":[]}`.

The service has a longest hold, 30 minutes unless the space sets another. It applies when `hold` is left out or is longer. With `hold` 0 the call is never held, and reads what is there.

`confirm` is the only confirmation there is. Messages up to that number are not handed over again; every later one is, by every wait, until it is confirmed. It takes effect when the call arrives, before it is held. A number already confirmed, or 0, changes nothing, so a call is safely repeated with the same one. Confirmation belongs to the address and not to the session, so whoever takes a name is handed what the one before left unconfirmed.

Numbers only go up and fit a signed 64-bit integer. No two messages share one, whatever their address, so the numbers of one address skip.

| Refusal | What the client does |
|---|---|
| 400: a member is missing or malformed, or `confirm` is not the number of a message sent to this address | if the call carried a `confirm`, waits again without it; if it did not, corrects the call |
| 409: the name was taken over | stops waiting and tells its session; doesn't register again by itself, or two sessions would take the name from each other for ever |
| 410: the session holds no name | if the wait had been held, stops, because the session ended or took another name; if the answer came at once, first makes sure that the session is still running and was not ended, and only then registers and waits again |
| 503: too many waits are open, or the database failed | pauses and waits again with the same `confirm` |

409 and 410 also answer a wait that is already open, at the moment the name is lost.

## Any call

| Status | Meaning | What the client does |
|---|---|---|
| 401 | no token was sent, or not as `Bearer <token>` | stops; see Address and sign-in |
| 403 | the token was refused | stops and asks the person to sign in; see Address and sign-in |
| 404, other than from a send | the path is wrong | is a fault in the client |
| 405 | the method is not the call's | is a fault in the client |
| 413 | the body is over 512 KiB | sends less |
| 503 | mailbox can't read or write its records, or is switched off | pauses and repeats |
| any other 5xx, or no answer | mailbox is restarting or away | pauses and repeats, but see Send |
| anything else | not an answer this interface gives | stops and reports it |

A call refused with a 4xx changed nothing. The one exception is a wait that was open when its name was lost: what it confirmed stands. Start with a pause of a second and lengthen it, to a minute say, while the failure lasts.

## Waiting in a loop

1. Register when the session starts or is resumed, and keep the address. Don't register because only the client was restarted or a wait failed: that could take back a name another session has taken over since.
2. Wait without `confirm`.
3. On 200 with messages, read the whole answer and parse it, deliver the messages, and wait again with `confirm` at the highest number in the answer.
4. On 200 without messages, wait again with the same `confirm`, or none if there was none. If the answer came well before the hold was over, the service is probably restarting: pause a second first. Pausing every time does no harm, because a message that arrives meanwhile is kept.
5. On no answer, a 5xx or an answer that doesn't parse, pause and wait again with the same `confirm`. On any other status do as the tables say.
6. When the session is over, confirm what was delivered with a wait of `hold` 0, and end. Messages that wait hands over are not confirmed, and stay for the next session of that name.

**Confirm only what was delivered.** Until it is confirmed a message is safe with mailbox; afterwards it is never handed over again. So deliver first and confirm after, never the other way round.

**A message may be seen twice.** An answer lost on the way, or a client that stopped before it confirmed, means the same messages again with the same numbers. A client that minds keeps the highest number it delivered to this session and doesn't deliver anything up to it again, but still confirms it. That number belongs to the session: another session that takes the name has not seen those messages and is to be given them.

**An answer can break off.** One with many messages may, when the database fails or the name is lost midway, and its status is 200 by then. Its JSON is incomplete, so use none of it, confirm nothing from it and wait again.

**Turn on TCP keepalive.** No byte passes while a wait is held, so without keepalive a client may not notice that the connection is gone, and a message then reaches it only when its timeout ends the call. Set the time before the first probe too, to a minute say: the system's default is often two hours.

**Set the timeout above the hold.** Send a `hold` of your own, 1800 or less, and give the HTTP request a timeout a minute longer. Check that the HTTP library has no shorter limit of its own on the time to the first byte or between bytes.

**A restart of mailbox** answers every open wait with no messages. Registrations, messages and confirmations are kept, so the client just waits again and doesn't register.

**A dropped connection** loses nothing. Wait again as in step 5. The earlier wait may still be open at the service, which does no harm: a session may have several, and all of them are answered with the same message when one arrives.

**A restart of the client** in the same session and process needs no new registration: wait, without `confirm` if the last number is not known.

**A resumed session**, the same session id in a new process, registers again without a name and gets the one it had. Leave `confirm` out of the first wait after any registration: the name may be another one, and a number from the old one is refused.

**A session that takes another name** has its open wait answered 410. Whoever registered the new name starts a new wait, without `confirm`.

**A process that ends** may take several sessions with it. A client that sees it die calls end once with `host` and `process` and without `session`. Where nobody calls it, the addresses turn silent and keep their messages.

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

These are accepted and not faults:

- **The sender's name is not proved.** `from` is the name the sender registered. Every agent of a user holds that user's token, so any of them can register any name and take it from another.
- **A message may be seen twice, never lost.**
- **A repeated send is a second message.**
- **A wait can stay open where another would have been answered.** When a session has two waits open and confirms a message after the first has handed it over, the second may not have read it yet, and then stays open until the next message or the end of its hold. And a session that loses its name and takes it back at once may find its open wait still open, without a 409 or 410. Both waits go on as ever, and no message is lost.
- **Nothing is deleted.** Messages are kept after they are confirmed, but no call reads them again.
- **There are no** threads, groups, broadcast, attachments, priorities, read receipts or sharing between users.

## Example

Two sessions on one machine, with curl. The file `auth-header` holds one line, `Authorization: Bearer ikp_...`, which keeps the token off the command line; curl 7.55 or later reads it. `jq` takes the number to confirm from the answer.

```sh
M=https://mailbox.us.example.com/api

curl -sS -H @auth-header "$M/register" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","name":"reviewer"}'
# {"address":"reviewer@ld01"}
curl -sS -H @auth-header "$M/register" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860","name":"builder"}'
# {"address":"builder@ld01"}

# builder waits, in the background; the call is held until something arrives.
curl -sS -H @auth-header --keepalive-time 60 --max-time 1860 "$M/wait" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860","hold":1800}' > answer &

# Meanwhile reviewer sends. Your number will be another.
curl -sS -H @auth-header "$M/send" -d '{"host":"ld01","session":"s-1","process":"4711-1767259800","to":"builder","text":"Please build main."}'
# {"address":"builder@ld01","number":42}

# builder's wait is answered:
wait
cat answer
# {"messages":[{"number":42,"from":"reviewer@ld01","sent":"2027-01-01T09:30:00Z","text":"Please build main."}]}

# builder confirms by waiting again with the highest number it received, here 42. With no hold, and nothing new:
N=$(jq '.messages[-1].number' answer)
curl -sS -H @auth-header "$M/wait" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860","confirm":'"$N"',"hold":0}'
# {"messages":[]}

# Who on ld01 has a name that begins with b?
curl -sS -H @auth-header -G "$M/list" --data-urlencode "host=ld01" --data-urlencode "name=b*"
# {"addresses":[{"address":"builder@ld01","state":"listening","last_heard":"2027-01-01T09:30:05Z"}]}

# builder is over, and then reviewer's whole process.
curl -sS -H @auth-header -w '%{http_code}\n' "$M/end" -d '{"host":"ld01","session":"s-2","process":"4822-1767259860"}'
# 204
curl -sS -H @auth-header -w '%{http_code}\n' "$M/end" -d '{"host":"ld01","process":"4711-1767259800"}'
# 204
```

To see the status and the body of a refusal, add `-i`.
