package calls_test

import (
	"context"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/events"
	"github.com/ikigenba/ikigenba/appkit/identity"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// Two made-up tracking codes.
const (
	tracking = "madeupcodemadeupcodemade22"
	another  = "zzyyxxwwvvuuttssrrqqpp7766"
)

// with holds an hour for somebody who came with the code, all by the engine.
func (w *world) with(start time.Time, email, code, fix string) store.Booking {
	w.t.Helper()
	w.open(start)
	r := ask(start, email)
	r.Tracking, r.Fix = code, fix
	b, err := w.engine.Request(w.t.Context(), email, r)
	w.must(err)
	return b
}

func (w *world) confirm(b store.Booking) {
	w.t.Helper()
	b, err := w.engine.Confirm(w.t.Context(), b.Link)
	w.must(err)
	wantEqual(w.t, "state", b.State, store.Scheduled)
}

// cancels are the ways a call is cancelled.
var cancels = map[string]func(w *world, b store.Booking){
	"by the visitor": func(w *world, b store.Booking) {
		_, err := w.engine.CancelLink(w.t.Context(), b.Link)
		w.must(err)
	},
	"by the owner": func(w *world, b store.Booking) {
		_, err := w.engine.CancelCall(w.byOwner(), b.ID)
		w.must(err)
	},
}

// byOwner is the context of a request of the owner's, which an event brought about.
func (w *world) byOwner() context.Context {
	ctx := identity.NewContext(w.t.Context(), identity.Caller{UserID: "user-owner", Email: "owner@example.com", RequestID: "request"})
	return events.NewContext(ctx, events.Cause{ID: "evt_0123456789abcdef", Depth: 1})
}

func hourAfter(n int) time.Time { return thursday.Add(time.Duration(n) * time.Hour) }

func TestTheCodeOfABooking(t *testing.T) {
	// R-TPAK-31O8
	t.Parallel()
	bubble(t, func(t *testing.T) {
		w := newWorld(t)
		kept := func(what string, b store.Booking, email, code string) {
			t.Helper()
			wantEqual(t, "code of "+what, b.Tracking, code)
			typed := ask(b.Start, email)
			wantEqual(t, "details of "+what, []string{b.Name, b.Email, b.Phone, b.Note}, []string{typed.Name, typed.Email, typed.Phone, typed.Note})
		}
		for sent, code := range map[string]string{
			tracking: tracking, "MadeUp" + tracking[6:]: tracking, another: another, "": "",
			tracking[:25]: "", tracking + "a": "", tracking[:25] + "1": "", tracking[:25] + "8": "", " " + tracking[1:]: "",
			tracking[:25] + "\u212a": "", // which lower case would make a k
		} {
			b := w.with(thursday, "dana@example.com", sent, "")
			kept("one sent with "+sent, w.booking(b.ID), "dana@example.com", code)
			_, err := w.engine.CancelLink(t.Context(), b.Link)
			w.must(err)
			w.clock.advance(store.RequestWindow) // which lets the address ask again
		}

		first := w.with(thursday, "dana@example.com", tracking, "")
		kept("a correction", w.with(thursday, "dora@example.com", another, first.Fix), "dora@example.com", tracking)
		bare := w.with(hourAfter(1), "kim@example.com", "no code", "")
		kept("a correction of a hold with none", w.with(hourAfter(1), "lee@example.com", another, bare.Fix), "lee@example.com", another)
	})
}
