package store

import (
	"context"
	"database/sql"
	"errors"
	"math"
)

// Register makes the session live and the holder of the name, or of the one its
// host and id last had when name is empty, and returns its address. When another
// session holds that last one, held is its address and the session gets none.
func (s *Store) Register(ctx context.Context, session Session, name string) (address, held string, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) (ended []Session, err error) {
		found, err := ofID(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		var own live
		for _, l := range found {
			if l.Process == session.Process {
				own = l
			} else {
				ended = append(ended, l.Session)
			}
		}
		var at row
		if name != "" {
			at, err = named(ctx, tx, session.User, session.Host, name)
		} else if at, err = lastNamed(ctx, tx, session); err == nil {
			if at.session != "" && fold(at.session) != fold(session.ID) {
				if err := call(ctx, tx, session, at.name); err != nil {
					return nil, err
				}
				held, at = Address{Name: at.name, Host: at.host}.String(), row{}
			}
			name = at.name
		}
		if err != nil {
			return nil, err
		}
		if name == "" && !isName(session.ID) {
			return nil, ErrNeedsName
		}
		if at.session != "" && fold(at.session) != fold(session.ID) {
			if at.process != session.Process {
				return nil, &HeldError{at.session, at.process}
			}
			ended = append(ended, Session{session.User, at.host, at.session, at.process})
		}
		for _, e := range ended {
			l, err := caller(ctx, tx, e)
			if err != nil {
				return nil, err
			}
			if err := take(ctx, tx, l.Session); err != nil {
				return nil, err
			}
			if err := s.end(ctx, tx, l, now); err != nil {
				return nil, err
			}
		}
		if err := s.place(ctx, tx, own, session, name, at.id, now); err != nil {
			return nil, err
		}
		if err := exec(ctx, tx, "DELETE FROM taken WHERE user = ? AND host = ? COLLATE NOCASE AND key = ? AND process = ?",
			session.User, session.Host, fold(session.ID), session.Process); err != nil {
			return nil, err
		}
		own, err = caller(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		address = own.address()
		told, err := deliver(ctx, tx, now, math.MaxInt)
		return append(ended, told...), err
	})
	if err != nil {
		return "", "", err
	}
	return address, held, nil
}

// lastNamed finds the row of the name that the host and id last had. Spellings of
// an id that the release before told apart may have several.
func lastNamed(ctx context.Context, tx *sql.Tx, s Session) (row, error) {
	return findRow(ctx, tx, `SELECT `+rowColumns+` FROM names n INDEXED BY names_key CROSS JOIN addresses a ON a.user = n.user AND a.host = n.host COLLATE NOCASE AND a.name = n.name COLLATE NOCASE
		WHERE n.user = ? AND n.host = ? COLLATE NOCASE AND n.key = ? ORDER BY a.heard DESC`, s.User, s.Host, fold(s.ID))
}

// call notes the name that the session's host and id have last.
func call(ctx context.Context, tx *sql.Tx, s Session, name string) error {
	if err := exec(ctx, tx, "DELETE FROM names INDEXED BY names_key WHERE user = ? AND host = ? COLLATE NOCASE AND key = ?", s.User, s.Host, fold(s.ID)); err != nil {
		return err
	}
	return exec(ctx, tx, "INSERT OR REPLACE INTO names (user, host, session, name, key) VALUES (?, ?, ?, ?, ?)", s.User, s.Host, s.ID, name, fold(s.ID))
}

// place makes the session live, when own is not it yet, and lists it under the
// name, whose row is at when there is one and is held by no other. A session
// keeps its mailbox, so the row of a name it gives up is another one.
func (s *Store) place(ctx context.Context, tx *sql.Tx, own live, session Session, name string, at, now int64) error {
	box, state := own.box.id, own.box.state
	if own.number == 0 {
		box, state = at, Registered
		if box == 0 {
			if err := tx.QueryRowContext(ctx, `INSERT INTO addresses (user, name, host, state, heard, confirmed, todo)
				SELECT '', COALESCE(max(id), 0) + 1, '', ?, ?, 0, 0 FROM addresses RETURNING id`, state, now).Scan(&box); err != nil {
				return err
			}
		}
		if err := exec(ctx, tx, "INSERT INTO sessions (user, host, id, key, process, mailbox) VALUES (?, ?, ?, ?, ?, ?)",
			session.User, session.Host, session.ID, fold(session.ID), session.Process, box); err != nil {
			return err
		}
	} else if err := exec(ctx, tx, "UPDATE sessions SET host = ?, id = ? WHERE number = ?", session.Host, session.ID, own.number); err != nil {
		return err
	}
	if err := exec(ctx, tx, "UPDATE addresses SET state = ?, heard = ? WHERE id = ?", state, now, box); err != nil || name == "" {
		return err
	}
	if at != 0 && at != box {
		if err := hide(ctx, tx, at, settled); err != nil {
			return err
		}
	}
	if err := hold(ctx, tx, box, session, name, settled); err != nil {
		return err
	}
	if own.number != 0 {
		if err := exec(ctx, tx, "UPDATE addresses SET first = ? WHERE id = ?", own.box.first, box); err != nil {
			return err
		}
	}
	if err := call(ctx, tx, session, name); err != nil {
		return err
	}
	if own.box.user == "" || at == box {
		return nil
	}
	return s.giveUp(ctx, tx, own, at, now)
}

// giveUp lists the name the session had as ended, in the row at when there is one.
// An open wait was contact until now.
func (s *Store) giveUp(ctx context.Context, tx *sql.Tx, own live, at, now int64) error {
	last := own.box.heard
	if s.open[own.key()] != nil {
		last = now
	}
	if err := lose(ctx, tx, own.User, own.box.name, own.Host, own.ID, own.number); err != nil {
		return err
	}
	if at == 0 {
		return exec(ctx, tx, "INSERT INTO addresses (user, name, host, state, heard, confirmed, todo) VALUES (?, ?, ?, ?, ?, 0, 0)",
			own.User, own.box.name, own.Host, Ended, last)
	}
	return exec(ctx, tx, "UPDATE addresses SET user = ?, name = ?, host = ?, state = ?, heard = ? WHERE id = ?",
		own.User, own.box.name, own.Host, Ended, last, at)
}

// end ends the session and deletes its unread messages. The signals it causes are
// due. An open wait was contact until now.
func (s *Store) end(ctx context.Context, tx *sql.Tx, l live, now int64) error {
	if s.open[l.key()] != nil {
		if err := heard(ctx, tx, l, now); err != nil {
			return err
		}
	}
	if err := drop(ctx, tx, l); err != nil {
		return err
	}
	if err := exec(ctx, tx, "DELETE FROM messages WHERE address = ? AND number > ?", l.box.id, l.box.confirmed); err != nil {
		return err
	}
	return exec(ctx, tx, "UPDATE addresses SET first = confirmed, todo = ? WHERE id = ?", settled, l.box.id)
}

// End ends the session, or without an ID every session of its process. Ending
// none is no error.
func (s *Store) End(ctx context.Context, session Session) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		var ending []live
		var err error
		if session.ID == "" {
			ending, err = sessions(ctx, tx, selectLive+" WHERE s.user = ? AND s.process = ? AND s.host = ? COLLATE NOCASE", session.User, session.Process, session.Host)
		} else {
			ending = make([]live, 1)
			ending[0], err = caller(ctx, tx, session)
		}
		if errors.Is(err, ErrNoSession) || errors.Is(err, ErrTaken) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var ended []Session
		for _, l := range ending {
			if err := s.end(ctx, tx, l, now); err != nil {
				return nil, err
			}
			ended = append(ended, l.Session)
		}
		told, err := deliver(ctx, tx, now, math.MaxInt)
		return append(ended, told...), err
	})
}
