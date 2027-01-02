package store

import (
	"context"
	"database/sql"
	"errors"
)

// What a row of addresses still needs. Settle does all of one kind before the
// next, because the kinds build on each other.
const (
	settled = iota
	// The release before changed who holds the name.
	changed
	// Messages nobody confirmed are left of a holder that is gone.
	unread
	// Another name may differ from this one in case only.
	twin
)

// settlePage is how many records, or messages of one of them, Settle changes
// before it goes on to the next, and how many it changes in a transaction.
const settlePage = 100

// Settle makes the records whole that the release before wrote: it takes over
// the sessions that release holds, ends those it ended, deletes the unread
// messages of names nobody holds, leaves one of the sessions and names that
// differ in case only, and sends the exit signals all that causes. What it has
// done is marked with the records, so a run that was cut short is gone on with.
func (s *Store) Settle(ctx context.Context) error {
	for more := true; more; {
		if err := s.write(ctx, func(tx *sql.Tx, now int64) (_ []Session, err error) {
			more = true
			for i := 0; i < settlePage && more && err == nil; i++ {
				more, err = settleNext(ctx, tx, now)
			}
			return nil, err
		}); err != nil {
			return err
		}
	}
	return nil
}

// settleNext settles one record and says whether there was one.
func settleNext(ctx context.Context, tx *sql.Tx, now int64) (bool, error) {
	// The last heard from comes last, so that it is the last to lose an address.
	r, err := findRow(ctx, tx, selectRow+" WHERE a.todo > 0 ORDER BY a.todo, a.heard")
	if err != nil {
		return false, err
	}
	if r.todo == changed {
		return true, settleHolder(ctx, tx, r)
	}
	// Who is live is known from here on.
	var at Session
	var name string
	err = tx.QueryRowContext(ctx, "SELECT user, host, session, name FROM names INDEXED BY names_todo WHERE key IS NULL LIMIT 1").Scan(&at.User, &at.Host, &at.ID, &name)
	if err == nil {
		return true, settleID(ctx, tx, at, name)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	err = tx.QueryRowContext(ctx, "SELECT user, host, session, process FROM taken INDEXED BY taken_todo WHERE key IS NULL LIMIT 1").Scan(&at.User, &at.Host, &at.ID, &at.Process)
	if err == nil {
		return true, settleTaken(ctx, tx, at)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	switch r.todo {
	case unread:
		return true, settleUnread(ctx, tx, r)
	case twin:
		return true, settleTwin(ctx, tx, r)
	}
	told, err := deliver(ctx, tx, now, 1)
	return len(told) > 0, err
}

// settleID settles an id that the release before registered with the name and
// that holds none now. It has ended, also as the session without a name that this
// release held. Another spelling of it that is live has the name it holds.
func settleID(ctx context.Context, tx *sql.Tx, at Session, name string) error {
	if err := exec(ctx, tx, "DELETE FROM names WHERE user = ? AND host = ? AND session = ?", at.User, at.Host, at.ID); err != nil {
		return err
	}
	found, err := ofID(ctx, tx, at)
	if err != nil {
		return err
	}
	for _, l := range found {
		if l.box.user != "" {
			return call(ctx, tx, l.Session, l.box.name)
		}
		if l.ID == at.ID && l.Host == at.Host {
			if err := drop(ctx, tx, l); err != nil {
				return err
			}
		}
	}
	if isName(at.ID) {
		if err := lose(ctx, tx, at.User, at.ID, at.Host, at.ID, 0); err != nil {
			return err
		}
	}
	return exec(ctx, tx, "INSERT INTO names (user, host, session, name, key) VALUES (?, ?, ?, ?, ?)", at.User, at.Host, at.ID, name, fold(at.ID))
}

// settleTaken settles a note of the release before that the session was taken. It
// is out of date when another spelling of the session is live.
func settleTaken(ctx context.Context, tx *sql.Tx, at Session) error {
	if err := take(ctx, tx, at); err != nil {
		return err
	}
	_, err := caller(ctx, tx, at)
	if errors.Is(err, ErrTaken) {
		return nil
	}
	if err != nil {
		return err
	}
	return untake(ctx, tx, at)
}

// holding finds the row that the session id holds as the release before sees it.
func holding(ctx context.Context, tx *sql.Tx, s Session) (row, error) {
	return findRow(ctx, tx, selectRow+" WHERE a.user = ? AND a.host = ? AND a.session = ?", s.User, s.Host, s.ID)
}

// settleHolder takes over who holds the name of a row that the release before
// changed.
func settleHolder(ctx context.Context, tx *sql.Tx, r row) error {
	former, err := sessions(ctx, tx, selectLive+" WHERE s.mailbox = ?", r.id)
	if err != nil {
		return err
	}
	if err := follow(ctx, tx, former); err != nil {
		return err
	}
	if r.session == "" {
		// Who held it last is not recorded there.
		if err := lose(ctx, tx, r.user, r.name, r.host, nil, 0); err != nil {
			return err
		}
		return mark(ctx, tx, r.id, unread)
	}
	holder := Session{r.user, r.host, r.session, r.process}
	same, err := ofID(ctx, tx, holder)
	if err != nil {
		return err
	}
	for _, l := range same {
		if l.box.user != "" || l.Session == holder {
			continue
		}
		// When it has registered there since, its own row has to come first.
		there, err := holding(ctx, tx, l.Session)
		if err != nil {
			return err
		}
		if there.id != 0 && there.process == l.Process {
			return settleHolder(ctx, tx, there)
		}
	}
	if err := follow(ctx, tx, same); err != nil {
		return err
	}
	if same, err = ofID(ctx, tx, holder); err != nil {
		return err
	}
	own := live{Session: holder, box: r}
	var others []live
	for _, l := range same {
		if l.Session == holder {
			own = l
		} else {
			others = append(others, l)
		}
	}
	switch {
	case own.number == 0:
		err = tx.QueryRowContext(ctx, "INSERT INTO sessions (user, host, id, key, process, mailbox) VALUES (?, ?, ?, ?, ?, ?) RETURNING number",
			holder.User, holder.Host, holder.ID, fold(holder.ID), holder.Process, r.id).Scan(&own.number)
	case own.box.id != r.id:
		own.box, err = join(ctx, tx, own, r)
	}
	if err != nil {
		return err
	}
	own.box.todo = twin
	if err := mark(ctx, tx, own.box.id, twin); err != nil {
		return err
	}
	for _, other := range others {
		gone, stays := other, own
		if (other.ID != own.ID || other.Host != own.Host) && other.box.heard > own.box.heard {
			gone, stays = own, other
		}
		// Of one process, the two are one session, which lives on.
		if gone.Process != stays.Process {
			if err := take(ctx, tx, gone.Session); err != nil {
				return err
			}
		}
		if err := drop(ctx, tx, gone); err != nil || gone.number == own.number {
			return err
		}
	}
	if err := untake(ctx, tx, own.Session); err != nil {
		return err
	}
	return call(ctx, tx, own.Session, r.name)
}

// follow finds the sessions this release knew where the release before has them
// now, and ends those it has nowhere. One without a name is unknown there.
func follow(ctx context.Context, tx *sql.Tx, known []live) error {
	for _, l := range known {
		if l.box.user == "" || l.Session == (Session{l.box.user, l.box.host, l.box.session, l.box.process}) {
			continue
		}
		now, err := holding(ctx, tx, l.Session)
		if err != nil {
			return err
		}
		if now.id != 0 && now.process == l.Process {
			if err := exec(ctx, tx, "UPDATE sessions SET mailbox = ? WHERE number = ?", now.id, l.number); err != nil {
				return err
			}
			continue
		}
		if now.id != 0 {
			if err := take(ctx, tx, l.Session); err != nil {
				return err
			}
		}
		if err := over(ctx, tx, l); err != nil {
			return err
		}
	}
	return nil
}

// join makes one mailbox of the one that the session had without a name and the
// row r, which the release before gave it with one. The unread messages of either
// go to the other, which is r when the session confirmed something there, since
// that confirms what was sent to it earlier too, or when a message that is unread
// there would count as confirmed here.
func join(ctx context.Context, tx *sql.Tx, own live, r row) (row, error) {
	stays := r.confirmed > r.first
	if !stays {
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM messages WHERE address = ? AND number > ? AND number <= ?)", r.id, r.confirmed, own.box.confirmed).Scan(&stays); err != nil {
			return r, err
		}
	}
	if stays {
		if err := exec(ctx, tx, "UPDATE messages SET address = ? WHERE address = ? AND number > ?", r.id, own.box.id, own.box.confirmed); err != nil {
			return r, err
		}
		return r, exec(ctx, tx, "UPDATE sessions SET mailbox = ? WHERE number = ?", r.id, own.number)
	}
	if err := exec(ctx, tx, "UPDATE messages SET address = ? WHERE address = ? AND number > ?", own.box.id, r.id, r.confirmed); err != nil {
		return r, err
	}
	if err := hide(ctx, tx, r.id, settled); err != nil {
		return r, err
	}
	if err := hold(ctx, tx, own.box.id, own.Session, r.name, twin); err != nil {
		return r, err
	}
	if own.box.state == Listening {
		r.state = Listening
	}
	r.id = own.box.id
	return r, exec(ctx, tx, "UPDATE addresses SET state = ?, heard = ?, first = ? WHERE id = ?", r.state, r.heard, own.box.first, r.id)
}

// settleUnread deletes the unread messages of a row whose session is over, a page
// of them at a time.
func settleUnread(ctx context.Context, tx *sql.Tx, r row) error {
	result, err := tx.ExecContext(ctx, "DELETE FROM messages WHERE number IN (SELECT number FROM messages WHERE address = ? AND number > ? ORDER BY number LIMIT ?)", r.id, r.confirmed, settlePage)
	if err != nil {
		return err
	}
	deleted, err := result.RowsAffected()
	if err != nil || deleted == settlePage {
		return err
	}
	next := twin
	if r.user == "" {
		next = settled
	}
	return exec(ctx, tx, "UPDATE addresses SET first = confirmed, todo = ? WHERE id = ?", next, r.id)
}

// settleTwin leaves one of two names that differ in case only: a held one, or else
// the one last heard from. A session that loses its name by it lives on without
// one, or ends when its id cannot be an address.
func settleTwin(ctx context.Context, tx *sql.Tx, r row) error {
	other, err := findRow(ctx, tx, selectRow+" WHERE a.user = ? AND a.host = ? COLLATE NOCASE AND a.name = ? COLLATE NOCASE AND a.id <> ?", r.user, r.host, r.name, r.id)
	if err != nil {
		return err
	}
	if other.id == 0 {
		return mark(ctx, tx, r.id, settled)
	}
	loser := other
	if r.session == "" && other.session != "" || (r.session == "") == (other.session == "") && other.heard > r.heard {
		loser = r
	}
	if loser.session == "" || isName(loser.session) {
		return hide(ctx, tx, loser.id, settled)
	}
	found, err := sessions(ctx, tx, selectLive+" WHERE s.mailbox = ?", loser.id)
	if err != nil {
		return err
	}
	for _, l := range found {
		if err := over(ctx, tx, l); err != nil {
			return err
		}
	}
	return hide(ctx, tx, loser.id, unread)
}
