package pages_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// R-IHMO-QAGX
func TestTheOwnersScreenShowsNoTrackingCode(t *testing.T) {
	// Each screen is over a store of its own whose secrets are the same.
	screen := func(code string) string {
		now := time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC)
		f := newFixture(t, now)
		first := time.Date(2027, 1, 7, 16, 0, 0, 0, time.UTC)
		for i, name := range []string{"Hana", "Cal"} {
			start := first.Add(time.Duration(i) * time.Hour)
			f.open(start)
			b, err := f.store.Hold(context.Background(), store.Request{Start: start, Name: name, Email: name + "@example.com", Zone: ownerZ, Tracking: code})
			if err != nil {
				t.Fatal(err)
			}
			if b.Tracking != code {
				t.Fatalf("the hold keeps %q", b.Tracking)
			}
			if i == 0 {
				continue
			}
			if _, err := f.store.Schedule(context.Background(), b.ID, ""); err != nil {
				t.Fatal(err)
			}
			f.google.add(b.ID, b.Start, b.Start.Add(time.Hour))
		}
		f.start()
		w := f.get("/owner", asOwner)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Hana") || !strings.Contains(w.Body.String(), "Cal") {
			t.Fatalf("the screen answers %d without them", w.Code)
		}
		return w.Body.String()
	}
	if got, want := screen("madeupcodemadeupcodemade22"), screen(""); got != want {
		t.Errorf("the screen is\n%s\nwant\n%s", got, want)
	}
}
