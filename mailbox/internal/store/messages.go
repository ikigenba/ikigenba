package store

import (
	"context"
	"database/sql"
	"strings"
)

// Send keeps the text as a message from the session's address to the one that to
// names, and returns that address and the message's number.
func (s *Store) Send(ctx context.Context, session Session, to, text string) (address string, number int64, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		from, err := held(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		id, a, holder, err := recipient(ctx, tx, session.User, to)
		if err != nil {
			return nil, err
		}
		address = a.String()
		if err := tx.QueryRowContext(ctx, "INSERT INTO messages (address, sender, sent, text) VALUES (?, ?, ?, ?) RETURNING number",
			id, from.address, now, text).Scan(&number); err != nil {
			return nil, err
		}
		return []Session{holder}, heard(ctx, tx, session, now)
	})
	if err != nil {
		return "", 0, err
	}
	return address, number, nil
}

// recipient finds the one address that to names, and the session that holds it,
// which has no ID when none does.
func recipient(ctx context.Context, tx *sql.Tx, user, to string) (id int64, a Address, holder Session, err error) {
	query, args := "SELECT id, name, host, COALESCE(session, ''), COALESCE(process, '') FROM addresses WHERE user = ? AND name = ? LIMIT 2", []any{user, to}
	if name, host, whole := strings.Cut(to, "@"); whole {
		query, args = "SELECT id, name, host, COALESCE(session, ''), COALESCE(process, '') FROM addresses WHERE user = ? AND name = ? AND host = ?", []any{user, name, host}
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, a, holder, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, a, holder, err
		}
		return 0, a, holder, ErrNoAddress
	}
	if err := rows.Scan(&id, &a.Name, &a.Host, &holder.ID, &holder.Process); err != nil {
		return 0, a, holder, err
	}
	if rows.Next() {
		return 0, a, holder, ErrAmbiguous
	}
	holder.User, holder.Host = user, a.Host
	return id, a, holder, rows.Err()
}

// Listen notes that the session waits, confirms the messages of its address up
// to the number confirm, none when it is 0, and returns the address.
func (s *Store) Listen(ctx context.Context, session Session, confirm int64) (address string, err error) {
	err = s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		h, err := held(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		if confirm != 0 {
			var sent bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM messages WHERE number = ? AND address = ?)", confirm, h.id).Scan(&sent); err != nil {
				return nil, err
			}
			if !sent {
				return nil, ErrConfirm
			}
		}
		address = h.address
		return nil, exec(ctx, tx, "UPDATE addresses SET state = ?, heard = ?, confirmed = ? WHERE id = ?",
			Listening, now, max(h.confirmed, confirm), h.id)
	})
	if err != nil {
		return "", err
	}
	return address, nil
}

// Unconfirmed returns the first BatchSize unconfirmed messages above the number
// after of the address, by number, while the session holds it.
func (s *Store) Unconfirmed(ctx context.Context, session Session, address string, after int64) ([]Message, error) {
	var messages []Message
	err := s.d.Read(ctx, func(tx *sql.Tx) error {
		h, err := held(ctx, tx, session)
		if err != nil {
			return err
		}
		if h.address != address {
			return ErrNoName
		}
		rows, err := tx.QueryContext(ctx, "SELECT number, sender, sent, text FROM messages WHERE address = ? AND number > ? ORDER BY number LIMIT ?",
			h.id, max(h.confirmed, after), BatchSize)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var m Message
			var sent int64
			if err := rows.Scan(&m.Number, &m.From, &sent, &m.Text); err != nil {
				return err
			}
			m.Sent = instant(sent)
			messages = append(messages, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, reached(err)
	}
	return messages, nil
}
