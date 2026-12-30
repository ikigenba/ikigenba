package store_test

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// run is count bytes of one value.
type run struct {
	value byte
	count int
}

func entropy(runs ...run) []byte {
	out := []byte{}
	for _, r := range runs {
		out = append(out, bytes.Repeat([]byte{r.value}, r.count)...)
	}
	return out
}

func (f *fixture) draw(r io.Reader) {
	f.s = store.New(f.d, store.Config{Now: func() time.Time { return f.now }, Rand: r})
}

func (f *fixture) trackingIDs() []store.TrackingRow {
	f.t.Helper()
	rows, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{}, "", "", 1000)
	return must(f.t, rows, e)
}

// R-6MU3-HBIF
func TestCampaignMinting(t *testing.T) {
	f := newFixture(t)
	f.draw(bytes.NewReader(entropy(run{0x5a, 8})))
	c := f.campaign("mail")
	eq(t, c.ID, "camp_5a5a5a5a5a5a5a5a")
	_, _, e := f.s.DeleteCampaign(ctx, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	f.draw(bytes.NewReader(entropy(run{0x5a, 8}, run{0x6b, 8})))
	eq(t, f.campaign().ID, "camp_6b6b6b6b6b6b6b6b")
}

// R-V6UA-AL4W
func TestPieceMinting(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	f.draw(bytes.NewReader(entropy(run{0x5a, 32})))
	p := f.member(c, 1, "mail").Pieces[0].Piece
	eq(t, []string{p.ID, p.Token, p.TrackingID}, []string{"piece_5a5a5a5a5a5a5a5a", "ljnfuws2ljnfuws2ljnfuws2li", "trk_5a5a5a5a5a5a5a5a"})

	f = newFixture(t)
	c = f.campaign()
	f.draw(bytes.NewReader(entropy(run{0x5a, 8}, run{0x6b, 16}, run{0x5a, 8}, run{0x7c, 8}, run{0x8d, 16}, run{0x7c, 8})))
	m := f.member(c, 1, "email", "mail")
	mail, email := m.Pieces[0].Piece, m.Pieces[1].Piece
	eq(t, []string{mail.Channel, mail.ID, mail.Token, mail.TrackingID}, []string{"mail", "piece_5a5a5a5a5a5a5a5a", "nnvww23lnnvww23lnnvww23lnm", "trk_5a5a5a5a5a5a5a5a"})
	eq(t, []string{email.Channel, email.ID, email.Token, email.TrackingID}, []string{"email", "piece_7c7c7c7c7c7c7c7c", "rwgy3dmnrwgy3dmnrwgy3dmnru", "trk_7c7c7c7c7c7c7c7c"})

	// Each part is drawn again alone, also when the clash is inside the call.
	_, _, e := f.s.DeleteCampaign(ctx, c.ID)
	if e != nil {
		t.Fatal(e)
	}
	c = f.campaignFrom(0x21)
	f.draw(bytes.NewReader(entropy(
		run{0x5a, 8}, run{0x31, 8}, run{0x6b, 16}, run{0x32, 16}, run{0x7c, 8}, run{0x33, 8},
		run{0x31, 8}, run{0x34, 8}, run{0x32, 16}, run{0x35, 16}, run{0x33, 8}, run{0x36, 8})))
	m = f.member(c, 2, "mail", "email")
	eq(t, []string{m.Pieces[0].Piece.ID, m.Pieces[0].Piece.TrackingID}, []string{"piece_3131313131313131", "trk_3333333333333333"})
	eq(t, []string{m.Pieces[1].Piece.ID, m.Pieces[1].Piece.TrackingID}, []string{"piece_3434343434343434", "trk_3636363636363636"})
	if m.Pieces[0].Piece.Token == m.Pieces[1].Piece.Token {
		t.Fatal("token reused")
	}

	// A code only a tracking id holds, and a token only a piece holds, are both taken.
	f.draw(bytes.NewReader(entropy(run{0x41, 16}, run{0x42, 8})))
	ids, e := f.s.CreateTrackingIDs(ctx, []store.TrackingInput{{Label: "ad"}}, "owner", "")
	ad := must(t, ids, e)[0].TrackingID
	writeRecords(t, f, "INSERT INTO pieces(id,campaign,candidate,channel,state,token,created)VALUES(?,?,?,?,?,?,?)", "piece_4343434343434343", c.ID, "cand_0000000000000002", "other", store.StatePlanned, tokenOf(0x44), stamp(f).Format(time.RFC3339))
	f.draw(bytes.NewReader(entropy(run{0x45, 8}, run{0x41, 16}, run{0x44, 16}, run{0x46, 16}, run{0x47, 8})))
	p = f.member(c, 3, "mail").Pieces[0].Piece
	eq(t, []string{ad.Code, p.Token, p.TrackingID}, []string{tokenOf(0x41), tokenOf(0x46), "trk_4747474747474747"})
}

func (f *fixture) campaignFrom(b byte) store.Campaign {
	f.t.Helper()
	f.draw(bytes.NewReader(entropy(run{b, 8})))
	return f.campaign()
}

// R-V826-OCVL
func TestMintingFailuresRecordNothing(t *testing.T) {
	f := newFixture(t)
	old := f.campaignFrom(0x5a)
	f.draw(bytes.NewReader(entropy(run{0x5a, 8}, run{0x6b, 16}, run{0x5a, 8})))
	held := f.member(old, 1, "mail").Pieces[0].Piece
	eq(t, held.Token, "nnvww23lnnvww23lnnvww23lnm")
	_, _, e := f.s.DeleteCampaign(ctx, old.ID)
	if e != nil {
		t.Fatal(e)
	}
	c := f.campaignFrom(0x5b)
	f.draw(bytes.NewReader(entropy(run{0x11, 8}, run{0x6b, 16}, run{0x7c, 24})))
	p := f.member(c, 1, "mail").Pieces[0].Piece
	eq(t, []string{p.ID, p.Token, p.TrackingID}, []string{"piece_1111111111111111", "pr6hy7d4pr6hy7d4pr6hy7d4pq", "trk_7c7c7c7c7c7c7c7c"})

	before := f.trackingIDs()
	for _, tc := range []struct {
		name      string
		data      []byte
		remaining int
	}{
		{"nothing to read", nil, 0},
		{"short piece id", entropy(run{0x22, 7}), 0},
		{"short token", entropy(run{0x22, 8}, run{0x23, 15}), 0},
		{"short tracking id", entropy(run{0x22, 24}, run{0x23, 7}), 0},
		{"after the first piece", entropy(run{0x22, 32}), 0},
		{"piece ids held", entropy(run{0x5a, 64}, run{0x22, 64}), 64},
		{"tokens held", entropy(run{0x22, 8}, run{0x6b, 128}, run{0x23, 64}), 64},
		{"tracking ids held", entropy(run{0x22, 24}, run{0x5a, 64}, run{0x23, 64}), 64},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := bytes.NewReader(tc.data)
			f.draw(r)
			row, b, e := f.s.AddMember(ctx, store.MemberInput{Campaign: c.ID, Candidate: "cand_0000000000000003", Channels: []string{"mail", "email"}, UserID: "owner"})
			errIs(t, e, store.ErrUnreachable)
			eq(t, row, store.MemberRow{})
			eq(t, b, false)
			eq(t, r.Len(), tc.remaining)
			_, e = f.s.GetMember(ctx, c.ID, "cand_0000000000000003")
			errIs(t, e, store.ErrNotFound)
			_, e = f.s.GetPiece(ctx, "piece_2222222222222222")
			errIs(t, e, store.ErrNotFound)
			eq(t, f.trackingIDs(), before)
		})
	}
	for _, tc := range []struct {
		data      []byte
		remaining int
	}{{nil, 0}, {entropy(run{0x5a, 64}, run{0x22, 8}), 8}} {
		r := bytes.NewReader(tc.data)
		f.draw(r)
		v, e := f.s.CreateCampaign(ctx, store.Campaign{Name: "refused", Channels: []string{"mail"}, Destination: c.Destination, CreatedUserID: "owner"})
		errIs(t, e, store.ErrUnreachable)
		eq(t, v, store.Campaign{})
		eq(t, r.Len(), tc.remaining)
	}
	rows, e := f.s.ListCampaigns(ctx, "", "", 10)
	eq(t, len(must(t, rows, e)), 1)
	eq(t, rows[0].Counts, store.Counts{Members: 1})
}

// trackingCalls is every method of the tracking ids that draws nothing.
func trackingCalls(f *fixture, c store.Campaign, m store.MemberRow) []call {
	p := m.Pieces[0].Piece
	label := "a label"
	return []call{
		{"tracking id", func(ctx context.Context) error { _, e := f.s.GetTrackingID(ctx, p.TrackingID); return e }},
		{"edit tracking id", func(ctx context.Context) error {
			_, _, e := f.s.EditTrackingID(ctx, store.TrackingEdit{ID: p.TrackingID, Label: &label})
			return e
		}},
		{"tracking ids", func(ctx context.Context) error {
			_, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{Campaign: c.ID}, "", "", 5)
			return e
		}},
		{"tracking visits", func(ctx context.Context) error {
			_, e := f.s.ListTrackingVisits(ctx, p.TrackingID, 0, 5)
			return e
		}},
		{"list calls", func(ctx context.Context) error { _, e := f.s.ListCalls(ctx, p.TrackingID, "", "", 5); return e }},
		{"record call", func(ctx context.Context) error {
			_, e := f.s.RecordCall(ctx, p.Token, store.Call{Call: "call", Start: f.now, Confirmed: f.now})
			return e
		}},
		{"lookup codes", func(ctx context.Context) error { _, e := f.s.LookupCodes(ctx, []string{p.Token}); return e }},
		{"record unknown", func(ctx context.Context) error { return f.s.RecordUnknown(ctx, "unknown", store.VisitInput{}) }},
		{"unknown codes", func(ctx context.Context) error { _, e := f.s.ListUnknownCodes(ctx, "", "", 5); return e }},
		{"mark tracking opened", func(ctx context.Context) error { _, _, e := f.s.MarkTrackingOpened(ctx, "", 5); return e }},
		{"tracking told", func(ctx context.Context) error { return f.s.TrackingTold(ctx, p.TrackingID) }},
		{"page checked", func(ctx context.Context) error { return f.s.PageChecked(ctx, c.Destination, "") }},
		{"due pages", func(ctx context.Context) error { _, e := f.s.DuePages(ctx, 5); return e }},
	}
}

func memberTold(f *fixture, m store.MemberRow) call {
	return call{"member told", func(ctx context.Context) error {
		return f.s.MemberTold(ctx, store.MemberKey{Campaign: m.Member.Campaign, Candidate: m.Member.Candidate})
	}}
}

// R-VP4S-159B
func TestRandomOnlyForNewRecords(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail")
	gone := f.campaign()
	r := &failedReader{}
	f.draw(r)
	all := append(calls(f, c, m), markOpenedCall(f), memberTold(f, m))
	for _, call := range append(all, trackingCalls(f, c, m)...) {
		e := call.fn(ctx)
		// The member is rejected before its piece is delivered.
		if call.name == "deliver" {
			errIs(t, e, store.ErrInvalid)
		} else if e != nil {
			t.Fatal(call.name, e)
		}
	}
	_, b, e := f.s.DeleteCampaign(ctx, gone.ID)
	if e != nil || !b {
		t.Fatal(b, e)
	}
	_, e = f.s.CreateCampaign(ctx, store.Campaign{Name: " ", Channels: []string{"mail"}, Destination: c.Destination, CreatedUserID: "owner"})
	errIs(t, e, store.ErrInvalid)
	eq(t, r.reads, 0)
}
