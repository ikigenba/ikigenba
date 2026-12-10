package seam_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

// R-Y1NR-G0BX R-Y2VN-TS2M
func TestPublicTypes(t *testing.T) {
	cmd := seam.Cmd{Path: "/bin/true", Args: []string{}, Dir: t.TempDir()}
	result := seam.Result{Stdout: []byte("a"), Output: []byte("b"), ExitCode: 0}
	var exec seam.Runner = seam.Exec
	var stream seam.StreamRunner = seam.Stream
	deps := seam.Deps{Dir: cmd.Dir, EUID: 1000, Getenv: func(string) string { return "" }, Exec: exec, Stream: stream}
	got, err := deps.Exec(context.Background(), cmd)
	if err != nil || got.ExitCode != result.ExitCode {
		t.Fatalf("%+v %v", got, err)
	}
}

func script(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "helper")
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	file, err := root.OpenFile("helper", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("#!/bin/sh\n" + content); err != nil {
		t.Fatal(err)
	}
	if err := file.Chmod(0700); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

// R-Y8Z5-QMS3 R-0EC6-P58T
func TestArgumentsDirectory(t *testing.T) {
	p := script(t, "printf '%s\\n' \"$@\"; pwd\n")
	t.Setenv("PATH", filepath.Dir(p))
	dir := t.TempDir()
	cmd := seam.Cmd{Path: "helper", Args: []string{"a b", "x"}, Dir: dir, Env: []string{"PATH=/nonexistent"}}
	r, err := seam.Exec(context.Background(), cmd)
	want := "a b\nx\n" + dir + "\n"
	if err != nil || string(r.Stdout) != want {
		t.Fatalf("%q %v", r.Stdout, err)
	}
	var b bytes.Buffer
	r, err = seam.Stream(context.Background(), cmd, &b)
	if err != nil || b.String() != want || r.ExitCode != 0 {
		t.Fatalf("%q %+v %v", b.String(), r, err)
	}
}

// R-L3X8-34GP R-L554-GW7E R-L6D0-UNY3
func TestEnvironment(t *testing.T) {
	t.Setenv("SANDBOX_TEST_ENV", "unaltered value")
	cases := []struct {
		name string
		env  []string
	}{
		{name: "inherited"},
		{name: "explicit", env: []string{"SANDBOX_TEST_ENV=child value", "ANOTHER=value=with=equals"}},
		{name: "empty", env: []string{}},
		{name: "repeated key", env: []string{"SANDBOX_TEST_ENV=first", "SANDBOX_TEST_ENV=second"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd := seam.Cmd{Path: "/usr/bin/env", Args: []string{"-0"}, Dir: t.TempDir(), Env: tc.env}
			executed, err := seam.Exec(context.Background(), cmd)
			if err != nil || executed.ExitCode != 0 {
				t.Fatalf("env exit code %d, error %v", executed.ExitCode, err)
			}
			entries := environmentEntries(executed.Stdout)
			if tc.env == nil {
				if !slices.Equal(withoutPWD(entries), withoutPWD(os.Environ())) {
					t.Fatal("Exec changed the inherited environment")
				}
			} else if !slices.Equal(entries, slices.Sorted(slices.Values(tc.env))) {
				t.Fatal("Exec environment differed from Cmd.Env")
			}
			var output bytes.Buffer
			streamed, err := seam.Stream(context.Background(), cmd, &output)
			if err != nil || streamed.ExitCode != 0 {
				t.Fatalf("streamed env exit code %d, error %v", streamed.ExitCode, err)
			}
			if !slices.Equal(environmentEntries(output.Bytes()), entries) {
				t.Fatal("Stream environment differed from Exec")
			}
		})
	}
}

func environmentEntries(output []byte) []string {
	if len(output) == 0 {
		return nil
	}
	entries := strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00")
	slices.Sort(entries)
	return entries
}

func withoutPWD(values []string) []string {
	var out []string
	for _, v := range values {
		if !strings.HasPrefix(v, "PWD=") {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// R-YCMU-VY06 R-0GRZ-GOQ7
func TestEmptyInput(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reader.Close(); err != nil {
			t.Error(err)
		}
	}()
	defer func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	}()
	_, err = writer.WriteString("must not inherit")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = reader
	defer func() { os.Stdin = old }()
	cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", "cat"}, Dir: t.TempDir()}
	r, err := seam.Exec(context.Background(), cmd)
	if err != nil || len(r.Stdout) != 0 {
		t.Fatalf("%+v %v", r, err)
	}
	var b bytes.Buffer
	_, err = seam.Stream(context.Background(), cmd, &b)
	if err != nil || b.Len() != 0 {
		t.Fatalf("%q %v", b.String(), err)
	}
}

// R-YNLY-BVOF
func TestStreamCapture(t *testing.T) {
	for _, tc := range []struct{ source, out, diagnostic string }{{"printf 'abc'; printf 'def' >&2", "abc", "def"}, {"printf 'abc'", "abc", ""}, {"printf 'def' >&2", "", "def"}} {
		cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", tc.source}, Dir: t.TempDir()}
		var b bytes.Buffer
		r, err := seam.Stream(context.Background(), cmd, &b)
		if err != nil || b.String() != tc.out || string(r.Output) != tc.diagnostic || len(r.Stdout) != 0 {
			t.Fatalf("stream %q %+v %v", b.String(), r, err)
		}
	}
}

// A shell-only producer, with 32 KiB chunks so each stream makes multiple writes.
const writeRepeated = `
repeat() {
    chunk=$1
    for step in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do
        chunk=$chunk$chunk
    done
    remaining=$2
    while [ "$remaining" -ge 32768 ]; do
        printf '%s' "$chunk" || return 1
        remaining=$((remaining - 32768))
    done
    printf '%.*s' "$remaining" "$chunk"
}
`

// R-BLPF-NF3D
func TestUncappedStdout(t *testing.T) {
	for _, limit := range []int{0, -1} {
		cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", writeRepeated + "repeat o 70000; printf stderr >&2"}, Dir: t.TempDir(), Limit: limit}
		result, err := seam.Exec(t.Context(), cmd)
		if err != nil || string(result.Stdout) != strings.Repeat("o", 70000) || result.Overflow {
			t.Fatalf("limit %d returned %d stdout bytes, overflow %v, error %v", limit, len(result.Stdout), result.Overflow, err)
		}
	}
}

// R-BMXC-16U2 R-BPD4-SQBG
func TestMergedCapture(t *testing.T) {
	for _, tc := range []struct {
		stdout, stderr string
		limit          int
	}{
		{stdout: "abcdefghij", stderr: "0123456789", limit: 4},
		{stdout: "abc", stderr: "012", limit: 4},
		{stdout: "abc", stderr: "012"},
		{stdout: "abc"},
		{stderr: "012"},
		{stdout: "abc", stderr: "012", limit: -1},
		{stdout: "abc", limit: -1},
		{stderr: "012", limit: -1},
	} {
		cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", `printf '%s' "$1"; printf '%s' "$2" >&2`, "helper", tc.stdout, tc.stderr}, Dir: t.TempDir(), Limit: tc.limit}
		result, err := seam.Exec(t.Context(), cmd)
		wantOut, wantErr := tc.stdout, tc.stderr
		if tc.limit > 0 {
			wantOut = wantOut[:min(tc.limit, len(wantOut))]
			wantErr = wantErr[:min(tc.limit, len(wantErr))]
		}
		// The fixture uses letters for stdout and digits for stderr so each subsequence is identifiable.
		var out, diagnostic strings.Builder
		for _, c := range string(result.Output) {
			if c >= 'a' && c <= 'z' {
				out.WriteRune(c)
			} else {
				diagnostic.WriteRune(c)
			}
		}
		if err != nil || string(result.Stdout) != wantOut || out.String() != wantOut || diagnostic.String() != wantErr {
			t.Fatalf("case %+v: stdout %q, merged %q, error %v", tc, result.Stdout, result.Output, err)
		}
	}
}

// R-BO58-EYKR
func TestStdoutCapBoundaries(t *testing.T) {
	for _, tc := range []struct {
		limit, size int
	}{{4, 3}, {4, 4}, {4, 5}, {65537, 65537}, {65537, 65538}} {
		// Finish with a distinct byte to distinguish taking a prefix from taking a suffix.
		cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", writeRepeated + `repeat o "$1"; printf x; printf stderr >&2`, "helper", strconv.Itoa(tc.size - 1)}, Dir: t.TempDir(), Limit: tc.limit}
		result, err := seam.Exec(t.Context(), cmd)
		want := strings.Repeat("o", tc.size-1) + "x"
		if err != nil || string(result.Stdout) != want[:min(tc.size, tc.limit)] || result.Overflow != (tc.size > tc.limit) {
			t.Fatalf("limit %d, size %d: got %d stdout bytes, overflow %v, error %v", tc.limit, tc.size, len(result.Stdout), result.Overflow, err)
		}
	}
}

// R-BQL1-6I25
func TestCappedExecDrainsBothStreams(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", writeRepeated + "repeat o 1048576 && repeat e 1048576 >&2 && exit 7"}, Dir: t.TempDir(), Limit: 16}
	result, err := seam.Exec(ctx, cmd)
	if err != nil || result.ExitCode != 7 || !result.Overflow {
		t.Fatalf("exit %d, overflow %v, error %v", result.ExitCode, result.Overflow, err)
	}
}

// R-BT0T-Y1JJ
func TestCappedExecAllocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", writeRepeated + "repeat o 67108864 && repeat e 67108864 >&2"}, Dir: t.TempDir(), Limit: 65537}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	result, err := seam.Exec(ctx, cmd)
	runtime.ReadMemStats(&after)
	if err != nil || result.ExitCode != 0 || !result.Overflow {
		t.Fatalf("exit %d, overflow %v, error %v", result.ExitCode, result.Overflow, err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 16<<20 {
		t.Fatalf("allocated %d bytes, want less than 16 MiB", allocated)
	}
}

// R-BU8Q-BTA8
func TestStreamIgnoresLimit(t *testing.T) {
	cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", "printf abcdefghij; printf 0123456789 >&2; exit 3"}, Dir: t.TempDir()}
	var baseline, output bytes.Buffer
	want, wantErr := seam.Stream(t.Context(), cmd, &baseline)
	cmd.Limit = 4
	got, gotErr := seam.Stream(t.Context(), cmd, &output)
	if wantErr != nil || gotErr != nil || got.ExitCode != want.ExitCode || got.Overflow != want.Overflow || !bytes.Equal(got.Stdout, want.Stdout) || !bytes.Equal(got.Output, want.Output) || !bytes.Equal(output.Bytes(), baseline.Bytes()) {
		t.Fatalf("limit 4 returned %+v, stdout %q, error %v; limit 0 returned %+v, stdout %q, error %v", got, &output, gotErr, want, &baseline, wantErr)
	}
}

func listenUnix(t *testing.T) net.Listener {
	t.Helper()
	dir, err := os.MkdirTemp("", "sandbox-seam-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(dir); err != nil {
			t.Error(err)
		}
	})
	listener, err := net.Listen("unix", filepath.Join(dir, "http.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	return listener
}

func serveUnix(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	listener := listenUnix(t)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			t.Error(err)
		}
	})
	return listener.Addr().String()
}

func httpRequest(ctx context.Context, t *testing.T, method, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func closeResponse(t *testing.T, resp *http.Response) {
	t.Helper()
	if resp != nil {
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
	}
}

// R-NTNX-0MVM
func TestRequestUsesNamedSocket(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("http_proxy", "http://127.0.0.1:1")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type endpoint struct {
		socket string
		status int
		seen   chan *http.Request
	}
	var servers []endpoint
	for _, status := range []int{http.StatusOK, http.StatusUnauthorized, http.StatusForbidden, http.StatusBadGateway} {
		seen := make(chan *http.Request, 1)
		socket := serveUnix(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case seen <- r:
			default:
			}
			w.WriteHeader(status)
		})
		servers = append(servers, endpoint{socket: socket, status: status, seen: seen})
	}
	check := func(index int, req *http.Request, wantURI string) {
		t.Helper()
		server := servers[index]
		req.Header.Set("Authorization", "Bearer "+strconv.Itoa(server.status))
		req.Header["X-Seam"] = []string{"first", "second"}
		wantHeader := req.Header.Clone()
		wantMethod, wantHost := req.Method, req.URL.Host
		resp, err := seam.Request(server.socket, req)
		closeResponse(t, resp)
		if err != nil || resp == nil || resp.StatusCode != server.status {
			t.Fatalf("socket status %d: response %v, error %v", server.status, resp, err)
		}
		select {
		case r := <-server.seen:
			if r.Method != wantMethod || r.Host != wantHost || r.RequestURI != wantURI || !maps.EqualFunc(r.Header, wantHeader, slices.Equal) {
				t.Errorf("server received %s %s%s with headers %v", r.Method, r.Host, r.RequestURI, r.Header)
			}
		default:
			t.Fatal("request did not reach the named socket")
		}
	}
	for index := range servers {
		check(index, httpRequest(ctx, t, http.MethodGet, "http://auth/check"), "/check")
	}
	req := httpRequest(ctx, t, http.MethodHead, "http://other.invalid/a%2Fb?first=1&first=%2B")
	req.Header.Set("User-Agent", "seam test")
	check(0, req, "/a%2Fb?first=1&first=%2B")
}

// R-BWOJ-3CRM
func TestRequestReturnsBeforeBody(t *testing.T) {
	const body = "response body"
	release := make(chan struct{})
	socket := serveUnix(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Ready", "yes")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.WriteHeader(http.StatusOK)
		if err := http.NewResponseController(w).Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
		case <-release:
			if _, err := io.WriteString(w, body); err != nil {
				t.Error(err)
			}
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	resp, err := seam.Request(socket, httpRequest(ctx, t, http.MethodGet, "http://auth/check"))
	defer closeResponse(t, resp)
	if err != nil || resp == nil || resp.StatusCode != http.StatusOK || resp.Header.Get("X-Ready") != "yes" {
		t.Fatalf("headers did not arrive before the body was released: response %v, error %v", resp, err)
	}
	close(release)
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != body {
		t.Fatalf("caller could not read the released body: %q, %v", data, err)
	}
}

// R-NUVT-EEMB
func TestRequestContextCancellation(t *testing.T) {
	accepted := make(chan struct{})
	socket := serveUnix(t, func(_ http.ResponseWriter, r *http.Request) {
		close(accepted)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	deadline, stop := context.WithTimeout(t.Context(), 10*time.Second)
	defer stop()
	type answer struct {
		resp *http.Response
		err  error
	}
	done := make(chan answer, 1)
	req := httpRequest(ctx, t, http.MethodGet, "http://auth/check")
	go func() {
		resp, err := seam.Request(socket, req)
		done <- answer{resp: resp, err: err}
	}()
	select {
	case <-accepted:
		cancel()
	case <-deadline.Done():
		t.Fatal("server did not receive the request")
	}
	select {
	case got := <-done:
		closeResponse(t, got.resp)
		if got.resp != nil || got.err == nil {
			t.Fatalf("cancelled request returned response %v, error %v", got.resp, got.err)
		}
	case <-deadline.Done():
		t.Fatal("request did not return after context cancellation")
	}
}

// R-NXBM-5Y3P
func TestRequestResponseHeaderBounds(t *testing.T) {
	for _, lines := range []int{900, 1126, 64 * 1024} {
		t.Run(strconv.Itoa(lines), func(t *testing.T) {
			listener := listenUnix(t)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			const prefix = "X-Fill: "
			value := strings.Repeat("v", 1024-len(prefix)-2)
			line := []byte(prefix + value + "\r\n")
			go writeResponseHeader(listener, line, lines)
			req := httpRequest(ctx, t, http.MethodGet, "http://auth/check")
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			resp, err := seam.Request(listener.Addr().String(), req)
			runtime.ReadMemStats(&after)
			defer closeResponse(t, resp)
			if lines == 900 {
				if err != nil || resp == nil || resp.StatusCode != http.StatusOK {
					t.Fatalf("900 KiB header returned response %v, error %v", resp, err)
				}
				values := resp.Header.Values("X-Fill")
				if len(values) != lines || values[len(values)-1] != value {
					t.Fatalf("received header has %d complete lines, want %d", len(values), lines)
				}
			} else if err == nil || resp != nil || ctx.Err() != nil {
				t.Fatalf("large header returned response present %v, error %v, context error %v", resp != nil, err, ctx.Err())
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; lines == 64*1024 && allocated >= 16<<20 {
				t.Fatalf("allocated %d bytes, want less than 16 MiB", allocated)
			}
		})
	}
}

func writeResponseHeader(listener net.Listener, line []byte, lines int) {
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return
	}
	if err := req.Body.Close(); err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n"); err != nil {
		return
	}
	for range lines {
		if _, err := conn.Write(line); err != nil {
			return
		}
	}
	_, _ = io.WriteString(conn, "\r\n")
}

// R-YGAK-1989 R-YHIG-F0YY R-0HZV-UGGW R-0J7S-887L
func TestExit(t *testing.T) {
	for _, tc := range []struct {
		source string
		code   int
	}{{"exit 0", 0}, {"exit 17", 17}, {"kill -TERM $$", 143}} {
		cmd := seam.Cmd{Path: "/bin/sh", Args: []string{"-c", tc.source}, Dir: t.TempDir()}
		r, err := seam.Exec(context.Background(), cmd)
		if err != nil || r.ExitCode != tc.code {
			t.Fatalf("%+v %v", r, err)
		}
		r, err = seam.Stream(context.Background(), cmd, io.Discard)
		if err != nil || r.ExitCode != tc.code {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

// R-YIQC-SSPN R-YJY9-6KGC R-0KFO-LZYA R-0LNK-ZROZ
func TestStartFailures(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "started")
	p := script(t, "touch '"+marker+"'\n")
	for _, cmd := range []seam.Cmd{{Path: "missing-sandbox-test-program", Dir: t.TempDir()}, {Path: p, Dir: filepath.Join(t.TempDir(), "missing")}, {Path: p, Dir: ""}} {
		if _, err := seam.Exec(context.Background(), cmd); err == nil {
			t.Fatal("exec succeeded")
		}
		if _, err := seam.Stream(context.Background(), cmd, io.Discard); err == nil {
			t.Fatal("stream succeeded")
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("program started %v", err)
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// R-YME1-Y3XQ
func TestStreamingBeforeExit(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "release")
	if err := syscall.Mkfifo(fifo, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var b bytes.Buffer
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	}()
	writer := writerFunc(func(p []byte) (int, error) {
		b.Write(p)
		f, err := root.OpenFile("release", os.O_WRONLY, 0)
		if err != nil {
			return 0, err
		}
		_, err = f.WriteString("go\n")
		closeErr := f.Close()
		if err != nil {
			return 0, err
		}
		if closeErr != nil {
			return 0, closeErr
		}
		return len(p), nil
	})
	_, err = seam.Stream(ctx, seam.Cmd{Path: "/bin/sh", Args: []string{"-c", "echo ready; read value < \"$1\"", "helper", fifo}, Dir: dir}, writer)
	if err != nil || b.String() != "ready\n" {
		t.Fatalf("%q %v", b.String(), err)
	}
}

// R-YR9N-H6WI
func TestWriterFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	want := errors.New("writer failure")
	pid := 0
	var pidErr error
	_, err := seam.Stream(ctx, seam.Cmd{Path: "/bin/sh", Args: []string{"-c", "echo $$; exec sleep 600"}, Dir: t.TempDir()}, writerFunc(func(p []byte) (int, error) {
		pid, pidErr = strconv.Atoi(strings.TrimSpace(string(p)))
		return 0, want
	}))
	if !errors.Is(err, want) || ctx.Err() != nil {
		t.Fatalf("%v ctx %v", err, ctx.Err())
	}
	if pidErr != nil || pid <= 0 {
		t.Fatalf("child did not report its pid: %d %v", pid, pidErr)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("child %d still exists after Stream returned: %v", pid, err)
	}
}

// R-OMBQ-I4VZ R-ONJM-VWMO
func TestCancellationKillsGroup(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			pid := 0
			done := make(chan error, 1)
			if stream {
				go func() {
					_, err := seam.Stream(ctx, seam.Cmd{Path: "/bin/sh", Args: []string{"-c", "sleep 600 & echo $$; sleep 600"}, Dir: dir}, writerFunc(func(p []byte) (int, error) {
						var err error
						pid, err = strconv.Atoi(strings.TrimSpace(string(p)))
						if err != nil {
							return 0, err
						}
						cancel()
						return len(p), nil
					}))
					done <- err
				}()
			} else {
				fifo := filepath.Join(dir, "pid")
				if err := syscall.Mkfifo(fifo, 0600); err != nil {
					t.Fatal(err)
				}
				go func() {
					_, err := seam.Exec(ctx, seam.Cmd{Path: "/bin/sh", Args: []string{"-c", "sleep 600 & echo $$ > \"$1\"; sleep 600", "helper", fifo}, Dir: dir})
					done <- err
				}()
				root, err := os.OpenRoot(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := root.Close(); err != nil {
						t.Error(err)
					}
				}()
				f, err := root.Open("pid")
				if err != nil {
					t.Fatal(err)
				}
				data, err := io.ReadAll(f)
				closeErr := f.Close()
				if err != nil || closeErr != nil {
					t.Fatalf("%v %v", err, closeErr)
				}
				pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
				if err != nil {
					t.Fatal(err)
				}
				cancel()
			}
			select {
			case err := <-done:
				if !errors.Is(err, ctx.Err()) {
					t.Fatalf("%v ctx %v", err, ctx.Err())
				}
			case <-time.After(12 * time.Second):
				t.Fatal("runner did not return")
			}
			if pid <= 0 {
				t.Fatal("no group pid")
			}
			assertNoLiveGroup(t, pid)
		})
	}
}
func assertNoLiveGroup(t *testing.T, pid int) {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "stat"))
		if err != nil {
			continue
		}
		end := strings.LastIndex(string(data), ")")
		if end < 0 {
			continue
		}
		fields := strings.Fields(string(data)[end+1:])
		if len(fields) > 2 && fields[2] == strconv.Itoa(pid) && fields[0] != "Z" {
			t.Fatalf("live group member %s: %s", entry.Name(), data)
		}
	}
}
