package store

import (
	"context"
	"database/sql"
	"sync"
)

// waits are the open waits of one session. They share a channel, and the next
// change has a new one.
type waits struct {
	count   int
	changed chan struct{}
}

// Watch opens a wait of the session, which is contact until release is called.
// The channel is closed when a message is sent to the address the session holds
// or the session stops holding it. A caller reads the records after Watch, so
// that no change falls between.
func (s *Store) Watch(session Session) (changed <-chan struct{}, release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.open[session]
	if w == nil {
		w = &waits{changed: make(chan struct{})}
		s.open[session] = w
	}
	w.count++
	return w.changed, sync.OnceFunc(func() { s.release(session) })
}

// release closes one wait of the session; the last leaves the time on the address
// it holds. When the database fails that time is lost, and the address was last
// heard from when its records say.
func (s *Store) release(session Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.open[session]
	w.count--
	if w.count > 0 {
		return
	}
	delete(s.open, session)
	// The request that waited may be over, so its context is not used.
	ctx := context.Background()
	_ = s.d.Write(ctx, func(tx *sql.Tx) error { return heard(ctx, tx, session, s.cfg.Now().UnixMilli()) })
}

// tell closes the channel of the session's open waits. The caller holds mu.
func (s *Store) tell(session Session) {
	if w := s.open[session]; w != nil {
		close(w.changed)
		w.changed = make(chan struct{})
	}
}
