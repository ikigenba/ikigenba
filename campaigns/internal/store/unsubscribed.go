package store

import (
	"context"
	"database/sql"
	"net/mail"
	"strings"
	"time"
)

// Unsubscribed is an address on the do-not-mail list.
type Unsubscribed struct {
	Address string
	Added   time.Time
}

// ValidAddress accepts one bare email address in printable ASCII.
func ValidAddress(s string) bool {
	if len(s) > 254 || strings.Count(s, "@") != 1 {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x21 || s[i] > 0x7E {
			return false
		}
	}
	_, domain, _ := strings.Cut(s, "@")
	if len(domain) < 3 || !strings.Contains(domain[1:len(domain)-1], ".") {
		return false
	}
	a, e := mail.ParseAddress(s)
	return e == nil && a.Name == "" && a.Address == s
}

// Unsubscribe puts an address on the do-not-mail list, or leaves the one it holds.
func (s *Store) Unsubscribe(ctx context.Context, address string) error {
	return s.run(ctx, true, func(tx *sql.Tx) error {
		address := strings.TrimSpace(address)
		if !ValidAddress(address) {
			return ErrInvalid
		}
		return exec(ctx, tx, "INSERT INTO unsubscribed(address,added)VALUES(?,?) ON CONFLICT(address) DO NOTHING", strings.ToLower(address), rfc(s.stamp()))
	})
}

// IsUnsubscribed reports whether an address is on the do-not-mail list.
func (s *Store) IsUnsubscribed(ctx context.Context, address string) (bool, error) {
	return result(ctx, s, false, func(tx *sql.Tx) (bool, error) {
		found, e := keys(ctx, tx, "SELECT address FROM unsubscribed WHERE address=?", strings.ToLower(strings.TrimSpace(address)))
		return len(found) > 0, e
	})
}

// ListUnsubscribed reads the do-not-mail list, latest added first.
func (s *Store) ListUnsubscribed(ctx context.Context, added, address string, n int) ([]Unsubscribed, error) {
	return result(ctx, s, false, func(tx *sql.Tx) ([]Unsubscribed, error) {
		if n < 1 {
			return nil, ErrUnreachable
		}
		if address == "" {
			return query[Unsubscribed](ctx, tx, "SELECT address,added FROM unsubscribed ORDER BY added DESC,address DESC LIMIT ?", n)
		}
		return query[Unsubscribed](ctx, tx, "SELECT address,added FROM unsubscribed WHERE (added,address)<(?,?) ORDER BY added DESC,address DESC LIMIT ?", added, address, n)
	})
}
