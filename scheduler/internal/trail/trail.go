// Package trail names the events scheduler records beyond appkit's own, and those
// it puts on the event bus.
package trail

import "github.com/ikigenba/ikigenba/appkit/events"

// The events of the trail.
const (
	// BookingHeld names a hold made.
	BookingHeld = "booking.held"
	// BookingScheduled names a booking scheduled.
	BookingScheduled = "booking.scheduled"
	// BookingCancelled names a booking cancelled.
	BookingCancelled = "booking.cancelled"
	// TimesChanged names hours opened or closed.
	TimesChanged = "times.changed"
	// MailFinished names a try at an email that has ended.
	MailFinished = "mail.finished"
	// AccountChanged names a change in how the last contact with Google's Calendar
	// or Gmail went.
	AccountChanged = "account.changed"
	// WorkFailed names a step of the work no answer waits for that the store failed.
	WorkFailed = "work.failed"
)

// The events of the bus.
const (
	// CallScheduled names a hold that became a call.
	CallScheduled = "call.scheduled"
	// CallMoved names a call given another start.
	CallMoved = "call.moved"
	// CallCancelled names a call cancelled.
	CallCancelled = "call.cancelled"
)

// Emits declares the events of the bus, each with what it tells of its call.
func Emits() []events.Emission {
	var all []events.Emission
	for _, name := range []string{CallScheduled, CallMoved, CallCancelled} {
		all = append(all, events.Emission{Event: name, Attrs: []string{"call", "code", "start", "confirmed", "cancelled"}})
	}
	return all
}
