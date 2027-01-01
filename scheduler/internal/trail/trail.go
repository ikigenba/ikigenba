// Package trail names the events scheduler records beyond appkit's own.
package trail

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
