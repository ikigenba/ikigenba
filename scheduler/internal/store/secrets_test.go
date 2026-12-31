package store_test

import (
	"encoding/base32"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// threeHolds makes three bookings, the last in place of the first.
func (f *fixture) threeHolds() []store.Booking {
	f.t.Helper()
	first := f.hold(request("dana@example.com", noon))
	other := f.hold(request("other@example.com", noon.Add(time.Hour)))
	r := request("dana.b@example.com", noon)
	r.Fix = first.Fix
	return []store.Booking{first, other, f.hold(r)}
}

// secrets are the two of a booking.
func secrets(b *store.Booking) []*string { return []*string{&b.Link, &b.Fix} }

// spelledAt returns where in given the 16 bytes begin that text spells, or -1.
func spelledAt(given []byte, text string) int {
	for at := range len(given) - 15 {
		if strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(given[at:at+16])) == text {
			return at
		}
	}
	return -1
}

// R-JUUR-WBLC
func TestEveryBookingGetsItsSecrets(t *testing.T) {
	f := newFixture(t)
	for _, b := range f.threeHolds() {
		for _, secret := range secrets(&b) {
			if !store.IsSecret(*secret) {
				t.Errorf("%q is no secret", *secret)
			}
		}
		eq(t, must(f.ByLink(t.Context(), b.Link))(t).ID, b.ID)
		eq(t, must(f.ByFix(t.Context(), b.Fix))(t).ID, b.ID)
	}
}

// sparing gives at most five bytes of a source at a time, as a reader may.
type sparing struct{ io.Reader }

func (s sparing) Read(p []byte) (int, error) { return s.Reader.Read(p[:min(len(p), 5)]) }

// R-JW2O-A3C1
func TestSecretsSpellRandomBytes(t *testing.T) {
	f := newFixture(t)
	f.cfg.Rand = sparing{f.rand}
	f.Store = store.New(f.d, f.cfg)
	for _, b := range f.threeHolds() {
		for _, secret := range secrets(&b) {
			if spelledAt(f.rand.given, *secret) < 0 {
				t.Errorf("%q spells no 16 bytes of the random source", *secret)
			}
		}
	}

	// Without random bytes to spell there is no booking.
	f.cfg.Rand = iotest.ErrReader(errors.New("no bytes"))
	third := request("third@example.com", noon.Add(2*time.Hour))
	must(f.Open(t.Context(), []time.Time{third.Start}))(t)
	if _, err := store.New(f.d, f.cfg).Hold(t.Context(), third); err == nil {
		t.Error("a booking was made without random bytes")
	}
	f.hold(third) // which nothing else stood in the way of
}

// R-JXAK-NV2Q: with the bytes a secret spells inverted, that secret alone is
// another.
func TestASecretsBytesServeNothingElse(t *testing.T) {
	made := func(from, to int) ([]store.Booking, []byte) {
		f := newFixture(t)
		f.rand.from, f.rand.to = from, to
		return f.threeHolds(), f.rand.given
	}
	want, given := made(0, 0)
	for i := range want {
		for n, secret := range secrets(&want[i]) {
			at := spelledAt(given, *secret)
			if at < 0 {
				t.Fatalf("%q spells no bytes of the random source", *secret)
			}
			got, _ := made(at, at+16)
			changed := secrets(&got[i])[n]
			eq(t, *changed == *secret, false)
			*changed = *secret
			eq(t, got, want)
		}
	}
}
