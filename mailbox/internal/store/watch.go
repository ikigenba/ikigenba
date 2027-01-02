package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Watch has the session sent one exit signal when the session that to reaches
// ends, or at once when it reaches none.
func (s *Store) Watch(ctx context.Context, session Session, to string) error {
	return s.write(ctx, func(tx *sql.Tx, now int64) ([]Session, error) {
		watcher, err := caller(ctx, tx, session)
		if err != nil {
			return nil, err
		}
		at := parse(to)
		found, err := reach(ctx, tx, session.User, at)
		if err != nil {
			return nil, err
		}
		if len(found) > 1 {
			return nil, ErrAmbiguous
		}
		if err := heard(ctx, tx, watcher, now); err != nil {
			return nil, err
		}
		if len(found) == 0 {
			exit, err := lastAt(ctx, tx, session.User, to, at)
			if err != nil {
				return nil, err
			}
			return []Session{session}, signal(ctx, tx, watcher, exit, now)
		}
		// An id is spelled as registered too, and a name wins over an equal id.
		watched := Address{Host: found[0].Host, Session: found[0].ID}
		if found[0].box.user != "" && fold(found[0].box.name) == fold(at.label) {
			watched.Name = found[0].box.name
		}
		return nil, exec(ctx, tx, "INSERT OR IGNORE INTO watches (watcher, watched, address, named) VALUES (?, ?, ?, ?)",
			watcher.number, found[0].number, watched.String(), watched.Name != "")
	})
}

// lastAt tells of the session that last lost the address, which is given back as
// it is when none ever had it. The id is there only when that session has ended.
func lastAt(ctx context.Context, tx *sql.Tx, user, to string, at address) (Exit, error) {
	query, args := "SELECT label, host, CASE WHEN EXISTS (SELECT 1 FROM sessions s WHERE s.number = holder) THEN '' ELSE COALESCE(session, '') END FROM lost WHERE user = ? AND label = ? COLLATE NOCASE", []any{user, at.label}
	if at.host != "" {
		query, args = query+" AND host = ? COLLATE NOCASE", append(args, at.host)
	}
	var last Address
	var exit Exit
	err := tx.QueryRowContext(ctx, query+" ORDER BY number DESC LIMIT 1", args...).Scan(&last.Name, &last.Host, &exit.Session)
	if errors.Is(err, sql.ErrNoRows) {
		return Exit{Address: to}, nil
	}
	if err != nil || exit.Session == "" {
		return Exit{Address: last.String()}, err
	}
	ended, err := registered(ctx, tx, Session{User: user, Host: last.Host, ID: exit.Session})
	return Exit{last.String(), ended.ID}, err
}

// signal keeps an exit signal as a message of the watcher.
func signal(ctx context.Context, tx *sql.Tx, watcher live, exit Exit, now int64) error {
	text := fmt.Sprintf(ExitUnknown, exit.Address)
	ended := sql.NullString{String: exit.Session, Valid: exit.Session != ""}
	if ended.Valid {
		text = fmt.Sprintf(ExitText, exit.Address, exit.Session)
	}
	return exec(ctx, tx, "INSERT INTO messages (address, sender, sent, text, exit, exit_session) VALUES (?, ?, ?, ?, ?, ?)",
		watcher.box.id, Address{Name: Service, Host: watcher.Host}.String(), now, text, exit.Address, ended)
}

// deliver sends the signals of the watches whose session has ended, limit of them
// at most, and returns the watchers. Each watch is over with its signal.
func deliver(ctx context.Context, tx *sql.Tx, now int64, limit int) ([]Session, error) {
	var told []Session
	for len(told) < limit {
		var watcher, watched int64
		var exit Exit
		err := tx.QueryRowContext(ctx, "SELECT watcher, watched, address, session FROM watches WHERE session IS NOT NULL LIMIT 1").Scan(&watcher, &watched, &exit.Address, &exit.Session)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, err
		}
		found, err := sessions(ctx, tx, selectLive+" WHERE s.number = ?", watcher)
		if err != nil {
			return nil, err
		}
		for _, l := range found {
			if err := signal(ctx, tx, l, exit, now); err != nil {
				return nil, err
			}
			told = append(told, l.Session)
		}
		if err := exec(ctx, tx, "DELETE FROM watches WHERE watcher = ? AND watched = ?", watcher, watched); err != nil {
			return nil, err
		}
	}
	return told, nil
}
