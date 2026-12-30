package tools

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/campaigns/internal/checks"
	"github.com/ikigenba/ikigenba/campaigns/internal/store"
)

const homepage = "https://michaelgreenly.dev/"

// siteAnswer is what the site answers for one page; the zero value passes.
type siteAnswer struct {
	status                int
	media, body, location string
	failed                bool
}

type site struct {
	mu      sync.Mutex
	answers map[string]siteAnswer
	asked   []string
	users   []string
	before  func()
}

func (s *site) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.before != nil {
		s.before()
	}
	page := r.URL.String()
	s.asked = append(s.asked, page)
	c, _ := identity.FromContext(r.Context())
	s.users = append(s.users, c.UserID)
	a, ok := s.answers[page]
	if !ok {
		a = siteAnswer{status: http.StatusOK, media: "text/html", body: "page"}
	}
	if a.failed {
		return nil, errors.New("fixture site failure")
	}
	h := http.Header{"Content-Type": {a.media}}
	if a.location != "" {
		h.Set("Location", a.location)
	}
	return &http.Response{StatusCode: a.status, Header: h, Body: io.NopCloser(strings.NewReader(a.body)), Request: r}, nil
}

// take returns the pages asked for since the last take.
func (s *site) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]string{}, s.asked...)
	s.asked = nil
	return out
}

func (s *site) set(page string, a siteAnswer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[page] = a
}

// badPage is a page that does not pass, the sentence for it and whether the site is asked.
type badPage struct {
	page, text string
	asked      bool
}

func (f *fixture) badPages() []badPage {
	f.site.set(homepage+"unreachable/", siteAnswer{failed: true})
	f.site.set(homepage+"status/", siteAnswer{status: http.StatusNotFound, media: "text/html", body: "page"})
	f.site.set(homepage+"redirect/", siteAnswer{status: http.StatusFound, location: homepage + "c/"})
	f.site.set(homepage+"not-html/", siteAnswer{status: http.StatusOK, media: "text/plain", body: "page"})
	return []badPage{
		{homepage + "c/", RefusePageOutside, false},
		{"https://example.test/", RefusePageOutside, false},
		{homepage + "unreachable/", RefusePageUnreachable, true},
		{homepage + "status/", RefusePageStatus, true},
		{homepage + "redirect/", RefusePageRedirect, true},
		{homepage + "not-html/", RefusePageNotHTML, true},
	}
}

func (b badPage) requests() []string {
	if b.asked {
		return []string{b.page}
	}
	return []string{}
}

// failPage makes a page fail two checks, which is what makes it failing.
func (f *fixture) failPage(page string) {
	f.t.Helper()
	for range 2 {
		if e := f.cfg.Store.PageChecked(context.Background(), page, checks.ReasonStatus); e != nil {
			f.t.Fatal(e)
		}
	}
}

// madeID records a tracking id beside the tools.
func (f *fixture) madeID(in store.TrackingInput) store.TrackingID {
	f.t.Helper()
	rows, e := f.cfg.Store.CreateTrackingIDs(context.Background(), []store.TrackingInput{in}, "u_maker", "mgreenly+fake02@gmail.com")
	if e != nil {
		f.t.Fatal(e)
	}
	return rows[0].TrackingID
}

func (f *fixture) row(id string) store.TrackingRow {
	f.t.Helper()
	r, e := f.cfg.Store.GetTrackingID(context.Background(), id)
	if e != nil {
		f.t.Fatal(e)
	}
	return r
}

func (f *fixture) visit(code string, in store.VisitInput) {
	f.t.Helper()
	if _, e := f.cfg.Store.Visit(context.Background(), code, in); e != nil {
		f.t.Fatal(e)
	}
}

// records dumps every table, so that a refusal is seen to change nothing.
func (f *fixture) records() map[string][]string {
	f.t.Helper()
	out := map[string][]string{}
	e := f.d.Read(context.Background(), func(tx *sql.Tx) error {
		tables, err := cells(tx, "SELECT name FROM sqlite_master WHERE type='table' ORDER BY name")
		for _, table := range tables {
			if out[table], err = cells(tx, "SELECT * FROM "+table); err != nil {
				return err
			}
		}
		return err
	})
	if e != nil {
		f.t.Fatal(e)
	}
	if _, ok := out["campaigns"]; !ok {
		f.t.Fatal("dump read no tables")
	}
	return out
}

func cells(tx *sql.Tx, query string) (out []string, err error) {
	rows, err := tx.Query(query)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		values, into := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err = rows.Scan(into...); err != nil {
			return nil, err
		}
		out = append(out, strings.Trim(fmt.Sprint(values...), " "))
	}
	return out, rows.Err()
}

func (f *fixture) unchanged(t *testing.T, before map[string][]string, name string) {
	t.Helper()
	after := f.records()
	for table, rows := range after {
		if strings.Join(rows, "\n") != strings.Join(before[table], "\n") {
			t.Fatalf("%s changed %s: %v to %v", name, table, before[table], rows)
		}
	}
}
