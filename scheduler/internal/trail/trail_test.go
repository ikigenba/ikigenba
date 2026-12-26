package trail_test

import (
	"testing"

	"github.com/ikigenba/ikigenba/scheduler/internal/trail"
)

// R-L1T9-VF3R
func TestEventNames(t *testing.T) {
	const (
		held      string = trail.BookingHeld
		scheduled string = trail.BookingScheduled
		cancelled string = trail.BookingCancelled
		times     string = trail.TimesChanged
		mail      string = trail.MailFinished
		account   string = trail.AccountChanged
		work      string = trail.WorkFailed
	)
	got := [...]string{held, scheduled, cancelled, times, mail, account, work}
	want := [...]string{"booking.held", "booking.scheduled", "booking.cancelled", "times.changed", "mail.finished", "account.changed", "work.failed"}
	if got != want {
		t.Fatalf("event names = %q; want %q", got, want)
	}
}
