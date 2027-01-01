# D13-sandbox

A sandbox has no real key and must not touch the owner's calendar or send mail, yet the whole flow has to be driven there: a call requested, confirmed from its email, given its Meet link, moved and made longer, cancelled from each side, an appointment in the owner's way, and what happens when Google refuses or makes no link. So the scheduler carries a stand-in for Google, a few answers over a folder of files.

A run uses it only when `IKIGENBA_SANDBOX` is present, whatever its value, and no HTTP client was handed in. The sandbox sets that variable for every app and nothing on a space does. The stand-in takes the place of the network under the Google client, so everything else runs as on a space, the signed token request included. On a space the folder means nothing.

The key a sandbox gives the scheduler is a throwaway one, from an entry of its own in the developer's secret store. Even a real key put there by mistake would reach no one: the stand-in sends nothing.

## Driving it

Everything is a file under `state/sandbox-google`, so no page, tool or port exists for it, and what it holds outlives a restart. `AGENTS.md` shows the commands.

`events/` holds the calendar, one file an event. A file added by hand is an appointment of the owner's. Editing a call's file is the owner changing its event in Google: another `start` moves it, and the `status` `cancelled` deletes it. An event the scheduler deletes keeps its file too, with that `status`. A file put there for a held booking's id before Confirm is an event that is there already: with a `hangoutLink` the call gets that link, without one the event is given a link, and a `cancelled` one is brought back. `mails/` holds the messages sent, as they were sent, the newest last.

`refuse` holds what to refuse, by the words `token`, `calendar`, `gmail` and `outage`, or an email address, which refuses only the messages to it. `outage` counts before `token`, and both before the rest.

`meet` says how the making of Meet links goes. Without it every new event gets a made-up link at once. With the word `pending` in it Google is still making the link, with `failed` it could not, and with `none` it ignored the request. Confirm then goes wrong, after some seconds when the word is `pending`, and the hold stands. Once `meet` is removed Confirm works, and the calendar holds one event with one link.

## Why it is so

- **It does not check the signature**, which the unit tests do.
- **A word for an outage** is there because the owner's screen says something else then than for a refusal.
- **A link is made from the request's id**, so two events never share one and a second link on an event is seen at once.
- **The same request id again is ignored, and another replaces the link**, as real Google did in tests on 2026-12-29, so that a mistake that costs a visitor his link shows here. One difference is accepted: in a test on 2026-12-31 Google ignored only the first repeat of an id, while the stand-in ignores every one.
- **An event that has a link keeps it**, whatever `meet` says, since a link put there by hand is there to be used.
- **A deleted event stays, as `cancelled`**, because Google keeps it too, and brings it back with the link it had, as our own test on the real calendar showed on 2026-12-31.
- **An event whose file is removed by hand is gone without a trace**, so its id can be inserted again, which Google refuses, and a move or a new length of its call is refused. To delete one as Google does, give it the `status` `cancelled`.
- **A full calendar gives up a deleted event, never one that stands**, since that is somebody's call; the mails drop the oldest.
- **Everything is bounded**, the events, the messages and the length of each, so a sandbox left running does not fill up.

## REQUIREMENTS

- R-43J6-0UHF: The `internal/standin` package MUST export `func Client(dir string) *http.Client` and the constants `MaxEvents = 50`, `MaxMails = 50` and `MaxFile = 64 << 10`.
- R-EPNN-JLX5: When `cli.Run` serves with a nil `Process.HTTP` and `LookupEnv` returns true for `IKIGENBA_SANDBOX`, every request to Google MUST be answered by `standin.Client` over the folder `state/sandbox-google` under `Process.Dir`, and none be sent over a network.
- R-52XD-MQHS: When `cli.Run` serves and `LookupEnv` returns false for `IKIGENBA_SANDBOX`, the folder `state/sandbox-google` under `Process.Dir` MUST mean nothing and be left as it is, and with a nil `Process.HTTP` the requests to Google go to the real one through the client `cli.DefaultHTTP` returns.
- R-EQVJ-XDNU: The folder `dir` of a `standin.Client` MUST hold each calendar event as `events/<id>.json`, one JSON object of at most `MaxFile` bytes in the form of the Calendar API, each message sent as `mails/<n>.eml`, `<n>` being six digits, and, when someone puts them there, the files `refuse` and `meet`; all of it counts as it stands at each request, so that what is put there, changed or removed by hand does.
- R-3WVQ-07X2: Over `standin.Client` the files in `events` MUST be the calendar of `google.Client`: `Insert` puts a new event in its file, `Busy` gives the events in the files that overlap the time asked for, `Delete` keeps the event's file and gives the event the `status` `cancelled`, and an event without a file is gone without a trace, so that `Insert` takes its id for a new one.
- R-0579-YSFG: When `events` holds `MaxEvents` events, `google.Client.Insert` of a new one over `standin.Client` MUST put it in the place of one whose `status` is `cancelled`, whose file goes, and only when none is cancelled return an error matching `google.ErrUnavailable` and leave the files as they are.
- R-07N2-QBWU: For an event whose `status` is not `cancelled`, `google.Client.Insert` over `standin.Client` MUST return the link the event has, also one put there by hand as its `hangoutLink`, and give an event that has neither link nor conference a made-up link of its own; but while the file `meet` holds `pending`, `failed` or `none`, return for an event without a link an error matching `google.ErrNoLink`, and once `meet` is removed go on with that same event and return its link.
- R-FZIP-E84G: For an event whose `status` is `cancelled`, `google.Client.Insert` over `standin.Client` MUST make the event stand again in its file, with the title, description and times given and the link it had, and go on as for an event that was never cancelled.
- R-G0QL-RZV5: `google.Client.Put` over `standin.Client` MUST make an event that has a file, also one whose `status` is `cancelled`, stand there with the title, description and times given and the link it had, and for an id without a file return an error matching `google.ErrRefused` and make none.
- R-EUJ9-2OVX: The words in `refuse`, separated by white space, MUST make the methods of `google.Client` over `standin.Client` fail: `outage` every method, with an error matching `google.ErrUnavailable`; otherwise `token` every method, `calendar` every method but `Send`, and `gmail` `Send`, with a `*google.DeniedError`; and otherwise an email address `Send` of a message to that address, and of no other, with an error matching `google.ErrRefused`.
- R-EVR5-GGMM: Each message of at most `MaxFile` bytes that `google.Client.Send` sends over `standin.Client` MUST be kept byte for byte as `mails/<n>.eml`, `<n>` being one more than the highest number there, or `000001` when there is none, and only the `MaxMails` messages with the highest numbers stay.
