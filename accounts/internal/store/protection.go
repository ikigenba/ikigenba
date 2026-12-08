package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ikigenba/ikigenba/accounts/internal/valid"
)

// Protection identifies the account and the identities that may protect its files.
type Protection struct {
	Account, Host     string
	GID, ProtectedUID int64
}

// ProtectionAs reads the active actor's account and protected identity.
func (s *Store) ProtectionAs(ctx context.Context, actor string) (Protection, error) {
	return read(ctx, &s.recordReader, actor != "", func(q query) (Protection, error) {
		var p Protection
		err := q.row("SELECT a.slug, a.host, a.gid, a.protected_uid FROM ssh_users u JOIN accounts a ON a.slug = u.account"+
			activeUser+" AND u.name = ?", UserActive, AccountRemoving, actor).
			Scan(&p.Account, &p.Host, &p.GID, &p.ProtectedUID)
		if errors.Is(err, sql.ErrNoRows) {
			return Protection{}, ErrNotActive
		}
		p.ProtectedUID = usableProtectedUID(p.Account, p.ProtectedUID)
		return p, err
	})
}

func usableProtectedUID(slug string, uid int64) int64 {
	if len(slug) > valid.MaxNewSlug {
		return 0
	}
	return uid
}
