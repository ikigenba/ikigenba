# D13-sandbox

A sandbox has no real key and must not touch the owner's calendar or send mail, yet the whole flow has to be driven there: a call requested, confirmed from its email, given its Meet link, refused for a conflict, moved by the owner, cancelled from each side, and everything that happens when Google refuses or makes no link. So the scheduler carries a stand-in for Google, a few answers over a folder of files.

A run uses it only when `IKIGENBA_SANDBOX` is present, whatever its value, and no HTTP client was handed in. The sandbox sets that variable for every app and nothing on a space does. The stand-in takes the place of the network under the Google client, so everything else runs as on a space, the signed token request included. On a space the folder means nothing.

The key a sandbox gives the scheduler is a throwaway one, from an entry of its own in the developer's secret store. Even a real key put there by mistake would reach no one: the stand-in sends nothing.

## Driving it

Everything is a file under `state/sandbox-google`, so no page, tool or port exists for it, and what it holds outlives a restart. `AGENTS.md` shows the commands.

`events/` holds the calendar, one file an event: adding one by hand makes a conflict, removing a call's is the owner deleting it, and giving it another `start` is the owner moving it. An event the scheduler deletes keeps its file, with the `status` `cancelled`, and stands no longer. A file put there for a held booking's id before Confirm is an event that is there already: with a `hangoutLink` the call gets that link, without one the event is given a link, and with the `status` `cancelled` it is a deleted one, which Confirm finds gone unless it asks for it back. `mails/` holds the messages sent, as they were sent, the newest last.

`refuse` holds what to refuse, by the words `token`, `calendar`, `gmail` and `outage`, or an email address, which refuses for good only the messages to it. `outage` counts before `token`, and both before the rest.

`meet` says how the making of Meet links goes. Without it every new event gets a made-up link at once. With the word `pending` in it Google is still making the link, with `failed` it could not, and with `none` it ignored the request. Confirm then goes wrong, after some seconds when the word is `pending`, and the hold stands. Once `meet` is removed Confirm works, and the calendar holds one event with one link.

## Why it is so

- **The list ignores the times asked for.** The scheduler compares every event with the hour itself, so more events than asked for change nothing, and there are at most fifty, which one page always holds.
- **A file that is no event fails the list**, so a mistake made by hand shows at once, and not as an hour that looks free.
- **It does not check the signature.** The unit tests do that against the key's public half; here it would only repeat them.
- **A request the scheduler does not make is refused**, so that a change to what it asks of Google shows here instead of passing unseen.
- **A word for an outage** is there because the owner's screen says something else then, and there is no other way to see it in a sandbox.
- **A link is made from the request's id**, so it shows which request made it, two events never share one, and a second link on an event is seen at once.
- **The same request id again is ignored, and another replaces the link**, as real Google did in tests on 2026-12-29. A stand-in that was kinder would hide a mistake that costs a visitor the link he was sent. In one thing it is kinder: in a test on 2026-12-31 Google ignored only the first repeat of an id and made another link at the second, while the stand-in ignores every repeat.
- **An event that has a link keeps it**, whatever `meet` says, since a link put there by hand is there to be used.
- **A deleted event stays, as `cancelled`**, because Google keeps it too: its id can't be inserted again, but the event can be brought back and has the link it had, as our own test on the real calendar showed on 2026-12-31. So a Confirm that Gmail refused, and the next one, go here as they do on a space.
- **An event whose file is removed by hand is gone without a trace**, so its id can be inserted again, which Google refuses. To delete one as Google shows it, give it the `status` `cancelled` instead.
- **A full calendar gives up a deleted event for a new one, and refuses the new one when it has none; the mails drop the oldest.** An event that stands is somebody's call; a deleted one is kept only to be brought back, and a mail has served once it is read.
- **Everything is bounded**: the events, the messages and the length of each, so a sandbox left running does not fill up. An event or a message longer than `MaxFile` is refused.

## REQUIREMENTS

- R-43J6-0UHF: The `internal/standin` package MUST export `func Client(dir string) *http.Client` and the constants `MaxEvents = 50`, `MaxMails = 50` and `MaxFile = 64 << 10`.
- R-EPNN-JLX5: When `cli.Run` serves with a nil `Process.HTTP` and `LookupEnv` returns true for `IKIGENBA_SANDBOX`, every request to Google MUST be answered by `standin.Client` over the folder `state/sandbox-google` under `Process.Dir`, and none be sent over a network.
- R-52XD-MQHS: When `cli.Run` serves and `LookupEnv` returns false for `IKIGENBA_SANDBOX`, the folder `state/sandbox-google` under `Process.Dir` MUST mean nothing and be left as it is, and with a nil `Process.HTTP` the requests to Google go to the real one through the client `cli.DefaultHTTP` returns.
- R-EQVJ-XDNU: The folder `dir` of a `standin.Client` MUST hold each calendar event as `events/<id>.json`, one JSON object of at most `MaxFile` bytes in the form of the Calendar API, each message sent as `mails/<n>.eml`, `<n>` being six digits, and, when someone puts them there, the files `refuse` and `meet`; all of it counts as it stands at each request, so that what is put there, changed or removed by hand does.
- R-03ZD-L0OR: Over `standin.Client` the files in `events` MUST be the calendar of `google.Client`: `Insert` puts a new event in its file, `Busy` and `Stands` go by the files, `Delete` keeps the event's file and gives the event the `status` `cancelled`, and an event without a file is gone without a trace, so that `Insert` takes its id for a new one.
- R-0579-YSFG: When `events` holds `MaxEvents` events, `google.Client.Insert` of a new one over `standin.Client` MUST put it in the place of one whose `status` is `cancelled`, whose file goes, and only when none is cancelled return an error matching `google.ErrUnavailable` and leave the files as they are.
- R-07N2-QBWU: For an event whose `status` is not `cancelled`, `google.Client.Insert` over `standin.Client` MUST return the link the event has, also one put there by hand as its `hangoutLink`, and give an event that has neither link nor conference a made-up link of its own; but while the file `meet` holds `pending`, `failed` or `none`, return for an event without a link an error matching `google.ErrNoLink`, and once `meet` is removed go on with that same event and return its link.
- R-08UZ-43NJ: For an event whose `status` is `cancelled`, `google.Client.Insert` over `standin.Client` MUST return an error matching `google.ErrGone` when `restore` is false, and when it is true make the event stand again in its file, with the title, description and times given and the link it had, and go on as for an event that was never cancelled.
- R-EUJ9-2OVX: The words in `refuse`, separated by white space, MUST make the methods of `google.Client` over `standin.Client` fail: `outage` every method, with an error matching `google.ErrUnavailable`; otherwise `token` every method, `calendar` every method but `Send`, and `gmail` `Send`, with a `*google.DeniedError`; and otherwise an email address `Send` of a message to that address, and of no other, with an error matching `google.ErrRefused`.
- R-EVR5-GGMM: Each message of at most `MaxFile` bytes that `google.Client.Send` sends over `standin.Client` MUST be kept byte for byte as `mails/<n>.eml`, `<n>` being one more than the highest number there, or `000001` when there is none, and only the `MaxMails` messages with the highest numbers stay.
