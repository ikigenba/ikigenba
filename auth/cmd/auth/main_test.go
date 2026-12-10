package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/appkit/version"
	"github.com/ikigenba/ikigenba/auth"
	"github.com/ikigenba/ikigenba/auth/internal/server"
	"github.com/ikigenba/ikigenba/auth/internal/store"
)

// TestMainWiring is the one test that builds and executes auth. It verifies
// the real process boundary, including socket activation and both signals.
func TestMainWiring(t *testing.T) {
	// R-3WNI-4FXO
	// R-P2IH-IN1T
	// R-6M7B-8W67
	// R-3FKW-RNJY: this test imports the module's packages by their
	// github.com/ikigenba/ikigenba/auth/internal/... paths.
	// R-LPHC-TKY0: the serve cases run the binary bare with the Google settings
	// and a socket on descriptor 3; they prove it opens state/auth.db in its
	// working directory, draws its banner from IKIGENBA_SERVICES, and stops
	// with exit 0 on SIGTERM and on SIGINT, allowing only the ahead-database warning.
	binary := buildBinary(t)
	// R-8CMC-DS2O: expected identity comes from appkit under the same
	// environment as the child, rather than from an auth version literal.
	commit, release := "0123456789abcdef0123456789abcdef01234567", "wiring-fixture"
	t.Setenv(version.CommitVariable, commit)
	t.Setenv(version.ReleaseVariable, release)
	// R-0EYY-0RCE: use the same environment to obtain the run identity.
	id := version.Read()
	display := version.Display()
	identityEnv := []string{version.CommitVariable + "=" + commit, version.ReleaseVariable + "=" + release}

	for _, tc := range []struct {
		name, wantOut, wantErr string
		wantCode               int
		args                   []string
		env                    []string
	}{
		// R-8IPU-AMS5: a host identity is displayed verbatim; without either
		// identity variable the executable emits exactly one empty line.
		{name: "version", args: []string{"--version"}, env: identityEnv, wantOut: display + "\n"},
		{name: "version without identity", args: []string{"--version"}, wantOut: "\n"},
		{name: "manifest", args: []string{"manifest"}, wantOut: wantManifest},
		// R-P9T2-UIFP
		{name: "bogus", args: []string{"bogus"}, wantErr: "auth: unknown command 'bogus'\n\nsee 'auth --help' for usage\n", wantCode: 2},
		{name: "bare", env: googleEnv(), wantErr: "auth: no socket was passed in\n\nrun it under systemd, with a listening socket passed in\n", wantCode: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errOut, code := execChild(t, binary, tc.env, tc.args...)
			if code != tc.wantCode || out != tc.wantOut || errOut != tc.wantErr {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
			}
		})
	}

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		for _, ahead := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/ahead=%t", sig, ahead), func(t *testing.T) {
				assertSocketActivated(t, binary, sig, ahead, identityEnv, id, display)
			})
		}
	}
}

func buildBinary(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "auth")
	goTool, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	cmd := &exec.Cmd{Path: goTool, Args: []string{"go", "build", "-o", path, "./cmd/auth"}, Dir: "../.."}
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	return path
}

const wantManifest = `app = "auth"
description = "` + server.Description + `"
default = false
secrets = ["GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET"]

[env]
WORKSPACE_DOMAIN = "michaelgreenly.dev"

[database]
engine = "sqlite"
path = "state/auth.db"

[resources]
slice = "core"
memory_max = "128M"

[home]
group = "core"
`

func googleEnv() []string {
	return []string{
		"GOOGLE_CLIENT_ID=client-id",
		"GOOGLE_CLIENT_SECRET=client-secret",
		"WORKSPACE_DOMAIN=example.test",
	}
}

func execChild(t *testing.T, binary string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := &exec.Cmd{Path: binary, Args: append([]string{binary}, args...)}
	cmd.Dir = t.TempDir()
	cmd.Env = append([]string{}, env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), childCode(t, err)
}

func childCode(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("child error: %v", err)
	}
	return exit.ExitCode()
}

func assertSocketActivated(t *testing.T, binary string, sig syscall.Signal, ahead bool, identityEnv []string, id version.Identity, display string) {
	t.Helper()
	shortDir, err := os.MkdirTemp("", "auth-socket-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
	socketPath := filepath.Join(shortDir, "auth.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	file, err := ln.File()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()

	notifyPath := filepath.Join(shortDir, "notify.sock")
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: notifyPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notify.Close() }()
	if err := notify.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		t.Fatal(err)
	}

	work := filepath.Join(shortDir, "work")
	if err := os.MkdirAll(filepath.Join(work, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := &exec.Cmd{Path: "/bin/sh", Args: []string{"/bin/sh", "-c", "LISTEN_PID=$$ LISTEN_FDS=1 exec \"$0\"", binary}}
	cmd.Dir = work
	cmd.Env = append(googleEnv(), "NOTIFY_SOCKET="+notifyPath)
	cmd.Env = append(cmd.Env, identityEnv...)
	// R-VJSN-K3C3 R-LWSR-47E6: the child's events cross the socket sink,
	// and a services-file replacement redirects later events without restart.
	first := new(wiringSink)
	second := new(wiringSink)
	firstSocket := serveTrail(t, shortDir, "first.sock", first)
	secondSocket := serveTrail(t, shortDir, "second.sock", second)
	services := filepath.Join(shortDir, "services.json")
	firstIcon := `<svg viewBox="0 0 24 24"><path d="M1 1h2v2H1z"/></svg>`
	secondIcon := `<svg viewBox="0 0 24 24"><path d="M3 3h18v18H3z"/></svg>`
	writeServices(t, services, firstSocket, firstIcon)
	cmd.Env = append(cmd.Env, "IKIGENBA_SERVICES="+services)
	var sessionID string
	wantStderr := ""
	if sig == syscall.SIGTERM || ahead {

		now := time.Now()
		handle, err := db.Open(t.Context(), db.Config{Path: filepath.Join(work, "state", "auth.db"), Migrations: auth.Migrations(), Now: func() time.Time { return now }})
		if err != nil {
			t.Fatal(err)
		}
		st := store.New(handle, bytes.NewReader(bytes.Repeat([]byte{0x42}, 4096)))
		u, _, err := st.UpsertUserOnLogin("https://accounts.google.com", "subject", "user@example.test", now)
		if err != nil {
			t.Fatal(err)
		}
		session, err := st.CreateSession(u.ID, now)
		if err != nil {
			t.Fatal(err)
		}
		sessionID = session.ID
		if ahead {
			var unknown int
			if err := handle.Write(t.Context(), func(tx *sql.Tx) error {
				if err := tx.QueryRowContext(t.Context(), "SELECT MAX(version) + 1 FROM schema_migrations").Scan(&unknown); err != nil {
					return err
				}
				_, err := tx.ExecContext(t.Context(), "INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?)", unknown, now.UTC().Format(time.RFC3339Nano))
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
		if err := handle.Close(); err != nil {
			t.Fatal(err)
		}
		if ahead {
			var warning bytes.Buffer
			handle, err := db.Open(t.Context(), db.Config{Path: filepath.Join(work, "state", "auth.db"), Migrations: auth.Migrations(), Now: func() time.Time { return now }, Service: "auth", Stderr: &warning})
			if err != nil {
				t.Fatal(err)
			}
			if err := handle.Close(); err != nil {
				t.Fatal(err)
			}
			wantStderr = warning.String()
		}
	}
	// Seeded cases start with only state/auth.db; the unseeded case starts
	// with an empty state directory. Services and sockets are outside work.
	assertRuntimeFiles(t, work, sessionID != "", false)
	cmd.ExtraFiles = []*os.File{file}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	message := make([]byte, 64)
	n, _, err := notify.ReadFromUnix(message)
	if err != nil {
		t.Fatalf("read readiness: %v; stderr=%q", err, stderr.String())
	}
	if string(message[:n]) != "READY=1" {
		t.Fatalf("readiness = %q", message[:n])
	}
	dbPath := filepath.Join(work, "state", "auth.db")
	info, err := os.Stat(dbPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		t.Fatalf("database %s: %v", dbPath, err)
	}
	first.wait(t, "service.started")
	if sessionID != "" {
		writeServices(t, services, secondSocket, secondIcon)
		// R-GNC2-6SEM: main leaves Inherit nil; the response comes from
		// the listening socket supplied as descriptor 3.
		// R-0HEQ-SATS: the cgo-free executable serves the live session from
		// a working directory containing only state/auth.db.
		transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
		}}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://auth/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: server.SessionCookieName, Value: sessionID, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			t.Fatalf("GET / status = %d, want 200", resp.StatusCode)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		// R-0G6U-EJ33: the footer receives the run's release and short commit.
		var footer bytes.Buffer
		if err := page.Templates().ExecuteTemplate(&footer, "footer", page.Banner{Service: "auth", Release: id.Release, Commit: id.Commit}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(body, footer.Bytes()) || !bytes.Contains(body, []byte(id.Release)) || !bytes.Contains(body, []byte(id.Commit)) {
			t.Fatal("main page omits supplied identity or expected footer")
		}
		// R-3XM6-MIPN: the current services file supplies the auth icon.
		if !bytes.Contains(body, []byte(secondIcon)) {
			t.Fatal("main page omits current auth icon")
		}
	}

	if sessionID != "" {
		second.wait(t, "request.finished")
	}
	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	code := childCode(t, cmd.Wait())
	if code != 0 || stdout.Len() != 0 || stderr.String() != wantStderr {
		t.Fatalf("%s code=%d stdout=%q stderr=%q", sig, code, stdout.String(), stderr.String())
	}
	firstEvents := first.capture.Events()
	if len(firstEvents) == 0 {
		t.Fatal("missing service.started")
	}
	started := firstEvents[0]
	if started.Name != "service.started" || started.Service != "auth" || started.RequestID != "" || started.User != "" || len(started.Attrs) != 1 || started.Attrs["version"] != display {
		t.Fatalf("start=%+v", started)
	}
	events := firstEvents
	if sessionID != "" {
		if len(firstEvents) != 1 {
			t.Fatalf("events sent to old socket: %+v", firstEvents)
		}
		events = second.capture.Events()
		if len(events) < 3 || events[0].Name != "request.started" || events[len(events)-2].Name != "request.finished" {
			t.Fatalf("replacement trail=%+v", events)
		}
	}
	last := events[len(events)-1]
	reason := "SIGTERM"
	if sig == syscall.SIGINT {
		reason = "SIGINT"
	}
	if last.Name != "service.stopping" || last.RequestID != "" || last.User != "" || len(last.Attrs) != 1 || last.Attrs["reason"] != reason {
		t.Fatalf("stop=%+v", last)
	}
	// R-LT51-YW63: after either signal, only the database and its named
	// SQLite auxiliary files remain in the working directory.
	assertRuntimeFiles(t, work, true, true)
	// R-NI60-D0O6
	if _, err := os.Stat(socketPath); err != nil {
		t.Fatalf("socket path removed: %v", err)
	}
	conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(t.Context(), "unix", socketPath)
	if err != nil {
		t.Fatalf("socket no longer accepts queued connections: %v", err)
	}
	_ = conn.Close()
}

// assertRuntimeFiles checks only the child-owned runtime fixture. It never
// reads the checkout or inspects process descriptors.
func assertRuntimeFiles(t *testing.T, work string, wantDatabase, allowAuxiliary bool) {
	t.Helper()
	entries, err := os.ReadDir(work)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state" || !entries[0].IsDir() {
		t.Fatalf("working directory must contain only state/: %v", entries)
	}
	entries, err = os.ReadDir(filepath.Join(work, "state"))
	if err != nil {
		t.Fatal(err)
	}
	foundDatabase := false
	for _, entry := range entries {
		switch entry.Name() {
		case "auth.db":
			foundDatabase = true
		case "auth.db-journal", "auth.db-wal", "auth.db-shm":
			if !allowAuxiliary {
				t.Fatalf("unexpected initial auxiliary file state/%s", entry.Name())
			}
		default:
			t.Fatalf("unexpected runtime file state/%s", entry.Name())
		}
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("state/%s is not a regular file", entry.Name())
		}
	}
	if foundDatabase != wantDatabase {
		t.Fatalf("database exists = %t, want %t", foundDatabase, wantDatabase)
	}
	if !wantDatabase && len(entries) != 0 {
		t.Fatalf("initial state directory must be empty: %v", entries)
	}
}

type wiringSink struct {
	capture telemetry.Capture
	mu      sync.Mutex
	notify  chan string
}

func (s *wiringSink) Deliver(ctx context.Context, e telemetry.Event) error {
	_ = s.capture.Deliver(ctx, e)
	s.mu.Lock()
	if s.notify != nil {
		s.notify <- e.Name
	}
	s.mu.Unlock()
	return nil
}
func (s *wiringSink) wait(t *testing.T, name string) {
	t.Helper()
	select {
	case got := <-s.notify:
		if got != name {
			s.wait(t, name)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("missing event %s", name)
	}
}
func serveTrail(t *testing.T, dir, name string, sink *wiringSink) string {
	t.Helper()
	sink.notify = make(chan string, 32)
	path := filepath.Join(dir, name)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: telemetry.IngestHandler(sink), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return path
}
func writeServices(t *testing.T, path, socket, icon string) {
	t.Helper()
	services := map[string]any{"services": []map[string]any{
		{"name": "telemetry", "url": "/", "description": "Trail", "socket": socket, "enabled": true, "mcp": false},
		{"name": "auth", "url": "http://auth/", "description": "Identity", "socket": "/run/auth.sock", "enabled": true, "mcp": false, "icon": icon},
	}}
	data, err := json.Marshal(services)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".new", data, 0o600); err != nil {
		t.Fatal(fmt.Errorf("services fixture: %w", err))
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}
