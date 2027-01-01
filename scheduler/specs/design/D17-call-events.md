# D17-call-events

What the scheduler tells the suite's event bus: that a call was scheduled, moved or cancelled. campaigns accepts these events and counts the calls that came from a tracking link. Which calls matter is for whoever accepts an event to judge, so every call is told, with a tracking code (`D15-tracking`) or without, whoever changed it: the visitor, the owner on his screen or an agent of his.

## What an event says

Each of the three events tells the whole call as it then stands, in the same five attributes, so a later one makes up for one that was lost and the same one twice does no harm. All are strings and always there. `code` is empty for a call without one and `cancelled` for a call that stands.

An event holds nothing the visitor typed and doesn't say who changed the call. appkit's emitter stamps an event with the user and the id of the request it is emitted for, which would name the owner, so the scheduler emits for nobody.

A call from a release that did not record when a call was scheduled has the nearest time known in its place: the end of its hold, or the moment of the change when that is sooner.

A time only held is no call, and a new length is no news: the call is when it was.

## Emit and move on

An event is emitted once the change is in the store, in the order of the changes, and that is the end of the scheduler's part. It waits for no answer, tries nothing again and keeps no record of what is owed.

appkit's emitter has its own tries, in memory, as for every service. It gives an event up when the events app refuses it, when it can't be delivered for a few minutes, when too many wait or when the scheduler stops first; a crash loses what was waiting. A lost event is accepted: campaigns is slightly off until the next event of that call. A loss the emitter sees is in the trail as its `event.lost`, and nothing of it is on standard error (`D11-trail`).

What waits is bounded by the emitter's queue, 1024 events, each a few hundred bytes: an id, a code and three times.

The events app reads the three names and their attributes from `/declarations` (`D03-serve`).

## Recorded decisions

- **An event, no longer a direct call to campaigns.** Inside a service a database transaction, between services an event. This replaces the decision against the bus, made because it can lose an event.
- **The code goes in the event.** Without it campaigns could not tell which link brought the call. It still goes neither into the trail nor onto standard error.
- **No copy in the trail.** The trail has its own events of a call scheduled and cancelled, without the code.
- **One event for each kind of change, all alike**, so an agent can subscribe to cancellations alone.

## REQUIREMENTS

- R-3JSG-5XFP: The `internal/trail` package MUST export the string constants `CallScheduled = "call.scheduled"`, `CallMoved = "call.moved"` and `CallCancelled = "call.cancelled"`, the names of the **call events**, and `func Emits() []events.Emission`, `events` being appkit's package, which returns one `events.Emission` for each of them, in this order, each with the `Attrs` `call`, `code`, `start`, `confirmed` and `cancelled`, in this order.
- R-3L0C-JP6E: Each call scheduled, with a tracking code or without, MUST bring `Process.EventSink` one `trail.CallScheduled`, each `Move` that gives a call another start one `trail.CallMoved`, and each call cancelled, by the visitor, on the owner's screen or by a tool, one `trail.CallCancelled`, in the order in which the changes were made, while a hold, whatever becomes of it but a call, a new length, a `Move` to the start the call has, and a request that changes nothing or whose change the store fails bring none.
- R-3M88-XGX3: A call event MUST have exactly these `Attrs`, each a string, that tell the call as it stands after the change: `call`, the booking's `ID`; `code`, its tracking code, empty when it has none; `start`, its `Start`; `confirmed`, when it was scheduled or, when no release recorded that, the sooner of the booking's `HoldEnds` and the moment of the change; and `cancelled`, when it was cancelled, empty when it was not; the times in UTC in the layout `time.RFC3339`; and its `User`, `RequestID` and `Cause` MUST be empty, whoever made the change.
- R-0MG5-R8Y7: A call event that the events app refuses, or that is given up undelivered while the scheduler runs or stops, MUST leave one `event.lost` in the trail, with the attributes appkit gives it, and not be emitted again.
- R-0NO2-50OW: Neither the scheduler's start nor time passing MUST bring a call event.
