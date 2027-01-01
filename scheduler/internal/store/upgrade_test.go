package store_test

import (
	"database/sql"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/store"
)

// block is what the release before and this one both have to give of a booking.
type block struct {
	Start, HoldEnds                time.Time
	State                          string
	Name, Email, Phone, Note, Zone string
	Link, Fix, MeetURL             string
}

func blockOf(b store.Booking) block {
	return block{
		Start: b.Start, HoldEnds: b.HoldEnds, State: b.State,
		Name: b.Name, Email: b.Email, Phone: b.Phone, Note: b.Note, Zone: b.Zone,
		Link: b.Link, Fix: b.Fix, MeetURL: b.MeetURL,
	}
}

// before returns the migrations the release before has.
func before(t *testing.T) fs.FS {
	t.Helper()
	files := must(fs.Glob(scheduler.Migrations(), "*.sql"))(t)
	earlier := fstest.MapFS{}
	for _, name := range files {
		if name < "0010" {
			earlier[name] = &fstest.MapFile{Data: must(fs.ReadFile(scheduler.Migrations(), name))(t)}
		}
	}
	eq(t, len(earlier), 9)
	return earlier
}

// The rows the release before writes: an hour, a hold, and what it then makes of
// one. ?1 is the booking's id, ?2 the time of the change and ?3 another start.
const (
	rowHour = "INSERT INTO times (start) VALUES (?) ON CONFLICT DO NOTHING"
	rowHold = `INSERT INTO bookings (id, link, fix, start, state, live, hold_ends, event, reminded, name, email, email_key, phone, note, zone, tracking, corrects)
		VALUES (?1, 'link-of-' || ?1, 'fix-of-' || ?1, ?2, 'held', 1, ?3, 0, 0, 'Dana of ' || ?1, ?1 || '@Example.com', ?1 || '@example.com', '+1 555 ' || ?1, 'the note' || char(10) || 'of ' || ?1, 'Asia/Tokyo', 'madeupcodemadeupcodemade22', nullif(?4, ''))`

	rowMarked    = "UPDATE bookings SET event = 1 WHERE id = ?1"
	rowUnmarked  = "UPDATE bookings SET event = 0 WHERE id = ?1"
	rowWithdrawn = "UPDATE bookings SET withdrawn = 1 WHERE id = ?1"
	rowScheduled = "UPDATE bookings SET state = 'scheduled', meet_url = 'https://meet.example.com/of-' || ?1, confirmed = ?2 WHERE id = ?1"
	rowReminded  = "UPDATE bookings SET reminded = 1, starting_attempts = 1, starting_sent = 1 WHERE id = ?1"
	rowBegun     = "UPDATE bookings SET live = 0 WHERE id = ?1"
	rowExpired   = "UPDATE bookings SET state = 'expired', live = 0 WHERE id = ?1"
	rowCancelled = "UPDATE bookings SET was_scheduled = (state = 'scheduled'), state = 'cancelled', live = 0, cancelled = ?2 WHERE id = ?1"
	rowTaken     = "UPDATE bookings SET taken = 1 WHERE id = ?1"
	rowMoved     = "UPDATE bookings SET moved = ?3, told_start = NULL WHERE id = ?1"
	rowMovedAt   = "UPDATE bookings SET moved_at = ?2 WHERE id = ?1 AND moved_at IS NULL"
	rowFollowed  = "UPDATE bookings SET start = moved, moved = NULL, followed = 1, reminded = 0, starting_attempts = 0, starting_unknown = 0, starting_sent = 0 WHERE id = ?1"
	// It kept bookings of releases that had no fix and no Meet link of a call's own.
	rowOlder = "UPDATE bookings SET fix = NULL, meet_url = NULL, tracking = NULL, confirmed = NULL WHERE id = ?1"
)

// The statements with which the release before reads its opened hours and its
// bookings.
const (
	readHours    = "SELECT start FROM times WHERE start >= ? ORDER BY start"
	readBookings = "SELECT id, link, coalesce(fix, ''), start, state, hold_ends, name, email, phone, note, zone, event, taken, not_sent, moved, moved_at, coalesce(meet_url, ''), coalesce(tracking, '') FROM bookings "
	readListed   = "WHERE start >= ? AND (state IN ('held', 'scheduled') OR event = 1) ORDER BY start, hold_ends, state, was_scheduled, taken, id"
)

// recorded fills the database, which has the schema of the release before, with
// what that release writes, and returns its opened hours and, by their ids, its
// bookings as they are to be found.
func (f *fixture) recorded() (opened []time.Time, blocks map[string]block) {
	f.t.Helper()
	blocks = map[string]block{}
	ok(f.t, f.d.Write(f.t.Context(), func(tx *sql.Tx) error {
		for _, hour := range []int{-90, 0, 1, 20} { // one gone by, one held, one scheduled and one free
			opened = append(opened, noon.Add(time.Duration(hour)*time.Hour))
			if _, err := tx.Exec(rowHour, opened[len(opened)-1].UnixMilli()); err != nil {
				return err
			}
		}
		for _, b := range []struct {
			id       string
			hour     int // of its start, after noon
			made     time.Duration
			state    string
			corrects string
			then     []string
		}{
			{"held", 0, 0, store.Held, "", nil},
			{"tried", 2, time.Hour, store.Held, "", []string{rowMarked}},
			{"withdrawn", 3, 0, store.Held, "", []string{rowMarked, rowWithdrawn, rowUnmarked}},
			{"ended", 4, store.HoldFor, store.Expired, "", []string{rowMarked}},
			{"put-away", 5, 9 * time.Hour, store.Expired, "", []string{rowExpired}},
			{"call", 1, time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled}},
			{"reminded", 6, time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled, rowReminded}},
			{"older-call", 7, time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled, rowOlder}},
			{"older-hold", 8, time.Hour, store.Held, "", []string{rowOlder}},
			{"moved", 9, time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled, rowMoved, rowMovedAt}},
			{"moved-before", 10, time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled, rowMoved}},
			{"followed", 11, time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled, rowReminded, rowMoved, rowMovedAt, rowFollowed}},
			{"over", -90, 30 * time.Hour, store.Scheduled, "", []string{rowMarked, rowScheduled, rowReminded, rowBegun}},
			{"called-off", 12, time.Hour, store.Cancelled, "", []string{rowMarked, rowScheduled, rowCancelled}},
			{"given-up", 12, time.Hour, store.Cancelled, "", []string{rowCancelled}},
			{"mistyped", 13, time.Hour, store.Cancelled, "", []string{rowCancelled}},
			{"corrected", 13, 0, store.Held, "mistyped", nil},
			{"taken", 14, time.Hour, store.Cancelled, "", []string{rowCancelled, rowTaken}},
		} {
			start := noon.Add(time.Duration(b.hour) * time.Hour)
			ends := f.now.Add(store.HoldFor - b.made)
			if _, err := tx.Exec(rowHold, b.id, start.UnixMilli(), ends.UnixMilli(), b.corrects); err != nil {
				return err
			}
			elsewhere := start.Add(100 * time.Hour)
			for _, q := range b.then {
				if _, err := tx.Exec(q, b.id, f.now.Add(-time.Minute).UnixMilli(), elsewhere.UnixMilli()); err != nil {
					return err
				}
			}
			want := block{
				Start: start, HoldEnds: ends, State: b.state,
				Name: "Dana of " + b.id, Email: b.id + "@Example.com", Phone: "+1 555 " + b.id, Note: "the note\nof " + b.id, Zone: "Asia/Tokyo",
				Link: "link-of-" + b.id, Fix: "fix-of-" + b.id,
			}
			if slices.Contains(b.then, rowScheduled) {
				want.MeetURL = "https://meet.example.com/of-" + b.id
			}
			if slices.Contains(b.then, rowOlder) {
				want.Fix, want.MeetURL = "", ""
			}
			if slices.Contains(b.then, rowFollowed) {
				want.Start = elsewhere
			}
			blocks[b.id] = want
		}
		return nil
	}))
	return opened, blocks
}

// stands says whether a booking takes its hour.
func (b block) stands() bool { return b.State == store.Held || b.State == store.Scheduled }

// R-AKBZ-J7JI
func TestAfterAnUpgrade(t *testing.T) {
	f := newFixture(t)
	f.path += ".before"
	f.reopen(before(t))
	opened, blocks := f.recorded()
	f.reopen(scheduler.Migrations())

	var open []time.Time
	listed := map[string]block{}
	for _, h := range must(f.Hours(t.Context(), time.Unix(0, 0)))(t) {
		if h.Opened {
			open = append(open, h.Start)
		}
		if h.Booking != nil {
			eq(t, h.Start, h.Booking.Start)
			listed[h.Booking.ID] = blockOf(*h.Booking)
		}
	}
	eq(t, open, opened)
	standing := map[string]block{}
	for id, want := range blocks {
		b := must(f.ByID(t.Context(), id))(t)
		eq(t, blockOf(b), want)
		eq(t, b.Minutes, 60)
		eq(t, must(f.ByLink(t.Context(), want.Link))(t), b)
		if want.Fix != "" {
			eq(t, must(f.ByFix(t.Context(), want.Fix))(t), b)
		}
		if want.stands() {
			standing[id] = want
		}
	}
	eq(t, listed, standing)
}

// readBefore reads bookings as the release before does. Its code judges whether a
// hold has ended by HoldEnds, and so does this.
func (f *fixture) readBefore(where string, arg any) map[string]block {
	f.t.Helper()
	found := map[string]block{}
	ok(f.t, f.d.Read(f.t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.Query(readBookings+where, arg)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, tracking string
			var b block
			var start, ends int64
			var event, taken, notSent bool
			var moved, movedAt sql.NullInt64
			if err := rows.Scan(&id, &b.Link, &b.Fix, &start, &b.State, &ends, &b.Name, &b.Email, &b.Phone, &b.Note, &b.Zone, &event, &taken, &notSent, &moved, &movedAt, &b.MeetURL, &tracking); err != nil {
				return err
			}
			b.Start, b.HoldEnds = time.UnixMilli(start).UTC(), time.UnixMilli(ends).UTC()
			if b.State == store.Held && !b.HoldEnds.After(f.now) {
				b.State = store.Expired
			}
			found[id] = b
		}
		return rows.Err()
	}))
	return found
}

// R-5B5D-Y92J
func TestAfterGoingBack(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.path += ".before"
	f.reopen(before(t))
	opened, blocks := f.recorded()
	f.reopen(scheduler.Migrations())
	minutes := map[string]int{}
	for id := range blocks {
		minutes[id] = 60
	}
	// record notes how a booking is to be found.
	record := func(b store.Booking, state string, length int) {
		b.State = state
		blocks[b.ID], minutes[b.ID] = blockOf(b), length
	}
	hour := func(n int) time.Time { return noon.Add(time.Duration(n) * time.Hour) }
	hold := func(name string, start time.Time) store.Booking {
		t.Helper()
		opened = append(opened, start)
		return f.hold(request(name+"@example.com", start))
	}
	schedule := func(b store.Booking, meetURL string) store.Booking {
		t.Helper()
		must(f.Mark(ctx, b.ID))(t)
		must(f.Schedule(ctx, b.ID, meetURL, store.Unknown))(t)
		b.MeetURL = meetURL
		return b
	}
	change := func(b store.Booking, start time.Time, length int) store.Booking {
		t.Helper()
		must(f.Change(ctx, b.ID, start, length))(t)
		b.Start = start
		return b
	}
	const link = "https://meet.example.com/abc-defg-hij"

	// The release before had noted moves of these two.
	record(change(must(f.ByID(ctx, "moved"))(t), hour(30), 90), store.Scheduled, 90)
	record(change(must(f.ByID(ctx, "moved-before"))(t), hour(10), 120), store.Scheduled, 120)

	record(hold("put-away-here", hour(40)), store.Expired, 60)
	record(schedule(hold("soon", f.now.Add(3*time.Hour)), link), store.Scheduled, 60)
	f.now = f.now.Add(time.Hour)
	tried := hold("ended-here", hour(41))
	must(f.Mark(ctx, tried.ID))(t)
	record(tried, store.Expired, 60)
	f.now = f.now.Add(time.Hour)
	for id, b := range blocks {
		if b.State == store.Held && !b.HoldEnds.After(f.now) {
			b.State = store.Expired
			blocks[id] = b
		}
	}
	record(hold("held-here", hour(42)), store.Held, 60)
	record(schedule(hold("call-here", hour(43)), link), store.Scheduled, 60)
	record(schedule(hold("linkless", hour(44)), ""), store.Scheduled, 60)
	record(change(schedule(hold("longer", hour(45)), link), hour(45), 90), store.Scheduled, 90)
	record(change(schedule(hold("moved-here", hour(47)), link), hour(-2), 30), store.Scheduled, 30)
	off := change(schedule(hold("called-off-here", hour(48)), link), hour(49), 150)
	must(f.Cancel(ctx, off.ID, true))(t)
	record(off, store.Cancelled, 150)
	given := hold("given-up-here", hour(53))
	must(f.Cancel(ctx, given.ID, false))(t)
	record(given, store.Cancelled, 60)
	mistyped := hold("mistyped-here", hour(54))
	r := request("corrected-here@example.com", hour(54))
	r.Fix = mistyped.Fix
	record(must(f.Hold(ctx, r))(t), store.Held, 60)
	record(mistyped, store.Cancelled, 60)
	must(f.Close(ctx, []time.Time{hour(42)}))(t)
	opened = slices.DeleteFunc(opened, hour(42).Equal)
	slices.SortFunc(opened, time.Time.Compare)
	opened = slices.Compact(opened)

	// One hold then ends by the clock alone, and one call begins.
	f.now = f.now.Add(time.Hour)
	f.reopen(before(t))
	var open []time.Time
	ok(t, f.d.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(readHours, 0)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var start int64
			if err := rows.Scan(&start); err != nil {
				return err
			}
			open = append(open, time.UnixMilli(start).UTC())
		}
		return rows.Err()
	}))
	eq(t, open, opened)
	listed := f.readBefore(readListed, 0)
	for id, want := range blocks {
		one := map[string]block{id: want}
		eq(t, f.readBefore("WHERE id = ?", id), one)
		eq(t, f.readBefore("WHERE link = ?", want.Link), one)
		if want.Fix != "" {
			eq(t, f.readBefore("WHERE fix = ?", want.Fix), one)
		}
		if want.stands() {
			eq(t, listed[id], want)
		}
	}

	f.reopen(scheduler.Migrations())
	for id, want := range minutes {
		eq(t, must(f.ByID(ctx, id))(t).Minutes, want)
	}
}
