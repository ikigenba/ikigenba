package store_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

// counting yields a different value at every read.
type counting struct{ n uint64 }

func (c *counting) Read(p []byte) (int, error) {
	c.n++
	clear(p)
	binary.BigEndian.PutUint64(p, c.n)
	return len(p), nil
}

func candidate(i int) string { return fmt.Sprintf("cand_%016x", i) }

func trk(b byte) string { return store.TrackingIDPrefix + strings.Repeat(fmt.Sprintf("%02x", b), 8) }

func (f *fixture) track(in ...store.TrackingInput) []store.TrackingRow {
	f.t.Helper()
	rows, e := f.s.CreateTrackingIDs(ctx, in, "owner", "mgreenly+fake00@gmail.com")
	return must(f.t, rows, e)
}

// trackAs creates an id whose digits and code are drawn from b.
func (f *fixture) trackAs(b byte, in store.TrackingInput) store.TrackingID {
	f.t.Helper()
	f.draw(bytes.NewReader(entropy(run{b, 24})))
	defer f.draw(f.rand)
	id := f.track(in)[0].TrackingID
	eq(f.t, []string{id.ID, id.Code}, []string{trk(b), tokenOf(b)})
	return id
}

func (f *fixture) row(id string) store.TrackingRow {
	f.t.Helper()
	r, e := f.s.GetTrackingID(ctx, id)
	return must(f.t, r, e)
}

func (f *fixture) edit(in store.TrackingEdit) (store.TrackingRow, bool) {
	f.t.Helper()
	r, b, e := f.s.EditTrackingID(ctx, in)
	return must(f.t, r, e), b
}

func (f *fixture) setPage(id, page string) {
	f.t.Helper()
	r, _ := f.edit(store.TrackingEdit{ID: id, Page: &page})
	eq(f.t, r.TrackingID.Page, page)
}

func (f *fixture) see(code string) store.Visited {
	f.t.Helper()
	v, e := f.s.Visit(ctx, code, store.VisitInput{})
	return must(f.t, v, e)
}

func (f *fixture) visitsOf(id string) []store.Visit {
	f.t.Helper()
	v, e := f.s.ListTrackingVisits(ctx, id, 0, 1000)
	return must(f.t, v, e)
}

func (f *fixture) deleteCampaign(id string) {
	f.t.Helper()
	_, b, e := f.s.DeleteCampaign(ctx, id)
	eq(f.t, must(f.t, b, e), true)
}

func (f *fixture) campaignTo(destination string) store.Campaign {
	f.t.Helper()
	c, e := f.s.CreateCampaign(ctx, store.Campaign{Name: "leads elsewhere", Channels: []string{"mail"}, Destination: destination, CreatedUserID: "owner"})
	return must(f.t, c, e)
}

func (f *fixture) rawTrackingVisit(id string, at time.Time) {
	f.t.Helper()
	writeRecords(f.t, f, "INSERT INTO visits(piece,tracking_id,at,user_agent,referrer,address)VALUES('',?,?,'raw agent','raw referrer','raw address')", id, at.UTC().Format(time.RFC3339))
}

func rowIDs(rows []store.TrackingRow) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r.TrackingID.ID)
	}
	return out
}

func walkTrackingOpened(f *fixture, n int) []store.TrackingOpened {
	f.t.Helper()
	out := []store.TrackingOpened{}
	after := ""
	for range 100 {
		next, page, e := f.s.MarkTrackingOpened(ctx, after, n)
		out = append(out, must(f.t, page, e)...)
		if next == "" {
			return out
		}
		after = next
	}
	f.t.Fatal("walk did not finish")
	return nil
}

// Each constant converts to a type of another kind only while it is untyped.
type word string

const (
	_ word    = store.TrackingIDPrefix
	_ float64 = store.MaxCodeBytes + store.MaxFieldBytes + store.MaxUnknownCodes + store.MaxCreate + store.MaxLookup
)

// R-YFWN-0KBK
func TestTrackingConstants(t *testing.T) {
	eq(t, store.TrackingIDPrefix, "trk_")
	eq(t, []int{store.MaxCodeBytes, store.MaxFieldBytes, store.MaxUnknownCodes, store.MaxCreate, store.MaxLookup}, []int{200, 1000, 10000, 100, 100})
	// The method calls hold the constants to their type.
	eq(t, []float64{store.RetellAfter.Minutes(), store.RecheckFailed.Minutes(), store.RecheckFailing.Minutes(), store.RecheckPassing.Hours()}, []float64{30, 5, 55, 23})
	for s, want := range map[string]bool{
		"trk_0123456789abcdef":      true,
		"trk_0000000000000000":      true,
		"trk_ffffffffffffffff":      true,
		"":                          false,
		"trk_":                      false,
		"0123456789abcdef":          false,
		"trk_0123456789abcde":       false,
		"trk_0123456789abcdef0":     false,
		"trk_0123456789abcdeg":      false,
		"trk_0123456789abcdeF":      false,
		"TRK_0123456789abcdef":      false,
		"trk-0123456789abcdef":      false,
		"piece_0123456789abcdef":    false,
		"trk_0123456789abcdef\n":    false,
		"\ttrk_0123456789abcdef":    false,
		"trk_0123456789abcd\u00e9":  false,
		"trk_trk_0123456789abcdef":  false,
		"trk_0123456789abcde\u0660": false,
	} {
		if store.ValidTrackingID(s) != want {
			t.Errorf("ValidTrackingID(%q) = %v", s, !want)
		}
	}
}

// Conversions compile only between structs with the same fields in the same order.
//
// R-YH4J-EC29
var (
	_ = struct {
		ID, Code, Candidate, Label, Page string
		Created                          time.Time
		CreatedUserID, CreatedUserEmail  string
	}(store.TrackingID{})
	_ = struct{ Candidate, Label, Page string }(store.TrackingInput{})
	_ = struct {
		ID                     string
		Candidate, Label, Page *string
	}(store.TrackingEdit{})
	_ = struct {
		URL     string
		Failing bool
		Reason  string
		Checked time.Time
	}(store.PageState{})
	_ = struct {
		TrackingID               store.TrackingID
		Campaign, Piece, Channel string
		CampaignDeleted          bool
		Page                     store.PageState
		Visits                   int
		First, Last              time.Time
		Calls, Cancelled         int
	}(store.TrackingRow{})
	_ = struct {
		Candidates []string
		Campaign   string
		Words      []string
	}(store.TrackingFilter{})
	_ = struct {
		ID, Candidate string
		First         time.Time
	}(store.TrackingOpened{})
	_ = struct {
		Call, TrackingID            string
		Start, Confirmed, Cancelled time.Time
	}(store.Call{})
	_ = struct {
		Code                         string
		Cut                          bool
		First, Last                  time.Time
		Count                        int
		UserAgent, Referrer, Address string
	}(store.UnknownCode{})
)

// R-YICF-S3SY
var _ interface {
	CreateTrackingIDs(ctx context.Context, in []store.TrackingInput, userID, userEmail string) ([]store.TrackingRow, error)
	GetTrackingID(ctx context.Context, id string) (store.TrackingRow, error)
	EditTrackingID(ctx context.Context, e store.TrackingEdit) (store.TrackingRow, bool, error)
	ListTrackingIDs(ctx context.Context, f store.TrackingFilter, created, id string, n int) ([]store.TrackingRow, error)
	ListTrackingVisits(ctx context.Context, id string, seq int64, n int) ([]store.Visit, error)
	ListCalls(ctx context.Context, id, confirmed, call string, n int) ([]store.Call, error)
	RecordCall(ctx context.Context, code string, c store.Call) (bool, error)
	LookupCodes(ctx context.Context, codes []string) ([]store.TrackingID, error)
	RecordUnknown(ctx context.Context, code string, in store.VisitInput) error
	ListUnknownCodes(ctx context.Context, last, code string, n int) ([]store.UnknownCode, error)
	MarkTrackingOpened(ctx context.Context, after string, n int) (string, []store.TrackingOpened, error)
	MemberTold(ctx context.Context, k store.MemberKey) error
	TrackingTold(ctx context.Context, id string) error
	PageChecked(ctx context.Context, url, reason string) error
	DuePages(ctx context.Context, n int) ([]string, error)
	Reconcile(ctx context.Context, n int) (bool, error)
} = (*store.Store)(nil)

// unanswered is every tracking method, each checked to answer zero values with its error.
func unanswered(f *fixture, id store.TrackingID, k store.MemberKey, page string, n int) []call {
	label := "changed"
	windows := []call{
		{"list", func(ctx context.Context) error {
			v, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{}, "", "", n)
			eq(f.t, v, []store.TrackingRow(nil))
			return e
		}},
		{"list of a missing campaign", func(ctx context.Context) error {
			v, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{Campaign: "missing"}, "", "", n)
			eq(f.t, v, []store.TrackingRow(nil))
			return e
		}},
		{"mark", func(ctx context.Context) error {
			last, v, e := f.s.MarkTrackingOpened(ctx, "", n)
			eq(f.t, last, "")
			eq(f.t, v, []store.TrackingOpened(nil))
			return e
		}},
		{"due", func(ctx context.Context) error {
			v, e := f.s.DuePages(ctx, n)
			eq(f.t, v, []string(nil))
			return e
		}},
		{"reconcile", func(ctx context.Context) error {
			v, e := f.s.Reconcile(ctx, n)
			eq(f.t, v, false)
			return e
		}},
		{"unknown codes", func(ctx context.Context) error {
			v, e := f.s.ListUnknownCodes(ctx, "", "", n)
			eq(f.t, v, []store.UnknownCode(nil))
			return e
		}},
	}
	for _, key := range []string{id.ID, "missing"} {
		windows = append(windows, call{"visits " + key, func(ctx context.Context) error {
			v, e := f.s.ListTrackingVisits(ctx, key, 0, n)
			eq(f.t, v, []store.Visit(nil))
			return e
		}}, call{"calls " + key, func(ctx context.Context) error {
			v, e := f.s.ListCalls(ctx, key, "", "", n)
			eq(f.t, v, []store.Call(nil))
			return e
		}})
	}
	if n < 1 {
		return windows
	}
	all := windows
	all = append(all,
		call{"member told", func(ctx context.Context) error { return f.s.MemberTold(ctx, k) }},
		call{"tracking told", func(ctx context.Context) error { return f.s.TrackingTold(ctx, id.ID) }},
		call{"page checked", func(ctx context.Context) error { return f.s.PageChecked(ctx, page, "") }},
	)
	for _, in := range [][]store.TrackingInput{nil, {{Label: "new"}}} {
		all = append(all, call{"create", func(ctx context.Context) error {
			v, e := f.s.CreateTrackingIDs(ctx, in, "owner", "")
			eq(f.t, v, []store.TrackingRow(nil))
			return e
		}})
	}
	for _, key := range []string{id.ID, "missing"} {
		all = append(all, call{"get " + key, func(ctx context.Context) error {
			v, e := f.s.GetTrackingID(ctx, key)
			eq(f.t, v, store.TrackingRow{})
			return e
		}}, call{"edit " + key, func(ctx context.Context) error {
			v, b, e := f.s.EditTrackingID(ctx, store.TrackingEdit{ID: key, Label: &label})
			eq(f.t, v, store.TrackingRow{})
			eq(f.t, b, false)
			return e
		}})
	}
	for _, c := range []store.Call{{}, {Call: "refused", Start: f.now, Confirmed: f.now}} {
		all = append(all, call{"record call", func(ctx context.Context) error {
			v, e := f.s.RecordCall(ctx, id.Code, c)
			eq(f.t, v, false)
			return e
		}})
	}
	for _, codes := range [][]string{{id.Code}, make([]string, store.MaxLookup+1)} {
		all = append(all, call{"lookup", func(ctx context.Context) error {
			v, e := f.s.LookupCodes(ctx, codes)
			eq(f.t, v, []store.TrackingID(nil))
			return e
		}})
	}
	for _, code := range []string{"", "refused"} {
		all = append(all, call{"record unknown", func(ctx context.Context) error {
			return f.s.RecordUnknown(ctx, code, store.VisitInput{})
		}})
	}
	return all
}

// R-YJKC-5VJN
func TestTrackingFailuresChangeNothing(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail")
	key := store.MemberKey{Campaign: c.ID, Candidate: m.Member.Candidate}
	// A visit the previous release left: its member unmarked, itself unreconciled.
	rawVisit(t, f, m.Pieces[0].Piece, stamp(f))
	const page, gone = "https://destination.invalid/kept", "https://destination.invalid/gone"
	id := f.track(store.TrackingInput{Candidate: candidate(1), Label: "kept", Page: gone})[0].TrackingID
	f.rawTrackingVisit(id.ID, stamp(f))
	for _, url := range []string{page, gone} {
		for range 2 {
			if e := f.s.PageChecked(ctx, url, "down"); e != nil {
				t.Fatal(e)
			}
		}
	}
	f.setPage(id.ID, page)
	if e := f.s.RecordUnknown(ctx, "held", store.VisitInput{}); e != nil {
		t.Fatal(e)
	}
	f.now = f.now.Add(store.RecheckFailing)

	type records struct {
		Rows    []store.TrackingRow
		Visits  [][]store.Visit
		Calls   [][]store.Call
		Unknown []store.UnknownCode
	}
	snapshot := func() records {
		t.Helper()
		out := records{Rows: f.trackingIDs()}
		for _, r := range out.Rows {
			out.Visits = append(out.Visits, f.visitsOf(r.TrackingID.ID))
			cs, e := f.s.ListCalls(ctx, r.TrackingID.ID, "", "", 100)
			out.Calls = append(out.Calls, must(t, cs, e))
		}
		u, e := f.s.ListUnknownCodes(ctx, "", "", 100)
		out.Unknown = must(t, u, e)
		return out
	}
	before := snapshot()
	refused := func(name string, e error) {
		t.Helper()
		if !errors.Is(e, store.ErrUnreachable) || errors.Is(e, store.ErrInvalid) || errors.Is(e, store.ErrNotFound) {
			t.Fatal(name, e)
		}
	}
	all := unanswered(f, id, key, page, 5)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	expired, stop := context.WithDeadline(ctx, time.Unix(0, 0))
	defer stop()
	for _, call := range all {
		for _, done := range []context.Context{cancelled, expired} {
			e := call.fn(done)
			refused(call.name, e)
			errIs(t, e, done.Err())
		}
	}
	f.d.SetFailing(true)
	for _, call := range all {
		refused(call.name, call.fn(ctx))
	}
	f.d.SetFailing(false)
	eq(t, snapshot(), before)
	for _, n := range []int{0, -1} {
		for _, call := range unanswered(f, id, key, page, n) {
			refused(call.name, call.fn(ctx))
		}
	}
	eq(t, snapshot(), before)
	if e := f.d.Close(); e != nil {
		t.Fatal(e)
	}
	for _, call := range all {
		refused(call.name, call.fn(ctx))
	}
	f.open()
	eq(t, snapshot(), before)

	// What no list shows is as it was too: the marks, the page nothing uses, the repair waiting.
	eq(t, walkTrackingOpened(f, 5), []store.TrackingOpened{{ID: id.ID, Candidate: id.Candidate, First: before.Rows[0].First}})
	eq(t, walkOpened(t, f.s, 5), []store.Opened{{Campaign: c.ID, Candidate: key.Candidate, First: before.Rows[0].First}})
	f.setPage(id.ID, gone)
	eq(t, f.row(id.ID).Page.Failing, true)
	b, e := f.s.Reconcile(ctx, 5)
	eq(t, must(t, b, e), true)
}

// together runs fn n times at once.
func together(n int, fn func(i int)) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			<-start
			fn(i)
		})
	}
	close(start)
	wg.Wait()
}

// R-YJKC-5VJN
func TestConcurrentTrackingCalls(t *testing.T) {
	f := newFixture(t)
	const n = 12
	made := make([]store.TrackingRow, n)
	together(n, func(i int) {
		rows, e := f.s.CreateTrackingIDs(ctx, []store.TrackingInput{{Label: "same"}}, "owner", "")
		if e != nil || len(rows) != 1 {
			t.Error(rows, e)
			return
		}
		made[i] = rows[0]
	})
	ids, codes := map[string]bool{}, map[string]bool{}
	for _, r := range made {
		ids[r.TrackingID.ID], codes[r.TrackingID.Code] = true, true
	}
	eq(t, []int{len(ids), len(codes), len(f.trackingIDs())}, []int{n, n, n})

	// One edit made by many changes the id once.
	label := "edited"
	changed := make([]bool, n)
	id := made[0].TrackingID
	together(n, func(i int) {
		r, b, e := f.s.EditTrackingID(ctx, store.TrackingEdit{ID: id.ID, Label: &label})
		if e != nil || r.TrackingID.Label != label {
			t.Error(r, e)
		}
		changed[i] = b
	})
	total := 0
	for _, b := range changed {
		if b {
			total++
		}
	}
	eq(t, total, 1)

	// Each repeat of a code counts, and a call told by many is held once.
	together(n, func(int) {
		if e := f.s.RecordUnknown(ctx, "missed", store.VisitInput{}); e != nil {
			t.Error(e)
		}
		b, e := f.s.RecordCall(ctx, id.Code, store.Call{Call: "booking", Start: f.now, Confirmed: f.now, Cancelled: f.now})
		if e != nil || !b {
			t.Error(b, e)
		}
	})
	u, e := f.s.ListUnknownCodes(ctx, "", "", 5)
	eq(t, must(t, u, e), []store.UnknownCode{{Code: "missed", First: stamp(f), Last: stamp(f), Count: n}})
	r := f.row(id.ID)
	eq(t, []int{r.Calls, r.Cancelled}, []int{1, 1})

	// A candidate is taken away before the first visit or not at all.
	for i := range 10 {
		id := f.track(store.TrackingInput{Candidate: candidate(1), Label: "raced"})[0].TrackingID
		none := ""
		var edited bool
		var refusal error
		var v store.Visited
		together(2, func(j int) {
			if j == i%2 {
				_, edited, refusal = f.s.EditTrackingID(ctx, store.TrackingEdit{ID: id.ID, Candidate: &none})
				return
			}
			var e error
			if v, e = f.s.Visit(ctx, id.Code, store.VisitInput{}); e != nil {
				t.Error(e)
			}
		})
		if edited {
			eq(t, refusal, nil)
			eq(t, []any{v.Candidate, v.Opened}, []any{"", false})
		} else {
			errIs(t, refusal, store.ErrInvalid)
			eq(t, []any{v.Candidate, v.Opened}, []any{candidate(1), true})
		}
		eq(t, f.row(id.ID).TrackingID.Candidate, v.Candidate)
	}
}

// R-YKS8-JNAC
func TestMembersPiecesHaveTrackingIDs(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 7, "mail", "email")
	want := map[string]store.TrackingID{}
	for _, p := range m.Pieces {
		eq(t, store.ValidTrackingID(p.Piece.TrackingID), true)
		want[p.Piece.TrackingID] = store.TrackingID{ID: p.Piece.TrackingID, Code: p.Piece.Token, Candidate: candidate(7), Created: stamp(f), CreatedUserID: "adder", CreatedUserEmail: "mgreenly+fake01@gmail.com"}
		eq(t, f.row(p.Piece.TrackingID).TrackingID, want[p.Piece.TrackingID])
	}
	eq(t, len(want), 2)
	if m.Pieces[0].Piece.Token == m.Pieces[1].Piece.Token {
		t.Fatal("one code for two pieces")
	}
	f.now = f.now.Add(time.Hour)
	// Neither a member with no piece nor one already there makes an id.
	_ = f.member(c, 8)
	_, b, e := f.s.AddMember(ctx, store.MemberInput{Campaign: c.ID, Candidate: candidate(7), Channels: []string{"mail"}, UserID: "owner"})
	eq(t, must(t, b, e), false)
	before := f.trackingIDs()
	eq(t, len(before), 2)
	// The second piece's tracking id can't be drawn.
	f.draw(bytes.NewReader(entropy(run{0xa1, 32}, run{0xa2, 31})))
	_, _, e = f.s.AddMember(ctx, store.MemberInput{Campaign: c.ID, Candidate: candidate(9), Channels: []string{"mail", "email"}, UserID: "owner"})
	errIs(t, e, store.ErrUnreachable)
	eq(t, f.trackingIDs(), before)
	f.draw(f.rand)
	_, _, e = f.s.AddMember(ctx, store.MemberInput{Campaign: c.ID, Candidate: candidate(9), Channels: []string{"sms"}, UserID: "owner"})
	errIs(t, e, store.ErrInvalid)
	eq(t, f.trackingIDs(), before)
}

// R-YM04-XF11
func TestTrackingMinting(t *testing.T) {
	f := newFixture(t)
	ad := store.TrackingInput{Label: "ad"}
	create := func(data []byte, in ...store.TrackingInput) ([]store.TrackingRow, int, error) {
		r := bytes.NewReader(data)
		f.draw(r)
		rows, e := f.s.CreateTrackingIDs(ctx, in, "owner", "")
		return rows, r.Len(), e
	}
	names := func(rows []store.TrackingRow) [][2]string {
		out := [][2]string{}
		for _, r := range rows {
			out = append(out, [2]string{r.TrackingID.Code, r.TrackingID.ID})
		}
		return out
	}
	rows, left, e := create(entropy(run{0x5a, 24}, run{0x01, 5}), ad)
	eq(t, names(must(t, rows, e)), [][2]string{{"ljnfuws2ljnfuws2ljnfuws2li", "trk_5a5a5a5a5a5a5a5a"}})
	eq(t, left, 5)

	// Eight codes, then eight ids, all held; what follows is never read.
	for _, tc := range []struct {
		data []byte
		left int
	}{
		{entropy(run{0x5a, 8 * 16}, run{0x01, 24}), 24},
		{entropy(run{0x02, 16}, run{0x5a, 8 * 8}, run{0x01, 24}), 24},
		{entropy(run{0x02, 15}), 0},
		{entropy(run{0x02, 16}, run{0x03, 7}), 0},
		{nil, 0},
	} {
		rows, left, e := create(tc.data, ad)
		errIs(t, e, store.ErrUnreachable)
		eq(t, rows, []store.TrackingRow(nil))
		eq(t, left, tc.left)
		eq(t, len(f.trackingIDs()), 1)
	}

	// The eighth attempt still counts, for the code and for the id.
	rows, left, e = create(entropy(run{0x5a, 7 * 16}, run{0x10, 16}, run{0x5a, 7 * 8}, run{0x11, 8}), ad)
	eq(t, names(must(t, rows, e)), [][2]string{{tokenOf(0x10), trk(0x11)}})
	eq(t, left, 0)

	// The digits are the bytes in the order read.
	rows, _, e = create([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}, ad)
	eq(t, names(must(t, rows, e)), [][2]string{{tokenFrom([]byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}), "trk_0123456789abcdef"}})

	// One minted earlier in the call is held too, and each part is drawn again alone.
	rows, left, e = create(entropy(run{0x20, 16}, run{0x21, 8}, run{0x20, 16}, run{0x22, 16}, run{0x21, 8}, run{0x23, 8}), ad, ad)
	eq(t, names(must(t, rows, e)), [][2]string{{tokenOf(0x20), trk(0x21)}, {tokenOf(0x22), trk(0x23)}})
	eq(t, left, 0)

	// A token only a piece has, as the previous release leaves one, is taken.
	f.draw(f.rand)
	c := f.campaign()
	m := f.member(c, 1, "mail")
	writeRecords(t, f, "UPDATE pieces SET token=? WHERE id=?", tokenOf(0x30), m.Pieces[0].Piece.ID)
	rows, left, e = create(entropy(run{0x30, 16}, run{0x31, 16}, run{0x32, 8}), ad)
	eq(t, names(must(t, rows, e)), [][2]string{{tokenOf(0x31), trk(0x32)}})
	eq(t, left, 0)
}

// R-YN81-B6RQ
func TestCreateTrackingIDs(t *testing.T) {
	f := newFixture(t)
	in := []store.TrackingInput{
		{Candidate: candidate(3), Label: "Letter", Page: "https://destination.invalid/letter"},
		{Label: " Spring ad \n"},
		{Candidate: candidate(2)},
		{Candidate: candidate(2)},
		{Label: "Autumn", Page: "https://destination.invalid/autumn"},
	}
	rows := f.track(in...)
	eq(t, len(rows), len(in))
	seen := map[string]bool{}
	for i, r := range rows {
		id := r.TrackingID
		eq(t, []bool{store.ValidTrackingID(id.ID), store.ValidToken(id.Code)}, []bool{true, true})
		seen[id.ID], seen[id.Code] = true, true
		want := store.TrackingRow{TrackingID: store.TrackingID{ID: id.ID, Code: id.Code, Candidate: in[i].Candidate, Label: in[i].Label, Page: in[i].Page, Created: stamp(f), CreatedUserID: "owner", CreatedUserEmail: "mgreenly+fake00@gmail.com"}, Page: store.PageState{URL: in[i].Page}}
		eq(t, r, want)
	}
	eq(t, len(seen), 2*len(in))
	f.reopen()
	for _, r := range rows {
		eq(t, f.row(r.TrackingID.ID), r)
	}

	full := make([]store.TrackingInput, store.MaxCreate)
	for i := range full {
		full[i].Label = fmt.Sprint("ad ", i)
	}
	f.draw(&counting{})
	f.now = f.now.Add(time.Minute)
	for i, r := range f.track(full...) {
		eq(t, r.TrackingID.Label, full[i].Label)
		eq(t, r.TrackingID.Created, stamp(f))
	}
	before := f.trackingIDs()
	eq(t, len(before), len(in)+store.MaxCreate)

	good := store.TrackingInput{Label: "good"}
	for name, bad := range map[string][]store.TrackingInput{
		"none":                       nil,
		"no element":                 {},
		"too many":                   append(append([]store.TrackingInput{}, full...), good),
		"neither":                    {good, {Page: "https://destination.invalid/x"}},
		"blank label":                {good, {Label: " \t\n"}},
		"blank label of a candidate": {good, {Candidate: candidate(1), Label: " "}},
		"candidate":                  {good, {Candidate: "cand_1", Label: "labelled"}},
		"candidate alone":            {good, {Candidate: "CAND_0000000000000001"}},
	} {
		t.Run(name, func(t *testing.T) {
			rows, e := f.s.CreateTrackingIDs(ctx, bad, "owner", "")
			errIs(t, e, store.ErrInvalid)
			eq(t, rows, []store.TrackingRow(nil))
			rows, e = f.s.CreateTrackingIDs(ctx, bad, "", "")
			errIs(t, e, store.ErrUnreachable)
			eq(t, errors.Is(e, store.ErrInvalid), false)
			eq(t, rows, []store.TrackingRow(nil))
		})
	}
	_, e := f.s.CreateTrackingIDs(ctx, []store.TrackingInput{good}, "", "mgreenly+fake00@gmail.com")
	errIs(t, e, store.ErrUnreachable)
	// The third element's id can't be drawn, so the first two aren't kept either.
	f.draw(bytes.NewReader(entropy(run{0xc1, 24}, run{0xc2, 24}, run{0xc3, 20})))
	_, e = f.s.CreateTrackingIDs(ctx, []store.TrackingInput{good, good, good}, "owner", "")
	errIs(t, e, store.ErrUnreachable)
	eq(t, f.trackingIDs(), before)
}

// R-YN81-B6RQ R-YUJF-LT7W R-ZAE4-KTUX
func TestTrackingWritesUseOneStamp(t *testing.T) {
	f := newFixture(t)
	base, reads := stamp(f), 0
	f.s = store.New(f.d, store.Config{Now: func() time.Time { reads++; return base.Add(time.Duration(reads) * time.Minute) }, Rand: f.rand})
	rows := f.track(store.TrackingInput{Candidate: candidate(1)}, store.TrackingInput{Candidate: candidate(2)})
	eq(t, []time.Time{rows[0].TrackingID.Created, rows[1].TrackingID.Created}, []time.Time{base.Add(time.Minute), base.Add(time.Minute)})
	eq(t, f.see(rows[0].TrackingID.Code).First, base.Add(2*time.Minute))
	f.rawTrackingVisit(rows[1].TrackingID.ID, base)
	eq(t, len(walkTrackingOpened(f, 5)), 1)
	eq(t, reads, 3)
}

// R-84YU-G7AU
func TestTrackingRow(t *testing.T) {
	f := newFixture(t)
	const own, shared = "https://destination.invalid/own", "https://destination.invalid/shared"
	c := f.campaignTo(shared)
	m := f.member(c, 1, "mail")
	p := m.Pieces[0].Piece
	for i, url := range []string{own, own, shared} {
		if e := f.s.PageChecked(ctx, url, fmt.Sprint("reason ", i)); e != nil {
			t.Fatal(e)
		}
	}
	checked := stamp(f)
	ownState := store.PageState{URL: own, Failing: true, Reason: "reason 1", Checked: checked}
	sharedState := store.PageState{URL: shared, Checked: checked}

	// Every method that answers a row answers it whole, as it stands.
	created := f.track(store.TrackingInput{Candidate: candidate(2), Page: own})[0]
	eq(t, created, store.TrackingRow{TrackingID: created.TrackingID, Page: ownState})
	want := store.TrackingRow{TrackingID: f.row(p.TrackingID).TrackingID, Campaign: c.ID, Piece: p.ID, Channel: "mail", Page: sharedState}
	eq(t, f.row(p.TrackingID), want)

	latest := stamp(f).Add(time.Hour)
	for _, at := range []time.Duration{0, time.Hour, -2 * time.Hour, -time.Hour} {
		f.now = checked.Add(at)
		_ = f.see(p.Token)
	}
	_ = f.see(created.TrackingID.Code)
	want.Visits, want.First, want.Last = 4, checked.Add(-2*time.Hour), latest
	for i, cancelled := range []time.Time{{}, f.now, {}, f.now, f.now} {
		b, e := f.s.RecordCall(ctx, p.Token, store.Call{Call: fmt.Sprint("booking ", i), Start: f.now, Confirmed: f.now, Cancelled: cancelled})
		eq(t, must(t, b, e), true)
	}
	want.Calls, want.Cancelled = 5, 3
	eq(t, f.row(p.TrackingID), want)
	listed := f.trackingIDs()
	eq(t, len(listed), 2)
	for _, r := range listed {
		eq(t, r, f.row(r.TrackingID.ID))
	}
	label := "labelled"
	want.TrackingID.Label = label
	for _, changed := range []bool{true, false} {
		r, b := f.edit(store.TrackingEdit{ID: p.TrackingID, Label: &label})
		eq(t, b, changed)
		eq(t, r, want)
	}

	// The page in use: its own first, else the live campaign's, else none.
	f.setPage(p.TrackingID, own)
	eq(t, f.row(p.TrackingID).Page, ownState)
	f.setPage(p.TrackingID, "")
	moved := "https://destination.invalid/moved"
	_, _, e := f.s.EditCampaign(ctx, store.CampaignEdit{ID: c.ID, Destination: &moved})
	if e != nil {
		t.Fatal(e)
	}
	want.Page = store.PageState{URL: moved}
	eq(t, f.row(p.TrackingID), want)
	f.deleteCampaign(c.ID)
	want.CampaignDeleted, want.Page = true, store.PageState{}
	eq(t, f.row(p.TrackingID), want)
	f.setPage(p.TrackingID, own)
	want.TrackingID.Page, want.Page = own, ownState
	eq(t, f.row(p.TrackingID), want)
}

// R-YQVQ-GHZT
func TestTrackingIDOutlivesItsCampaign(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	m := f.member(c, 1, "mail", "email")
	bare, paged := m.Pieces[0].Piece, m.Pieces[1].Piece
	const own = "https://destination.invalid/own"
	f.setPage(paged.TrackingID, own)
	_ = f.see(bare.Token)
	want, wantPaged := f.row(bare.TrackingID), f.row(paged.TrackingID)
	eq(t, []any{want.TrackingID.ID, want.Visits, want.Page.URL}, []any{bare.TrackingID, 1, c.Destination})
	f.reopen()
	eq(t, f.row(bare.TrackingID), want)

	_, _, e := f.s.DropPiece(ctx, store.PieceAction{Piece: bare.ID, UserID: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	_, _, e = f.s.RejectMember(ctx, store.Rejection{Campaign: c.ID, Candidate: candidate(1), Why: "why", UserID: "owner"})
	if e != nil {
		t.Fatal(e)
	}
	eq(t, f.row(bare.TrackingID), want)
	f.deleteCampaign(c.ID)
	want.CampaignDeleted, want.Page = true, store.PageState{}
	wantPaged.CampaignDeleted = true
	eq(t, wantPaged.Page.URL, own)
	for range 2 {
		eq(t, f.row(bare.TrackingID), want)
		eq(t, f.row(paged.TrackingID), wantPaged)
		f.reopen()
	}
	for _, id := range []string{"", "bad", "trk_00000000000000ff", bare.ID, bare.Token, strings.ToUpper(bare.TrackingID)} {
		r, e := f.s.GetTrackingID(ctx, id)
		errIs(t, e, store.ErrNotFound)
		eq(t, r, store.TrackingRow{})
	}
}

// R-YS3M-U9QI
func TestEditTrackingID(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	piece := f.member(c, 1, "mail").Pieces[0].Piece
	rows := f.track(store.TrackingInput{Candidate: candidate(1), Label: "free"}, store.TrackingInput{Candidate: candidate(1), Label: "visited"}, store.TrackingInput{Label: "called"}, store.TrackingInput{Label: "other"})
	free, visited, called := rows[0].TrackingID, rows[1].TrackingID, rows[2].TrackingID
	_ = f.see(visited.Code)
	b, e := f.s.RecordCall(ctx, called.Code, store.Call{Call: "booking", Start: f.now, Confirmed: f.now, Cancelled: f.now})
	eq(t, must(t, b, e), true)
	f.now = f.now.Add(time.Hour)

	str := func(s string) *string { return &s }
	refuse := func(in store.TrackingEdit, want error) {
		t.Helper()
		before := f.trackingIDs()
		r, b, e := f.s.EditTrackingID(ctx, in)
		errIs(t, e, want)
		eq(t, r, store.TrackingRow{})
		eq(t, b, false)
		eq(t, f.trackingIDs(), before)
	}
	change := func(in store.TrackingEdit, want store.TrackingRow) {
		t.Helper()
		others := []store.TrackingRow{}
		for _, r := range f.trackingIDs() {
			if r.TrackingID.ID != in.ID {
				others = append(others, r)
			}
		}
		// Repeated, it changes nothing.
		for _, changed := range []bool{true, false} {
			r, b := f.edit(in)
			eq(t, r, want)
			eq(t, b, changed)
			f.reopen()
			eq(t, f.row(in.ID), want)
		}
		after := []store.TrackingRow{}
		for _, r := range f.trackingIDs() {
			if r.TrackingID.ID != in.ID {
				after = append(after, r)
			}
		}
		eq(t, after, others)
	}

	r, changed := f.edit(store.TrackingEdit{ID: free.ID})
	eq(t, r, rows[0])
	eq(t, changed, false)
	want := rows[0]
	want.TrackingID.Candidate = candidate(2)
	change(store.TrackingEdit{ID: free.ID, Candidate: str(candidate(2))}, want)
	want.TrackingID.Candidate = ""
	change(store.TrackingEdit{ID: free.ID, Candidate: str("")}, want)
	refuse(store.TrackingEdit{ID: free.ID, Label: str("")}, store.ErrInvalid)
	want.TrackingID.Candidate, want.TrackingID.Label = candidate(3), ""
	want.TrackingID.Page, want.Page.URL = "https://destination.invalid/new", "https://destination.invalid/new"
	change(store.TrackingEdit{ID: free.ID, Candidate: str(candidate(3)), Label: str(""), Page: str("https://destination.invalid/new")}, want)
	refuse(store.TrackingEdit{ID: free.ID, Candidate: str("")}, store.ErrInvalid)
	refuse(store.TrackingEdit{ID: free.ID, Candidate: str("cand_3")}, store.ErrInvalid)
	refuse(store.TrackingEdit{ID: free.ID, Label: str(" \t")}, store.ErrInvalid)
	// One refused part refuses the rest with it.
	refuse(store.TrackingEdit{ID: free.ID, Label: str("fine"), Page: str(""), Candidate: str("cand_3")}, store.ErrInvalid)
	refuse(store.TrackingEdit{ID: "trk_00000000000000ff", Label: str("fine")}, store.ErrNotFound)
	refuse(store.TrackingEdit{ID: free.Code, Label: str("fine")}, store.ErrNotFound)

	// A piece, a visit or a call holds the candidate, and nothing else.
	for _, held := range []string{piece.TrackingID, visited.ID, called.ID} {
		now := f.row(held)
		for _, other := range []string{"", candidate(9)} {
			if other != now.TrackingID.Candidate {
				refuse(store.TrackingEdit{ID: held, Candidate: str(other), Label: str("not kept")}, store.ErrInvalid)
			}
		}
		now.TrackingID.Label = "renamed " + held
		now.TrackingID.Page, now.Page = "https://destination.invalid/later", store.PageState{URL: "https://destination.invalid/later"}
		change(store.TrackingEdit{ID: held, Candidate: str(now.TrackingID.Candidate), Label: str(now.TrackingID.Label), Page: str(now.TrackingID.Page)}, now)
	}

	// No other method changes an id's code, time or creator.
	m, e := f.s.GetMember(ctx, c.ID, candidate(1))
	before := f.row(piece.TrackingID).TrackingID
	before.Label = ""
	all := append(calls(f, c, must(t, m, e)), trackingCalls(f, c, m)...)
	for _, call := range append(all, markOpenedCall(f), memberTold(f, m)) {
		if e := call.fn(ctx); e != nil && call.name != "deliver" {
			t.Fatal(call.name, e)
		}
	}
	if _, e := f.s.Reconcile(ctx, 100); e != nil {
		t.Fatal(e)
	}
	after := f.row(piece.TrackingID).TrackingID
	after.Label = ""
	eq(t, after, before)
}

// R-YTBJ-81H7
func TestListTrackingIDs(t *testing.T) {
	f := newFixture(t)
	rows, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{}, "", "", 5)
	eq(t, must(t, rows, e), []store.TrackingRow{})
	k, empty := f.campaign(), f.campaign()
	base := f.now
	// Recorded in no order of theirs: the clock steps back and the digits are mixed.
	a := f.trackAs(0xa1, store.TrackingInput{Candidate: candidate(1), Label: "Spring ad, Gazette"}).ID
	b := f.trackAs(0xc1, store.TrackingInput{Label: "Gazette, May"}).ID
	c := f.trackAs(0xb1, store.TrackingInput{Candidate: candidate(2), Label: "100% off_"}).ID
	f.now = base.Add(-time.Hour)
	d := f.trackAs(0xd1, store.TrackingInput{Candidate: candidate(1), Label: "SPRING gazette \u00c9t\u00e9"}).ID
	f.now = base.Add(time.Minute)
	m1 := f.member(k, 1, "mail", "email")
	mail, email := m1.Pieces[0].Piece.TrackingID, m1.Pieces[1].Piece.TrackingID
	f.now = base.Add(2 * time.Minute)
	m2 := f.member(k, 2, "mail").Pieces[0].Piece.TrackingID
	label := "Gazette letter"
	_, _ = f.edit(store.TrackingEdit{ID: mail, Label: &label})
	f.now = base.Add(3 * time.Minute)
	z := f.trackAs(0x01, store.TrackingInput{Label: "quoted \"<x>\" & 'y' \\ \u212a"}).ID
	all := []string{z, m2, email, mail, b, c, a, d}

	const missing = "cand_00000000000000ff"
	filters := []struct {
		name string
		f    store.TrackingFilter
		want []string
	}{
		{"all", store.TrackingFilter{}, all},
		{"empty parts", store.TrackingFilter{Candidates: []string{}, Words: []string{}}, all},
		{"words", store.TrackingFilter{Words: []string{"gazette", "spring"}}, []string{a, d}},
		{"word", store.TrackingFilter{Words: []string{"GAZETTE"}}, []string{mail, b, a, d}},
		{"part of a word", store.TrackingFilter{Words: []string{"tte, "}}, []string{b}},
		{"percent", store.TrackingFilter{Words: []string{"%"}}, []string{c}},
		{"underscore", store.TrackingFilter{Words: []string{"_"}}, []string{c}},
		{"star", store.TrackingFilter{Words: []string{"*"}}, []string{}},
		{"accented", store.TrackingFilter{Words: []string{"\u00c9T\u00e9"}}, []string{d}},
		{"accented in the other case", store.TrackingFilter{Words: []string{"\u00e9t\u00e9"}}, []string{}},
		{"kelvin sign", store.TrackingFilter{Words: []string{"k"}}, []string{}},
		{"quoted", store.TrackingFilter{Words: []string{"\"<X>\" & 'Y' \\"}}, []string{z}},
		{"candidate", store.TrackingFilter{Candidates: []string{candidate(1)}}, []string{email, mail, a, d}},
		{"candidates", store.TrackingFilter{Candidates: []string{candidate(2), missing, candidate(1), candidate(2)}}, []string{m2, email, mail, c, a, d}},
		{"no candidate", store.TrackingFilter{Candidates: []string{""}}, []string{z, b}},
		{"missing candidate", store.TrackingFilter{Candidates: []string{missing}}, []string{}},
		{"candidates and words", store.TrackingFilter{Candidates: []string{candidate(2), candidate(1)}, Words: []string{"gazette"}}, []string{mail, a, d}},
		{"campaign", store.TrackingFilter{Campaign: k.ID}, []string{m2, email, mail}},
		{"campaign and words", store.TrackingFilter{Campaign: k.ID, Words: []string{"letter"}}, []string{mail}},
		{"campaign and candidates", store.TrackingFilter{Campaign: k.ID, Candidates: []string{candidate(1), missing}}, []string{email, mail}},
		{"everything", store.TrackingFilter{Campaign: k.ID, Candidates: []string{candidate(1)}, Words: []string{"GAZ", "ter"}}, []string{mail}},
		{"empty campaign", store.TrackingFilter{Campaign: empty.ID}, []string{}},
		{"empty campaign and candidates", store.TrackingFilter{Campaign: empty.ID, Candidates: []string{candidate(1)}}, []string{}},
	}
	check := func() {
		t.Helper()
		for _, tc := range filters {
			for _, n := range []int{1, 2, 3, 100} {
				got := []string{}
				created, id := "ignored", ""
				for range len(all) + 2 {
					rows, e := f.s.ListTrackingIDs(ctx, tc.f, created, id, n)
					if must(t, rows, e) == nil {
						t.Fatal(tc.name, "nil window")
					}
					for _, r := range rows {
						eq(t, r, f.row(r.TrackingID.ID))
					}
					got = append(got, rowIDs(rows)...)
					if len(rows) < n {
						break
					}
					last := rows[len(rows)-1].TrackingID
					created, id = last.Created.Format(time.RFC3339), last.ID
				}
				if fmt.Sprint(got) != fmt.Sprint(tc.want) {
					t.Fatalf("%s by %d: got %v; want %v", tc.name, n, got, tc.want)
				}
			}
		}
	}
	check()
	// A position no id stands at cuts the order in the same place.
	at := base.UTC().Format(time.RFC3339)
	for _, cs := range [][]string{nil, {candidate(1), candidate(2)}} {
		rows, e = f.s.ListTrackingIDs(ctx, store.TrackingFilter{Candidates: cs}, at, trk(0xb8), 10)
		eq(t, rowIDs(must(t, rows, e)), []string{c, a, d})
	}
	f.deleteCampaign(k.ID)
	check()
	for _, id := range []string{"missing", "camp_00000000000000ff"} {
		for _, cs := range [][]string{nil, {candidate(1)}} {
			rows, e := f.s.ListTrackingIDs(ctx, store.TrackingFilter{Campaign: id, Candidates: cs}, "", "", 5)
			errIs(t, e, store.ErrNotFound)
			eq(t, rows, []store.TrackingRow(nil))
		}
	}
}

// R-YUJF-LT7W R-YWZ8-DCPA
func TestVisitOfAPiecesID(t *testing.T) {
	in := store.VisitInput{UserAgent: "agent \xff " + strings.Repeat("a", 3*store.MaxFieldBytes), Referrer: " https://referrer.invalid/?q=\u00e9 ", Address: "198.51.100.3", Page: " /schedule/?q=\u00e9#top "}
	for _, state := range []string{store.StatePlanned, store.StateDropped, store.StateDelivered, "rejected", "deleted", "deleted with a page"} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			c := f.campaign()
			p := f.member(c, 1, "mail").Pieces[0].Piece
			page := store.PageState{URL: c.Destination}
			var e error
			switch state {
			case store.StateDropped:
				_, _, e = f.s.DropPiece(ctx, store.PieceAction{Piece: p.ID, UserID: "owner"})
			case store.StateDelivered:
				_, _, e = f.s.DeliverPiece(ctx, store.PieceAction{Piece: p.ID, UserID: "owner"})
			case "rejected":
				_, _, e = f.s.RejectMember(ctx, store.Rejection{Campaign: c.ID, Candidate: candidate(1), Why: "why", UserID: "owner"})
			case "deleted":
				f.deleteCampaign(c.ID)
				page = store.PageState{}
			case "deleted with a page":
				f.deleteCampaign(c.ID)
				page = store.PageState{URL: "https://destination.invalid/own", Failing: true, Reason: "down", Checked: stamp(f)}
				f.setPage(p.TrackingID, page.URL)
				e = errors.Join(f.s.PageChecked(ctx, page.URL, "slow"), f.s.PageChecked(ctx, page.URL, "down"))
			}
			if e != nil {
				t.Fatal(e)
			}
			first := stamp(f)
			want := []store.Visit{}
			for i := range 2 {
				v, e := f.s.Visit(ctx, p.Token, in)
				eq(t, must(t, v, e), store.Visited{TrackingID: p.TrackingID, Campaign: c.ID, Candidate: candidate(1), Piece: p.ID, Page: page, Opened: i == 0, First: firstWhen(i == 0, first)})
				want = append([]store.Visit{{Seq: int64(i + 1), Piece: p.ID, TrackingID: p.TrackingID, At: stamp(f), UserAgent: in.UserAgent, Referrer: in.Referrer, Address: in.Address, Page: in.Page}}, want...)
				f.now = f.now.Add(time.Minute)
			}
			got := f.visitsOf(p.TrackingID)
			if len(got) != 2 || got[0].Seq <= got[1].Seq {
				t.Fatal(got)
			}
			want[0].Seq, want[1].Seq = got[0].Seq, got[1].Seq
			eq(t, got, want)
		})
	}
}

// R-YUJF-LT7W R-7LGG-BVFQ R-YWZ8-DCPA
func TestVisitOfAnIDAlone(t *testing.T) {
	f := newFixture(t)
	const page = "https://destination.invalid/own"
	rows := f.track(store.TrackingInput{Candidate: candidate(1), Page: page}, store.TrackingInput{Label: "ad"}, store.TrackingInput{Candidate: candidate(1), Label: "unvisited"})
	named, ad, other := rows[0].TrackingID, rows[1].TrackingID, rows[2].TrackingID
	visited := func(id store.TrackingID, opened bool, first time.Time) store.Visited {
		return store.Visited{TrackingID: id.ID, Candidate: id.Candidate, Page: store.PageState{URL: id.Page}, Opened: opened, First: firstWhen(opened, first)}
	}
	first := stamp(f)
	eq(t, f.see(named.Code), visited(named, true, first))
	eq(t, f.see(ad.Code), visited(ad, false, first))
	f.now = f.now.Add(time.Hour)
	eq(t, f.see(named.Code), visited(named, false, first))
	f.reopen()
	// The clock steps back, which makes a later visit the earliest.
	f.now = f.now.Add(-3 * time.Hour)
	earlier := stamp(f)
	eq(t, f.see(named.Code), visited(named, false, earlier))
	f.now = f.now.Add(10 * time.Hour)
	eq(t, f.see(named.Code), visited(named, false, earlier))
	eq(t, f.see(ad.Code), visited(ad, false, first))

	// Only the first visit's stamp stands in the mark, and an ad has none.
	writeRecords(t, f, "UPDATE tracking_ids SET opened_emitted='' WHERE opened_emitted<>?", first.Format(time.RFC3339))
	eq(t, f.see(named.Code).Opened, false)
	writeRecords(t, f, "UPDATE tracking_ids SET opened_emitted='held' WHERE id=? AND opened_emitted=''", ad.ID)
	label := candidate(4)
	writeRecords(t, f, "UPDATE tracking_ids SET candidate=? WHERE id=? AND opened_emitted='held'", label, ad.ID)
	eq(t, f.see(ad.Code), visited(store.TrackingID{ID: ad.ID, Candidate: label}, false, first))
	writeRecords(t, f, "UPDATE tracking_ids SET opened_emitted='' WHERE opened_emitted=?", first.Format(time.RFC3339))
	eq(t, f.see(named.Code), visited(named, true, earlier))

	// A visit made before any was marked is still the earliest.
	f.rawTrackingVisit(other.ID, earlier.Add(-time.Hour))
	eq(t, f.see(other.Code), visited(other, true, earlier.Add(-time.Hour)))

	seq := int64(0)
	count := 0
	for _, r := range f.trackingIDs() {
		vs := f.visitsOf(r.TrackingID.ID)
		count += len(vs)
		for _, v := range vs {
			seq = max(seq, v.Seq)
		}
	}
	for _, code := range []string{"", "unknown", strings.ToUpper(named.Code), named.Code + " ", named.Code[:25], named.ID, tokenOf(0xee)} {
		v, e := f.s.Visit(ctx, code, store.VisitInput{})
		errIs(t, e, store.ErrNotFound)
		eq(t, v, store.Visited{})
	}
	after := 0
	for _, r := range f.trackingIDs() {
		after += len(f.visitsOf(r.TrackingID.ID))
	}
	eq(t, after, count)
	// The order of recording holds over every id.
	for _, code := range []string{ad.Code, named.Code, other.Code} {
		id := f.see(code).TrackingID
		v := f.visitsOf(id)[0]
		if v.Seq <= seq {
			t.Fatalf("sequence %d after %d", v.Seq, seq)
		}
		seq = v.Seq
		eq(t, v.Piece, "")
	}
}

// R-7LGG-BVFQ R-ZAE4-KTUX R-YJKC-5VJN
func TestConcurrentVisitsOpenOnce(t *testing.T) {
	for _, tc := range []struct {
		name           string
		in             store.TrackingInput
		before, sweeps bool
		opens          int
	}{
		{"visits", store.TrackingInput{Candidate: candidate(1)}, false, false, 1},
		{"visits and sweeps", store.TrackingInput{Candidate: candidate(1)}, true, true, 1},
		{"no candidate", store.TrackingInput{Label: "ad"}, true, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			id := f.track(tc.in)[0].TrackingID
			visits := 0
			first := stamp(f)
			if tc.before {
				first = first.Add(-time.Hour)
				f.rawTrackingVisit(id.ID, first)
				visits++
			}
			const n = 16
			opened := make([]int, n)
			together(n, func(i int) {
				if tc.sweeps && i%4 == 0 {
					_, page, e := f.s.MarkTrackingOpened(ctx, "", 5)
					if e != nil {
						t.Error(e)
					}
					opened[i] = len(page)
					return
				}
				v, e := f.s.Visit(ctx, id.Code, store.VisitInput{})
				if e != nil || !v.First.Equal(firstWhen(v.Opened, first)) {
					t.Error(v, e)
				}
				if v.Opened {
					opened[i] = 1
				}
			})
			total := 0
			for i, o := range opened {
				total += o
				if !tc.sweeps || i%4 != 0 {
					visits++
				}
			}
			eq(t, total, tc.opens)
			eq(t, f.row(id.ID).Visits, visits)
		})
	}
}

// R-YWZ8-DCPA
func TestListTrackingVisits(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	p := f.member(c, 1, "mail").Pieces[0].Piece
	rows := f.track(store.TrackingInput{Label: "ad"}, store.TrackingInput{Label: "quiet"})
	ad, quiet := rows[0].TrackingID, rows[1].TrackingID
	for range 3 {
		_ = f.see(p.Token)
		_ = f.see(ad.Code)
		f.now = f.now.Add(-time.Minute)
	}
	f.rawTrackingVisit(ad.ID, stamp(f).Add(time.Hour))
	// The previous release's visit is the id's once Reconcile has given it over.
	rawVisit(t, f, p, stamp(f))
	eq(t, len(f.visitsOf(p.TrackingID)), 3)
	b, e := f.s.Reconcile(ctx, 10)
	eq(t, must(t, b, e), true)

	for _, tc := range []struct{ id, piece, agent string }{{ad.ID, "", "raw agent"}, {p.TrackingID, p.ID, "old agent"}} {
		whole := f.visitsOf(tc.id)
		eq(t, len(whole), 4)
		eq(t, whole[0].UserAgent, tc.agent)
		for i, v := range whole {
			eq(t, []string{v.TrackingID, v.Piece}, []string{tc.id, tc.piece})
			if i > 0 && v.Seq >= whole[i-1].Seq {
				t.Fatal("order", whole)
			}
		}
		for _, n := range []int{1, 2, 4, 5} {
			got := []store.Visit{}
			seq := int64(-1)
			for range 6 {
				vs, e := f.s.ListTrackingVisits(ctx, tc.id, seq, n)
				if must(t, vs, e) == nil {
					t.Fatal("nil window")
				}
				if len(vs) == 0 {
					break
				}
				eq(t, len(vs) <= n, true)
				got = append(got, vs...)
				seq = vs[len(vs)-1].Seq
			}
			eq(t, got, whole)
		}
	}
	eq(t, f.visitsOf(quiet.ID), []store.Visit{})
	for _, id := range []string{"", "trk_00000000000000ff", p.ID, ad.Code} {
		vs, e := f.s.ListTrackingVisits(ctx, id, 0, 5)
		errIs(t, e, store.ErrNotFound)
		eq(t, vs, []store.Visit(nil))
	}
	f.deleteCampaign(c.ID)
	eq(t, len(f.visitsOf(p.TrackingID)), 4)
}

// R-Z0MX-INXD
func TestLookupCodes(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	p := f.member(c, 1, "mail").Pieces[0].Piece
	rows := f.track(store.TrackingInput{Candidate: candidate(2), Label: "one", Page: "https://destination.invalid/one"}, store.TrackingInput{Label: "two"})
	one, two, mine := rows[0].TrackingID, rows[1].TrackingID, f.row(p.TrackingID).TrackingID
	f.deleteCampaign(c.ID)
	for _, tc := range []struct {
		codes []string
		want  []store.TrackingID
	}{
		{nil, []store.TrackingID{}},
		{[]string{"unknown", ""}, []store.TrackingID{}},
		{[]string{two.Code, "unknown", mine.Code, two.Code, one.Code, mine.Code}, []store.TrackingID{two, mine, one}},
		{[]string{one.Code, strings.ToUpper(two.Code), two.ID, two.Code[:25]}, []store.TrackingID{one}},
	} {
		got, e := f.s.LookupCodes(ctx, tc.codes)
		must(t, got, e)
		eq(t, append([]store.TrackingID{}, got...), tc.want)
	}
	codes := make([]string, store.MaxLookup, store.MaxLookup+1)
	for i := range codes {
		codes[i] = fmt.Sprint("unknown ", i)
	}
	codes[store.MaxLookup-1] = one.Code
	got, e := f.s.LookupCodes(ctx, codes)
	eq(t, must(t, got, e), []store.TrackingID{one})
	// Elements are counted, not different codes.
	repeated := make([]string, store.MaxLookup+1)
	for i := range repeated {
		repeated[i] = one.Code
	}
	for _, many := range [][]string{append(codes, "one more"), repeated} {
		got, e = f.s.LookupCodes(ctx, many)
		errIs(t, e, store.ErrInvalid)
		eq(t, got, []store.TrackingID(nil))
	}
}

// R-Z7YB-TADJ
func TestToldKeepsItsFirstStamp(t *testing.T) {
	f := newFixture(t)
	c, d := f.campaign(), f.campaign()
	member := store.MemberKey{Campaign: c.ID, Candidate: candidate(1)}
	neighbours := []store.MemberKey{{Campaign: c.ID, Candidate: candidate(2)}, {Campaign: d.ID, Candidate: candidate(1)}}
	for _, m := range []store.MemberRow{f.member(c, 1, "mail"), f.member(c, 2, "mail"), f.member(d, 1, "mail")} {
		rawVisit(t, f, m.Pieces[0].Piece, stamp(f))
	}
	rows := f.track(store.TrackingInput{Candidate: candidate(1)}, store.TrackingInput{Candidate: candidate(1)})
	for _, r := range rows {
		f.rawTrackingVisit(r.TrackingID.ID, stamp(f))
	}
	tell := func() {
		t.Helper()
		if e := errors.Join(f.s.MemberTold(ctx, member), f.s.TrackingTold(ctx, rows[0].TrackingID.ID),
			f.s.MemberTold(ctx, store.MemberKey{Campaign: c.ID, Candidate: candidate(9)}), f.s.MemberTold(ctx, store.MemberKey{}),
			f.s.TrackingTold(ctx, "trk_00000000000000ff"), f.s.TrackingTold(ctx, "")); e != nil {
			t.Fatal(e)
		}
	}
	untold := func(told bool) {
		t.Helper()
		f.now = f.now.Add(store.RetellAfter)
		keys := map[store.MemberKey]bool{}
		for _, o := range walkOpened(t, f.s, 10) {
			keys[store.MemberKey{Campaign: o.Campaign, Candidate: o.Candidate}] = true
		}
		want := map[store.MemberKey]bool{neighbours[0]: true, neighbours[1]: true}
		ids := map[string]bool{}
		for _, o := range walkTrackingOpened(f, 10) {
			ids[o.ID] = true
		}
		wantIDs := map[string]bool{rows[1].TrackingID.ID: true}
		if !told {
			want[member], wantIDs[rows[0].TrackingID.ID] = true, true
		}
		eq(t, keys, want)
		eq(t, ids, wantIDs)
	}
	clearStamp := func(at time.Time) {
		t.Helper()
		for _, table := range []string{"members", "tracking_ids"} {
			writeRecords(t, f, "UPDATE "+table+" SET opened_told='' WHERE opened_told=?", at.Format(time.RFC3339))
		}
	}
	first := stamp(f)
	tell()
	f.now = f.now.Add(time.Hour)
	second := stamp(f)
	tell()
	untold(true)
	clearStamp(second)
	f.reopen()
	untold(true)
	clearStamp(first)
	untold(false)
}

// R-ZAE4-KTUX
func TestMarkTrackingOpenedPages(t *testing.T) {
	f := newFixture(t)
	last, opened, e := f.s.MarkTrackingOpened(ctx, "", 3)
	eq(t, last, "")
	eq(t, len(must(t, opened, e)), 0)
	c := f.campaign()
	first := stamp(f).Add(-2 * time.Hour)
	ad := f.trackAs(0x10, store.TrackingInput{Label: "ad"})
	quiet := f.trackAs(0x20, store.TrackingInput{Candidate: candidate(1)})
	named := f.trackAs(0x30, store.TrackingInput{Candidate: candidate(2), Label: "named"})
	f.draw(bytes.NewReader(entropy(run{0x40, 32})))
	p := f.member(c, 1, "mail").Pieces[0].Piece
	f.draw(f.rand)
	top := f.trackAs(0x50, store.TrackingInput{Candidate: candidate(2)})
	eq(t, p.TrackingID, trk(0x40))
	for _, id := range []string{ad.ID, named.ID, p.TrackingID, top.ID} {
		f.rawTrackingVisit(id, first.Add(time.Hour))
		f.rawTrackingVisit(id, first)
		f.rawTrackingVisit(id, first.Add(2*time.Hour))
	}
	at := stamp(f)
	type page struct {
		last   string
		opened []store.TrackingOpened
	}
	mark := func(after string, n int, want page) {
		t.Helper()
		last, opened, e := f.s.MarkTrackingOpened(ctx, after, n)
		must(t, opened, e)
		eq(t, page{last, append([]store.TrackingOpened(nil), opened...)}, want)
	}
	theNamed, theTop := store.TrackingOpened{ID: named.ID, Candidate: candidate(2), First: first}, store.TrackingOpened{ID: top.ID, Candidate: candidate(2), First: first}
	mark("", 2, page{quiet.ID, nil})
	mark(quiet.ID, 2, page{p.TrackingID, []store.TrackingOpened{theNamed}})
	mark(p.TrackingID, 2, page{"", []store.TrackingOpened{theTop}})
	mark("", 5, page{top.ID, nil})
	mark("", 6, page{"", nil})
	mark(top.ID, 1, page{"", nil})
	// An after no id has stands between those it lies between.
	mark(trk(0x25), 1, page{named.ID, nil})

	// Both marks hold the stamp of the call that made them.
	writeRecords(t, f, "UPDATE tracking_ids SET opened_emitted='' WHERE opened_emitted=?", at.Format(time.RFC3339))
	mark("", 5, page{top.ID, []store.TrackingOpened{theNamed, theTop}})
	f.now = at.Add(store.RetellAfter)
	mark("", 100, page{"", []store.TrackingOpened{theNamed, theTop}})
	// A stamp ahead of the clock is not an old one.
	f.now = at
	mark("", 100, page{"", nil})
}

// R-ZAE4-KTUX
func TestTrackingOpenedRetoldUntilTold(t *testing.T) {
	f := newFixture(t)
	id := f.track(store.TrackingInput{Candidate: candidate(1)})[0].TrackingID
	base := f.now
	first := stamp(f)
	eq(t, f.see(id.Code).Opened, true)
	want := []store.TrackingOpened{{ID: id.ID, Candidate: candidate(1), First: first}}
	for _, step := range []struct {
		at      time.Duration
		answers bool
	}{
		{0, false},
		{store.RetellAfter - time.Second, false},
		{store.RetellAfter, true},
		{store.RetellAfter, false},
		{2*store.RetellAfter - time.Second, false},
		{2 * store.RetellAfter, true},
		{5 * store.RetellAfter, true},
	} {
		f.now = base.Add(step.at)
		f.reopen()
		expected := []store.TrackingOpened{}
		if step.answers {
			expected = want
		}
		eq(t, walkTrackingOpened(f, 1), expected)
	}
	if e := f.s.TrackingTold(ctx, id.ID); e != nil {
		t.Fatal(e)
	}
	f.now = base.Add(100 * time.Hour)
	eq(t, walkTrackingOpened(f, 1), []store.TrackingOpened{})
	eq(t, f.see(id.Code).Opened, false)
}

const (
	_ word = store.TrackingFirst
	_ word = store.TrackingAfter
	_ word = store.TrackingCandidateFirst
	_ word = store.TrackingCandidateAfter
	_ word = store.TrackingCampaignFirst
	_ word = store.TrackingCampaignAfter
	_ word = store.TrackingVisitsFirst
	_ word = store.TrackingVisitsAfter
	_ word = store.CallsFirst
	_ word = store.CallsAfter
	_ word = store.UnknownFirst
	_ word = store.UnknownAfter
)

// R-ZCTX-CDCB
func TestTrackingWindowStatements(t *testing.T) {
	f := newFixture(t)
	c := f.campaign()
	_ = f.track(store.TrackingInput{Candidate: candidate(1), Label: "Spring ad"}, store.TrackingInput{Candidate: candidate(1), Label: "Spring letter"}, store.TrackingInput{Candidate: candidate(2), Label: "spring"}, store.TrackingInput{Label: "autumn"})
	for i := range 3 {
		f.now = f.now.Add(time.Minute)
		_ = f.member(c, i+1, "mail", "email")
	}
	label := "SPRING"
	for _, r := range f.trackingIDs()[1:] {
		if r.Channel == "mail" {
			_, _ = f.edit(store.TrackingEdit{ID: r.TrackingID.ID, Label: &label})
		}
	}
	ids := f.trackingIDs()
	busy := ids[2].TrackingID
	for i := range 4 {
		f.now = f.now.Add(time.Minute)
		_ = f.see(busy.Code)
		_ = f.see(ids[3].TrackingID.Code)
		for _, code := range []string{busy.Code, ids[3].TrackingID.Code} {
			b, e := f.s.RecordCall(ctx, code, store.Call{Call: fmt.Sprint("booking ", i, code), Start: f.now, Confirmed: f.now.Add(time.Duration(i/2) * time.Hour)})
			eq(t, must(t, b, e), true)
		}
		if e := f.s.RecordUnknown(ctx, fmt.Sprint("code ", i), store.VisitInput{}); e != nil {
			t.Fatal(e)
		}
	}
	text := func(at time.Time) string { return at.Format(time.RFC3339) }
	at := text(ids[1].TrackingID.Created)
	after := ids[1].TrackingID.ID
	spring := []string{"spring"}
	const words, one = "[]", "[\"spring\"]"

	listed := func(filter store.TrackingFilter, created, id string, n int) func() []string {
		return func() []string {
			rows, e := f.s.ListTrackingIDs(ctx, filter, created, id, n)
			return rowIDs(must(t, rows, e))
		}
	}
	seqs := func(seq int64) func() []string {
		return func() []string {
			vs, e := f.s.ListTrackingVisits(ctx, busy.ID, seq, 2)
			out := []string{}
			for _, v := range must(t, vs, e) {
				out = append(out, fmt.Sprint(v.Seq))
			}
			return out
		}
	}
	calls := func(confirmed, call string) func() []string {
		return func() []string {
			cs, e := f.s.ListCalls(ctx, busy.ID, confirmed, call, 2)
			out := []string{}
			for _, c := range must(t, cs, e) {
				out = append(out, c.Call)
			}
			return out
		}
	}
	unknown := func(last, code string) func() []string {
		return func() []string {
			us, e := f.s.ListUnknownCodes(ctx, last, code, 2)
			out := []string{}
			for _, u := range must(t, us, e) {
				out = append(out, u.Code)
			}
			return out
		}
	}
	cs, e := f.s.ListCalls(ctx, busy.ID, "", "", 1)
	lastCall := must(t, cs, e)[0]
	us, e := f.s.ListUnknownCodes(ctx, "", "", 1)
	lastCode := must(t, us, e)[0]
	seq := f.visitsOf(busy.ID)[0].Seq
	first := []string{candidate(1)}

	for _, st := range []struct {
		name, q string
		args    []any
		index   string
		end     string
		want    func() []string
	}{
		{"TrackingFirst", store.TrackingFirst, []any{words, 3}, "tracking_ids_window", "", listed(store.TrackingFilter{}, "", "", 3)},
		{"TrackingFirst words", store.TrackingFirst, []any{one, 3}, "tracking_ids_window", "", listed(store.TrackingFilter{Words: spring}, "", "", 3)},
		{"TrackingAfter", store.TrackingAfter, []any{at, after, one, 3}, "tracking_ids_window", " ((created,id)<(?,?))", listed(store.TrackingFilter{Words: spring}, at, after, 3)},
		{"TrackingCandidateFirst", store.TrackingCandidateFirst, []any{candidate(1), "", "", one, 3}, "tracking_ids_candidate", "", listed(store.TrackingFilter{Candidates: first, Words: spring}, "", "", 3)},
		{"TrackingCandidateFirst campaign", store.TrackingCandidateFirst, []any{candidate(1), c.ID, c.ID, words, 3}, "tracking_ids_candidate", "", listed(store.TrackingFilter{Candidates: first, Campaign: c.ID}, "", "", 3)},
		{"TrackingCandidateAfter", store.TrackingCandidateAfter, []any{candidate(1), at, after, "", "", words, 3}, "tracking_ids_candidate", " (candidate=? AND (created,id)<(?,?))", listed(store.TrackingFilter{Candidates: first}, at, after, 3)},
		{"TrackingCandidateAfter campaign", store.TrackingCandidateAfter, []any{candidate(1), at, after, c.ID, c.ID, one, 3}, "tracking_ids_candidate", " (candidate=? AND (created,id)<(?,?))", listed(store.TrackingFilter{Candidates: first, Campaign: c.ID, Words: spring}, at, after, 3)},
		{"TrackingCampaignFirst", store.TrackingCampaignFirst, []any{c.ID, one, 2}, "pieces_campaign_ids", "", listed(store.TrackingFilter{Campaign: c.ID, Words: spring}, "", "", 2)},
		{"TrackingCampaignAfter", store.TrackingCampaignAfter, []any{c.ID, at, after, words, 3}, "pieces_campaign_ids", " (campaign=? AND (created,tracking_id)<(?,?))", listed(store.TrackingFilter{Campaign: c.ID}, at, after, 3)},
		{"TrackingVisitsFirst", store.TrackingVisitsFirst, []any{busy.ID, 2}, "visits_tracking", "", seqs(0)},
		{"TrackingVisitsAfter", store.TrackingVisitsAfter, []any{busy.ID, seq, 2}, "visits_tracking", " (tracking_id=? AND seq<?)", seqs(seq)},
		{"CallsFirst", store.CallsFirst, []any{busy.ID, 2}, "calls_tracking", "", calls("", "")},
		{"CallsAfter", store.CallsAfter, []any{busy.ID, text(lastCall.Confirmed), lastCall.Call, 2}, "calls_tracking", " (tracking_id=? AND (confirmed,call)<(?,?))", calls(text(lastCall.Confirmed), lastCall.Call)},
		{"UnknownFirst", store.UnknownFirst, []any{2}, "unknown_codes_window", "", unknown("", "")},
		{"UnknownAfter", store.UnknownAfter, []any{text(lastCode.Last), lastCode.Code, 2}, "unknown_codes_window", " ((last,code)<(?,?))", unknown(text(lastCode.Last), lastCode.Code)},
	} {
		t.Run(st.name, func(t *testing.T) {
			want := st.want()
			if len(want) == 0 {
				t.Fatal("nothing to compare")
			}
			eq(t, column(t, f, 0, st.q, st.args...), want)
			plan := column(t, f, 3, "EXPLAIN QUERY PLAN "+st.q, st.args...)
			for _, detail := range plan {
				if strings.Contains(detail, "USE TEMP B-TREE") {
					t.Fatal(plan)
				}
			}
			if len(plan) == 0 || !strings.Contains(plan[0], st.index) || st.end != "" && !strings.HasSuffix(plan[0], st.index+st.end) {
				t.Fatal(plan)
			}
		})
	}
}

// column reads one column of every row a statement answers.
func column(t *testing.T, f *fixture, i int, q string, args ...any) []string {
	t.Helper()
	out := []string{}
	if e := f.d.Read(ctx, func(tx *sql.Tx) error {
		rs, e := tx.QueryContext(ctx, q, args...)
		if e != nil {
			return e
		}
		defer func() { _ = rs.Close() }()
		names, e := rs.Columns()
		if e != nil {
			return e
		}
		for rs.Next() {
			vals := make([]any, len(names))
			for j := range vals {
				vals[j] = new(any)
			}
			if e := rs.Scan(vals...); e != nil {
				return e
			}
			out = append(out, fmt.Sprint(*vals[i].(*any)))
		}
		return rs.Err()
	}); e != nil {
		t.Fatal(e)
	}
	return out
}

// meddled is a context whose every look runs a step, so that a write lands between the
// statements of the call it is given to, however the goroutines are scheduled.
type meddled struct {
	context.Context
	mu   *sync.Mutex
	step func()
}

func (m meddled) look() {
	if m.mu.TryLock() {
		defer m.mu.Unlock()
		m.step()
	}
}

func (m meddled) Done() <-chan struct{} { m.look(); return nil }

func (m meddled) Err() error { m.look(); return nil }

// rewrite changes, in one write, every record and count a list shows, and puts a new record at
// each end of every list.
func (f *fixture) rewrite(c store.Campaign, i int) {
	f.t.Helper()
	text := func(i int) string { return stamp(f).Add(time.Duration(i) * time.Hour).Format(time.RFC3339) }
	if e := f.d.Write(ctx, func(tx *sql.Tx) error {
		run := func(q string, args ...any) {
			if _, e := tx.ExecContext(ctx, q, args...); e != nil {
				f.t.Error(q, e)
			}
		}
		for side, at := range []string{text(-i), text(i)} {
			digits := fmt.Sprintf("%08x%08x", 0xf0+side, i)
			run("INSERT INTO campaigns(id,name,description,channels,destination,created,created_user_id,created_user_email)VALUES(?,'n','','mail',?,?,'owner','')", store.CampaignIDPrefix+digits, c.Destination, at)
			run("INSERT INTO members(campaign,candidate,cohort,added,added_user_id,added_user_email)VALUES(?,?,'',?,'owner','')", c.ID, "cand_"+digits, at)
			run("INSERT INTO tracking_ids(id,code,candidate,created,created_user_id,created_user_email)VALUES(?,?,?,?,'owner','')", store.TrackingIDPrefix+digits, "of a piece "+digits, "cand_"+digits, at)
			run("INSERT INTO pieces(id,campaign,candidate,channel,state,token,tracking_id,created)VALUES(?,?,?,'mail','delivered',?,?,?)", store.PieceIDPrefix+digits, c.ID, "cand_"+digits, "of a piece "+digits, store.TrackingIDPrefix+digits, at)
			run("INSERT INTO tracking_ids(id,code,candidate,created,created_user_id,created_user_email)VALUES(?,?,?,?,'owner','')", store.TrackingIDPrefix+"a"+digits[1:], "alone "+digits, candidate(side+1), text(i))
		}
		run("INSERT INTO members(campaign,candidate,cohort,added,added_user_id,added_user_email) SELECT id,?,'',?,'owner','' FROM campaigns WHERE id<>?", candidate(i), text(i), c.ID)
		run("INSERT INTO materials(campaign,path,label,artifact,added,added_user_id,added_user_email)VALUES(?,?,'','artifact',?,'owner','')", c.ID, fmt.Sprint(i), text(i))
		run("INSERT INTO unknown_codes(code,first,last,user_agent,referrer,address)VALUES(?,?,?,'','','')", fmt.Sprint(i), text(i), text(i))
		run("INSERT INTO visits(piece,tracking_id,at,user_agent,referrer,address) SELECT coalesce(p.id,''),t.id,?,'','','' FROM tracking_ids t LEFT JOIN pieces p ON p.tracking_id=t.id", text(i))
		run("INSERT INTO calls(call,tracking_id,start,confirmed) SELECT ?||id,id,'',? FROM tracking_ids", fmt.Sprint(i, " "), text(i))
		run("UPDATE campaigns SET description=?", i)
		run("UPDATE members SET rejected=?,why=?", i%2, i)
		run("UPDATE pieces SET how=?", i)
		run("UPDATE materials SET label=?", i)
		run("UPDATE visits SET user_agent=?", i)
		run("UPDATE tracking_ids SET label=?", i)
		run("UPDATE calls SET start=?", text(i))
		run("UPDATE unknown_codes SET count=?", i+1)
		run("UPDATE pages SET failures=2,reason=?", i)
		return nil
	}); e != nil {
		f.t.Error(e)
	}
}

// R-BN53-WOE4 R-YJKC-5VJN
func TestReadsAnswerOneMoment(t *testing.T) {
	type read struct {
		name string
		fn   func(context.Context, *fixture, store.Campaign, store.Piece) (any, error)
	}
	tracking := func(name string, filter func(store.Campaign) store.TrackingFilter) read {
		return read{"tracking ids " + name, func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.ListTrackingIDs(ctx, filter(c), "", "", 3)
		}}
	}
	for _, r := range []read{
		{"campaigns", func(ctx context.Context, f *fixture, _ store.Campaign, _ store.Piece) (any, error) {
			return f.s.ListCampaigns(ctx, "", "", 3)
		}},
		{"campaigns reversed", func(ctx context.Context, f *fixture, _ store.Campaign, _ store.Piece) (any, error) {
			return f.s.ListCampaignsReversed(ctx, "", "", 3)
		}},
		{"counts", func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.Counts(ctx, c.ID)
		}},
		{"materials", func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.Materials(ctx, c.ID)
		}},
		{"member", func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.GetMember(ctx, c.ID, candidate(1))
		}},
		{"members", func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.ListMembers(ctx, c.ID, "", "", 3)
		}},
		{"members reversed", func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.ListMembersReversed(ctx, c.ID, "", "", 3)
		}},
		{"merge list", func(ctx context.Context, f *fixture, c store.Campaign, _ store.Piece) (any, error) {
			return f.s.MergeList(ctx, c.ID, "mail", true, "", "", 3)
		}},
		{"piece", func(ctx context.Context, f *fixture, _ store.Campaign, p store.Piece) (any, error) {
			return f.s.GetPiece(ctx, p.ID)
		}},
		{"visits", func(ctx context.Context, f *fixture, _ store.Campaign, p store.Piece) (any, error) {
			return f.s.ListVisits(ctx, p.ID, 0, 3)
		}},
		{"tracking id", func(ctx context.Context, f *fixture, _ store.Campaign, p store.Piece) (any, error) {
			return f.s.GetTrackingID(ctx, p.TrackingID)
		}},
		tracking("all", func(store.Campaign) store.TrackingFilter { return store.TrackingFilter{} }),
		tracking("of a campaign", func(c store.Campaign) store.TrackingFilter { return store.TrackingFilter{Campaign: c.ID} }),
		tracking("of candidates", func(store.Campaign) store.TrackingFilter {
			return store.TrackingFilter{Candidates: []string{candidate(1), candidate(2)}}
		}),
		{"tracking visits", func(ctx context.Context, f *fixture, _ store.Campaign, p store.Piece) (any, error) {
			return f.s.ListTrackingVisits(ctx, p.TrackingID, 0, 3)
		}},
		{"calls", func(ctx context.Context, f *fixture, _ store.Campaign, p store.Piece) (any, error) {
			return f.s.ListCalls(ctx, p.TrackingID, "", "", 3)
		}},
		{"codes", func(ctx context.Context, f *fixture, _ store.Campaign, p store.Piece) (any, error) {
			return f.s.LookupCodes(ctx, []string{p.Token, "of a piece 000000f100000002"})
		}},
		{"unknown codes", func(ctx context.Context, f *fixture, _ store.Campaign, _ store.Piece) (any, error) {
			return f.s.ListUnknownCodes(ctx, "", "", 3)
		}},
	} {
		t.Run(r.name, func(t *testing.T) {
			f := newFixture(t)
			c := f.campaign()
			p := f.member(c, 1, "mail", "email").Pieces[0].Piece
			_ = f.member(c, 2, "mail")
			// Looks come while the handle holds its own locks, so the steps use another.
			beside := &fixture{t: t, now: f.now, path: f.path, rand: f.rand}
			beside.open()
			defer func() {
				if e := beside.d.Close(); e != nil {
					t.Error(e)
				}
			}()
			steps := 0
			var moments []any
			step := func() {
				steps++
				beside.rewrite(c, steps)
				v, e := r.fn(ctx, beside, c, p)
				if e != nil {
					t.Error(e)
				}
				if len(moments) > 0 && reflect.DeepEqual(v, moments[len(moments)-1]) {
					t.Error("a write the answer doesn't show")
				}
				moments = append(moments, v)
			}
			step()
			before := steps
			var mu sync.Mutex
			got, e := r.fn(meddled{ctx, &mu, step}, f, c, p)
			// A look from a goroutine database/sql left behind may still be writing; none starts after.
			mu.Lock()
			must(t, got, e)
			// Without a write after the first statement the test would prove nothing.
			if steps < before+3 {
				t.Fatalf("%d writes during the call", steps-before)
			}
			for _, v := range moments {
				if reflect.DeepEqual(got, v) {
					return
				}
			}
			t.Fatalf("an answer of no one moment: %+v", got)
		})
	}
}
