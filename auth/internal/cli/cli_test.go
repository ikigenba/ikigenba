package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/auth"
	"github.com/ikigenba/ikigenba/auth/internal/google"
	"github.com/ikigenba/ikigenba/auth/internal/idcodec"
	"github.com/ikigenba/ikigenba/auth/internal/server"
	"github.com/ikigenba/ikigenba/auth/internal/store"
)

const wantUsage = `Usage: auth [command]

Serve the auth service on the socket systemd passes in. With no command,
serve.

Commands:
  manifest    print the app manifest
  db status   print applied and pending migrations
  token create --issuer <issuer> --subject <subject> --email <email> --name <name>
              add the user if missing and print a new personal token

Options:
  --help      print this help
  --version   print the version

Exit codes:
  0  success
  1  failure
  2  usage error
`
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

const wantSocketHint = "\n\nrun it under systemd, with a listening socket passed in\n"

func TestSurface(t *testing.T) {
	// R-8DU8-RJTD
	// An unkeyed literal fixes the field set, order, and types at compile time;
	// reading each field back into a variable of its declared type fixes them exactly.
	var (
		args      []string
		lookupEnv func(string) (string, bool)
		unsetenv  func(string) error
		pid       int
		stdout    io.Writer
		stderr    io.Writer
		display   string
		inherit   func(uintptr) (net.Listener, error)
		now       func() time.Time
		rnd       io.Reader
		issuer    string
		dir       string
		banner    func(page.User) page.Banner
		sink      telemetry.Sink
	)
	p := Process{args, lookupEnv, unsetenv, pid, stdout, stderr, display, inherit, now, rnd, issuer, dir, banner, sink}
	args, lookupEnv, unsetenv, pid = p.Args, p.LookupEnv, p.Unsetenv, p.Pid
	stdout, stderr, display, inherit, now = p.Stdout, p.Stderr, p.Version, p.Inherit, p.Now
	rnd, issuer, dir, banner = p.Rand, p.OIDCIssuer, p.Dir, p.Banner
	sink = p.Sink
	_, _, _, _, _, _, _, _, _, _, _, _, _, _ = args, lookupEnv, unsetenv, pid, stdout, stderr, display, inherit, now, rnd, issuer, dir, banner, sink
	// R-LUR4-A3IV R-ZIUQ-Z3D6
	runFn := Run
	p = baseProcess(goodEnv(), t.TempDir(), nil)
	p.Args = []string{"--version"}
	if code := runFn(t.Context(), p); code != 0 {
		t.Fatal(code)
	}
}

func TestCommands(t *testing.T) {
	tests := []struct {
		args      []string
		out, diag string
		code      int
	}{
		{[]string{"--version"}, "test display\n", "", 0},                                                // R-8JXQ-OEIU
		{[]string{"--help"}, wantUsage, "", 0},                                                          // R-P1AL-4VB4 R-P8L6-GQP0
		{[]string{"manifest"}, wantManifest, "", 0},                                                     // R-P2IH-IN1T R-6M7B-8W67
		{[]string{"--bogus"}, "", "auth: unknown option '--bogus'\n\nsee 'auth --help' for usage\n", 2}, // R-P7E3-1Q0L
		{[]string{"manifest", "extra"}, "", "auth: unknown command 'extra'\n\nsee 'auth --help' for usage\n", 2},
		// R-P9T2-UIFP R-P8LZ-FHRA: report the first unknown command verbatim.
		{[]string{"bogus"}, "", "auth: unknown command 'bogus'\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"-h"}, "", "auth: unknown command '-h'\n\nsee 'auth --help' for usage\n", 2},
		{[]string{""}, "", "auth: unknown command ''\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"bogus\ncommand", "--help"}, "", "auth: unknown command 'bogus\ncommand'\n\nsee 'auth --help' for usage\n", 2},
		// R-PB0Z-8A6E: report token itself or its first unrecognized operand verbatim.
		{[]string{"token"}, "", "auth: unknown command 'token'\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"token", "list", "create"}, "", "auth: unknown command 'list'\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"token", "--help", "create"}, "", "auth: unknown option '--help'\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"token", ""}, "", "auth: unknown command ''\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"token", "-h\ncommand"}, "", "auth: unknown command '-h\ncommand'\n\nsee 'auth --help' for usage\n", 2},
		{[]string{"token", "--other\noption"}, "", "auth: unknown option '--other\noption'\n\nsee 'auth --help' for usage\n", 2},
	}
	// R-P7DA-2YYB R-7LL2-Y5F6 R-O01O-W2QW R-PC8V-M1X3 R-ZIUQ-Z3D6
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, "_"), func(t *testing.T) {
			inUnchangedDirectories(t, func(t *testing.T, dir string) {
				out := new(bytes.Buffer)
				errOut := &countWriter{}
				called := false
				p := baseProcess(goodEnv(), dir, nil)
				p.Args, p.Stdout, p.Stderr = tt.args, out, errOut
				p.LookupEnv = func(string) (string, bool) { called = true; return "", false }
				p.Unsetenv = func(string) error { called = true; return nil }
				p.Inherit = func(uintptr) (net.Listener, error) { called = true; return nil, errors.New("unexpected") }
				code := Run(t.Context(), p)
				if code != tt.code || out.String() != tt.out || errOut.String() != tt.diag || called {
					t.Fatalf("code=%d out=%q diag=%q called=%v", code, out, errOut.String(), called)
				}
				if tt.diag != "" && errOut.calls != 1 {
					t.Fatalf("diagnostic writes=%d", errOut.calls)
				}
			})
		})
	}
}

func TestTokenCreateArgumentErrors(t *testing.T) {
	// R-88Q1-S8JB R-8B5U-JS0P R-8CDQ-XJRE R-7LL2-Y5F6 R-ZIUQ-Z3D6
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"missing issuer first", nil, "missing option '--issuer'"},
		{"missing subject next", []string{"--issuer", "i"}, "missing option '--subject'"},
		{"missing email next", []string{"--issuer", "i", "--subject", "s"}, "missing option '--email'"},
		{"missing name last", []string{"--issuer", "i", "--subject", "s", "--email", "e"}, "missing option '--name'"},
		{"duplicate", []string{"--name", "n", "--name", "n"}, "option '--name' given more than once"},
		{"duplicate before missing value", []string{"--issuer", "i", "--issuer"}, "option '--issuer' given more than once"},
		{"duplicate before empty value", []string{"--subject", "s", "--subject", ""}, "option '--subject' given more than once"},
		{"following option", []string{"--issuer", "--subject", "s"}, "option '--issuer' needs a value"},
		{"following dash", []string{"--email", "-"}, "option '--email' needs a value"},
		{"last option", []string{"--name"}, "option '--name' needs a value"},
		{"empty name", []string{"--name", ""}, "option '--name' is empty"},
		{"empty issuer", []string{"--issuer", ""}, "option '--issuer' is empty"},
		{"whitespace name", []string{"--name", " \u2003\n"}, "option '--name' must be 1 to 64 characters"},
		{"accepted name length", []string{"--name", " \u2003" + strings.Repeat("界", 64) + "\u2003 "}, "missing option '--issuer'"},
		{"long name", []string{"--name", " " + strings.Repeat("界", 65) + " "}, "option '--name' must be 1 to 64 characters"},
		{"invalid UTF-8 counts", []string{"--name", strings.Repeat("界", 64) + "\xff"}, "option '--name' must be 1 to 64 characters"},
		{"long option with equals", []string{"--issuer=i"}, "unknown option '--issuer=i'"},
		{"single dash unknown command", []string{"-i", "i"}, "unknown command '-i'"},
		{"positional argument", []string{"extra"}, "unknown command 'extra'"},
		{"first offence", []string{"--bogus", "--issuer", ""}, "unknown option '--bogus'"},
		{"extra after all options", []string{"--name", "n", "--email", "e", "--issuer", "i", "--subject", "s", "extra"}, "unknown command 'extra'"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inUnchangedDirectories(t, func(t *testing.T, dir string) {
				p := baseProcess(goodEnv(), dir, nil)
				p.Args = append([]string{"token", "create"}, tc.args...)
				p.LookupEnv = func(string) (string, bool) { t.Fatal("command read environment"); return "", false }
				p.Unsetenv = func(string) error { t.Fatal("command removed environment"); return nil }
				p.Inherit = func(uintptr) (net.Listener, error) { t.Fatal("command inherited listener"); return nil, nil }
				want := "auth: " + tc.want + "\n\nsee 'auth --help' for usage\n"
				code := Run(t.Context(), p)
				stderr := p.Stderr.(*countWriter)
				if code != 2 || p.Stdout.(*bytes.Buffer).Len() != 0 || stderr.String() != want || stderr.calls != 1 {
					t.Fatalf("code=%d stdout=%q stderr=%q writes=%d, want stderr=%q", code, p.Stdout, stderr, stderr.calls, want)
				}
				if events := p.Sink.(*telemetry.Capture).Events(); len(events) != 0 {
					t.Fatalf("events=%+v", events)
				}
			})
		})
	}
}

func inUnchangedDirectories(t *testing.T, run func(*testing.T, string)) {
	t.Helper()
	t.Run("empty", func(t *testing.T) {
		dir := t.TempDir()
		run(t, dir)
		assertEmptyDir(t, dir)
	})
	t.Run("with existing file", func(t *testing.T) {
		dir := t.TempDir()
		const name, content = "sentinel", "existing file contents\n"
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		run(t, dir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != name {
			t.Fatalf("directory entries changed: %v", entries)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		got, err := root.ReadFile(name)
		if err != nil || string(got) != content {
			t.Fatalf("existing file = %q, error %v", got, err)
		}
	})
}

type countWriter struct {
	bytes.Buffer
	calls int
}

func (w *countWriter) Write(b []byte) (int, error) { w.calls++; return w.Buffer.Write(b) }

func baseProcess(env map[string]string, source string, ln net.Listener) Process {
	return Process{Version: "test display", Unsetenv: func(string) error { return nil }, Sink: &telemetry.Capture{}, LookupEnv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }, Pid: 42, Stdout: new(bytes.Buffer), Stderr: new(countWriter), Inherit: func(fd uintptr) (net.Listener, error) {
		if fd != 3 {
			return nil, fmt.Errorf("fd %d", fd)
		}
		return ln, nil
	}, Now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }, Rand: bytes.NewReader(bytes.Repeat([]byte{0x42}, 4096)), OIDCIssuer: "http://127.0.0.1:0", Dir: source, Banner: func(u page.User) page.Banner {
		return page.Banner{Service: "auth", Email: u.Email, ProfileURL: u.ProfileURL, LogoutURL: u.LogoutURL}
	}}
}
func goodEnv() map[string]string {
	return map[string]string{"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "secret", "WORKSPACE_DOMAIN": "example.test", "LISTEN_PID": "42", "LISTEN_FDS": "1"}
}
func testSource(t *testing.T) string { return t.TempDir() }

func TestConfigAndSocketValidation(t *testing.T) {
	// R-GESR-IE7R R-7WK6-E33F R-7XS2-RUU4 R-MMST-2TKU R-MQGI-84SX R-81FR-X627 R-82NO-AXSW
	dir, err := os.MkdirTemp("", "auth-validation-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	notifyPath := filepath.Join(dir, "notify.sock")
	notifications, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: notifyPath, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notifications.Close() }()
	cases := []struct {
		name   string
		mutate func(map[string]string)
		want   string
	}{
		{"missing client", func(e map[string]string) { delete(e, "GOOGLE_CLIENT_ID") }, "auth: GOOGLE_CLIENT_ID is not set\n"},
		{"empty secret", func(e map[string]string) { e["GOOGLE_CLIENT_SECRET"] = "" }, "auth: GOOGLE_CLIENT_SECRET is not set\n"},
		{"missing domain", func(e map[string]string) { delete(e, "WORKSPACE_DOMAIN") }, "auth: WORKSPACE_DOMAIN is not set\n"},
		{"drain zero", func(e map[string]string) { e["DRAIN_SECONDS"] = "0" }, "auth: DRAIN_SECONDS is '0', not a positive whole number of seconds\n"},
		{"drain leading zero", func(e map[string]string) { e["DRAIN_SECONDS"] = "05" }, "auth: DRAIN_SECONDS is '05', not a positive whole number of seconds\n"},
		{"drain fraction", func(e map[string]string) { e["DRAIN_SECONDS"] = "2.5" }, "auth: DRAIN_SECONDS is '2.5', not a positive whole number of seconds\n"},
		{"drain negative", func(e map[string]string) { e["DRAIN_SECONDS"] = "-1" }, "auth: DRAIN_SECONDS is '-1', not a positive whole number of seconds\n"},
		{"drain suffix", func(e map[string]string) { e["DRAIN_SECONDS"] = "5s" }, "auth: DRAIN_SECONDS is '5s', not a positive whole number of seconds\n"},
		{"drain whitespace", func(e map[string]string) { e["DRAIN_SECONDS"] = " 5" }, "auth: DRAIN_SECONDS is ' 5', not a positive whole number of seconds\n"},
		{"drain alpha", func(e map[string]string) { e["DRAIN_SECONDS"] = "abc" }, "auth: DRAIN_SECONDS is 'abc', not a positive whole number of seconds\n"},
		{"no pid", func(e map[string]string) { delete(e, "LISTEN_PID") }, "auth: no socket was passed in" + wantSocketHint},
		{"wrong pid", func(e map[string]string) { e["LISTEN_PID"] = "43" }, "auth: no socket was passed in" + wantSocketHint},
		{"no fds", func(e map[string]string) { delete(e, "LISTEN_FDS") }, "auth: no socket was passed in" + wantSocketHint},
		{"bad fds", func(e map[string]string) { e["LISTEN_FDS"] = "1x" }, "auth: no socket was passed in" + wantSocketHint},
		{"zero fds", func(e map[string]string) { e["LISTEN_FDS"] = "000" }, "auth: no socket was passed in" + wantSocketHint},
		{"two fds", func(e map[string]string) { e["LISTEN_FDS"] = "002" }, "auth: 002 sockets were passed in, expected 1" + wantSocketHint},
		{"huge fds", func(e map[string]string) { e["LISTEN_FDS"] = strings.Repeat("9", 100) }, "auth: " + strings.Repeat("9", 100) + " sockets were passed in, expected 1" + wantSocketHint},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			env := goodEnv()
			env["NOTIFY_SOCKET"] = notifyPath
			tt.mutate(env)
			p := baseProcess(env, testSource(t), nil)
			calls := 0
			p.Inherit = func(uintptr) (net.Listener, error) { calls++; return nil, errors.New("unexpected") }
			p.Unsetenv = func(string) error { calls++; return nil }
			code := Run(t.Context(), p)
			if code != 2 || p.Stdout.(*bytes.Buffer).Len() != 0 || p.Stderr.(*countWriter).String() != tt.want || calls != 0 {
				t.Fatalf("code=%d diag=%q calls=%d", code, p.Stderr, calls)
			}
			if _, err := os.Stat(filepath.Join(p.Dir, "state", "auth.db")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("database opened: %v", err)
			}
			assertEmptyDir(t, p.Dir)
			assertNoNotification(t, notifications)
		})
	}
	// Check precedence even when later inputs are bad.
	env := goodEnv()
	delete(env, "GOOGLE_CLIENT_ID")
	env["DRAIN_SECONDS"] = "0"
	env["LISTEN_FDS"] = "2"
	p := baseProcess(env, testSource(t), nil)
	if code := Run(t.Context(), p); code != 2 || p.Stderr.(*countWriter).String() != "auth: GOOGLE_CLIENT_ID is not set\n" {
		t.Fatal(p.Stderr)
	}
	// A bad drain is decided before either socket-activation lookup.
	env = goodEnv()
	env["DRAIN_SECONDS"] = "0"
	p = baseProcess(env, testSource(t), nil)
	p.LookupEnv = func(k string) (string, bool) {
		if k == "LISTEN_PID" || k == "LISTEN_FDS" {
			t.Fatalf("socket lookup before drain validation: %s", k)
		}
		v, ok := env[k]
		return v, ok
	}
	if code := Run(t.Context(), p); code != 2 || p.Stderr.(*countWriter).String() != "auth: DRAIN_SECONDS is '0', not a positive whole number of seconds\n" {
		t.Fatal(p.Stderr)
	}
}

func TestInheritedListenerFailuresAndOpenOrder(t *testing.T) {
	// R-GM45-T0NX R-83VK-OPJL
	env := goodEnv()
	source := testSource(t)
	p := baseProcess(env, source, nil)
	var unset []string
	calls := 0
	p.Unsetenv = func(k string) error { unset = append(unset, k); return nil }
	p.Inherit = func(fd uintptr) (net.Listener, error) {
		calls++
		if fd != 3 {
			t.Fatalf("fd %d", fd)
		}
		return nil, errors.New("bad listener")
	}
	if code := Run(t.Context(), p); code != 1 || p.Stderr.(*countWriter).String() != "auth: bad listener\n" || calls != 1 {
		t.Fatalf("code=%d diag=%q", code, p.Stderr)
	}
	slices.Sort(unset)
	if !slices.Equal(unset, []string{"LISTEN_FDNAMES", "LISTEN_FDS", "LISTEN_PID"}) {
		t.Fatal(unset)
	}
	if _, err := os.Stat(filepath.Join(source, "state", "auth.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("store opened before listener: %v", err)
	}
	assertEmptyDir(t, p.Dir)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	obstruction := filepath.Join(t.TempDir(), "parent-file")
	if err := os.WriteFile(obstruction, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	source = obstruction
	p = baseProcess(env, source, ln)
	if code := Run(t.Context(), p); code != 1 || !strings.HasPrefix(p.Stderr.(*countWriter).String(), "auth: cannot open database state/auth.db: ") {
		t.Fatalf("code=%d diag=%q", code, p.Stderr)
	}
	if p.Stdout.(*bytes.Buffer).Len() != 0 {
		t.Fatal("stdout on failure")
	}
}

type trackedListener struct {
	net.Listener
	closed atomic.Bool
}

func (ln *trackedListener) Close() error {
	ln.closed.Store(true)
	return ln.Listener.Close()
}

func TestRunTakesInjectedListener(t *testing.T) {
	// R-GNC2-6SEM R-FO7L-15H1
	for _, network := range []string{"tcp", "unix"} {
		for _, drain := range []string{"unset", "", "1"} {
			t.Run(network+"/"+drain, func(t *testing.T) {
				dir, err := os.MkdirTemp("", "auth-inherit-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.RemoveAll(dir) })
				address := "127.0.0.1:0"
				if network == "unix" {
					address = filepath.Join(dir, "serve.sock")
				}
				listener, err := (&net.ListenConfig{}).Listen(t.Context(), network, address)
				if err != nil {
					t.Fatal(err)
				}
				ln := &trackedListener{Listener: listener}
				t.Cleanup(func() { _ = listener.Close() })
				readyPath := filepath.Join(dir, "ready.sock")
				ready, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: readyPath, Net: "unixgram"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = ready.Close() })
				env := goodEnv()
				env["NOTIFY_SOCKET"] = readyPath
				if drain != "unset" {
					env["DRAIN_SECONDS"] = drain
				}
				p := baseProcess(env, testSource(t), ln)
				var descriptors []uintptr
				p.Inherit = func(fd uintptr) (net.Listener, error) {
					descriptors = append(descriptors, fd)
					return ln, nil
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan int, 1)
				go func() { done <- Run(ctx, p) }()
				if err := ready.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				if _, _, err := ready.ReadFromUnix(make([]byte, 32)); err != nil {
					t.Fatal(err)
				}
				transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
				}}
				defer transport.CloseIdleConnections()
				client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
				req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://auth/unknown", nil)
				if err != nil {
					t.Fatal(err)
				}
				response, err := client.Do(req)
				if err != nil {
					t.Fatalf("inherited listener did not answer: %v", err)
				}
				_ = response.Body.Close()
				cancel()
				<-done
				if !slices.Equal(descriptors, []uintptr{3}) {
					t.Fatalf("inherited descriptors = %v, want [3]", descriptors)
				}
				if !ln.closed.Load() {
					t.Fatal("Run returned without closing its listener")
				}
			})
		}
	}
}

func TestRunClosesListenerOnLaterFailure(t *testing.T) {
	// R-FO7L-15H1
	for _, failure := range []string{"store", "notify", "serve"} {
		t.Run(failure, func(t *testing.T) {
			env := goodEnv()
			source := testSource(t)
			var listener net.Listener
			if failure == "serve" {
				listener = &brokenListener{err: errors.New("accept failed")}
			} else {
				var err error
				listener, err = (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
			}
			if failure == "store" {
				obstruction := filepath.Join(t.TempDir(), "parent-file")
				if err := os.WriteFile(obstruction, []byte("not a directory"), 0o600); err != nil {
					t.Fatal(err)
				}
				source = obstruction
			}
			if failure == "notify" {
				env["NOTIFY_SOCKET"] = filepath.Join(t.TempDir(), "missing.sock")
			}
			ln := &trackedListener{Listener: listener}
			p := baseProcess(env, source, ln)
			Run(t.Context(), p)
			if !ln.closed.Load() {
				t.Fatal("Run returned without closing its listener")
			}
		})
	}
}

func TestServeReadinessAndInjectedSeam(t *testing.T) {
	// R-7BTV-VZHM R-T2AT-YN14 R-T3IQ-CERT R-N3VE-FLYK R-N6B7-75FY R-5RXL-FWKQ R-OYUS-DBTQ R-P7DA-2YYB
	for _, preexisting := range []bool{false, true} {
		t.Run(strconv.FormatBool(preexisting), func(t *testing.T) {
			source := testSource(t)
			if preexisting {
				h, err := db.Open(t.Context(), db.Config{Path: filepath.Join(source, "state", "auth.db"), Migrations: auth.Migrations(), Now: baseProcess(goodEnv(), source, nil).Now})
				if err != nil {
					t.Fatal(err)
				}
				if err := h.Close(); err != nil {
					t.Fatal(err)
				}
			}
			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			env := goodEnv()
			dir, err := os.MkdirTemp("", "auth-notify-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			addr := filepath.Join(dir, "notify.sock")
			if preexisting {
				addr = "@" + filepath.Base(dir)
			}
			notifyLn, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = notifyLn.Close() }()
			env["NOTIFY_SOCKET"] = addr
			p := baseProcess(env, source, ln)
			// R-T4RU-LM2C: no request may consult the banner source.
			p.Banner = func(page.User) page.Banner { t.Error("banner called without request"); return page.Banner{} }
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan int, 1)
			go func() { done <- Run(ctx, p) }()
			if err := notifyLn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 32)
			n, _, err := notifyLn.ReadFromUnix(buf)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			if string(buf[:n]) != "READY=1" {
				t.Fatalf("notify %q", buf[:n])
			}

			cancel()
			if code := <-done; code != 0 {
				t.Fatalf("code=%d diag=%q", code, p.Stderr)
			}
			if p.Stdout.(*bytes.Buffer).Len() != 0 || p.Stderr.(*countWriter).Len() != 0 {
				t.Fatalf("streams %q %q", p.Stdout, p.Stderr)
			}
			assertNoNotification(t, notifyLn)
			if _, err := os.Stat(filepath.Join(source, "state", "auth.db")); err != nil {
				t.Fatalf("store not opened: %v", err)
			}
		})
	}
}

func TestRunWiresIssuerAndRandomness(t *testing.T) {
	// R-T2AT-YN14 R-7BTV-VZHM: serve a request through Run's inherited listener.
	var issuerCalls atomic.Int32
	credentials := make(chan [2]string, 1)
	var issuer *httptest.Server
	issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuerCalls.Add(1)
		if r.URL.Path == "/token" {
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			id, secret, ok := r.BasicAuth()
			if !ok {
				id, secret = r.Form.Get("client_id"), r.Form.Get("client_secret")
			}
			credentials <- [2]string{id, secret}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"unused","token_type":"Bearer"}`)
			return
		}
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/authorize",
			"token_endpoint": issuer.URL + "/token", "jwks_uri": issuer.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"},
		})
	}))
	defer issuer.Close()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dir, err := os.MkdirTemp("", "auth-notify-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	addr := filepath.Join(dir, "notify.sock")
	ready, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ready.Close() }()
	env := goodEnv()
	env["NOTIFY_SOCKET"] = addr
	source := testSource(t)
	p := baseProcess(env, source, ln)
	handle, err := db.Open(t.Context(), db.Config{Path: filepath.Join(p.Dir, "state", "auth.db"), Migrations: auth.Migrations(), Now: p.Now})
	st := store.New(handle, &synchronizedRand{})
	if err != nil {
		t.Fatal(err)
	}
	u, _, err := st.UpsertUserOnLogin("issuer", "subject", "user@example.test", p.Now())
	if err != nil {
		t.Fatal(err)
	}
	session, err := st.CreateSession(u.ID, p.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := handle.Close(); err != nil {
		t.Fatal(err)
	}
	bannerCalls := 0
	p.Banner = func(u page.User) page.Banner {
		bannerCalls++
		return page.Banner{Service: "injected-banner", Email: u.Email, ProfileURL: u.ProfileURL, LogoutURL: u.LogoutURL}
	}
	p.OIDCIssuer = issuer.URL
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, p) }()
	if err := ready.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	if _, _, err := ready.ReadFromUnix(buf); err != nil {
		t.Fatal(err)
	}
	if issuerCalls.Load() != 0 {
		t.Fatal("issuer contacted before a request")
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	reqCtx, reqCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+ln.Addr().String()+"/login/google", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	verifier := idcodec.Encode(bytes.Repeat([]byte{0x42}, 32))
	sum := sha256.Sum256([]byte(verifier))
	if resp.StatusCode != http.StatusFound || loc.Scheme+"://"+loc.Host+loc.Path != issuer.URL+"/authorize" || loc.Query().Get("client_id") != "id" || loc.Query().Get("hd") != "example.test" || loc.Query().Get("state") != idcodec.Encode(bytes.Repeat([]byte{0x42}, 16)) || loc.Query().Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Fatalf("status=%d location=%s", resp.StatusCode, loc)
	}
	callback, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+ln.Addr().String()+"/login/google/callback?code=test&state="+url.QueryEscape(loc.Query().Get("state")), nil)
	if err != nil {
		t.Fatal(err)
	}
	callback.Header.Set("X-Request-Id", "wiring")
	failure, err := client.Do(callback)
	if err != nil {
		t.Fatal(err)
	}
	_ = failure.Body.Close()
	if failure.StatusCode != http.StatusBadGateway {
		t.Fatalf("callback status=%d", failure.StatusCode)
	}
	if got := <-credentials; got != [2]string{"id", "secret"} {
		t.Fatalf("client credentials=%q", got)
	}
	// The client supplies the reason; its wording is not part of Run's contract.
	_, exchangeErr := google.NewClient("id", "secret", "example.test", issuer.URL).Exchange(reqCtx, "test", verifier, loc.Query().Get("redirect_uri"))
	if exchangeErr == nil {
		t.Fatal("fake token response unexpectedly supplied an ID token")
	}
	profile, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+ln.Addr().String()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	profile.AddCookie(&http.Cookie{Name: "ikigenba_session", Value: session.ID, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	page, err := client.Do(profile)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(page.Body)
	_ = page.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("Run=%d diagnostic=%q", code, p.Stderr)
	}
	// R-5RXL-FWKQ R-2J42-BC4C: handled provider trouble records its status without a diagnostic.
	if got := p.Stderr.(*countWriter); got.String() != "" || got.calls != 0 || p.Stdout.(*bytes.Buffer).Len() != 0 {
		t.Fatalf("stdout=%q stderr=%q calls=%d", p.Stdout, got.String(), got.calls)
	}
	foundFailure := false
	for _, e := range p.Sink.(*telemetry.Capture).Events() {
		if e.Name == "request.finished" && e.RequestID == "wiring" {
			foundFailure = e.Attrs["status"] == int64(502)
		}
	}
	if !foundFailure {
		t.Fatal("no request.finished status for handled provider failure")
	}
	if bannerCalls == 0 || !bytes.Contains(body, []byte("injected-banner")) {
		t.Fatalf("banner calls=%d page=%s", bannerCalls, body)
	}
}

func TestNotificationFailureAndServeFailure(t *testing.T) {
	// R-N53A-TDP9 R-N8QZ-YOXC
	env := goodEnv()
	env["NOTIFY_SOCKET"] = filepath.Join(t.TempDir(), "absent.sock")
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := baseProcess(env, testSource(t), ln)
	_, dialErr := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: env["NOTIFY_SOCKET"], Net: "unixgram"})
	if dialErr == nil {
		t.Fatal("missing notification socket unexpectedly accepted a datagram")
	}
	if code := Run(t.Context(), p); code != 1 || p.Stderr.(*countWriter).String() != "auth: "+dialErr.Error()+"\n" || p.Stderr.(*countWriter).calls != 1 {
		t.Fatalf("code=%d diag=%q", code, p.Stderr)
	}
	// A listener with a failing Accept makes Serve report its error.
	delete(env, "NOTIFY_SOCKET")
	p = baseProcess(env, testSource(t), &brokenListener{err: errors.New("accept failed")})
	if code := Run(t.Context(), p); code != 1 || p.Stderr.(*countWriter).String() != "auth: accept failed\n" {
		t.Fatalf("code=%d diag=%q", code, p.Stderr)
	}
}

func TestDrainDuration(t *testing.T) {
	// R-MP8L-UD28
	if got := drainDuration("1"); got != time.Second {
		t.Fatal(got)
	}
	maxSeconds := int64(^uint64(0)>>1) / int64(time.Second)
	if got := drainDuration(strconv.FormatInt(maxSeconds, 10)); got != time.Duration(maxSeconds)*time.Second {
		t.Fatal(got)
	}
	for _, value := range []string{strconv.FormatInt(maxSeconds+1, 10), strings.Repeat("9", 1000)} {
		if got := drainDuration(value); got != time.Duration(1<<63-1) {
			t.Fatalf("%q = %v", value, got)
		}
	}
}

func TestRunUsesConfiguredDrainDeadline(t *testing.T) {
	// R-MP8L-UD28 R-KON7-OYQU: hold a callback inside Google so Run must use Serve's drain.
	for _, tc := range []struct {
		name, setting string
		want          time.Duration
	}{
		{"configured", "1", time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			arrived := make(chan struct{}, 1)
			release := make(chan struct{})
			var issuer *httptest.Server
			issuer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/.well-known/openid-configuration":
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]any{"issuer": issuer.URL, "authorization_endpoint": issuer.URL + "/authorize", "token_endpoint": issuer.URL + "/token", "jwks_uri": issuer.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"}})
				case "/token":
					arrived <- struct{}{}
					<-release
				default:
					http.NotFound(w, r)
				}
			}))
			defer issuer.Close()
			defer close(release)
			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			dir, err := os.MkdirTemp("", "auth-notify-")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			addr := filepath.Join(dir, "notify.sock")
			ready, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ready.Close() }()
			env := goodEnv()
			env["NOTIFY_SOCKET"] = addr
			if tc.setting != "" {
				env["DRAIN_SECONDS"] = tc.setting
			}
			p := baseProcess(env, testSource(t), ln)
			callbackFinished := make(chan struct{}, 1)
			output := &overrunWriter{finished: callbackFinished}
			p.Stderr = output
			sink := &overrunSink{finished: callbackFinished}
			p.Sink = sink
			p.OIDCIssuer = issuer.URL
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(errors.New("cleanup"))
			done := make(chan int, 1)
			go func() { done <- Run(ctx, p) }()
			if err := ready.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 32)
			if _, _, err := ready.ReadFromUnix(buf); err != nil {
				t.Fatal(err)
			}
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			loginCtx, loginCancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer loginCancel()
			login, err := http.NewRequestWithContext(loginCtx, http.MethodGet, "http://"+ln.Addr().String()+"/login/google", nil)
			if err != nil {
				t.Fatal(err)
			}
			login.Header.Set("X-Request-Id", "drain-login")
			response, err := client.Do(login)
			if err != nil {
				t.Fatal(err)
			}
			loginResponseBytes, err := io.Copy(io.Discard, response.Body)
			_ = response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != http.StatusFound {
				t.Fatalf("login status=%d", response.StatusCode)
			}
			loc, err := url.Parse(response.Header.Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			callbackCtx, callbackCancel := context.WithTimeout(t.Context(), tc.want+5*time.Second)
			defer callbackCancel()
			callback, err := http.NewRequestWithContext(callbackCtx, http.MethodGet, "http://"+ln.Addr().String()+"/login/google/callback?state="+url.QueryEscape(loc.Query().Get("state"))+"&code=held", nil)
			if err != nil {
				t.Fatal(err)
			}
			callback.Header.Set("X-Request-Id", "drain-callback")
			callbackDone := make(chan struct{})
			go func() {
				resp, err := client.Do(callback)
				if err == nil {
					_ = resp.Body.Close()
				}
				close(callbackDone)
			}()
			select {
			case <-arrived:
			case <-time.After(5 * time.Second):
				t.Fatal("callback did not reach token endpoint")
			}
			started := time.Now()
			cancel(errors.New("overrun test stop"))
			select {
			case code := <-done:
				t.Fatalf("Run returned early: %d", code)
			case <-time.After(tc.want - 100*time.Millisecond):
			}
			select {
			case code := <-done:
				if code != 1 {
					t.Fatalf("Run=%d", code)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Run missed drain deadline")
			}
			if elapsed := time.Since(started); elapsed < tc.want-100*time.Millisecond || elapsed > tc.want+2*time.Second {
				t.Fatalf("drain elapsed %s, want %s", elapsed, tc.want)
			}
			// A closed connection cancels the held callback; wait for its final
			// event whether it reaches the sink or the fallback stream.
			select {
			case <-callbackFinished:
			case <-time.After(5 * time.Second):
				t.Fatal("callback did not record its final event")
			}
			got := output.String()
			// The callback's connection was cut off, so its response body is
			// unavailable here. Keep its reported count in the exact fallback
			// comparison; the server tests prove body-byte count correctness.
			callbackResponseBytes := int64(-1)
			for _, line := range strings.Split(got, "\n") {
				data, ok := strings.CutPrefix(line, "auth: undelivered event: ")
				if !ok {
					continue
				}
				var event struct {
					Name      string `json:"event"`
					RequestID string `json:"request_id"`
					Attrs     struct {
						ResponseBytes int64 `json:"response_bytes"`
					} `json:"attrs"`
				}
				if err := json.Unmarshal([]byte(data), &event); err != nil {
					t.Fatal(err)
				}
				if event.Name == "request.finished" && event.RequestID == "drain-callback" {
					callbackResponseBytes = event.Attrs.ResponseBytes
				}
			}
			if callbackResponseBytes < 0 {
				t.Fatalf("callback response byte count=%d, want nonnegative count", callbackResponseBytes)
			}
			wantEvents := []telemetry.Event{
				{Time: p.Now(), Service: "auth", Name: "service.started", Attrs: telemetry.Attrs{"version": p.Version}},
				{Time: p.Now(), Service: "auth", Name: "request.started", RequestID: "drain-login", Attrs: telemetry.Attrs{"method": "GET", "path": "/login/google"}},
				{Time: p.Now(), Service: "auth", Name: "request.finished", RequestID: "drain-login", Attrs: telemetry.Attrs{"status": 302, "duration_us": 0, "request_bytes": 0, "response_bytes": loginResponseBytes}},
				{Time: p.Now(), Service: "auth", Name: "request.started", RequestID: "drain-callback", Attrs: telemetry.Attrs{"method": "GET", "path": "/login/google/callback"}},
				{Time: p.Now(), Service: "auth", Name: "sign_in.refused", RequestID: "drain-callback", Attrs: telemetry.Attrs{"reason": "provider_failed"}},
				{Time: p.Now(), Service: "auth", Name: "request.finished", RequestID: "drain-callback", Attrs: telemetry.Attrs{"status": 502, "duration_us": 0, "request_bytes": 0, "response_bytes": callbackResponseBytes}},
				{Time: p.Now(), Service: "auth", Name: "service.stopping", Attrs: telemetry.Attrs{"reason": context.Cause(ctx).Error()}},
			}
			wantLines := make([]string, len(wantEvents))
			for i, e := range wantEvents {
				data, err := e.MarshalJSON()
				if err != nil {
					t.Fatal(err)
				}
				wantLines[i] = "auth: undelivered event: " + string(data)
			}
			if !strings.HasSuffix(got, "\n") {
				t.Fatalf("unterminated diagnostic: %q", got)
			}
			lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
			calls := output.Calls()
			if len(calls) != len(lines) {
				t.Fatalf("fallback writes=%d lines=%d", len(calls), len(lines))
			}
			for i, line := range lines {
				if calls[i] != line+"\n" {
					t.Fatalf("non-atomic diagnostic: %q", calls[i])
				}
			}
			if len(lines) != len(wantEvents)+1 {
				t.Fatalf("event accounting: %q", got)
			}
			positions := make([]int, len(wantEvents))
			for i, want := range wantLines {
				positions[i] = -1
				for j, line := range lines {
					if line == want {
						if positions[i] >= 0 {
							t.Fatalf("duplicate event: %q", line)
						}
						positions[i] = j
					}
				}
				if positions[i] < 0 {
					t.Fatalf("missing exact fallback %q in %q", want, got)
				}
			}
			// These four events were all recorded before cancellation and could not
			// be delivered: the sink held its first call until that call's context ended.
			for i := range 4 {
				if positions[i] != i {
					t.Fatalf("pre-overrun event order: %q", got)
				}
			}
			stop := positions[6]
			if stop < 4 || positions[4] > positions[5] {
				t.Fatalf("event order: %q", got)
			}
			diagnostic := -1
			for i, line := range lines {
				if line == "auth: stopped with 1 request unfinished" {
					diagnostic = i
				}
			}
			if diagnostic <= stop {
				t.Fatalf("stopping must precede the diagnostic: %q", got)
			}
			if events := sink.capture.Events(); len(events) != 0 {
				t.Fatalf("done-context delivery accepted events: %+v", events)
			}
			// Callback domain/finished events may fall on either side of Serve's
			// return; writer-after-Shutdown rejection is proved separately below.
			_ = callbackDone
		})
	}
}

func TestEmptyNotificationAndHugeDrainServe(t *testing.T) {
	// R-N3VE-FLYK R-MMST-2TKU R-MP8L-UD28
	for _, drain := range []string{"1", strings.Repeat("9", 100)} {
		t.Run(drain[:1], func(t *testing.T) {
			env := goodEnv()
			env["NOTIFY_SOCKET"] = ""
			env["DRAIN_SECONDS"] = drain
			ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			p := baseProcess(env, testSource(t), ln)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p.Sink = cancelStartedSink{cancel: cancel}
			if code := Run(ctx, p); code != 0 || p.Stderr.(*countWriter).Len() != 0 {
				t.Fatalf("code=%d diagnostic=%q", code, p.Stderr)
			}
		})
	}
}

type overlapWriter struct {
	active     atomic.Int32
	calls      atomic.Int32
	overlapped atomic.Bool
}

type synchronizedRand struct {
	mu   sync.Mutex
	next byte
}

func (r *synchronizedRand) Read(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	for i := range b {
		b[i] = r.next
	}
	return len(b), nil
}

func (w *overlapWriter) Write(b []byte) (int, error) {
	if w.active.Add(1) != 1 {
		w.overlapped.Store(true)
	}
	w.calls.Add(1)
	for range 100 {
		runtime.Gosched()
	}
	w.active.Add(-1)
	return len(b), nil
}

func TestDiagnosticWriterSerializesCalls(t *testing.T) {
	// R-5T5H-TOBF: a full trail queue sends concurrent request events to the shared diagnostic writer.
	underlying := new(overlapWriter)
	issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer issuer.Close()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	dir, err := os.MkdirTemp("", "auth-notify-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	addr := filepath.Join(dir, "notify.sock")
	ready, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ready.Close() }()
	env := goodEnv()
	env["NOTIFY_SOCKET"] = addr
	p := baseProcess(env, testSource(t), ln)
	p.OIDCIssuer = issuer.URL
	p.Stderr = underlying
	sink := &blockingRejectSink{entered: make(chan struct{}), release: make(chan struct{})}
	p.Sink = sink
	p.Rand = &synchronizedRand{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- Run(ctx, p) }()
	if err := ready.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	if _, _, err := ready.ReadFromUnix(buf); err != nil {
		t.Fatal(err)
	}
	<-sink.entered
	client := &http.Client{Timeout: 5 * time.Second}
	for range telemetry.QueueCapacity / 2 {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+ln.Addr().String()+"/missing", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	const count = 30
	var wg sync.WaitGroup
	wg.Add(count)
	problems := make(chan error, count)
	for range count {
		go func() {
			defer wg.Done()
			reqCtx, reqCancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer reqCancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+ln.Addr().String()+"/missing", nil)
			if err != nil {
				problems <- err
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				problems <- err
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				problems <- fmt.Errorf("status %d", resp.StatusCode)
			}
		}()
	}
	wg.Wait()
	close(problems)
	for err := range problems {
		t.Error(err)
	}
	close(sink.release)
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("Run=%d", code)
	}
	if underlying.calls.Load() < count {
		t.Fatalf("writes=%d", underlying.calls.Load())
	}
	if underlying.overlapped.Load() {
		t.Fatal("concurrent underlying writes")
	}
}

type brokenListener struct{ err error }

func (b *brokenListener) Accept() (net.Conn, error) { return nil, b.err }
func (b *brokenListener) Close() error              { return nil }
func (b *brokenListener) Addr() net.Addr            { return &net.TCPAddr{} }

func TestSocketUsageErrorsHaveNoServingSideEffects(t *testing.T) {
	// R-81FR-X627 R-82NO-AXSW
	dir, err := os.MkdirTemp("", "auth-notify-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	addr := filepath.Join(dir, "notify.sock")
	notifications, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: addr, Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notifications.Close() }()
	for _, fds := range []string{"0", "002", strings.Repeat("9", 100)} {
		for _, drain := range []string{"unset", "", "1", "9999999999999999999999999"} {
			t.Run(fds+"/"+drain, func(t *testing.T) {
				env := goodEnv()
				env["LISTEN_FDS"] = fds
				env["NOTIFY_SOCKET"] = addr
				if drain != "unset" {
					env["DRAIN_SECONDS"] = drain
				}
				p := baseProcess(env, testSource(t), nil)
				p.Inherit = func(uintptr) (net.Listener, error) {
					t.Fatal("attempted listener inheritance")
					return nil, errors.New("unexpected inheritance")
				}
				p.Unsetenv = func(string) error { t.Fatal("removed environment variable"); return nil }
				want := "auth: no socket was passed in" + wantSocketHint
				if fds != "0" {
					want = "auth: " + fds + " sockets were passed in, expected 1" + wantSocketHint
				}
				if code := Run(t.Context(), p); code != 2 || p.Stdout.(*bytes.Buffer).Len() != 0 || p.Stderr.(*countWriter).String() != want {
					t.Fatalf("code=%d stdout=%q stderr=%q", code, p.Stdout, p.Stderr)
				}
				if _, err := os.Stat(filepath.Join(p.Dir, "state", "auth.db")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("database opened: %v", err)
				}
				assertEmptyDir(t, p.Dir)
				assertNoNotification(t, notifications)
			})
		}
	}
}

func assertNoNotification(t *testing.T, notifications *net.UnixConn) {
	t.Helper()
	// Run has returned synchronously: inspect the datagram queue without waiting.
	raw, err := notifications.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var receiveErr error
	if err := raw.Read(func(fd uintptr) bool {
		_, _, receiveErr = syscall.Recvfrom(int(fd), make([]byte, 32), syscall.MSG_DONTWAIT)
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(receiveErr, syscall.EAGAIN) {
		t.Fatalf("notification queue was not empty: %v", receiveErr)
	}
}

// overrunSink holds the first delivery until its context ends. Every call
// completing with a live context succeeds, and every done-context call fails.
type overrunSink struct {
	entered chan struct{}
	doneAwareSink
	first    bool
	finished chan struct{}
}

func (s *overrunSink) Deliver(ctx context.Context, e telemetry.Event) error {
	if !s.first {
		s.first = true
		if s.entered != nil {
			close(s.entered)
		}
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	err := s.doneAwareSink.Deliver(ctx, e)
	if e.Name == "request.finished" && e.RequestID == "drain-callback" {
		s.finished <- struct{}{}
	}
	return err
}

type overrunWriter struct {
	calls []string
	mu    sync.Mutex
	bytes.Buffer
	finished chan struct{}
}

func (w *overrunWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n, err := w.Buffer.Write(b)
	w.calls = append(w.calls, string(b))
	if bytes.Contains(b, []byte(`"event":"request.finished"`)) && bytes.Contains(b, []byte(`"request_id":"drain-callback"`)) {
		w.finished <- struct{}{}
	}
	return n, err
}
func (w *overrunWriter) String() string { w.mu.Lock(); defer w.mu.Unlock(); return w.Buffer.String() }

func (w *overrunWriter) Calls() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.calls)
}

func TestOverrunWriterRejectsEventsAfterShutdown(t *testing.T) {
	// R-KON7-OYQU R-WDMN-5QBC: Run's expired shutdown uses this published
	// writer behavior for any request event recorded after Serve has returned.
	sink := &overrunSink{entered: make(chan struct{})}
	var output bytes.Buffer
	now := func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }
	writer := telemetry.New(telemetry.Config{Service: "auth", Version: "test display", Sink: sink, Stderr: &output, Now: now, Rand: zeroRand{}})
	writer.Ready()
	<-sink.entered
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	writer.Shutdown(ctx, "overrun")
	writer.Emit(t.Context(), "sign_in.refused", telemetry.Attrs{"reason": "provider_failed"})
	writer.Emit(t.Context(), "request.finished", telemetry.Attrs{"status": 502, "duration_us": 0})
	expected := []telemetry.Event{
		{Time: now(), Service: "auth", Name: "service.started", Attrs: telemetry.Attrs{"version": "test display"}},
		{Time: now(), Service: "auth", Name: "service.stopping", Attrs: telemetry.Attrs{"reason": "overrun"}},
		{Time: now(), Service: "auth", Name: "sign_in.refused", Attrs: telemetry.Attrs{"reason": "provider_failed"}},
		{Time: now(), Service: "auth", Name: "request.finished", Attrs: telemetry.Attrs{"status": 502, "duration_us": 0}},
	}
	var want strings.Builder
	for _, event := range expected {
		data, err := event.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		want.WriteString("auth: undelivered event: ")
		want.Write(data)
		want.WriteByte('\n')
	}
	if got := output.String(); got != want.String() {
		t.Fatalf("fallback=%q want=%q", got, want.String())
	}
	if events := sink.capture.Events(); len(events) != 0 {
		t.Fatalf("late events delivered: %+v", events)
	}
}

type cancelStartedSink struct{ cancel context.CancelFunc }

func (s cancelStartedSink) Deliver(_ context.Context, e telemetry.Event) error {
	if e.Name == "service.started" {
		s.cancel()
	}
	return nil
}
