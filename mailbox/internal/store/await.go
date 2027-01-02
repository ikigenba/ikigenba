package store

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// waits are the open waits of one session. They share a channel, and the next
// change has a new one.
type waits struct {
	count   int
	changed chan struct{}
}

// Await opens a wait of the session, which is contact until release is called.
// The channel is closed when a message is kept for the session or it ends. A
// caller reads the records after Await, so that no change falls between.
func (s *Store) Await(session Session) (changed <-chan struct{}, release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.open[session.key()]
	if w == nil {
		w = &waits{changed: make(chan struct{})}
		s.open[session.key()] = w
	}
	w.count++
	return w.changed, sync.OnceFunc(func() { s.release(session) })
}

// release closes one wait of the session; the last leaves the time with the
// session if it is live. When the database fails that time is lost, and the
// session was last heard from when its records say.
func (s *Store) release(session Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.open[session.key()]
	w.count--
	if w.count > 0 {
		return
	}
	delete(s.open, session.key())
	// The request that waited may be over, so its context is not used.
	ctx := context.Background()
	_ = s.d.Write(ctx, func(tx *sql.Tx) error {
		l, err := caller(ctx, tx, session)
		if errors.Is(err, ErrNoSession) || errors.Is(err, ErrTaken) {
			return nil
		}
		if err != nil {
			return err
		}
		return heard(ctx, tx, l, s.cfg.Now().UnixMilli())
	})
}

// tell closes the channel of the session's open waits. The caller holds mu.
func (s *Store) tell(session Session) {
	if w := s.open[session.key()]; w != nil {
		close(w.changed)
		w.changed = make(chan struct{})
	}
}
