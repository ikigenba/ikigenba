package store

import (
	"context"
	"database/sql"
	"time"
)

// Delays to a page's next check, a little under the hour and the day they stand for.
const (
	RecheckFailed  = 5 * time.Minute
	RecheckFailing = 55 * time.Minute
	RecheckPassing = 23 * time.Hour
)

// PageState is a page and how its last checks went.
type PageState struct {
	URL     string
	Failing bool
	Reason  string
	Checked time.Time
}

// usePage gives a page now in use a row due at once, unless it has one.
func usePage(ctx context.Context, tx *sql.Tx, url string) error {
	if url == "" {
		return nil
	}
	return exec(ctx, tx, "INSERT INTO pages(url)VALUES(?) ON CONFLICT DO NOTHING", url)
}

func pageState(ctx context.Context, tx *sql.Tx, url string) (PageState, error) {
	if url == "" {
		return PageState{}, nil
	}
	p := PageState{URL: url}
	rs, e := query[struct {
		Failures int
		Reason   string
		Checked  time.Time
	}](ctx, tx, "SELECT failures,reason,checked FROM pages WHERE url=?", url)
	if e != nil || len(rs) == 0 {
		return p, e
	}
	p.Checked = rs[0].Checked
	if rs[0].Failures > 1 {
		p.Failing = true
		p.Reason = rs[0].Reason
	}
	return p, nil
}

// PageChecked records how a check of a page went; an empty reason is a pass.
func (s *Store) PageChecked(ctx context.Context, url, reason string) error {
	return s.run(ctx, true, func(tx *sql.Tx) error {
		at := s.stamp()
		if reason == "" {
			return exec(ctx, tx, "INSERT INTO pages(url,checked,next_check)VALUES(?,?,?) ON CONFLICT(url) DO UPDATE SET failures=0,reason='',checked=excluded.checked,next_check=excluded.next_check", url, rfc(at), rfc(at.Add(RecheckPassing)))
		}
		return exec(ctx, tx, "INSERT INTO pages(url,failures,reason,checked,next_check)VALUES(?1,1,?2,?3,?4) ON CONFLICT(url) DO UPDATE SET failures=failures+1,reason=?2,checked=?3,next_check=iif(failures=0,?4,?5)", url, reason, rfc(at), rfc(at.Add(RecheckFailed)), rfc(at.Add(RecheckFailing)))
	})
}

// DuePages forgets the due pages nothing uses and reads the first of the others, longest due first.
func (s *Store) DuePages(ctx context.Context, n int) ([]string, error) {
	return result(ctx, s, true, func(tx *sql.Tx) ([]string, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		at := rfc(s.stamp())
		// The page <> '' lets SQLite use the partial index on it.
		if e := exec(ctx, tx, "DELETE FROM pages WHERE next_check<=? AND NOT EXISTS(SELECT 1 FROM tracking_ids WHERE page=pages.url AND page <> '') AND NOT EXISTS(SELECT 1 FROM campaigns WHERE destination=pages.url AND deleted=0)", at); e != nil {
			return nil, e
		}
		return keys(ctx, tx, "SELECT url FROM pages WHERE next_check<=? ORDER BY next_check,url LIMIT ?", at, n)
	})
}
