package store

import (
	"context"
	"database/sql"
	"strings"
)

// address is what a send or a watch gives: a name or an id, and a host or none.
type address struct{ label, host string }

func parse(to string) address {
	label, host, _ := strings.Cut(to, "@")
	return address{label, host}
}

// Send keeps the text as a message from the session to the one that to reaches,
// and returns that one's address and the message's number.
func (s *Store) Send(ctx context.Context, session Session, to, text string) (address string, number int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		from, err := caller(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		found, err := reach(ctx, tx, session.User, parse(to))
		switch {
		case err != nil:
			return nil, err
		case len(found) == 0:
			return nil, ErrNoAddress
		case len(found) > 1:
			return nil, ErrAmbiguous
		}
		address = found[0].address()
		if err := tx.QueryRowContext(ctx, "INSERT INTO messages (address, sender, sent, text) VALUES (?, ?, ?, ?) RETURNING number",
			found[0].box.id, from.address(), now, text).Scan(&number); err != nil {
			return nil, err
		}
		return []Session{found[0].Session}, heard(ctx, tx, from, now)
	})
	if err != nil {
		return "", 0, err
	}
	return address, number, nil
}

// Listen notes that the session waits and confirms its messages up to the number
// confirm, none when it is 0.
func (s *Store) Listen(ctx context.Context, session Session, confirm int64) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		l, err := caller(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		if confirm != 0 {
			var sent bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM messages WHERE number = ? AND address = ? AND number > ?)", confirm, l.box.id, l.box.first).Scan(&sent); err != nil {
				return nil, err
			}
			if !sent {
				return nil, ErrConfirm
			}
		}
		return nil, exec(ctx, tx, "UPDATE addresses SET state = ?, heard = ?, confirmed = ? WHERE id = ?",
			Listening, now, max(l.box.confirmed, confirm), l.box.id)
	})
}

// Unconfirmed returns the first BatchSize unconfirmed messages of the session
// above the number after, by number.
func (s *Store) Unconfirmed(ctx context.Context, session Session, after int64) (messages []Message, err error) {
	err = s.d.Read(ctx, func(tx *sql.Tx) error {
		l, err := caller(ctx, tx, session)
		if err != nil {
			return err
		}
		messages, err = collect(ctx, tx, scanMessage, "SELECT number, sender, sent, text, exit, COALESCE(exit_session, '') FROM messages WHERE address = ? AND number > ? ORDER BY number LIMIT ?",
			l.box.id, max(l.box.confirmed, after), BatchSize)
		return err
	})
	if err != nil {
		return nil, reached(err)
	}
	return messages, nil
}

func scanMessage(rows *sql.Rows, m *Message) error {
	var sent int64
	var watched sql.NullString
	var ended string
	if err := rows.Scan(&m.Number, &m.From, &sent, &m.Text, &watched, &ended); err != nil {
		return err
	}
	m.Sent = instant(sent)
	if watched.Valid {
		m.Exit = &Exit{watched.String, ended}
	}
	return nil
}
