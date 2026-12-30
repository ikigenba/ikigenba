package links

import (
	"net/netip"
	"strings"
	"sync"
	"time"
)

// What is written of unknown codes: so many in a window from one address and
// so many in all.
const (
	UnknownWindow     = time.Hour
	UnknownPerAddress = 20
	UnknownOverall    = 500
)

// Limiter counts the unknown codes let through in the current window. It holds
// at most UnknownOverall addresses.
type Limiter struct {
	now    func() time.Time
	mu     sync.Mutex
	began  time.Time
	total  int
	counts map[string]int
}

// NewLimiter returns a limiter whose first window begins at its first call.
func NewLimiter(now func() time.Time) *Limiter {
	return &Limiter{now: now}
}

// Allow reports whether one more unknown code from the address may be written,
// and counts it when it may.
func (l *Limiter) Allow(address string) bool {
	key := addressKey(address)
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if l.counts == nil || now.Sub(l.began) >= UnknownWindow {
		l.began, l.total, l.counts = now, 0, make(map[string]int)
	}
	if l.total >= UnknownOverall || l.counts[key] >= UnknownPerAddress {
		return false
	}
	l.total++
	l.counts[key]++
	return true
}

// addressKey makes the addresses of one IPv6 /64 one, since a visitor may
// have a whole /64.
func addressKey(address string) string {
	addr, err := netip.ParseAddr(address)
	if err != nil {
		// A copy, so that the request's headers are not kept with it.
		return strings.Clone(address)
	}
	if addr.Is6() {
		return netip.PrefixFrom(addr.WithZone(""), 64).Masked().String()
	}
	return addr.String()
}
