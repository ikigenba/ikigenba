package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
	"unicode/utf8"
)

// Bounds on the unknown codes kept.
const (
	MaxCodeBytes    = 200
	MaxFieldBytes   = 1000
	MaxUnknownCodes = 10000
)

// UnknownCode is a code no tracking id has, as it was received.
type UnknownCode struct {
	Code                         string
	Cut                          bool
	First, Last                  time.Time
	Count                        int
	UserAgent, Referrer, Address string
}

// clip keeps whole characters up to limit bytes, each invalid byte becoming the
// replacement character, and reports whether it left any out.
func clip(s string, limit int) (string, bool) {
	var b strings.Builder
	for _, r := range s {
		if b.Len()+utf8.RuneLen(r) > limit {
			return b.String(), true
		}
		b.WriteRune(r)
	}
	return b.String(), false
}

// RecordUnknown counts a code no tracking id has, dropping the stalest when the table is full.
func (s *Store) RecordUnknown(ctx context.Context, code string, in VisitInput) error {
	return s.run(ctx, true, func(tx *sql.Tx) error {
		if code == "" {
			return ErrInvalid
		}
		code, cut := clip(code, MaxCodeBytes)
		agent, _ := clip(in.UserAgent, MaxFieldBytes)
		referrer, _ := clip(in.Referrer, MaxFieldBytes)
		address, _ := clip(in.Address, MaxFieldBytes)
		at := rfc(s.stamp())
		held, e := wrote(ctx, tx, "UPDATE unknown_codes SET count=count+1,last=?,cut=max(cut,?),user_agent=?,referrer=?,address=? WHERE code=?", at, cut, agent, referrer, address, code)
		if e != nil || held {
			return e
		}
		var n int
		if e = tx.QueryRowContext(ctx, "SELECT count(*) FROM unknown_codes").Scan(&n); e != nil {
			return e
		}
		if n >= MaxUnknownCodes {
			if e = exec(ctx, tx, "DELETE FROM unknown_codes WHERE code=(SELECT code FROM unknown_codes ORDER BY (count > 1),last,code LIMIT 1)"); e != nil {
				return e
			}
		}
		return exec(ctx, tx, "INSERT INTO unknown_codes(code,cut,first,last,user_agent,referrer,address)VALUES(?,?,?,?,?,?,?)", code, cut, at, at, agent, referrer, address)
	})
}

// UnknownFirst is the indexed SQL statement for this window.
const UnknownFirst = "SELECT code FROM unknown_codes ORDER BY last DESC,code DESC LIMIT ?"

// UnknownAfter is the indexed SQL statement for this window.
const UnknownAfter = "SELECT code FROM unknown_codes WHERE (last,code)<(?,?) ORDER BY last DESC,code DESC LIMIT ?"

// ListUnknownCodes reads the unknown codes, latest seen first.
func (s *Store) ListUnknownCodes(ctx context.Context, last, code string, n int) ([]UnknownCode, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]UnknownCode, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		q, args := UnknownFirst, []any{n}
		if code != "" {
			q, args = UnknownAfter, []any{last, code, n}
		}
		return each(ctx, tx, func(key string) (UnknownCode, error) {
			return one[UnknownCode](ctx, tx, "SELECT * FROM unknown_codes WHERE code=?", key)
		}, q, args...)
	})
}
