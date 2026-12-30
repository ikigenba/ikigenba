package links_test

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/campaigns/internal/links"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

func allowed(l *links.Limiter, address string, n int) int {
	count := 0
	for range n {
		if l.Allow(address) {
			count++
		}
	}
	return count
}

// R-XV6C-IGPR
func TestLimiterCountsPerAddress(t *testing.T) {
	if links.UnknownWindow != time.Hour || links.UnknownPerAddress != 20 || links.UnknownOverall != 500 {
		t.Fatal("limits differ")
	}
	now := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	began := now
	l := links.NewLimiter(func() time.Time { return now })
	if got := allowed(l, "203.0.113.7", 19); got != 19 {
		t.Fatalf("allowed %d of 19", got)
	}
	// The window runs from its first call, not from an address's last.
	now = began.Add(time.Hour - time.Nanosecond)
	if got := allowed(l, "203.0.113.7", 5); got != 1 {
		t.Fatalf("allowed %d more, want 1", got)
	}
	if !l.Allow("203.0.113.8") || !l.Allow("") {
		t.Fatal("another address refused")
	}
	now = began.Add(time.Hour)
	if got := allowed(l, "203.0.113.7", 25); got != 20 {
		t.Fatalf("allowed %d in the next window", got)
	}
	// The second window began at its own first call.
	now = began.Add(2*time.Hour - time.Nanosecond)
	if l.Allow("203.0.113.7") {
		t.Fatal("window ended early")
	}
	// After a quiet time a window begins at the next call, not on the hour.
	now = began.Add(5*time.Hour + 30*time.Minute)
	if got := allowed(l, "203.0.113.7", 25); got != 20 {
		t.Fatalf("allowed %d after a quiet time", got)
	}
	now = now.Add(45 * time.Minute)
	if l.Allow("203.0.113.7") {
		t.Fatal("window aligned to the first one")
	}
}

// R-XV6C-IGPR
func TestLimiterTakesASubnetAsOneAddress(t *testing.T) {
	now := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	l := links.NewLimiter(func() time.Time { return now })
	for i := range links.UnknownPerAddress {
		if !l.Allow(fmt.Sprintf("2001:db8:1:2:%x::1", i)) {
			t.Fatalf("call %d refused", i)
		}
	}
	for _, same := range []string{"2001:db8:1:2::", "2001:0DB8:0001:0002:ffff:ffff:ffff:ffff"} {
		if l.Allow(same) {
			t.Fatalf("%s is another address", same)
		}
	}
	for _, other := range []string{"2001:db8:1:3::1", "2001:db8:2:2::1"} {
		if !l.Allow(other) {
			t.Fatalf("%s refused", other)
		}
	}
}

// R-XV6C-IGPR
func TestLimiterCountsInAll(t *testing.T) {
	now := time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)
	l := links.NewLimiter(func() time.Time { return now })
	address := func(i int) string { return fmt.Sprintf("198.51.%d.%d", i/250, i%250) }
	// Refused calls are not counted against the whole.
	if got := allowed(l, address(0), 1000); got != 20 {
		t.Fatalf("allowed %d", got)
	}
	var wg sync.WaitGroup
	var count atomic.Int64
	for i := 1; i <= 600; i++ {
		wg.Go(func() {
			if l.Allow(address(i)) {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != links.UnknownOverall-20 {
		t.Fatalf("allowed %d others", count.Load())
	}
	now = now.Add(links.UnknownWindow)
	for i := 1; i <= links.UnknownOverall; i++ {
		if !l.Allow(address(i)) {
			t.Fatalf("call %d refused in the next window", i)
		}
	}
	if l.Allow(address(501)) {
		t.Fatal("501st address allowed")
	}
}

// R-7QC1-UYEI
func TestUnknownCodesAreKeptAsReceived(t *testing.T) {
	f := setup(t)
	headers := http.Header{"User-Agent": {"unknown agent"}, "Referer": {"https://header.example/"}, "X-Real-Ip": {"203.0.113.7"}}
	paths := map[string]string{
		"/t/" + strings.Repeat("Ab", 13):   strings.Repeat("Ab", 13),
		"/t/Hello?r=https%3A%2F%2Fq.test/": "Hello",
		"/t/" + f.piece.Token + "/":        f.piece.Token + "/",
		"/t/a%2Fb":                         "a/b",
	}
	for path, code := range paths {
		f.now = f.now.Add(time.Second)
		answer(t, request(t, f, http.MethodGet, path, headers, nil), homepage)
		answer(t, request(t, f, http.MethodHead, path, headers, nil), homepage)
		referrer := "https://header.example/"
		if strings.Contains(path, "?r=") {
			referrer = "https://q.test/"
		}
		at := f.now.UTC().Truncate(time.Second)
		want := store.UnknownCode{Code: code, First: at, Last: at, Count: 2, UserAgent: "unknown agent", Referrer: referrer, Address: "203.0.113.7"}
		if got := unknownCodes(t, f); !reflect.DeepEqual(got[0], want) {
			t.Fatalf("kept %+v want %+v", got[0], want)
		}
	}
	visitorAnswer(t, tell(f, callBody(t, "Told By The Page", "https://page.example/"), headers), false, homepage)
	found := false
	for _, c := range unknownCodes(t, f) {
		if c.Code == "Told By The Page" {
			found = c.Referrer == "https://page.example/" && c.UserAgent == "unknown agent" && c.Address == "203.0.113.7" && c.Count == 1
		}
	}
	if !found || len(unknownCodes(t, f)) != len(paths)+1 {
		t.Fatalf("kept %+v", unknownCodes(t, f))
	}
	if len(visits(t, f)) != 0 {
		t.Fatal("unknown code recorded as a visit")
	}
	assertNothingLeaked(t, f, "told by the page", "unknown agent", "header.example", "203.0.113.7")
	if len(f.capture.Events()) != 0 {
		t.Fatalf("unknown code told: %+v", f.capture.Events())
	}
}

// R-7QC1-UYEI
func TestFloodOfUnknownCodesIsNotWrittenAndSlowsNoVisit(t *testing.T) {
	f := setup(t)
	flood := func(i int, address string) {
		t.Helper()
		headers := http.Header{"X-Real-Ip": {address}}
		if i%2 == 0 {
			answer(t, request(t, f, http.MethodGet, fmt.Sprintf("/t/unknown-%d", i), headers, nil), homepage)
		} else {
			visitorAnswer(t, tell(f, callBody(t, fmt.Sprintf("unknown-%d", i), ""), headers), false, homepage)
		}
	}
	// Both routes share the limit of one address.
	for i := range 30 {
		flood(i, "203.0.113.7")
	}
	if got := unknownCodes(t, f); len(got) != links.UnknownPerAddress {
		t.Fatalf("one address wrote %d codes", len(got))
	}
	for i := 30; i < 630; i++ {
		flood(i, fmt.Sprintf("198.51.%d.%d", i/250, i%250))
	}
	if got := unknownCodes(t, f); len(got) != links.UnknownOverall {
		t.Fatalf("a flood wrote %d codes", len(got))
	}
	headers := http.Header{"X-Real-Ip": {"203.0.113.7"}}
	for range 25 {
		answer(t, request(t, f, http.MethodGet, "/t/"+f.piece.Token, headers, nil), campaignPage)
		visitorAnswer(t, tell(f, callBody(t, f.piece.Token, ""), headers), true, campaignPage)
	}
	if got := visits(t, f); len(got) != 50 {
		t.Fatalf("visits after a flood: %d", len(got))
	}
	f.now = f.now.Add(links.UnknownWindow)
	flood(1000, "203.0.113.7")
	if got := unknownCodes(t, f); len(got) != links.UnknownOverall+1 || got[0].Code != "unknown-1000" {
		t.Fatalf("next hour's code not kept: %d", len(got))
	}
}

// R-7QC1-UYEI
func TestOnlyUnknownCodesAreCounted(t *testing.T) {
	f := setup(t)
	const address = "203.0.113.7"
	headers := http.Header{"X-Real-Ip": {address}}
	post := func(method, path, origin, body string) {
		h := headers.Clone()
		if origin != "" {
			h.Set("Origin", origin)
		}
		visitorRequest(f, method, path, strings.NewReader(body), h)
	}
	good := callBody(t, "unknown", "")
	for range links.UnknownPerAddress + 1 {
		request(t, f, http.MethodGet, "/t/"+f.piece.Token, headers, nil)
		request(t, f, http.MethodGet, "/t/", headers, nil)
		request(t, f, http.MethodGet, "/t", headers, nil)
		request(t, f, http.MethodGet, "/x/unknown", headers, nil)
		request(t, f, http.MethodPost, "/t/unknown", headers, nil)
		post(http.MethodPost, "/visitor/visit", "", callBody(t, f.piece.Token, ""))
		post(http.MethodPost, "/visitor/other", "", good)
		post(http.MethodGet, "/visitor/visit", "", good)
		post(http.MethodPost, "/visitor/visit", "https://other.example", good)
		post(http.MethodPost, "/visitor/visit", "", "not json")
	}
	f.d.SetFailing(true)
	for range links.UnknownPerAddress + 1 {
		request(t, f, http.MethodGet, "/t/"+f.piece.Token, headers, nil)
		post(http.MethodPost, "/visitor/visit", "", callBody(t, f.piece.Token, ""))
	}
	f.d.SetFailing(false)
	if got := unknownCodes(t, f); len(got) != 0 {
		t.Fatalf("kept %+v", got)
	}
	if got := allowed(f.unknown, address, links.UnknownPerAddress+1); got != links.UnknownPerAddress {
		t.Fatalf("%d calls left to the address, want all %d", got, links.UnknownPerAddress)
	}
	if err := f.st.RecordUnknown(context.Background(), "control", store.VisitInput{}); err != nil || len(unknownCodes(t, f)) != 1 {
		t.Fatalf("store keeps no codes: %v", err)
	}
}
