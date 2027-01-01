package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// literal keeps GLOB from giving any character but * a meaning.
var literal = strings.NewReplacer("?", "[?]", "[", "[[]")

// holding is the address a session holds.
type holding struct {
	id, confirmed int64
	address       string
}

// held finds the address the session holds, or says why it holds none.
func held(ctx context.Context, tx *sql.Tx, s Session) (holding, error) {
	a := Address{Host: s.Host}
	var h holding
	err := tx.QueryRowContext(ctx, "SELECT id, confirmed, name FROM addresses WHERE user = ? AND host = ? AND session = ? AND process = ?",
		s.User, s.Host, s.ID, s.Process).Scan(&h.id, &h.confirmed, &a.Name)
	if errors.Is(err, sql.ErrNoRows) {
		var taken bool
		err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM taken WHERE user = ? AND host = ? AND session = ? AND process = ?)",
			s.User, s.Host, s.ID, s.Process).Scan(&taken)
		switch {
		case err != nil:
			return h, err
		case taken:
			return h, ErrTaken
		default:
			return h, ErrNoName
		}
	}
	h.address = a.String()
	return h, err
}

// Register makes the session the holder of the name, or of the one its host and
// id last had when name is empty, and returns the address.
func (s *Store) Register(ctx context.Context, session Session, name string) (address string, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		if name == "" {
			err := tx.QueryRowContext(ctx, "SELECT name FROM names WHERE user = ? AND host = ? AND session = ?",
				session.User, session.Host, session.ID).Scan(&name)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, ErrNoName
			}
			if err != nil {
				return nil, err
			}
		}
		address = Address{Name: name, Host: session.Host}.String()
		return s.register(ctx, tx, session, name, now)
	})
	if err != nil {
		return "", err
	}
	return address, nil
}

// register returns the sessions that lost their name by it.
func (s *Store) register(ctx context.Context, tx *sql.Tx, session Session, name string, now int64) ([]Session, error) {
	holder := Session{User: session.User, Host: session.Host}
	err := tx.QueryRowContext(ctx, "SELECT session, process FROM addresses WHERE user = ? AND name = ? AND host = ? AND session IS NOT NULL",
		session.User, name, session.Host).Scan(&holder.ID, &holder.Process)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil && holder == session {
		return nil, heard(ctx, tx, session, now)
	}
	var lost []Session
	if err == nil {
		lost = append(lost, holder)
		if err := exec(ctx, tx, "INSERT OR IGNORE INTO taken (user, host, session, process) VALUES (?, ?, ?, ?)",
			holder.User, holder.Host, holder.ID, holder.Process); err != nil {
			return nil, err
		}
	}
	// The same session id holds at most one other name, from whatever process.
	former := Session{User: session.User, Host: session.Host, ID: session.ID}
	err = tx.QueryRowContext(ctx, "SELECT process FROM addresses WHERE user = ? AND host = ? AND session = ? AND name <> ?",
		session.User, session.Host, session.ID, name).Scan(&former.Process)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		lost = append(lost, former)
		if err := s.end(ctx, tx, former, now); err != nil {
			return nil, err
		}
	}
	if err := exec(ctx, tx, `INSERT INTO addresses (user, name, host, state, heard, session, process, confirmed) VALUES (?, ?, ?, ?, ?, ?, ?, 0)
		ON CONFLICT (user, name, host) DO UPDATE SET state = excluded.state, heard = excluded.heard, session = excluded.session, process = excluded.process`,
		session.User, name, session.Host, Registered, now, session.ID, session.Process); err != nil {
		return nil, err
	}
	if err := exec(ctx, tx, "INSERT OR REPLACE INTO names (user, host, session, name) VALUES (?, ?, ?, ?)",
		session.User, session.Host, session.ID, name); err != nil {
		return nil, err
	}
	return lost, exec(ctx, tx, "DELETE FROM taken WHERE user = ? AND host = ? AND session = ? AND process = ?",
		session.User, session.Host, session.ID, session.Process)
}

// heard notes that the session was heard from, on the address it holds if any.
func heard(ctx context.Context, tx *sql.Tx, s Session, now int64) error {
	return exec(ctx, tx, "UPDATE addresses SET heard = ? WHERE user = ? AND host = ? AND session = ? AND process = ?",
		now, s.User, s.Host, s.ID, s.Process)
}

// end gives up the address the session holds. An open wait was contact until now.
func (s *Store) end(ctx context.Context, tx *sql.Tx, session Session, now int64) error {
	if s.open[session] != nil {
		if err := heard(ctx, tx, session, now); err != nil {
			return err
		}
	}
	return exec(ctx, tx, "UPDATE addresses SET state = ?, session = NULL, process = NULL WHERE user = ? AND host = ? AND session = ? AND process = ?",
		Ended, session.User, session.Host, session.ID, session.Process)
}

// End gives up the name the session holds, or without an ID those of every
// session of its process. Holding none is no error.
func (s *Store) End(ctx context.Context, session Session) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		ending := []Session{session}
		if session.ID == "" {
			var err error
			if ending, err = ofProcess(ctx, tx, session); err != nil {
				return nil, err
			}
		} else if _, err := held(ctx, tx, session); errors.Is(err, ErrNoName) || errors.Is(err, ErrTaken) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		for _, e := range ending {
			if err := s.end(ctx, tx, e, now); err != nil {
				return nil, err
			}
		}
		return ending, nil
	})
}

// ofProcess returns the sessions of one process that hold a name.
func ofProcess(ctx context.Context, tx *sql.Tx, s Session) ([]Session, error) {
	rows, err := tx.QueryContext(ctx, "SELECT session FROM addresses WHERE user = ? AND host = ? AND process = ?", s.User, s.Host, s.Process)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var sessions []Session
	for rows.Next() {
		if err := rows.Scan(&s.ID); err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	return sessions, rows.Err()
}

// List returns the first limit of the user's addresses that match the filter and
// come after the given one, by name and then host, and whether more do.
func (s *Store) List(ctx context.Context, user string, f Filter, after Address, limit int) (addresses []Address, more bool, err error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := s.cfg.Now()
	silence := now.Add(-s.cfg.Silent).UnixMilli()
	err = s.d.Read(ctx, func(tx *sql.Tx) error {
		// The query has no LIMIT because only the store knows the open waits: it
		// gives a row at a time, in the order of an index, until the page is full.
		rows, err := tx.QueryContext(ctx, `SELECT name, host, state, heard, COALESCE(session, ''), COALESCE(process, '') FROM addresses
			WHERE user = @user AND (name, host) > (@name, @host)
			AND (@onHost = '' OR host = @onHost) AND (@pattern = '' OR name GLOB @pattern)
			AND (@state = '' OR state = @state OR (@state = @silent AND state <> @ended AND heard <= @silence))
			ORDER BY name, host`,
			sql.Named("user", user), sql.Named("name", after.Name), sql.Named("host", after.Host),
			sql.Named("onHost", f.Host), sql.Named("pattern", literal.Replace(f.Name)),
			sql.Named("state", f.State), sql.Named("silent", Silent), sql.Named("ended", Ended), sql.Named("silence", silence))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var a Address
			var last int64
			holder := Session{User: user}
			if err := rows.Scan(&a.Name, &a.Host, &a.State, &last, &holder.ID, &holder.Process); err != nil {
				return err
			}
			holder.Host = a.Host
			a.LastHeard = instant(last)
			switch {
			case a.State == Ended:
			case s.open[holder] != nil:
				a.LastHeard = now.UTC()
			case last <= silence:
				a.State = Silent
			}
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
		return nil, false, reached(err)
	}
	return addresses, more, nil
}
