package store

import (
	"context"
	"database/sql"
	"maps"
	"slices"
	"time"
)

// Open opens hours and returns how many were not open.
func (s *Store) Open(ctx context.Context, starts []time.Time) (int, error) {
	return s.each(ctx, "INSERT INTO times (start) VALUES (?) ON CONFLICT DO NOTHING", starts)
}

// Close closes hours and returns how many were open; bookings stay.
func (s *Store) Close(ctx context.Context, starts []time.Time) (int, error) {
	return s.each(ctx, "DELETE FROM times WHERE start = ?", starts)
}

func (s *Store) each(ctx context.Context, q string, starts []time.Time) (int, error) {
	changed := 0
	err := s.write(ctx, func(tx *sql.Tx, _ int64) error {
		for _, start := range starts {
			res, err := tx.ExecContext(ctx, q, start.UnixMilli())
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			changed += int(n)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return changed, nil
}

// hour is an hour in milliseconds.
const hour = int64(time.Hour / time.Millisecond)

// hours returns the start of the first whole hour of the owner's zone that b
// takes, and the end of the last.
func (s *Store) hours(b Booking) (first, last int64) {
	whole := func(t time.Time) int64 {
		local := t.In(s.cfg.Notice.Zone)
		past := time.Duration(local.Minute())*time.Minute + time.Duration(local.Second())*time.Second + time.Duration(local.Nanosecond())
		return t.Add(-past).UnixMilli()
	}
	first, last = whole(b.Start), whole(b.End())
	if last < b.End().UnixMilli() {
		last += hour
	}
	return first, last
}

// Hours returns the hours from a time on that are opened or taken, in order. A
// call comes before a hold where an earlier release let both take one.
func (s *Store) Hours(ctx context.Context, from time.Time) ([]Hour, error) {
	least := from.UnixMilli()
	if instant(least).Before(from) {
		least++
	}
	found := map[int64]Hour{}
	err := s.read(ctx, func(tx *sql.Tx, now int64) error {
		if err := openedFrom(ctx, tx, least, found); err != nil {
			return err
		}
		bookings, err := s.many(ctx, tx, now, "WHERE state IN ('held', 'scheduled') AND start + minutes * 60000 > ? ORDER BY state, start", least)
		if err != nil {
			return err
		}
		for _, b := range bookings {
			if !standing(b) {
				continue
			}
			first, last := s.hours(b)
			for at := first; at < last; at += hour {
				if at >= least {
					found[at] = Hour{Start: instant(at), Opened: found[at].Opened, Booking: &b}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return slices.SortedFunc(maps.Values(found), func(a, b Hour) int { return a.Start.Compare(b.Start) }), nil
}

func openedFrom(ctx context.Context, tx *sql.Tx, least int64, found map[int64]Hour) error {
	rows, err := tx.QueryContext(ctx, "SELECT start FROM times WHERE start >= ?", least)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var start int64
		if err := rows.Scan(&start); err != nil {
			return err
		}
		found[start] = Hour{Start: instant(start), Opened: true}
	}
	return rows.Err()
}
