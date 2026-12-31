package store_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// R-JM42-20MA
var (
	_ func(string) bool = store.ValidAddress
	_                   = struct {
		Address string
		Added   time.Time
	}(store.Unsubscribed{})
	_ interface {
		Unsubscribe(ctx context.Context, address string) error
		IsUnsubscribed(ctx context.Context, address string) (bool, error)
		ListUnsubscribed(ctx context.Context, added, address string, n int) ([]store.Unsubscribed, error)
		PieceSent(ctx context.Context, a store.PieceAction) (store.Piece, bool, error)
	} = (*store.Store)(nil)
)

func (f *fixture) unsubscribe(address string) {
	f.t.Helper()
	if e := f.s.Unsubscribe(ctx, address); e != nil {
		f.t.Fatal(e)
	}
}

func (f *fixture) unsubscribed() []store.Unsubscribed {
	f.t.Helper()
	us, e := f.s.ListUnsubscribed(ctx, "", "", 100)
	return must(f.t, us, e)
}

// R-JNBY-FSCZ
func TestValidAddress(t *testing.T) {
	const domain = "@example.com"
	long := strings.Repeat("a", 254-len(domain)) + domain
	for s, want := range map[string]bool{
		"mgreenly+one@gmail.com":       true,
		"Dana.O'Hara@mail.Example.com": true,
		"a@b.c":                        true,
		long:                           true,
		"a" + long:                     false,
		"":                             false,
		"mgreenly":                     false,
		"a@b":                          false,
		"a@.b":                         false,
		"a@b.":                         false,
		"a@.":                          false,
		"a@":                           false,
		"@example.com":                 false,
		"a@b@example.com":              false,
		"\"a@b\"@example.com":          false,
		"\"a\"@example.com":            false,
		"a..b@example.com":             false,
		"<a@example.com>":              false,
		"Dana<a@example.com>":          false,
		"a@example.com(Dana)":          false,
		"a@example.com, b@example.com": false,
		" a@example.com":               false,
		"a@example.com\n":              false,
		"a\x7f@example.com":            false,
		"d\u00e9@example.com":          false,
		"a@ex\u00e4mple.com":           false,
	} {
		if got := store.ValidAddress(s); got != want {
			t.Errorf("%q: got %v", s, got)
		}
	}
}

// R-JPRR-7BUD
func TestUnsubscribe(t *testing.T) {
	f := newFixture(t)
	want := []store.Unsubscribed{{Address: "dana@example.com", Added: stamp(f)}}
	f.unsubscribe(" Dana@Example.com ")
	eq(t, f.unsubscribed(), want)
	f.now = f.now.Add(time.Hour)
	f.unsubscribe("dana@example.com")
	f.unsubscribe("\tDANA@example.com\n")
	for _, address := range []string{"", " ", "dana", "dana@example", "Dana <new@example.com>", "new@example.com, other@example.com"} {
		errIs(t, f.s.Unsubscribe(ctx, address), store.ErrInvalid)
	}
	for range 2 {
		eq(t, f.unsubscribed(), want)
		for address, on := range map[string]bool{
			"dana@example.com": true, "DANA@example.com": true,
			"dana+one@example.com": false, "ana@example.com": false, "": false,
		} {
			got, e := f.s.IsUnsubscribed(ctx, address)
			eq(t, must(t, got, e), on)
		}
		spaced, e := f.s.IsUnsubscribed(ctx, "\n Dana@Example.com ")
		eq(t, must(t, spaced, e), true)
		f.reopen()
	}
}

// R-JQZN-L3L2
func TestListUnsubscribed(t *testing.T) {
	f := newFixture(t)
	eq(t, f.unsubscribed(), []store.Unsubscribed{})
	base := f.now
	for _, u := range []struct {
		name string
		at   time.Duration
	}{{"b", 0}, {"d", -time.Hour}, {"a", 0}, {"e", time.Hour}, {"c", 0}} {
		f.now = base.Add(u.at)
		f.unsubscribe(u.name + "@example.com")
	}
	at := func(name string, d time.Duration) store.Unsubscribed {
		return store.Unsubscribed{Address: name + "@example.com", Added: base.Add(d).UTC().Truncate(time.Second)}
	}
	want := []store.Unsubscribed{at("e", time.Hour), at("c", 0), at("b", 0), at("a", 0), at("d", -time.Hour)}
	for _, n := range []int{1, 2, 3, 5, 100} {
		got := []store.Unsubscribed{}
		// Without an address the added time is no position.
		added, address := "0", ""
		for {
			us, e := f.s.ListUnsubscribed(ctx, added, address, n)
			if must(t, us, e) == nil {
				t.Fatal("nil page")
			}
			eq(t, len(us), min(n, len(want)-len(got)))
			if len(us) == 0 {
				break
			}
			got = append(got, us...)
			last := us[len(us)-1]
			added, address = last.Added.Format(time.RFC3339), last.Address
		}
		eq(t, got, want)
	}
	// A position needs no address at it.
	us, e := f.s.ListUnsubscribed(ctx, base.UTC().Format(time.RFC3339), "bb@example.com", 1)
	eq(t, must(t, us, e), want[2:3])
	for _, n := range []int{0, -1} {
		for _, address := range []string{"", "b@example.com"} {
			_, e := f.s.ListUnsubscribed(ctx, "", address, n)
			errIs(t, e, store.ErrUnreachable)
		}
	}
}

// R-JTFG-CN2G
func TestPieceSent(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	held := map[string]store.PieceRow{}
	kept := func() {
		t.Helper()
		for id, want := range held {
			got, e := f.s.GetPiece(ctx, id)
			eq(t, must(t, got, e), want)
		}
	}
	add := func(i int, channel string) store.Piece {
		t.Helper()
		r := f.member(c, i, channel).Pieces[0]
		held[r.Piece.ID] = r
		return r.Piece
	}
	act := func(p store.Piece) store.PieceAction {
		return store.PieceAction{Piece: p.ID, UserID: "sender", UserEmail: "sender@example.com"}
	}
	reject := func(p store.Piece) {
		t.Helper()
		if _, _, e := f.s.RejectMember(ctx, store.Rejection{Campaign: c.ID, Candidate: p.Candidate, Why: "why", UserID: "owner"}); e != nil {
			t.Fatal(e)
		}
	}
	sent, byHand, dropped := add(1, store.ChannelEmail), add(2, store.ChannelEmail), add(3, store.ChannelEmail)
	rejected, planned, mail := add(4, store.ChannelEmail), add(5, store.ChannelEmail), add(6, store.ChannelMail)

	f.now = f.now.Add(time.Minute)
	send := func(p store.Piece) store.Piece {
		t.Helper()
		want := p
		want.State, want.Delivered, want.DeliveredUserID, want.DeliveredUserEmail, want.How = store.StateDelivered, stamp(f), "sender", "sender@example.com", store.HowSystem
		got, changed, e := f.s.PieceSent(ctx, act(p))
		eq(t, must(t, got, e), want)
		eq(t, changed, true)
		held[p.ID] = store.PieceRow{Piece: want}
		return want
	}
	want, wantMail := send(sent), send(mail)
	hand, _, e := f.s.DeliverPiece(ctx, store.PieceAction{Piece: byHand.ID, UserID: "owner"})
	held[byHand.ID] = store.PieceRow{Piece: must(t, hand, e)}
	drop, _, e := f.s.DropPiece(ctx, store.PieceAction{Piece: dropped.ID, UserID: "owner"})
	held[dropped.ID] = store.PieceRow{Piece: must(t, drop, e)}
	reject(rejected)
	kept()

	f.now = f.now.Add(time.Minute)
	again := func() {
		t.Helper()
		for _, p := range []store.Piece{want, wantMail, hand} {
			got, changed, e := f.s.PieceSent(ctx, store.PieceAction{Piece: p.ID, UserID: "other"})
			eq(t, must(t, got, e), p)
			eq(t, changed, false)
		}
	}
	again()
	reject(sent)
	reject(byHand)
	again()

	gone := f.campaign()
	unheld := f.member(gone, 1, store.ChannelEmail).Pieces[0].Piece
	if _, _, e := f.s.DeleteCampaign(ctx, gone.ID); e != nil {
		t.Fatal(e)
	}
	for i, tc := range []struct {
		in   store.PieceAction
		want error
	}{
		{act(dropped), store.ErrInvalid},
		{act(rejected), store.ErrInvalid},
		{store.PieceAction{Piece: planned.ID}, store.ErrUnreachable},
		{store.PieceAction{Piece: "bad"}, store.ErrUnreachable},
		{store.PieceAction{Piece: "bad", UserID: "sender"}, store.ErrNotFound},
		{act(store.Piece{ID: store.PieceIDPrefix + strings.Repeat("f", 16)}), store.ErrNotFound},
		{act(unheld), store.ErrNotFound},
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			got, changed, e := f.s.PieceSent(ctx, tc.in)
			errIs(t, e, tc.want)
			eq(t, got, store.Piece{})
			eq(t, changed, false)
		})
	}
	_, _, e = f.s.DropPiece(ctx, act(sent))
	errIs(t, e, store.ErrInvalid)
	kept()
	f.reopen()
	kept()
}
