package store_test

import (
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func rawVisit(t *testing.T, f *fixture, p store.Piece, at time.Time) {
	t.Helper()
	if e := f.d.Write(ctx, func(tx *sql.Tx) error {
		_, e := tx.ExecContext(ctx, "INSERT INTO visits(piece,at,user_agent,referrer,address)VALUES(?,?,?,?,?)", p.ID, legacyTime(at), "old agent", "old referrer", "old address")
		return e
	}); e != nil {
		t.Fatal(e)
	}
}

func writeRecords(t *testing.T, f *fixture, q string, args ...any) {
	t.Helper()
	if e := f.d.Write(ctx, func(tx *sql.Tx) error { _, e := tx.ExecContext(ctx, q, args...); return e }); e != nil {
		t.Fatal(e)
	}
}

func walkOpened(t *testing.T, s *store.Store, n int) []store.Opened {
	t.Helper()
	out := []store.Opened{}
	var key store.MemberKey
	for range 100 {
		next, page, e := s.MarkOpened(ctx, key, n)
		if e != nil {
			t.Fatal(e)
		}
		if page == nil {
			t.Fatal("nil successful page")
		}
		out = append(out, page...)
		if next == (store.MemberKey{}) {
			return out
		}
		key = next
	}
	t.Fatal("walk did not finish")
	return nil
}

// R-ZQ4J-G68T R-ZSKC-7PQ7 R-ZW81-D0YA R-VFDK-YZBR
func TestOpenedPages(t *testing.T) {
	f := newFixture(t)
	key, opened, e := f.s.MarkOpened(ctx, store.MemberKey{}, 2)
	eq(t, key, store.MemberKey{})
	eq(t, must(t, opened, e), []store.Opened{})
	a, deleted, b := f.campaign(), f.campaign(), f.campaign()
	a3 := f.member(a, 3, "mail", "email")
	a1 := f.member(a, 1, "mail")
	_ = f.member(a, 2, "mail") // An unvisited member still consumes a page position.
	d := f.member(deleted, 1, "mail")
	b1 := f.member(b, 1, "mail")
	first := stamp(f).Add(-2 * time.Hour)
	rawVisit(t, f, a3.Pieces[0].Piece, stamp(f))
	rawVisit(t, f, a3.Pieces[1].Piece, first)
	rawVisit(t, f, a1.Pieces[0].Piece, first)
	rawVisit(t, f, d.Pieces[0].Piece, first)
	rawVisit(t, f, b1.Pieces[0].Piece, first)
	_, _, e = f.s.RejectMember(ctx, store.Rejection{Campaign: a.ID, Candidate: a3.Member.Candidate, Why: "kept rejection", UserID: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	_, _, e = f.s.DeleteCampaign(ctx, deleted.ID)
	if e != nil {
		t.Fatal(e)
	}
	before, e := f.s.GetMember(ctx, a.ID, a3.Member.Candidate)
	if e != nil {
		t.Fatal(e)
	}
	key, opened, e = f.s.MarkOpened(ctx, store.MemberKey{}, 2)
	eq(t, key, store.MemberKey{a.ID, "cand_0000000000000002"})
	eq(t, must(t, opened, e), []store.Opened{{a.ID, a1.Member.Candidate, first}})
	key, opened, e = f.s.MarkOpened(ctx, key, 2)
	eq(t, key, store.MemberKey{deleted.ID, d.Member.Candidate})
	eq(t, must(t, opened, e), []store.Opened{{a.ID, a3.Member.Candidate, first}, {deleted.ID, d.Member.Candidate, first}})
	key, opened, e = f.s.MarkOpened(ctx, key, 2)
	eq(t, key, store.MemberKey{})
	eq(t, must(t, opened, e), []store.Opened{{b.ID, b1.Member.Candidate, first}})
	after, e := f.s.GetMember(ctx, a.ID, a3.Member.Candidate)
	eq(t, must(t, after, e), before)
	eq(t, walkOpened(t, f.s, 1), []store.Opened{})
	// A full final page returns its key, then the next page ends the walk.
	key, opened, e = f.s.MarkOpened(ctx, store.MemberKey{b.ID, ""}, 1)
	eq(t, key, store.MemberKey{b.ID, b1.Member.Candidate})
	eq(t, must(t, opened, e), []store.Opened{})
	key, opened, e = f.s.MarkOpened(ctx, key, 1)
	eq(t, key, store.MemberKey{})
	eq(t, must(t, opened, e), []store.Opened{})
}

// R-03JF-NNEG
func TestOpenedInvalidPageDoesNotMark(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail")
	rawVisit(t, f, m.Pieces[0].Piece, stamp(f))
	for _, n := range []int{0, -1} {
		key, page, e := f.s.MarkOpened(ctx, store.MemberKey{c.ID, m.Member.Candidate}, n)
		eq(t, key, store.MemberKey{})
		eq(t, page, []store.Opened(nil))
		errIs(t, e, store.ErrUnreachable)
	}
	eq(t, walkOpened(t, f.s, 2), []store.Opened{{c.ID, m.Member.Candidate, stamp(f)}})
}

// firstWhen is the First a visit answers: the earliest visit's time only when it opened.
func firstWhen(opened bool, first time.Time) time.Time {
	if opened {
		return first
	}
	return time.Time{}
}

func visited(c store.Campaign, p store.Piece, opened bool, first time.Time) store.Visited {
	return store.Visited{TrackingID: p.TrackingID, Campaign: c.ID, Candidate: p.Candidate, Piece: p.ID, Page: store.PageState{URL: c.Destination}, Opened: opened, First: firstWhen(opened, first)}
}

// R-7K8J-Y3P1 R-VGLH-CR2G R-VHTD-QIT5
func TestVisitMarksOnceWithEarliestTime(t *testing.T) {
	for _, state := range []string{store.StatePlanned, store.StateDropped, store.StateDelivered, "rejected"} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			c := f.campaign()
			m := f.member(c, 1, "mail", "email")
			p, other := m.Pieces[0].Piece, m.Pieces[1].Piece
			var e error
			switch state {
			case store.StateDropped:
				_, _, e = f.s.DropPiece(ctx, store.PieceAction{Piece: p.ID, UserID: "owner"})
			case store.StateDelivered:
				_, _, e = f.s.DeliverPiece(ctx, store.PieceAction{Piece: p.ID, UserID: "owner"})
			case "rejected":
				_, _, e = f.s.RejectMember(ctx, store.Rejection{Campaign: c.ID, Candidate: m.Member.Candidate, Why: "reason", UserID: "owner"})
			}
			if e != nil {
				t.Fatal(e)
			}
			first := stamp(f).Add(-time.Hour)
			rawVisit(t, f, other, first)
			f.d.SetFailing(true)
			_, e = f.s.Visit(ctx, p.Token, store.VisitInput{})
			errIs(t, e, store.ErrUnreachable)
			f.d.SetFailing(false)
			markedAt := stamp(f)
			v, e := f.s.Visit(ctx, p.Token, store.VisitInput{UserAgent: "agent"})
			eq(t, must(t, v, e), visited(c, p, true, first))
			f.now = f.now.Add(time.Hour)
			v, e = f.s.Visit(ctx, other.Token, store.VisitInput{})
			eq(t, must(t, v, e), visited(c, other, false, first))
			f.reopen()
			v, e = f.s.Visit(ctx, p.Token, store.VisitInput{})
			eq(t, must(t, v, e), visited(c, p, false, first))
			visits, e := f.s.ListVisits(ctx, p.ID, 0, 10)
			eq(t, len(must(t, visits, e)), 2)
			// Only the first call's exact UTC stamp can clear this member's mark.
			writeRecords(t, f, "UPDATE members SET opened_emitted='' WHERE opened_emitted<>?", markedAt.Format(time.RFC3339))
			v, e = f.s.Visit(ctx, p.Token, store.VisitInput{})
			eq(t, must(t, v, e).Opened, false)
			writeRecords(t, f, "UPDATE members SET opened_emitted='' WHERE opened_emitted=?", markedAt.Format(time.RFC3339))
			v, e = f.s.Visit(ctx, p.Token, store.VisitInput{})
			eq(t, must(t, v, e).Opened, true)
		})
	}
}

// R-7K8J-Y3P1
func TestFirstVisitOpens(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail", "email")
	first := stamp(f)
	v, e := f.s.Visit(ctx, m.Pieces[1].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e), visited(c, m.Pieces[1].Piece, true, first))
	f.now = f.now.Add(time.Minute)
	v, e = f.s.Visit(ctx, m.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e), visited(c, m.Pieces[0].Piece, false, first))
}

// R-VFDK-YZBR R-VGLH-CR2G
func TestSweepUsesOneStampAndHonorsMarks(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	a, b, fixed := f.member(c, 1, "mail"), f.member(c, 2, "mail"), f.member(c, 3, "mail")
	for _, m := range []store.MemberRow{a, b, fixed} {
		rawVisit(t, f, m.Pieces[0].Piece, stamp(f))
	}
	at := stamp(f).Add(time.Hour)
	writeRecords(t, f, "UPDATE members SET opened_emitted=? WHERE candidate=?", at.Format(time.RFC3339), fixed.Member.Candidate)
	f.d.SetFailing(true)
	_, _, e := f.s.MarkOpened(ctx, store.MemberKey{}, 10)
	errIs(t, e, store.ErrUnreachable)
	f.d.SetFailing(false)
	reads := 0
	f.s = store.New(f.d, store.Config{Now: func() time.Time { reads++; return at.Add(time.Duration(reads-1) * time.Second) }, Rand: f.rand})
	want := []store.Opened{{c.ID, a.Member.Candidate, stamp(f)}, {c.ID, b.Member.Candidate, stamp(f)}}
	eq(t, walkOpened(t, f.s, 10), want)
	eq(t, reads, 1)
	v, e := f.s.Visit(ctx, fixed.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e).Opened, false)
	writeRecords(t, f, "UPDATE members SET opened_emitted='' WHERE opened_emitted=? AND candidate<>?", at.Format(time.RFC3339), fixed.Member.Candidate)
	eq(t, walkOpened(t, f.s, 10), want)
}

// R-VFDK-YZBR R-VHTD-QIT5
func TestSweepRetellsUntilTold(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	a, b := f.member(c, 1, "mail"), f.member(c, 2, "mail")
	first := stamp(f)
	v, e := f.s.Visit(ctx, a.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e).Opened, true)
	rawVisit(t, f, b.Pieces[0].Piece, first)
	both := []store.Opened{{c.ID, a.Member.Candidate, first}, {c.ID, b.Member.Candidate, first}}
	eq(t, walkOpened(t, f.s, 1), both[1:])
	f.now = f.now.Add(store.RetellAfter - time.Second)
	eq(t, walkOpened(t, f.s, 1), []store.Opened{})
	f.now = f.now.Add(time.Second)
	f.reopen()
	eq(t, walkOpened(t, f.s, 1), both)
	eq(t, walkOpened(t, f.s, 1), []store.Opened{})
	if e := f.s.MemberTold(ctx, store.MemberKey{Campaign: c.ID, Candidate: a.Member.Candidate}); e != nil {
		t.Fatal(e)
	}
	f.now = f.now.Add(store.RetellAfter)
	eq(t, walkOpened(t, f.s, 1), both[1:])
	if e := f.s.MemberTold(ctx, store.MemberKey{Campaign: c.ID, Candidate: b.Member.Candidate}); e != nil {
		t.Fatal(e)
	}
	f.now = f.now.Add(24 * time.Hour)
	eq(t, walkOpened(t, f.s, 1), []store.Opened{})
	v, e = f.s.Visit(ctx, b.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e), visited(c, b.Pieces[0].Piece, false, first))
}

// R-VGLH-CR2G
func TestOnlyMarkingCallsChangeMarks(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail")
	key := store.MemberKey{Campaign: c.ID, Candidate: m.Member.Candidate}
	markedAt := stamp(f)
	v, e := f.s.Visit(ctx, m.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e).Opened, true)
	f.now = f.now.Add(time.Minute)
	others := append(calls(f, c, m), trackingCalls(f, c, m)...)
	for _, call := range others {
		_ = call.fn(ctx)
	}
	if _, e := f.s.Reconcile(ctx, 10); e != nil {
		t.Fatal(e)
	}
	// Untold still, and marked with the first visit's stamp: due at exactly this time.
	f.now = markedAt.Add(store.RetellAfter - time.Second)
	eq(t, walkOpened(t, f.s, 5), []store.Opened{})
	f.now = markedAt.Add(store.RetellAfter)
	eq(t, walkOpened(t, f.s, 5), []store.Opened{{c.ID, m.Member.Candidate, markedAt}})
	sweptAt := stamp(f)
	if e := f.s.MemberTold(ctx, key); e != nil {
		t.Fatal(e)
	}
	f.now = f.now.Add(time.Hour)
	eq(t, walkOpened(t, f.s, 5), []store.Opened{})
	// Being told leaves the sweep's stamp in the mark.
	writeRecords(t, f, "UPDATE members SET opened_emitted='' WHERE opened_emitted=?", sweptAt.Format(time.RFC3339))
	v, e = f.s.Visit(ctx, m.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e).Opened, true)
}

// R-VJ1A-4AJU
func TestConcurrentOpened(t *testing.T) {
	for _, tc := range []struct{ sweep, visitedBefore bool }{{false, false}, {true, false}, {true, true}} {
		t.Run(fmt.Sprint(tc), func(t *testing.T) {
			f := newFixture(t)
			c := f.campaign()
			_ = f.member(c, 1, "mail")
			m := f.member(c, 2, "mail", "email")
			expected := 16
			if tc.visitedBefore {
				rawVisit(t, f, m.Pieces[0].Piece, stamp(f).Add(-time.Hour))
				expected++
			}
			start := make(chan struct{})
			var mu sync.Mutex
			total := 0
			told := func(n int, e error) {
				mu.Lock()
				defer mu.Unlock()
				total += n
				if e != nil {
					t.Error(e)
				}
			}
			var wg sync.WaitGroup
			for i := range 16 {
				wg.Go(func() {
					<-start
					v, e := f.s.Visit(ctx, m.Pieces[i%2].Piece.Token, store.VisitInput{})
					n := 0
					if v.Opened {
						n = 1
					}
					told(n, e)
				})
			}
			if tc.sweep {
				wg.Go(func() {
					<-start
					var key store.MemberKey
					for range 10 {
						next, page, e := f.s.MarkOpened(ctx, key, 1)
						told(len(page), e)
						if key = next; key == (store.MemberKey{}) {
							return
						}
					}
					t.Error("walk did not finish")
				})
			}
			close(start)
			wg.Wait()
			eq(t, total, 1)
			eq(t, walkOpened(t, f.s, 1), []store.Opened{})
			row, e := f.s.GetMember(ctx, c.ID, m.Member.Candidate)
			eq(t, must(t, row, e).Engagement.Opens, expected)
		})
	}
}

// R-7K8J-Y3P1 R-VFDK-YZBR R-VGLH-CR2G
func TestOpenedWithZeroClock(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	a := f.member(c, 1, "mail")
	b := f.member(c, 2, "mail")
	f.now = time.Time{}
	v, e := f.s.Visit(ctx, a.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e), visited(c, a.Pieces[0].Piece, true, time.Time{}))
	v, e = f.s.Visit(ctx, a.Pieces[0].Piece.Token, store.VisitInput{})
	eq(t, must(t, v, e).Opened, false)
	rawVisit(t, f, b.Pieces[0].Piece, time.Time{})
	eq(t, walkOpened(t, f.s, 10), []store.Opened{{c.ID, b.Member.Candidate, time.Time{}}})
	eq(t, walkOpened(t, f.s, 10), []store.Opened{})
	writeRecords(t, f, "UPDATE members SET opened_emitted='' WHERE opened_emitted=?", time.Time{}.Format(time.RFC3339))
	eq(t, walkOpened(t, f.s, 10), []store.Opened{{c.ID, a.Member.Candidate, time.Time{}}, {c.ID, b.Member.Candidate, time.Time{}}})
}
