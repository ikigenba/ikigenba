package cli

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/auth"
	"github.com/ikigenba/ikigenba/auth/internal/store"
)

const (
	tokenCreateTestIssuer  = " issuer "
	tokenCreateTestSubject = " subject\t"
	tokenCreateTestEmail   = " recipient@example.test "
	serviceAutomationLabel = "整備用 🔑"
)

func tokenCreateTestProcess(t *testing.T) Process {
	t.Helper()
	p := baseProcess(nil, t.TempDir(), nil)
	p.Args = []string{"token", "create", "--email", tokenCreateTestEmail, "--name", "\t" + serviceAutomationLabel + "  ", "--subject", tokenCreateTestSubject, "--issuer", tokenCreateTestIssuer}
	p.Rand = &synchronizedRand{}
	return p
}

func openTokenCreateTestDB(t *testing.T, p Process, stderr io.Writer) *db.DB {
	t.Helper()
	h, err := db.Open(t.Context(), db.Config{Path: filepath.Join(p.Dir, "state", "auth.db"), Migrations: auth.Migrations(), Now: p.Now, Service: "auth", Stderr: stderr})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func tokenCreateTestSecret(t *testing.T, p Process) string {
	t.Helper()
	secret, newline := strings.CutSuffix(p.Stdout.(*bytes.Buffer).String(), "\n")
	if !newline || secret == "" || strings.ContainsRune(secret, '\n') {
		t.Fatal("stdout must hold exactly one non-empty line")
	}
	return secret
}

func tokenCreateTestIdentity(t *testing.T, p Process, secret string) store.Identity {
	t.Helper()
	h := openTokenCreateTestDB(t, p, io.Discard)
	defer func() { _ = h.Close() }()
	ident, err := store.New(h, p.Rand).LookupTokenIdentity(secret, "", p.Now())
	if err != nil {
		t.Fatal(err)
	}
	return ident
}

func TestTokenCreateDatabaseOpenFailure(t *testing.T) {
	// R-8DLN-BBI3
	p := tokenCreateTestProcess(t)
	if err := os.WriteFile(filepath.Join(p.Dir, "state"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	var reference bytes.Buffer
	h, openErr := db.Open(t.Context(), db.Config{Path: filepath.Join(p.Dir, "state", "auth.db"), Migrations: auth.Migrations(), Now: p.Now, Service: "auth", Stderr: &reference})
	if openErr == nil {
		_ = h.Close()
		t.Fatal("fixture unexpectedly opens")
	}
	want := "auth: cannot open database state/auth.db: " + strings.ReplaceAll(openErr.Error(), "\n", " ") + "\n"
	assertTokenCreateFailure(t, p, want)
}

func TestTokenCreateMigratesFreshDatabase(t *testing.T) {
	// R-8ETJ-P38S R-P7DA-2YYB
	p := tokenCreateTestProcess(t)
	if code := Run(t.Context(), p); code != 0 {
		t.Fatalf("Run=%d stderr=%q", code, p.Stderr)
	}
	root, err := os.ReadDir(p.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(root) != 1 || root[0].Name() != "state" || !root[0].IsDir() {
		t.Fatalf("Dir entries=%v", root)
	}
	state, err := os.ReadDir(filepath.Join(p.Dir, "state"))
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, entry := range state {
		if !entry.Type().IsRegular() {
			t.Fatalf("non-regular state entry %s", entry.Name())
		}
		switch entry.Name() {
		case "auth.db":
			found = true
		case "auth.db-journal", "auth.db-wal", "auth.db-shm":
		default:
			t.Fatalf("unexpected state entry %s", entry.Name())
		}
	}
	if !found {
		t.Fatal("state/auth.db is missing")
	}
	comparison := p
	comparison.Dir = t.TempDir()
	h := openTokenCreateTestDB(t, comparison, io.Discard)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	want, err := statusOf(t, comparison)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := statusOf(t, p); err != nil || got != want {
		t.Fatalf("status=%q want=%q err=%v", got, want, err)
	}
}

func tokenCreateMarkDBAhead(t *testing.T, p Process) string {
	t.Helper()
	h := openTokenCreateTestDB(t, p, io.Discard)
	version := unknownMigrationVersion(t)
	err := h.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)", version, p.Now().Format("2006-01-02T15:04:05.000000Z"))
		return err
	})
	if closeErr := h.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	var warning countWriter
	h = openTokenCreateTestDB(t, p, &warning)
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if warning.Len() == 0 || warning.calls != 1 {
		t.Fatalf("reference warning=%q writes=%d", warning.String(), warning.calls)
	}
	return warning.String()
}

func TestTokenCreateUsesAheadDatabase(t *testing.T) {
	// R-8YBX-TF3W
	p := tokenCreateTestProcess(t)
	h := openTokenCreateTestDB(t, p, io.Discard)
	old, _, seedErr := store.New(h, p.Rand).UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, "earlier@example.test", p.Now())
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if seedErr != nil {
		t.Fatal(seedErr)
	}
	warning := tokenCreateMarkDBAhead(t, p)
	before, err := statusOf(t, p)
	if err != nil {
		t.Fatal(err)
	}
	if code := Run(t.Context(), p); code != 0 {
		t.Fatalf("Run=%d stderr=%q", code, p.Stderr)
	}
	stderr := p.Stderr.(*countWriter)
	if stderr.String() != warning || stderr.calls != 1 {
		t.Fatalf("stderr=%q want=%q writes=%d", stderr.String(), warning, stderr.calls)
	}
	if after, err := statusOf(t, p); err != nil || after != before {
		t.Fatalf("status after=%q before=%q err=%v", after, before, err)
	}
	h = openTokenCreateTestDB(t, p, io.Discard)
	defer func() { _ = h.Close() }()
	st := store.New(h, p.Rand)
	ident, err := st.LookupTokenIdentity(tokenCreateTestSecret(t, p), "", p.Now())
	if err != nil || ident.Email != tokenCreateTestEmail || ident.UserID != old.ID {
		t.Fatalf("token identity=%+v want user=%q err=%v", ident, old.ID, err)
	}
	user, inserted, err := st.UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, tokenCreateTestEmail, p.Now())
	if err != nil || inserted || user.ID != old.ID {
		t.Fatalf("user=%+v want ID=%q inserted=%v err=%v", user, old.ID, inserted, err)
	}
}

func TestTokenCreateStoresTokenAndRefreshesLogin(t *testing.T) {
	// R-8ZJU-76UL R-8G1G-2UZH R-8H9C-GMQ6 R-8IH8-UEGV R-8JP5-867K
	for _, tc := range []struct {
		name     string
		existing bool
	}{
		{name: "new user"},
		{name: "existing user with stale login", existing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tokenCreateTestProcess(t)
			var existingUser store.User
			var oldSecret string
			if tc.existing {
				existingUser, oldSecret = seedStaleToken(t, p)
			}
			if code := Run(t.Context(), p); code != 0 {
				t.Fatalf("Run=%d stderr=%q", code, p.Stderr)
			}
			secret := tokenCreateTestSecret(t, p)
			h := openTokenCreateTestDB(t, p, io.Discard)
			defer func() { _ = h.Close() }()
			st := store.New(h, p.Rand)
			now := p.Now()
			ident, err := st.LookupTokenIdentity(secret, "", now)
			if err != nil || ident.Email != tokenCreateTestEmail {
				t.Fatalf("identity=%+v err=%v", ident, err)
			}
			created, err := st.FindToken(ident.UserID, ident.TokenID)
			if err != nil || created.Name != serviceAutomationLabel || created.Kind != store.TokenPersonal || created.Host != "" || !created.Enabled || !created.CreatedAt.Equal(now) || created.ExpiresAt != nil || created.LastUsedAt != nil {
				t.Fatalf("token=%+v err=%v", created, err)
			}
			boundary := now.Add(store.TokenLoginWindow)
			if _, err := st.LookupTokenIdentity(secret, "", boundary); err != nil {
				t.Fatalf("token unusable at end of login window: %v", err)
			}
			if _, err := st.LookupTokenIdentity(secret, "", boundary.Add(time.Nanosecond)); !errors.Is(err, store.ErrNotFound) {
				t.Fatalf("lookup after login window: %v", err)
			}
			if tc.existing {
				old, err := st.LookupTokenIdentity(oldSecret, "", now)
				if err != nil || old.UserID != existingUser.ID || old.Email != tokenCreateTestEmail {
					t.Fatalf("earlier token identity=%+v err=%v", old, err)
				}
				if ident.UserID != existingUser.ID {
					t.Fatalf("new token user=%q want=%q", ident.UserID, existingUser.ID)
				}
			}
			user, inserted, err := st.UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, tokenCreateTestEmail, now)
			if err != nil || inserted || user.ID != ident.UserID {
				t.Fatalf("user=%+v inserted=%v err=%v", user, inserted, err)
			}
		})
	}
}

func seedStaleToken(t *testing.T, p Process) (store.User, string) {
	t.Helper()
	h := openTokenCreateTestDB(t, p, io.Discard)
	defer func() { _ = h.Close() }()
	st := store.New(h, p.Rand)
	old := p.Now().Add(-store.TokenLoginWindow - time.Nanosecond)
	user, _, err := st.UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, "earlier@example.test", old)
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := st.CreateToken(user.ID, "earlier", store.ExpiryNever, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.LookupTokenIdentity(secret, "", p.Now()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("earlier token unexpectedly usable: %v", err)
	}
	return user, secret
}

type tokenCreateFailingReader struct{ err error }

func (r tokenCreateFailingReader) Read([]byte) (int, error) { return 0, r.err }

func TestTokenCreateStoreFails(t *testing.T) {
	// R-8VW5-1VMI
	t.Run("upsert fails to read randomness", func(t *testing.T) {
		p := tokenCreateTestProcess(t)
		p.Rand = tokenCreateFailingReader{err: errors.New("random source failed\nsecond line")}
		reference := p
		reference.Dir = t.TempDir()
		h := openTokenCreateTestDB(t, reference, io.Discard)
		defer func() { _ = h.Close() }()
		_, _, err := store.New(h, reference.Rand).UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, tokenCreateTestEmail, reference.Now())
		if err == nil {
			t.Fatal("reference upsert unexpectedly succeeded")
		}
		assertTokenCreateFailure(t, p, "auth: "+strings.ReplaceAll(err.Error(), "\n", " ")+"\n")
	})
	t.Run("token insert is aborted", func(t *testing.T) {
		p := tokenCreateTestProcess(t)
		changeDatabase(t, p, `CREATE TRIGGER reject_token BEFORE INSERT ON tokens BEGIN SELECT RAISE(ABORT, 'token rejected'); END`)
		h := openTokenCreateTestDB(t, p, io.Discard)
		st := store.New(h, p.Rand)
		fixtureUser, _, err := st.UpsertUserOnLogin("fixture issuer", "fixture subject", "fixture@example.test", p.Now())
		if err != nil {
			_ = h.Close()
			t.Fatal(err)
		}
		_, _, tokenErr := st.CreateToken(fixtureUser.ID, serviceAutomationLabel, store.ExpiryNever, p.Now())
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
		if tokenErr == nil {
			t.Fatal("reference token insert unexpectedly succeeded")
		}
		assertTokenCreateFailure(t, p, "auth: "+strings.ReplaceAll(tokenErr.Error(), "\n", " ")+"\n")
		h = openTokenCreateTestDB(t, p, io.Discard)
		defer func() { _ = h.Close() }()
		_, inserted, err := store.New(h, p.Rand).UpsertUserOnLogin(tokenCreateTestIssuer, tokenCreateTestSubject, tokenCreateTestEmail, p.Now())
		if err != nil || inserted {
			t.Fatalf("failed command did not leave its user: inserted=%v err=%v", inserted, err)
		}
	})
}

func assertTokenCreateFailure(t *testing.T, p Process, want string) {
	t.Helper()
	code := Run(t.Context(), p)
	stderr := p.Stderr.(*countWriter)
	if code != 1 || p.Stdout.(*bytes.Buffer).Len() != 0 || stderr.String() != want || stderr.calls != 1 {
		t.Fatalf("Run=%d stdout empty=%v stderr=%q writes=%d want=%q", code, p.Stdout.(*bytes.Buffer).Len() == 0, stderr.String(), stderr.calls, want)
	}
	if events := p.Sink.(*telemetry.Capture).Events(); len(events) != 0 {
		t.Fatalf("failure recorded events: %+v", events)
	}
}

type tokenCreatePartialWriter struct {
	attempted string
	accepted  bytes.Buffer
	calls     int
	err       error
}

func (w *tokenCreatePartialWriter) Write(b []byte) (int, error) {
	w.calls++
	w.attempted = string(b)
	n, _ := w.accepted.Write(b[:len(b)/2])
	return n, w.err
}

func TestTokenCreatePartialStdoutFailure(t *testing.T) {
	// R-8X41-FND7 R-O01O-W2QW R-ZIUQ-Z3D6
	for _, tc := range []struct {
		name         string
		existingUser bool
		reject       bool
		ahead        bool
	}{
		{name: "new user, delivered"},
		{name: "new user, undelivered", reject: true},
		{name: "existing user, delivered", existingUser: true},
		{name: "existing user, undelivered, newer schema", existingUser: true, reject: true, ahead: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := tokenTrailProcess(t, tc.existingUser)
			var wantWrites []string
			if tc.ahead {
				wantWrites = append(wantWrites, tokenCreateMarkDBAhead(t, p))
			}
			stdout := &tokenCreatePartialWriter{err: errors.New("cannot write secret\nsecond line")}
			stderr := &tokenTrailStderr{}
			p.Stdout = stdout
			p.Stderr = stderr
			capture := &telemetry.Capture{}
			p.Sink = capture
			events := capture.Events
			if tc.reject {
				sink := &observedSink{reject: true}
				p.Sink = sink
				events = sink.capture.Events
			}
			if code := Run(t.Context(), p); code != 1 {
				t.Fatalf("Run=%d stderr writes=%q", code, stderr.writes())
			}
			if stdout.calls != 1 || stdout.accepted.Len() == 0 || stdout.accepted.Len() >= len(stdout.attempted) || !strings.HasPrefix(stdout.attempted, stdout.accepted.String()) {
				t.Fatalf("stdout writes=%d accepted bytes=%d attempted bytes=%d", stdout.calls, stdout.accepted.Len(), len(stdout.attempted))
			}
			p.Stdout = bytes.NewBufferString(stdout.attempted)
			wantEvents := wantTokenTrail(t, p, tc.existingUser)
			assertTokenTrail(t, events(), wantEvents)
			if tc.reject {
				for _, event := range wantEvents {
					body, err := event.MarshalJSON()
					if err != nil {
						t.Fatal(err)
					}
					wantWrites = append(wantWrites, "auth: undelivered event: "+string(body)+"\n")
				}
			}
			wantWrites = append(wantWrites, "auth: cannot write secret second line\n")
			if got := stderr.writes(); !slices.Equal(got, wantWrites) {
				t.Fatalf("stderr writes=%q want=%q", got, wantWrites)
			}
			if stderr.overlap.Load() {
				t.Fatal("stderr writes overlapped")
			}
		})
	}
}
