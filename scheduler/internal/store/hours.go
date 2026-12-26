package store

import (
	"context"
	"database/sql"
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

// Hours returns the hours from a time on that are opened or occupied.
func (s *Store) Hours(ctx context.Context, from time.Time) ([]Hour, error) {
	first := from.UnixMilli()
	if instant(first).Before(from) {
		first++
	}
	var out []Hour
	err := s.read(ctx, func(tx *sql.Tx, now int64) error {
		opened, err := openedFrom(ctx, tx, first)
		if err != nil {
			return err
		}
		bookings, err := many(ctx, tx, now, "WHERE start >= ? AND (state IN ('held', 'scheduled') OR event = 1) ORDER BY start, hold_ends, id", first)
		if err != nil {
			return err
		}
		out = opened
		for len(bookings) > 0 {
			start := bookings[0].Start
			n := 1
			for n < len(bookings) && bookings[n].Start.Equal(start) {
				n++
			}
			b := occupant(bookings[:n])
			bookings = bookings[n:]
			if b == nil {
				continue
			}
			i, found := slices.BinarySearchFunc(out, start, func(h Hour, t time.Time) int { return h.Start.Compare(t) })
			if !found {
				out = slices.Insert(out, i, Hour{Start: start})
			}
			out[i].Booking = b
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func openedFrom(ctx context.Context, tx *sql.Tx, first int64) ([]Hour, error) {
	rows, err := tx.QueryContext(ctx, "SELECT start FROM times WHERE start >= ? ORDER BY start", first)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Hour{}
	for rows.Next() {
		var start int64
		if err := rows.Scan(&start); err != nil {
			return nil, err
		}
		out = append(out, Hour{Start: instant(start), Opened: true})
	}
	return out, rows.Err()
}
