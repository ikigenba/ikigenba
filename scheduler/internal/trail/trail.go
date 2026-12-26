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
	// MailFinished names an attempt at an email, or one dropped.
	MailFinished = "mail.finished"
	// AccountChanged names a Google account that started or stopped working.
	AccountChanged = "account.changed"
	// WorkFailed names a step of the background work the store failed.
	WorkFailed = "work.failed"
)
