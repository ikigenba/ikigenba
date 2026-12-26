# D11-trail

What scheduler records through appkit's telemetry writer beyond the pairs the middleware and the MCP server record. An event says what happened to which booking, by its id, and never who the person is: no event carries a visitor's name, email address, phone number, note or link, or the Meet link. A client address is not in one either.

A change is recorded once it is in the store. What the pass does, it does for nobody, so its events carry no user.

Nothing is written to standard error while serving but what `D03-serve` states; a failure behind the scenes is an event.

## REQUIREMENTS

- R-L1T9-VF3R: The `internal/trail` package MUST export the string constants `BookingHeld = "booking.held"`, `BookingScheduled = "booking.scheduled"`, `BookingCancelled = "booking.cancelled"`, `TimesChanged = "times.changed"`, `MailFinished = "mail.finished"`, `AccountChanged = "account.changed"` and `WorkFailed = "work.failed"`.
- R-L316-96UG: Whenever `cli.Run` serves, every event handed to `Sink` MUST have a `Name` that is one of those seven, `service.started`, `service.stopping`, `request.started`, `request.finished`, `tool.called`, `sibling.called` and `google.called` (`D06-google`).
- R-MLK3-7XE0: The engine MUST record exactly one `booking.held` for each hold made, one `booking.scheduled` for each booking scheduled and one `booking.cancelled` for each cancelled, each with `Attrs` `booking`, its id, and `start`, `when.ID` of its start; `booking.cancelled` also `by`, `visitor`, `owner`, `calendar` for a deleted event, `conflict` for a hold whose hour was blocked at Confirm, or `correction` for a hold that another replaced; and none for a call that changed nothing, so that a second press of Confirm records nothing.
- R-L5GZ-0QBU: The engine MUST record one `times.changed` for each `OpenTimes` or `CloseTimes` that changed at least one hour, with `Attrs` exactly `change`, `opened` or `closed`, and `hours`, how many as an `int64`; and one `account.changed` each time the last contact with an account goes from success, or from none, to failure or from failure to success, with `Attrs` exactly `account`, `calendar` or `sending`, and `working`, a `bool`.
- R-L6OV-EI2J: The engine MUST record one `mail.finished` for each attempt at an email and each one dropped, with `Attrs` exactly `booking`, `kind`, the store's word, `result`, `sent`, `failed` or `dropped`, and `attempts`, the attempts made so far as an `int64`; and one `work.failed` with `Attrs` exactly `step`, `calendar`, `removal`, `reminder` or `mail`, for each time a pass or the errands meet a store failure.
- R-L7WR-S9T8: No event scheduler hands `Sink`, and no byte `Run` writes to `Stderr`, MUST hold a visitor's name, email address, phone number, note or link, the Meet link, or a Google token, whatever Google, connections or the store answers; so that a run with made-up values for each of them, in which a call is requested, confirmed, reminded and cancelled and in another every Google answer is an error quoting its request, shows none of them there.
