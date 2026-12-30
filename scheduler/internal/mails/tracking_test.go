package mails_test

import (
	"reflect"
	"testing"

	"github.com/ikigenba/ikigenba/scheduler/internal/mails"
)

// R-IHMO-QAGX
func TestNothingHoldsATrackingCode(t *testing.T) {
	plain, tracked := booking(), booking()
	tracked.Tracking = "madeupcodemadeupcodemade22"
	s := ownersSettings()
	for _, kind := range allMails {
		want, err := mails.Build(s, kind, plain, now)
		if err != nil {
			t.Fatal(err)
		}
		got, err := mails.Build(s, kind, tracked, now)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s differs with a tracking code", kind)
		}
	}
	title, description := mails.Event(plain)
	if gotTitle, gotDescription := mails.Event(tracked); gotTitle != title || gotDescription != description {
		t.Errorf("the event is %q, %q; want %q, %q", gotTitle, gotDescription, title, description)
	}
	if got, want := mails.Entry(s, tracked), mails.Entry(s, plain); !reflect.DeepEqual(got, want) {
		t.Errorf("the entry is %+v; want %+v", got, want)
	}
}
