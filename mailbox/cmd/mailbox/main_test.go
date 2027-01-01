package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/appkit/version"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/cli"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
)

// deadline fails the test when the binary does not do what it waits for.
const deadline = 10 * time.Second

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// R-IHIL-D2R0, R-5YQC-RUM1
func TestBinary(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "mailbox")
	build := exec.Command("go")
	build.Args = append(build.Args, "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	commit := strings.Repeat("a1b2c3d4", 5)
	t.Setenv(version.CommitVariable, commit)
	t.Setenv(version.ReleaseVariable, "the release of this test")
	t.Setenv(services.Variable, "")
	id := version.Read()
	env := []string{version.CommitVariable + "=" + commit, version.ReleaseVariable + "=" + id.Release}

	// A command, a refused one, and a start by hand do what cli.Run does.
	for _, tc := range []struct {
		env     []string
		version string
		args    []string
	}{
		{env, id.String(), []string{"--version"}},
		{[]string{}, "", []string{"--version"}},
		{env, id.String(), []string{"manifest"}},
		{env, id.String(), []string{"bogus"}},
		{env, id.String(), nil},
	} {
		var out, errout, wantOut, wantErr bytes.Buffer
		wantCode := cli.Run(t.Context(), cli.Process{
			Args: tc.args, Version: tc.version, Dir: t.TempDir(), Stdout: &wantOut, Stderr: &wantErr,
			LookupEnv: func(string) (string, bool) { return "", false },
			Inherit:   func(uintptr) (net.Listener, error) { return nil, net.ErrClosed },
		})
		command := &exec.Cmd{Path: binary, Args: append([]string{binary}, tc.args...), Env: tc.env, Dir: t.TempDir(), Stdout: &out, Stderr: &errout}
		_ = command.Run()
		if code := command.ProcessState.ExitCode(); code != wantCode || out.String() != wantOut.String() || errout.String() != wantErr.String() {
			t.Errorf("%q: %d, %q, %q; want %d, %q, %q", tc.args, code, &out, &errout, wantCode, &wantOut, &wantErr)
		}
		if len(tc.args) == 1 && tc.args[0] == "--version" && out.String() != tc.version+"\n" {
			t.Errorf("--version printed %q", &out)
		}
	}

	serves(t, binary, env, id, syscall.SIGTERM, "SIGTERM")
	serves(t, binary, env, id, syscall.SIGINT, "SIGINT")
}

// serves starts the binary the way systemd does, uses it, and stops it with the
// signal.
func serves(t *testing.T, binary string, env []string, id version.Identity, signal syscall.Signal, name string) {
	t.Helper()
	// A socket's path is short, and t.TempDir's may not be.
	dir, err := os.MkdirTemp("", "mailbox-")
	ok(t, err)
	defer func() { _ = os.RemoveAll(dir) }()
	path := func(name string) string { return filepath.Join(dir, name) }

	trail := &telemetry.Capture{}
	ingest, err := net.Listen("unix", path("telemetry"))
	ok(t, err)
	telemetryServer := &http.Server{Handler: telemetry.IngestHandler(trail), ReadHeaderTimeout: deadline}
	go func() { _ = telemetryServer.Serve(ingest) }()
	defer func() { _ = telemetryServer.Close() }()
	entry := func(name, url, socket string) map[string]any {
		return map[string]any{"name": name, "url": url, "socket": socket, "description": "", "enabled": true, "mcp": false}
	}
	file, err := json.Marshal(map[string]any{"services": []any{entry("telemetry", "", path("telemetry")), entry("auth", "https://accounts.example.test", "")}})
	ok(t, err)
	ok(t, os.WriteFile(path("services.json"), file, 0o600))

	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path("http"), Net: "unix"})
	ok(t, err)
	defer func() { _ = ln.Close() }()
	passed, err := ln.File()
	ok(t, err)
	defer func() { _ = passed.Close() }()
	notify, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: path("notify"), Net: "unixgram"})
	ok(t, err)
	defer func() { _ = notify.Close() }()

	var out, errout bytes.Buffer
	child := exec.Command("/bin/sh")
	child.Args = append(child.Args, "-c", `LISTEN_PID=$$ LISTEN_FDS=1 exec "$0"`, binary)
	child.Dir = t.TempDir()
	child.Env = append([]string{services.Variable + "=" + path("services.json"), "NOTIFY_SOCKET=" + path("notify")}, env...)
	child.ExtraFiles = []*os.File{passed}
	child.Stdout, child.Stderr = &out, &errout
	before := time.Now().Truncate(time.Microsecond)
	ok(t, child.Start())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = child.Wait()
	}()
	defer func() {
		_ = child.Process.Kill()
		<-done
	}()
	ok(t, notify.SetReadDeadline(time.Now().Add(deadline)))
	datagram := make([]byte, 128)
	n, err := notify.Read(datagram)
	if err != nil || string(datagram[:n]) != "READY=1" {
		t.Fatalf("readiness %q, %v", datagram[:n], err)
	}

	client := &http.Client{Timeout: deadline, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", path("http"))
	}}}
	do := func(method, target, body string) string {
		t.Helper()
		r, err := http.NewRequestWithContext(t.Context(), method, "http://mailbox.example.test"+target, strings.NewReader(body))
		ok(t, err)
		r.Header.Set("X-User-Id", "ann")
		r.Header.Set("X-User-Email", "ann@example.test")
		response, err := client.Do(r)
		ok(t, err)
		defer func() { _ = response.Body.Close() }()
		read, err := io.ReadAll(response.Body)
		ok(t, err)
		if response.StatusCode != http.StatusOK {
			t.Fatalf("%s %s = %d %s", method, target, response.StatusCode, read)
		}
		return string(read)
	}
	if got := do(http.MethodPost, "/api/register", `{"host":"ld01","session":"s1","process":"p1","name":"reviewer"}`); got != `{"address":"reviewer@ld01"}` {
		t.Errorf("register = %s", got)
	}
	banner := page.New(pages.ServiceName, id).Banner(page.User{Email: "ann@example.test", ProfileURL: "https://accounts.example.test/", LogoutURL: "https://accounts.example.test/logout"})
	banner.Trail = []page.Level{{Name: "about", URL: "/about"}}
	templates, err := page.Templates().ParseFS(mailbox.Assets(), "*.html")
	ok(t, err)
	var about bytes.Buffer
	ok(t, templates.ExecuteTemplate(&about, "about", pages.AboutData{Banner: banner, Description: pages.Description}))
	got := do(http.MethodGet, "/about", "")
	if got != about.String() || !strings.Contains(got, id.Release) || !strings.Contains(got, id.Commit) {
		t.Errorf("/about = %s", got)
	}

	ok(t, child.Process.Signal(signal))
	select {
	case <-done:
	case <-time.After(deadline):
		t.Fatalf("%s did not stop the binary", name)
	}
	if code := child.ProcessState.ExitCode(); code != cli.ExitSuccess || out.Len() != 0 || errout.Len() != 0 {
		t.Errorf("%s: %d, %q, %q", name, code, &out, &errout)
	}
	if info, err := os.Stat(filepath.Join(child.Dir, "state", "mailbox.db")); err != nil || !info.Mode().IsRegular() {
		t.Errorf("the database: %v, %v", info, err)
	}
	events := trail.Events()
	first, last := events[0], events[len(events)-1]
	if first.Name != "service.started" || !reflect.DeepEqual(first.Attrs, telemetry.Attrs{"version": id.String()}) {
		t.Errorf("the first event is %+v", first)
	}
	if last.Name != "service.stopping" || !reflect.DeepEqual(last.Attrs, telemetry.Attrs{"reason": name}) {
		t.Errorf("the last event is %+v", last)
	}
	if first.Time.Before(before) || last.Time.After(time.Now()) {
		t.Errorf("the events are from %v to %v", first.Time, last.Time)
	}
}
