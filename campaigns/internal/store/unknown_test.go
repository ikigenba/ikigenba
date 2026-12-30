package store_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func (f *fixture) missed(code string) {
	f.t.Helper()
	if e := f.s.RecordUnknown(ctx, code, store.VisitInput{}); e != nil {
		f.t.Fatal(e)
	}
}

func (f *fixture) unknown(n int) []store.UnknownCode {
	f.t.Helper()
	us, e := f.s.ListUnknownCodes(ctx, "", "", n)
	return must(f.t, us, e)
}

// R-Z1UT-WFO2
func TestRecordUnknown(t *testing.T) {
	const bad = "\uFFFD"
	a := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name, code, kept string
		cut              bool
		field, keptField string
	}{
		{"plain", "Some/Code ?", "Some/Code ?", false, " as sent ", " as sent "},
		{"at the bounds", a(200), a(200), false, a(1000), a(1000)},
		{"over the bounds", a(300), a(200), true, a(1001), a(1000)},
		{"one over", a(201), a(200), true, "", ""},
		{"two bytes across the bound", a(199) + "\u00e9", a(199), true, a(999) + "\u00e9", a(999)},
		{"two bytes at the bound", a(198) + "\u00e9", a(198) + "\u00e9", false, a(998) + "\u00e9", a(998) + "\u00e9"},
		{"three bytes across the bound", a(198) + "\u20ac" + "b", a(198), true, a(998) + "\u20ac" + "b", a(998)},
		{"four bytes across the bound", a(197) + "\U0001F600", a(197), true, a(997) + "\U0001F600", a(997)},
		{"four bytes at the bound", a(196) + "\U0001F600", a(196) + "\U0001F600", false, a(996) + "\U0001F600", a(996) + "\U0001F600"},
		{"each invalid byte", "x\xff\xfey\xe2\x82z", "x" + bad + bad + "y" + bad + bad + "z", false, "\xc3(", bad + "("},
		{"a surrogate", "\xed\xa0\x80", bad + bad + bad, false, "\xed\xa0\x80", bad + bad + bad},
		{"grown past the bound", strings.Repeat("\xff", 67), strings.Repeat(bad, 66), true, strings.Repeat("\xff", 334), strings.Repeat(bad, 333)},
		{"grown to the bound", a(197) + "\xff", a(197) + bad, false, a(997) + "\xff", a(997) + bad},
		{"cut inside a character of the input", a(199) + "\xff", a(199), true, a(999) + "\xff", a(999)},
		{"replacement as sent", bad, bad, false, bad, bad},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			// Each field is kept as its own.
			for _, in := range []store.VisitInput{{UserAgent: tc.field}, {Referrer: tc.field}, {Address: tc.field}} {
				if e := f.s.RecordUnknown(ctx, tc.code, in); e != nil {
					t.Fatal(e)
				}
				got := f.unknown(5)
				eq(t, len(got), 1)
				keep := func(s string) string {
					if s == "" {
						return ""
					}
					return tc.keptField
				}
				eq(t, got[0], store.UnknownCode{Code: tc.kept, Cut: tc.cut, First: stamp(f), Last: stamp(f), Count: got[0].Count, UserAgent: keep(in.UserAgent), Referrer: keep(in.Referrer), Address: keep(in.Address)})
			}
		})
	}
}

// R-Z1UT-WFO2
func TestRepeatedUnknownCode(t *testing.T) {
	f := newFixture(t)
	first := stamp(f)
	long := strings.Repeat("a", store.MaxCodeBytes)
	record := func(code string, in store.VisitInput, want store.UnknownCode) {
		t.Helper()
		if e := f.s.RecordUnknown(ctx, code, in); e != nil {
			t.Fatal(e)
		}
		f.reopen()
		eq(t, f.unknown(5), []store.UnknownCode{want})
	}
	record(long, store.VisitInput{UserAgent: "one", Referrer: "two", Address: "three"}, store.UnknownCode{Code: long, First: first, Last: first, Count: 1, UserAgent: "one", Referrer: "two", Address: "three"})
	f.now = f.now.Add(time.Hour)
	record(long, store.VisitInput{UserAgent: "four", Address: "six"}, store.UnknownCode{Code: long, First: first, Last: stamp(f), Count: 2, UserAgent: "four", Address: "six"})
	// A longer one that is cut to the same is the same, marked from then on.
	f.now = f.now.Add(time.Hour)
	record(long+"b", store.VisitInput{}, store.UnknownCode{Code: long, Cut: true, First: first, Last: stamp(f), Count: 3})
	// The latest is the call's, though the clock stepped back.
	f.now = f.now.Add(-5 * time.Hour)
	record(long, store.VisitInput{Referrer: "last"}, store.UnknownCode{Code: long, Cut: true, First: first, Last: stamp(f), Count: 4, Referrer: "last"})
	f.now = f.now.Add(time.Hour)
	errIs(t, f.s.RecordUnknown(ctx, "", store.VisitInput{Referrer: "refused"}), store.ErrInvalid)
	eq(t, len(f.unknown(5)), 1)
	eq(t, f.unknown(5)[0].Count, 4)
	// Codes are told apart byte for byte.
	f.missed(strings.ToUpper(long))
	f.missed(long[1:])
	eq(t, len(f.unknown(5)), 3)
}

// fill adds codes of the given count, seen a second apart from first on.
func (f *fixture) fill(prefix string, n, count int, first time.Time) {
	f.t.Helper()
	writeRecords(f.t, f, "WITH RECURSIVE i(n) AS (SELECT 0 UNION ALL SELECT n+1 FROM i WHERE n+1<?1) INSERT INTO unknown_codes(code,first,last,count,user_agent,referrer,address) SELECT printf('%s%05d',?2,n),strftime('%Y-%m-%dT%H:%M:%SZ',?3,'+'||n||' seconds'),strftime('%Y-%m-%dT%H:%M:%SZ',?3,'+'||n||' seconds'),?4,'','','' FROM i", n, prefix, first.UTC().Format(time.RFC3339), count)
}

// table is the codes a full table should hold, with their counts.
type table map[string]int

func (h table) filled(prefix string, n, count int) {
	for i := range n {
		h[fmt.Sprintf("%s%05d", prefix, i)] = count
	}
}

// listed compares the whole table, asking for one more than the bound so that one over it shows.
func (h table) listed(f *fixture) {
	f.t.Helper()
	got := table{}
	us := f.unknown(store.MaxUnknownCodes + 1)
	eq(f.t, len(us), store.MaxUnknownCodes)
	for _, u := range us {
		got[u.Code] = u.Count
	}
	eq(f.t, got, h)
}

// replace records a new code and checks which one went, without listing them all.
func (h table) replace(f *fixture, code, gone string) {
	f.t.Helper()
	f.missed(code)
	eq(f.t, column(f.t, f, 0, "SELECT count(*) FROM unknown_codes"), []string{fmt.Sprint(store.MaxUnknownCodes)})
	eq(f.t, column(f.t, f, 0, "SELECT code FROM unknown_codes WHERE code IN (?,?)", code, gone), []string{code})
	delete(h, gone)
	h[code] = 1
	f.now = f.now.Add(time.Second)
}

// R-Z32Q-A7ER
func TestUnknownCodesAreBounded(t *testing.T) {
	f := newFixture(t)
	f.missed("twice")
	f.missed("twice")
	base := stamp(f).Add(time.Second)
	f.fill("once ", store.MaxUnknownCodes-3, 1, base.Add(time.Hour))
	// The two seen longest ago share their second; the later code came first.
	f.now = base
	f.missed("tied b")
	f.missed("tied a")
	held := table{"twice": 3, "tied a": 1, "tied b": 1}
	held.filled("once ", store.MaxUnknownCodes-3, 1)
	f.now = base.Add(24 * time.Hour)
	// A repeat, or one refused, takes nobody's place.
	f.missed("twice")
	errIs(t, f.s.RecordUnknown(ctx, "", store.VisitInput{}), store.ErrInvalid)
	held.listed(f)
	held.replace(f, "new 1", "tied a")
	held.replace(f, "new 2", "tied b")
	held.replace(f, "new 3", "once 00000")
	held.replace(f, "new 4", "once 00001")
	held.listed(f)
}

// R-Z32Q-A7ER
func TestUnknownCodesAllSeenAgain(t *testing.T) {
	f := newFixture(t)
	base := stamp(f)
	f.fill("again ", store.MaxUnknownCodes-2, 2, base.Add(time.Hour))
	f.fill("early ", 1, 7, base)
	f.fill("earlier code ", 1, 2, base)
	held := table{"early 00000": 7, "earlier code 00000": 2}
	held.filled("again ", store.MaxUnknownCodes-2, 2)
	f.now = base.Add(24 * time.Hour)
	// With all seen again the one last seen longest ago goes, then the only one seen once.
	held.replace(f, "new 1", "earlier code 00000")
	held.replace(f, "new 2", "new 1")
	held.replace(f, "new 3", "new 2")
	f.missed("new 3")
	held["new 3"] = 2
	held.replace(f, "new 4", "early 00000")
	held.listed(f)
}

// R-Z4AM-NZ5G
func TestListUnknownCodes(t *testing.T) {
	f := newFixture(t)
	eq(t, f.unknown(5), []store.UnknownCode{})
	base := f.now
	for _, c := range []struct {
		code string
		at   time.Duration
	}{{"b", 0}, {"d", -time.Hour}, {"a", 0}, {"e", time.Hour}, {"B", 0}, {"\u00e9", 0}, {"f", -2 * time.Hour}} {
		f.now = base.Add(c.at)
		f.missed(c.code)
	}
	// Seen again, it moves to its latest time.
	f.now = base.Add(2 * time.Hour)
	f.missed("f")
	want := "[f e \u00e9 b a B d]"
	for _, n := range []int{1, 2, 3, 7, 100} {
		got := []string{}
		last, code := "ignored", ""
		for range 9 {
			us, e := f.s.ListUnknownCodes(ctx, last, code, n)
			if must(t, us, e) == nil || len(us) > n {
				t.Fatal(n, us)
			}
			for _, u := range us {
				got = append(got, u.Code)
				last, code = u.Last.Format(time.RFC3339), u.Code
			}
			if len(us) == 0 {
				break
			}
		}
		eq(t, fmt.Sprint(got), want)
	}
	// A position needs no code at it.
	us, e := f.s.ListUnknownCodes(ctx, base.UTC().Format(time.RFC3339), "aa", 1)
	eq(t, must(t, us, e)[0].Code, "a")
}
