package trail_test

import (
	"reflect"
	"testing"

	"github.com/ikigenba/ikigenba/appkit/events"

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

// R-3JSG-5XFP
func TestTheEventsOfTheBus(t *testing.T) {
	const (
		scheduled string = trail.CallScheduled
		moved     string = trail.CallMoved
		cancelled string = trail.CallCancelled
	)
	func(func() []events.Emission) {}(trail.Emits)
	got := trail.Emits()
	want := []events.Emission{
		{Event: "call.scheduled", Attrs: []string{"call", "code", "start", "confirmed", "cancelled"}},
		{Event: "call.moved", Attrs: []string{"call", "code", "start", "confirmed", "cancelled"}},
		{Event: "call.cancelled", Attrs: []string{"call", "code", "start", "confirmed", "cancelled"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("emits %v; want %v", got, want)
	}
	if names := [...]string{scheduled, moved, cancelled}; names != [...]string{want[0].Event, want[1].Event, want[2].Event} {
		t.Fatalf("event names = %q", names)
	}
}
