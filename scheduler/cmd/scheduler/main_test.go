package main_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/identity"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/appkit/version"
	"github.com/ikigenba/ikigenba/scheduler/internal/calls"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/tools"
)

const ownerEmail = "owner@example.test"

// TestBinary is the one test that runs the binary; every other test goes
// through the run seam.
//
// R-KFM5-DA9N R-RG4R-J136
func TestBinary(t *testing.T) {
	const commit, release = "0123456789abcdef-dirty", "binary-test-release"
	t.Setenv(version.CommitVariable, commit)
	t.Setenv(version.ReleaseVariable, release)
	t.Setenv(services.Variable, "")
	display := version.Read().String()
	identified := map[string]string{version.CommitVariable: commit, version.ReleaseVariable: release}
	configured := map[string]string{
		"SCHEDULER_OWNER_NAME": "Robin Fields", "SCHEDULER_OWNER_EMAIL": ownerEmail, "SCHEDULER_OWNER_PHONE": "(218) 555-0100",
		"SCHEDULER_MEET_URL": "https://meet.example.com/abc-defg-hij", "SCHEDULER_HOURS": "9-17", "SCHEDULER_DAYS": "monday-friday", "SCHEDULER_TIME_ZONE": "America/Chicago",
		"SCHEDULER_GOOGLE_ACCOUNT": "account@example.test", "SCHEDULER_GOOGLE_KEY": throwawayKey(t),
		"SCHEDULER_NOTICE_DAYS": "2", "SCHEDULER_REQUESTS_PER_HOUR": "5", "SCHEDULER_MAX_HOLDS": "5", "SCHEDULER_EMAILS_PER_DAY": "30",
		"SCHEDULER_SITE_URL": "https://example.com/schedule/",
	}
	maps.Copy(configured, identified)
	root := buildBinary(t)

	// What ends by itself ends as it does through the run seam.
	for _, tc := range []struct {
		arg     string
		env     map[string]string
		version string
	}{
		{"--version", identified, display},
		{"--version", nil, ""},
		{"manifest", identified, display},
		{"bogus", identified, display},
		{"", identified, display},
		{"", configured, display},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := command(ctx, t, tc.arg)
		cmd.Env, cmd.Dir = environment(tc.env), workdir(t, root)
		var out, diagnostic, wantOut, wantDiagnostic bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &diagnostic
		err := cmd.Run()
		cancel()
		if cmd.ProcessState == nil {
			t.Fatal(err)
		}
		p := cli.Process{
			LookupEnv: func(key string) (string, bool) { value, ok := tc.env[key]; return value, ok },
			Inherit:   func(uintptr) (net.Listener, error) { return nil, errors.New("no socket was passed in") },
			Stdout:    &wantOut, Stderr: &wantDiagnostic, Version: tc.version, Now: time.Now, Dir: t.TempDir(),
		}
		if tc.arg != "" {
			p.Args = []string{tc.arg}
		}
		want := cli.Run(context.Background(), p)
		if code := cmd.ProcessState.ExitCode(); code != want || out.String() != wantOut.String() || diagnostic.String() != wantDiagnostic.String() {
			t.Fatalf("argument %q: code %d, stdout %q, stderr %q; want %d, %q, %q", tc.arg, code, out.String(), diagnostic.String(), want, wantOut.String(), wantDiagnostic.String())
		}
	}

	for _, stop := range []struct {
		signal syscall.Signal
		name   string
	}{{syscall.SIGTERM, "SIGTERM"}, {syscall.SIGINT, "SIGINT"}} {
		capture, path := trailSocket(t)
		env := maps.Clone(configured)
		env[services.Variable] = path
		env["IKIGENBA_SANDBOX"] = "1"             // so that its Google is the stand-in
		env["HTTPS_PROXY"] = "http://127.0.0.1:0" // which nothing answers, should it be another
		begun := time.Now()
		child := start(t, workdir(t, root), env)
		child.reachesStandIn(t)
		child.stop(t, stop.signal)
		if child.out.Len() != 0 || child.diagnostic.Len() != 0 {
			t.Fatalf("stdout %q, stderr %q", child.out.String(), child.diagnostic.String())
		}
		events := capture.Events()
		if len(events) < 2 {
			t.Fatalf("events %+v", events)
		}
		first, last := events[0], events[len(events)-1]
		if first.Name != "service.started" || first.Attrs["version"] != display || last.Name != "service.stopping" || last.Attrs["reason"] != stop.name {
			t.Fatalf("the trail runs from %+v to %+v", first, last)
		}
		if first.Time.Before(begun.Add(-time.Second)) || last.Time.After(time.Now().Add(time.Second)) {
			t.Fatalf("the trail runs from %v to %v, not on the real clock", first.Time, last.Time)
		}
	}
}

func environment(values map[string]string) []string {
	env := []string{}
	for name, value := range values {
		env = append(env, name+"="+value)
	}
	return env
}

// throwawayKey is a service account's key made for this run, as the setting
// carries one.
func throwawayKey(t *testing.T) string {
	t.Helper()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(map[string]string{
		"client_email": "signer@example.test", "private_key_id": "made-up-key",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func buildBinary(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	tree, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tree.Close() }()
	file, err := tree.OpenFile("scheduler", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	// The compiler writes its product straight into the test's own file.
	cmd := exec.CommandContext(ctx, "go", "build", "-o", "/dev/stdout", ".")
	var diagnostic bytes.Buffer
	cmd.Stdout, cmd.Stderr = file, &diagnostic
	if err := cmd.Run(); err != nil {
		t.Fatalf("build: %v\n%s", err, diagnostic.String())
	}
	if err := file.Chmod(0700); err != nil {
		t.Fatal(err)
	}
	return root
}

// workdir makes an empty directory beside the binary, which every command
// names from there.
func workdir(t *testing.T, root string) string {
	t.Helper()
	dir, err := os.MkdirTemp(root, "work-")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func command(ctx context.Context, t *testing.T, arg string) *exec.Cmd {
	t.Helper()
	switch arg {
	case "--version":
		return exec.CommandContext(ctx, "../scheduler", "--version")
	case "manifest":
		return exec.CommandContext(ctx, "../scheduler", "manifest")
	case "bogus":
		return exec.CommandContext(ctx, "../scheduler", "bogus")
	case "":
		return exec.CommandContext(ctx, "../scheduler")
	}
	t.Fatalf("unknown argument %q", arg)
	return nil
}

type child struct {
	cmd             *exec.Cmd
	out, diagnostic bytes.Buffer
	done            chan error
	finished        bool
	mcp             *mcp.Client
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "scheduler-binary-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

// start stands in for systemd: it passes the binary a listening socket as
// descriptor 3 and waits for READY=1, by which the database must be there.
func start(t *testing.T, dir string, env map[string]string) *child {
	t.Helper()
	sockets := shortDir(t)
	socket := filepath.Join(sockets, "http")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	defer func() { _ = ln.Close() }()
	file, err := ln.File()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(sockets, "notify"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = notify.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `LISTEN_PID=$$ LISTEN_FDS=1 exec "$0"`, "../scheduler")
	cmd.Env = append(environment(env), "NOTIFY_SOCKET="+notify.LocalAddr().String())
	cmd.Dir, cmd.ExtraFiles = dir, []*os.File{file}
	c := &child{cmd: cmd, done: make(chan error, 1)}
	cmd.Stdout, cmd.Stderr = &c.out, &c.diagnostic
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	go func() { c.done <- cmd.Wait() }()
	transport := telemetry.SocketTransport(socket)
	c.mcp = mcp.NewClient(mcp.ClientConfig{Endpoint: "http://scheduler/mcp", HTTPClient: &http.Client{Transport: transport, Timeout: 10 * time.Second}, Name: "binary-test"})
	t.Cleanup(func() {
		cancel()
		if !c.finished {
			_ = cmd.Process.Kill()
			<-c.done
		}
		transport.CloseIdleConnections()
	})
	if err := notify.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var message [128]byte
	n, _, err := notify.ReadFromUnix(message[:])
	if err != nil || string(message[:n]) != "READY=1" {
		t.Fatalf("readiness %q, %v", message[:n], err)
	}
	if info, err := os.Stat(filepath.Join(dir, "state", "scheduler.db")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("no database at readiness: %v", err)
	}
	return c
}

// reachesStandIn waits until list_times tells how Google answered the first
// pass, which only the stand-in can have done without a fault.
func (c *child) reachesStandIn(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	state := calls.GoogleUnknown
	for state == calls.GoogleUnknown {
		result, err := c.mcp.CallTool(ctx, identity.Caller{UserID: "binary-owner", Email: ownerEmail}, "list_times", json.RawMessage(`{}`))
		if err != nil || result.IsError() {
			t.Fatalf("list_times: %+v, %v", result, err)
		}
		text, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var answer struct {
			StructuredContent tools.TimesResult `json:"structuredContent"`
		}
		if err := json.Unmarshal(text, &answer); err != nil {
			t.Fatal(err)
		}
		state = answer.StructuredContent.Google.State
	}
	if state != calls.GoogleWorking {
		t.Fatalf("Google is %s", state)
	}
}

func (c *child) stop(t *testing.T, signal syscall.Signal) {
	t.Helper()
	if err := c.cmd.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-c.done:
		c.finished = true
		if err != nil {
			t.Fatalf("stop: %v; stdout %q, stderr %q", err, c.out.String(), c.diagnostic.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the binary did not stop")
	}
}

// trailSocket stands in for telemetry and returns a services file naming it.
func trailSocket(t *testing.T) (*telemetry.Capture, string) {
	t.Helper()
	socket := filepath.Join(shortDir(t), "telemetry")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	capture := new(telemetry.Capture)
	mux := http.NewServeMux()
	mux.Handle(telemetry.IngestPath, telemetry.IngestHandler(capture))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	b, err := json.Marshal(map[string]any{"services": []map[string]any{{"name": telemetry.ServiceName, "socket": socket, "url": "http://telemetry.test", "description": "trail", "enabled": true, "mcp": false}}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "services.json")
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return capture, path
}
