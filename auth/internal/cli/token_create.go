package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/auth"
	"github.com/ikigenba/ikigenba/auth/internal/store"
)

func runTokenCreate(ctx context.Context, p Process, args tokenCreateArgs) int {
	h, err := db.Open(ctx, db.Config{Path: filepath.Join(p.Dir, "state", "auth.db"), Migrations: auth.Migrations(), Now: p.Now, Service: "auth", Stderr: p.Stderr})
	if err != nil {
		_, _ = fmt.Fprintf(p.Stderr, "auth: cannot open database state/auth.db: %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		return 1
	}
	defer func() { _ = h.Close() }()

	st := store.New(h, p.Rand)
	now := p.Now()
	user, created, err := st.UpsertUserOnLogin(args.issuer, args.subject, args.email, now)
	if err != nil {
		return tokenCreateFailure(p.Stderr, err)
	}
	token, secret, err := st.CreateToken(user.ID, args.name, store.ExpiryNever, now)
	if err != nil {
		return tokenCreateFailure(p.Stderr, err)
	}
	_, writeErr := p.Stdout.Write([]byte(secret + "\n"))

	stderr := &tokenCreateDiagnostics{w: p.Stderr}
	trail := telemetry.New(telemetry.Config{Service: "auth", Version: p.Version, Now: p.Now, Rand: p.Rand, Stderr: stderr, Sink: p.Sink})
	caller := identity.NewContext(ctx, identity.Caller{UserID: user.ID})
	if created {
		trail.Emit(caller, "user.created", nil)
	}
	trail.Emit(caller, "token.minted", telemetry.Attrs{"token": token.ID})

	// Shutdown records service.stopping. A command only flushes its events.
	wait, cancel := context.WithTimeout(ctx, DeliveryWait)
	_ = trail.Flush(wait)
	cancel()
	stderr.stop()
	if writeErr != nil {
		return tokenCreateFailure(p.Stderr, writeErr)
	}
	return 0
}

func tokenCreateFailure(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "auth: %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
	return 1
}

// tokenCreateDiagnostics lets a sender that outlives the command finish without
// writing to the command's stderr after the delivery wait has ended.
type tokenCreateDiagnostics struct {
	mu sync.Mutex
	w  io.Writer
}

func (d *tokenCreateDiagnostics) Write(b []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.w == nil {
		return len(b), nil
	}
	return d.w.Write(b)
}

func (d *tokenCreateDiagnostics) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.w = nil
}
