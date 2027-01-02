package store

import (
	"context"
	"database/sql"
	"strings"
)

// literal keeps GLOB from giving any character but * a meaning.
var literal = strings.NewReplacer("?", "[?]", "[", "[[]")

// List returns the first limit of the user's addresses that match the filter and
// come after the given one, by what stands before the @, then host, then session,
// and whether more do.
func (s *Store) List(ctx context.Context, user string, f Filter, after Address, limit int) (addresses []Address, more bool, err error) {
	before := after.Name
	if before == "" {
		before = after.Session
	}
	err = s.read(ctx, func(tx *sql.Tx, now, silence int64) error {
		// The query has no LIMIT because only the store knows the open waits: it
		// gives a row at a time, in the order of two indexes, until the page is full.
		rows, err := tx.QueryContext(ctx, `SELECT name, host, COALESCE(session, '') AS holder, state, heard, COALESCE(process, ''), TRUE FROM addresses
			WHERE user = @user AND (name, host) >= (@before, @host) AND (name, host, COALESCE(session, '')) > (@before, @host, @session)
			AND (@onHost = '' OR host = @onHost COLLATE NOCASE) AND (@pattern = '' OR lower(name) GLOB @pattern)
			AND (@state = '' OR state = @state OR (@state = @silent AND state <> @ended AND heard <= @silence))
			UNION ALL SELECT s.id, s.host, s.id, a.state, a.heard, s.process, FALSE FROM sessions s CROSS JOIN addresses a ON a.id = s.mailbox
			WHERE @all AND a.user = '' AND s.user = @user AND (s.id, s.host) >= (@before, @host) AND (s.id, s.host, s.id) > (@before, @host, @session)
			AND (@onHost = '' OR s.host = @onHost COLLATE NOCASE) AND (@pattern = '' OR lower(s.id) GLOB @pattern)
			AND (@state = '' OR a.state = @state OR (@state = @silent AND a.heard <= @silence))
			ORDER BY 1, 2, 3`,
			sql.Named("user", user), sql.Named("before", before), sql.Named("host", after.Host), sql.Named("session", after.Session),
			sql.Named("onHost", f.Host), sql.Named("pattern", literal.Replace(fold(f.Name))), sql.Named("all", f.All),
			sql.Named("state", f.State), sql.Named("silent", Silent), sql.Named("ended", Ended), sql.Named("silence", silence))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			a := Address{}
			var last int64
			var process string
			var isNamed bool
			if err := rows.Scan(&a.Name, &a.Host, &a.Session, &a.State, &last, &process, &isNamed); err != nil {
				return err
			}
			if !isNamed {
				a.Name = ""
			}
			s.present(&a, Session{user, a.Host, a.Session, process}, last, now, silence)
			if f.State != "" && a.State != f.State {
				continue
			}
			if len(addresses) == limit {
				more = true
				return nil
			}
			addresses = append(addresses, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, false, err
	}
	return addresses, more, nil
}

// Matches returns the addresses of the live sessions that hold the name to on any
// host, or when there are none of those that have it as their id, by host: the
// first limit on a host after the given one, and whether more follow.
func (s *Store) Matches(ctx context.Context, user, to, after string, limit int) (addresses []Address, more bool, err error) {
	err = s.read(ctx, func(tx *sql.Tx, now, silence int64) error {
		var isNamed bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM addresses WHERE user = ? AND name = ? COLLATE NOCASE AND session IS NOT NULL)", user, to).Scan(&isNamed); err != nil {
			return err
		}
		query := selectLive + " WHERE s.user = ? AND s.key = ? AND s.host > ? ORDER BY s.host LIMIT ?"
		if isNamed {
			query = selectLive + " WHERE a.user = ? AND a.name = ? COLLATE NOCASE AND a.session IS NOT NULL AND a.host > ? ORDER BY a.host LIMIT ?"
		}
		found, err := sessions(ctx, tx, query, user, fold(to), after, limit+1)
		if err != nil {
			return err
		}
		if more = len(found) > limit; more {
			found = found[:limit]
		}
		for _, l := range found {
			a := Address{Host: l.Host, Session: l.ID, State: l.box.state}
			if l.box.user != "" {
				a.Name = l.box.name
			}
			s.present(&a, l.Session, l.box.heard, now, silence)
			addresses = append(addresses, a)
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return addresses, more, nil
}

// read runs fn in a read transaction while the open waits stand still, giving it
// the time now and that from which on a session is not silent.
func (s *Store) read(ctx context.Context, fn func(tx *sql.Tx, now, silence int64) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.cfg.Now()
	return reached(s.d.Read(ctx, func(tx *sql.Tx) error { return fn(tx, now.UnixMilli(), now.Add(-s.cfg.Silent).UnixMilli()) }))
}

// present fills in the time an address was last heard from, at which an open wait
// of its holder has it now, and makes one unheard for long silent.
func (s *Store) present(a *Address, holder Session, last, now, silence int64) {
	a.LastHeard = instant(last)
	switch {
	case a.State == Ended:
	case s.open[holder.key()] != nil:
		a.LastHeard = instant(now)
	case last <= silence:
		a.State = Silent
	}
}
