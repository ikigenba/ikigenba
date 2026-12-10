package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

const upAuthAndDummyURLs = "auth   http://auth.wip.localhost:7400\ndummy  http://dummy.wip.localhost:7400\n"
const storedDiagnosticToken = "ikp_0123456789abcdef0123456789abcdef"

func rejectTokenRequest(t *testing.T) seam.Requester {
	t.Helper()
	return func(string, *http.Request) (*http.Response, error) {
		t.Fatal("unexpected token request")
		return nil, nil
	}
}

func TestUpTokenOrder(t *testing.T) {
	// R-IUNT-AOFH R-IVVP-OG66 R-9MXX-73R0 R-J1Z7-LAVN R-JE67-F0AL
	for _, tc := range []struct {
		name, stored string
		active       bool
		status       int
	}{
		{name: "down and absent"},
		{name: "up and absent", active: true},
		{name: "down and accepted", stored: "ikp_a", status: 200},
		{name: "up and accepted", stored: "ikp_a", active: true, status: 200},
		{name: "down and refused", stored: "ikp_a", status: 403},
		{name: "up and refused", stored: "ikp_a", active: true, status: 401},
		{name: "accepted different token", stored: "ikp_b", status: 200},
		{name: "refused different token", stored: "ikp_b", status: 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "dummy", "auth")
			f.active = tc.active
			path := filepath.Join(f.data, "token")
			if tc.status != 0 {
				f.put(path, tc.stored, 0600)
			}
			verb := "start"
			if tc.active {
				verb = "reload"
			}
			want := []seam.Cmd{
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "start", "sandbox-wip-auth.socket"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "start", "sandbox-wip-dummy.socket"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "restart", "sandbox-wip-auth.service"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "restart", "sandbox-wip-dummy.service"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", verb, "sandbox-wip-nginx.service"}},
			}
			state := seam.Cmd{Path: "systemctl", Dir: "/", Args: []string{"--user", "show", "--property=ActiveState", "--value", "sandbox-wip-nginx.service"}}
			stateIndex := -1
			checks, creates := 0, 0
			authBinary := filepath.Join(f.data, "bin", "auth")
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if reflect.DeepEqual(c, state) {
					if stateIndex != -1 {
						t.Fatal("repeated state run")
					}
					stateIndex = len(f.calls) - 1
				}
				if c.Path == authBinary {
					creates++
					if tc.status != 0 && checks != 1 {
						t.Fatal("token creation did not follow the check")
					}
				}
				return f.answer(c)
			}
			f.request = func(string, *http.Request) (*http.Response, error) {
				checks++
				if tc.status == 0 || stateIndex == -1 || !reflect.DeepEqual(f.calls[stateIndex+1:], want) {
					t.Fatalf("token check did not follow nginx %s: %+v", verb, f.calls)
				}
				return &http.Response{StatusCode: tc.status, Body: http.NoBody}, nil
			}
			if code, out, diagnostic := f.run("up"); code != 0 || out != upAuthAndDummyURLs || diagnostic != "" {
				t.Fatalf("up: %d %q %q", code, out, diagnostic)
			}
			if stateIndex == -1 {
				t.Fatal("missing state run")
			}
			calls := f.calls[stateIndex+1:]
			wantToken := tc.stored
			if tc.status != 200 {
				if creates != 1 || len(calls) != len(want)+1 || calls[len(calls)-1].Path != authBinary {
					t.Fatalf("want exactly one final token run: %+v", f.calls)
				}
				calls = calls[:len(want)]
				wantToken = "ikp_a"
			} else if creates != 0 {
				t.Fatalf("created an unnecessary token: %+v", f.calls)
			}
			if !reflect.DeepEqual(calls, want) || (tc.status == 0 && checks != 0) || (tc.status != 0 && checks != 1) {
				t.Fatalf("runs after state: %+v, checks %d", calls, checks)
			}
			if got := upRead(t, path); got != wantToken {
				t.Fatalf("stored token %q, want %q", got, wantToken)
			}
		})
	}
}

func TestUpStoresAuthToken(t *testing.T) {
	// R-AW0Q-GMVH R-JBQE-NGT7
	oldUmask := syscall.Umask(022)
	defer syscall.Umask(oldUmask)
	for _, tc := range []struct {
		name, ending, stored string
		symlink              bool
	}{
		{name: "LF", ending: "\n"},
		{name: "CRLF", ending: "\r\n"},
		{name: "no ending"},
		{name: "replace symlink", ending: "\n", symlink: true},
		{name: "replace refused token", ending: "\n", stored: "ikp_bb"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			target := filepath.Join(f.root, "outside")
			f.put(target, "outside sentinel", 0600)
			link := filepath.Join(f.root, "earlier-token")
			f.request = rejectTokenRequest(t)
			if tc.stored != "" {
				f.put(path, tc.stored, 0644)
				if err := os.Link(path, link); err != nil {
					t.Fatal(err)
				}
				f.request = func(string, *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
				}
			}
			var before map[string]string
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path != filepath.Join(f.data, "bin", "auth") {
					return f.answer(c)
				}
				if tc.stored == "" {
					upMissing(t, path)
				} else if upRead(t, path) != tc.stored {
					t.Fatal("stored token changed before token run")
				}
				before = upStable(t, f, false)
				delete(before, "token")
				if tc.symlink {
					if err := os.Symlink(target, path); err != nil {
						t.Fatal(err)
					}
				}
				return seam.Result{Stdout: []byte("ikp_a" + tc.ending), Output: []byte("auth note\nikp_a" + tc.ending)}, nil
			}
			if code, out, diagnostic := f.run("up"); code != 0 || out != upAuthAndDummyURLs || diagnostic != "" {
				t.Fatalf("up: %d %q %q", code, out, diagnostic)
			}
			info, err := os.Lstat(path)
			if err != nil || info.Mode() != 0600 {
				t.Fatalf("token should be a regular file of mode 0600: %v %v", info, err)
			}
			if got := upRead(t, path); got != "ikp_a" {
				t.Fatalf("stored token %q", got)
			}
			if got := upRead(t, target); got != "outside sentinel" {
				t.Fatalf("symlink target was changed to %q", got)
			}
			if tc.stored != "" && (upRead(t, link) != tc.stored || os.SameFile(info, tokenEntryInfo(t, link))) {
				t.Fatal("refused token was modified in place")
			}
			if before == nil {
				t.Fatal("token runner not reached")
			}
			upMissing(t, filepath.Join(f.data, "stage"))
			after := upStable(t, f, false)
			delete(after, "token")
			if !reflect.DeepEqual(after, before) {
				t.Fatal("other deployment entries changed after the token run")
			}
		})
	}
}

func TestUpTokenFailureLeavesDeployment(t *testing.T) {
	// R-IH38-WJRY R-IIB5-ABIN R-IC7N-DGT6 R-AW0Q-GMVH R-DX00-5OPR R-JCYB-18JW
	const invalid = "sandbox: create token: auth did not print a bearer token\n\na bearer token is one line beginning 'ikp_'\n"
	type tokenFailure struct {
		name, want, stored string
		result             seam.Result
		err                error
		directory          bool
		refusal            int
	}
	cases := []tokenFailure{
		{
			name:   "exit status",
			result: seam.Result{ExitCode: 1, Output: []byte("auth: open state/auth.db: unable to open database file\n")},
			want:   "sandbox: create token: exit status 1\n\n> auth: open state/auth.db: unable to open database file\n",
		},
		{name: "runner error", err: errors.New("runner failed"), want: "sandbox: create token: runner failed\n"},
		{name: "store error", directory: true, result: seam.Result{Stdout: []byte("ikp_a\n")}},
	}
	for _, stdout := range []string{"", "\n", "hunter2\n", "ikp_", "ikp_a b", "ikp_a\n\n", "ikp_a\r\n\r\n", "ikp_a\r", "ikp_a\nikp_b\n"} {
		cases = append(cases, tokenFailure{name: "invalid stdout " + strconv.Quote(stdout), result: seam.Result{Stdout: []byte(stdout), Output: []byte(stdout)}, want: invalid})
	}
	for _, failure := range []tokenFailure{cases[0], cases[1], cases[3]} {
		failure.name += " after refusal"
		failure.stored = "ikp_b"
		failure.refusal = http.StatusUnauthorized
		cases = append(cases, failure)
	}
	cases = append(cases,
		tokenFailure{
			name:    "exit output echoes refused token",
			stored:  storedDiagnosticToken,
			refusal: http.StatusForbidden,
			result:  seam.Result{ExitCode: 1, Output: []byte(storedDiagnosticToken + " is refused\n")},
			want:    "sandbox: create token: exit status 1\n\n> [secret] is refused\n",
		},
		tokenFailure{
			name:    "runner error echoes refused token",
			stored:  storedDiagnosticToken,
			refusal: http.StatusUnauthorized,
			err:     errors.New("start " + storedDiagnosticToken),
			want:    "sandbox: create token: start [secret]\n",
		},
	)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			var before map[string]string
			var directory os.FileInfo
			var tokenRun int
			var stored os.FileInfo
			f.request = rejectTokenRequest(t)
			if tc.stored != "" {
				f.put(path, tc.stored, 0600)
				stored = tokenEntryInfo(t, path)
				f.request = func(string, *http.Request) (*http.Response, error) {
					return &http.Response{StatusCode: tc.refusal, Body: http.NoBody}, nil
				}
			}
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path != filepath.Join(f.data, "bin", "auth") {
					return f.answer(c)
				}
				if tc.stored == "" {
					upMissing(t, path)
				}
				tokenRun = len(f.calls)
				if tc.directory {
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
					var err error
					directory, err = os.Lstat(path)
					if err != nil {
						t.Fatal(err)
					}
				}
				f.put(filepath.Join(f.data, "apps", "auth", "state", "auth.db"), "auth state", 0600)
				before = upStable(t, f, false)
				return tc.result, tc.err
			}
			want := tc.want
			if tc.directory {
				want = "sandbox: " + path + ": " + syscall.EEXIST.Error() + "\n"
			}
			if code, out, diagnostic := f.run("up"); code != 1 || out != "" || diagnostic != want {
				t.Fatalf("up: %d %q %q, want %q", code, out, diagnostic, want)
			}
			if tokenRun == 0 || tokenRun != len(f.calls) {
				t.Fatalf("token run was not the final run: %+v", f.calls)
			}
			switch {
			case tc.directory:
				after, err := os.Lstat(path)
				if err != nil || !os.SameFile(directory, after) || !after.IsDir() {
					t.Fatalf("token directory changed: %v", err)
				}
			case tc.stored != "":
				after := tokenEntryInfo(t, path)
				if !os.SameFile(stored, after) || after.Mode().Perm() != 0600 || upRead(t, path) != tc.stored {
					t.Fatal("refused token changed during failed replacement")
				}
			default:
				upMissing(t, path)
			}
			upMissing(t, filepath.Join(f.data, "stage"))
			if !reflect.DeepEqual(upStable(t, f, false), before) {
				t.Fatal("deployment entries changed after token run failed")
			}
			entries := f.records()
			if len(entries) != 1 || entries[0].Port != 7400 || !reflect.DeepEqual(entries[0].Apps, []registryApp{{Name: "auth"}, {Name: "dummy"}}) {
				t.Fatalf("registry not recorded at token failure: %+v", entries)
			}
		})
	}
}

func TestUpTokenRequest(t *testing.T) {
	// R-STC2-QL2C
	f := newUpFixture(t, "auth", "dummy")
	f.put(filepath.Join(f.data, "token"), "ikp_a", 0600)
	calls := 0
	f.request = func(socket string, req *http.Request) (*http.Response, error) {
		calls++
		if socket != "/run/user/1000/sandbox/7400/auth.sock" || req.Method != "GET" || req.URL.Path != "/check" || req.URL.RawQuery != "" {
			t.Fatalf("request %s %s on %s", req.Method, req.URL, socket)
		}
		if strings.Contains(req.URL.String(), "ikp_a") {
			t.Fatal("token in URL")
		}
		if got := req.Header.Values("Authorization"); !reflect.DeepEqual(got, []string{"Bearer ikp_a"}) {
			t.Fatalf("authorization values %q", got)
		}
		for key, values := range req.Header {
			if key == "Authorization" {
				continue
			}
			for _, value := range values {
				if strings.Contains(value, "ikp_a") {
					t.Fatalf("token in %s header", key)
				}
			}
		}
		if req.Body != nil {
			b, err := io.ReadAll(req.Body)
			if len(b) != 0 || err != nil {
				t.Fatalf("unexpected request body of size %d: %v", len(b), err)
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}
	code, out, diagnostic := f.run("up")
	if code != 0 || out != upAuthAndDummyURLs || diagnostic != "" || calls != 1 {
		t.Fatalf("up: %d %q %q, %d requests", code, out, diagnostic, calls)
	}
}

func TestUpTokenRequestDeadline(t *testing.T) {
	// R-5U8V-75HE
	for _, tc := range []struct {
		name   string
		parent func(context.Context) (context.Context, context.CancelFunc)
	}{
		{name: "no parent deadline", parent: context.WithCancel},
		{name: "earlier parent deadline", parent: func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, 8*time.Second)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			f.put(filepath.Join(f.data, "token"), "ikp_a", 0600)
			parent, cancel := tc.parent(context.Background())
			defer cancel()
			calls := 0
			f.request = func(_ string, req *http.Request) (*http.Response, error) {
				now := time.Now()
				calls++
				requestContext := req.Context()
				deadline, ok := requestContext.Deadline()
				if delay := deadline.Sub(now); !ok || delay <= 9*time.Second || delay > 10*time.Second {
					t.Fatalf("request context deadline in %v, present %t", delay, ok)
				}
				if err := requestContext.Err(); err != nil {
					t.Fatalf("request context before parent cancel: %v", err)
				}
				cancel()
				if !errors.Is(requestContext.Err(), context.Canceled) {
					t.Fatalf("request context after parent cancel: %v", requestContext.Err())
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			}
			code, out, diagnostic := f.runContext(parent, "up")
			if code != 0 || out != upAuthAndDummyURLs || diagnostic != "" || calls != 1 {
				t.Fatalf("up: %d %q %q, %d requests", code, out, diagnostic, calls)
			}
		})
	}
}

func TestUpTokenRequestSkipped(t *testing.T) {
	// R-9MXX-73R0
	t.Run("no auth", func(t *testing.T) {
		f := newUpFixture(t, "dummy")
		path := filepath.Join(f.data, "token")
		f.put(path, "ikp_a", 0600)
		f.request = rejectTokenRequest(t)
		if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" || upRead(t, path) != "ikp_a" {
			t.Fatalf("up: %d %q or token changed", code, diagnostic)
		}
	})
	for _, failure := range []seam.Cmd{
		{Path: "go"},
		{Path: "systemctl", Args: []string{"--user", "start", "sandbox-wip-nginx.service"}},
		{Path: "systemctl", Args: []string{"--user", "restart", "sandbox-wip-dummy.service"}},
	} {
		t.Run(failure.Path+" "+strings.Join(failure.Args, " "), func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			f.put(filepath.Join(f.data, "token"), "ikp_a", 0600)
			f.request = rejectTokenRequest(t)
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path == failure.Path && (failure.Args == nil || reflect.DeepEqual(c.Args, failure.Args)) {
					return seam.Result{ExitCode: 1}, nil
				}
				return f.answer(c)
			}
			if code, _, _ := f.run("up"); code != 1 {
				t.Fatalf("up: %d", code)
			}
		})
	}
	t.Run("url", func(t *testing.T) {
		f := newUpFixture(t, "auth", "dummy")
		f.registry(registryApp{Name: "auth"}, registryApp{Name: "dummy"})
		f.active = true
		f.put(filepath.Join(f.data, "token"), "ikp_a", 0600)
		f.request = rejectTokenRequest(t)
		if code, out, diagnostic := f.run("url"); code != 0 || out != upAuthAndDummyURLs || diagnostic != "" {
			t.Fatalf("url: %d %q %q", code, out, diagnostic)
		}
	})
}

func TestUpStoredTokenInvalid(t *testing.T) {
	// R-VNQN-WUX8 R-J1Z7-LAVN
	for _, tc := range []struct {
		name, contents, reason string
		directory              bool
	}{
		{name: "directory", directory: true, reason: "is a directory"},
		{name: "empty", reason: "does not hold a bearer token"},
		{name: "line ending", contents: "ikp_a\n", reason: "does not hold a bearer token"},
		{name: "other secret", contents: "hunter2", reason: "does not hold a bearer token"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			if tc.directory {
				f.put(filepath.Join(path, "keep"), "sentinel", 0600)
			} else {
				f.put(path, tc.contents, 0600)
			}
			before := tokenEntryInfo(t, path)
			deploymentBefore := upSnapshot(t, path)
			f.request = rejectTokenRequest(t)
			if code, out, diagnostic := f.run("up"); code != 1 || out != "" || diagnostic != "sandbox: "+path+": "+tc.reason+"\n" {
				t.Fatalf("up: %d %q %q", code, out, diagnostic)
			}
			assertNginxWasLastRun(t, f)
			if !os.SameFile(before, tokenEntryInfo(t, path)) || !reflect.DeepEqual(deploymentBefore, upSnapshot(t, path)) {
				t.Fatal("token entry changed")
			}
		})
	}
}

func tokenEntryInfo(t *testing.T, path string) os.FileInfo {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func assertNginxWasLastRun(t *testing.T, f *upFixture) {
	t.Helper()
	want := seam.Cmd{Path: "systemctl", Args: []string{"--user", "start", "sandbox-wip-nginx.service"}, Dir: "/"}
	if len(f.calls) == 0 || !reflect.DeepEqual(f.calls[len(f.calls)-1], want) {
		t.Fatalf("nginx start was not the final run: %+v", f.calls)
	}
}

func TestUpStoredTokenReadLimit(t *testing.T) {
	// R-9LQ0-TC0B
	const limit = 65536
	for _, size := range []int{limit, limit + 1, 64 << 20} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			writeRepeatedToken(t, path, size)
			if size == limit {
				requests := 0
				f.request = func(_ string, req *http.Request) (*http.Response, error) {
					requests++
					if req.Header.Get("Authorization") != "Bearer ikp_"+strings.Repeat("a", limit-4) {
						t.Fatal("the full boundary-sized token was not sent")
					}
					return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
				}
				if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" || requests != 1 {
					t.Fatalf("up: %d %q, %d requests", code, diagnostic, requests)
				}
				return
			}
			f.request = rejectTokenRequest(t)
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			code, out, diagnostic := f.run("up")
			runtime.ReadMemStats(&after)
			if code != 1 || out != "" || diagnostic != "sandbox: "+path+": is longer than 65536 bytes\n" {
				t.Fatalf("up: %d %q %q", code, out, diagnostic)
			}
			if size == 64<<20 && after.TotalAlloc-before.TotalAlloc >= 16<<20 {
				t.Fatalf("allocated %d bytes processing a large token", after.TotalAlloc-before.TotalAlloc)
			}
			assertNginxWasLastRun(t, f)
		})
	}
}

func writeRepeatedToken(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := file.WriteString("ikp_"); err != nil {
		t.Fatal(err)
	}
	remaining := size - 4
	chunk := strings.Repeat("a", 32768)
	for remaining > 0 {
		n, err := file.WriteString(chunk[:min(len(chunk), remaining)])
		if err != nil {
			t.Fatal(err)
		}
		remaining -= n
	}
}

func TestUpAcceptedTokenPreservesEntry(t *testing.T) {
	// R-J373-Z2MC
	for _, mode := range []os.FileMode{0600, 0644} {
		f := newUpFixture(t, "auth", "dummy")
		path := filepath.Join(f.data, "token")
		f.put(path, "ikp_a", mode)
		if err := upChmod(path, mode); err != nil {
			t.Fatal(err)
		}
		before := tokenEntryInfo(t, path)
		checks := 0
		f.request = func(string, *http.Request) (*http.Response, error) {
			checks++
			return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
		}
		if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" || checks != 1 {
			t.Fatalf("up: %d %q, %d checks", code, diagnostic, checks)
		}
		after := tokenEntryInfo(t, path)
		if !os.SameFile(before, after) || after.Mode().Perm() != mode || upRead(t, path) != "ikp_a" {
			t.Fatalf("accepted token entry changed for mode %o", mode)
		}
	}
}

type unreadTokenResponse struct {
	t      *testing.T
	closes int
}

func (b *unreadTokenResponse) Read([]byte) (int, error) {
	b.t.Fatal("read token response body")
	return 0, io.EOF
}
func (b *unreadTokenResponse) Close() error {
	b.closes++
	return nil
}

func TestUpTokenResponse(t *testing.T) {
	// R-J4F0-CUD1 R-J82P-I5L4 R-J1Z7-LAVN
	for _, status := range []int{200, 401, 403, 204, 302, 404, 500, 502} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			f.put(filepath.Join(f.data, "token"), "ikp_a", 0600)
			var bodies []*unreadTokenResponse
			f.request = func(string, *http.Request) (*http.Response, error) {
				body := &unreadTokenResponse{t: t}
				bodies = append(bodies, body)
				return &http.Response{StatusCode: status, Body: body}, nil
			}
			code, out, diagnostic := f.run("up")
			switch status {
			case 200, 401, 403:
				if code != 0 || out != upAuthAndDummyURLs || diagnostic != "" {
					t.Fatalf("up: %d %q %q", code, out, diagnostic)
				}
			default:
				if code != 1 || out != "" || diagnostic != fmt.Sprintf("sandbox: check token: auth answered %d\n", status) {
					t.Fatalf("up: %d %q %q", code, out, diagnostic)
				}
				assertNginxWasLastRun(t, f)
			}
			if len(bodies) != 1 || bodies[0].closes != 1 {
				t.Fatal("token response body must be closed exactly once")
			}
		})
	}
}

func TestUpTokenCheckFailureLeavesDeployment(t *testing.T) {
	// R-IFVC-IS19 R-IC7N-DGT6 R-XGOJ-HSUI R-J1Z7-LAVN
	for _, tc := range []struct {
		name, old, want string
		response        int
		err             error
	}{
		{name: "unexpected status", old: "ikp_a", response: 502, want: "sandbox: check token: auth answered 502\n"},
		{name: "request error", old: "ikp_a", err: errors.New("boom"), want: "sandbox: check token: boom\n"},
		{name: "error with newline", old: "ikp_a", err: errors.New("a\nb"), want: "sandbox: check token: a\\x0ab\n"},
		{name: "error echoes stored token", old: storedDiagnosticToken, err: errors.New("rejected " + storedDiagnosticToken), want: "sandbox: check token: rejected [secret]\n"},
		{name: "invalid file", old: "hunter2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			f.put(path, tc.old, 0600)
			tokenBefore := tokenEntryInfo(t, path)
			var deployed map[string]string
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path == "systemctl" && reflect.DeepEqual(c.Args, []string{"--user", "start", "sandbox-wip-nginx.service"}) {
					deployed = upStable(t, f, false)
				}
				return f.answer(c)
			}
			want := tc.want
			checks := 0
			if tc.old == "hunter2" {
				f.request = rejectTokenRequest(t)
				want = "sandbox: " + path + ": does not hold a bearer token\n"
			} else {
				f.request = func(string, *http.Request) (*http.Response, error) {
					if deployed == nil {
						t.Fatal("token check ran before nginx started")
					}
					checks++
					if tc.err != nil {
						return nil, tc.err
					}
					return &http.Response{StatusCode: tc.response, Body: http.NoBody}, nil
				}
			}
			if code, out, diagnostic := f.run("up"); code != 1 || out != "" || diagnostic != want {
				t.Fatalf("up: %d %q %q, want %q", code, out, diagnostic, want)
			}
			if tc.old != "hunter2" && checks != 1 {
				t.Fatalf("token checks: %d, want 1", checks)
			}
			assertNginxWasLastRun(t, f)
			upMissing(t, filepath.Join(f.data, "stage"))
			if !reflect.DeepEqual(deployed, upStable(t, f, false)) || !os.SameFile(tokenBefore, tokenEntryInfo(t, path)) {
				t.Fatal("token or deployment changed after nginx started")
			}
			entries := f.records()
			if len(entries) != 1 || entries[0].Port != 7400 || !reflect.DeepEqual(entries[0].Apps, []registryApp{{Name: "auth"}, {Name: "dummy"}}) {
				t.Fatalf("registry did not retain discovered apps: %+v", entries)
			}
		})
	}
}

func TestUpTokenDoesNotLeakDuringDeployment(t *testing.T) {
	// R-B9BI-5HDU
	for _, tc := range []struct {
		name, diagnostic  string
		status, tokenExit int
		absent            bool
	}{
		{name: "accepted", status: http.StatusOK},
		{name: "replacement", status: http.StatusUnauthorized},
		{name: "failed replacement", status: http.StatusForbidden, tokenExit: 1,
			diagnostic: "sandbox: create token: exit status 1\n\n> auth: token generation failed\n"},
		{name: "unexpected status", status: http.StatusBadGateway, diagnostic: "sandbox: check token: auth answered 502\n"},
		{name: "request error", diagnostic: "sandbox: check token: could not connect\n"},
		{name: "no stored token", absent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			f.registry()
			f.request = func(string, *http.Request) (*http.Response, error) {
				if tc.status == 0 {
					return nil, errors.New("could not connect")
				}
				return &http.Response{StatusCode: tc.status, Body: http.NoBody}, nil
			}
			if tc.absent {
				f.request = rejectTokenRequest(t)
			}
			type observation struct {
				stdout, stderr string
				commands       []seam.Cmd
				state, config  map[string]string
			}
			observe := func(stored, minted string) observation {
				path := filepath.Join(f.data, "token")
				if stored != "" {
					f.put(path, stored, 0600)
				}
				f.exec = func(c seam.Cmd) (seam.Result, error) {
					if c.Path != filepath.Join(f.data, "bin", "auth") {
						return f.answer(c)
					}
					if tc.tokenExit != 0 {
						return seam.Result{ExitCode: tc.tokenExit, Output: []byte("auth: token generation failed\n")}, nil
					}
					return seam.Result{Stdout: []byte(minted + "\n")}, nil
				}
				f.calls = nil
				code, stdout, stderr := f.run("up")
				if (code == 0) != (tc.diagnostic == "") || stderr != tc.diagnostic {
					t.Fatalf("up exited %d with stderr %q, want %q", code, stderr, tc.diagnostic)
				}
				wantToken := stored
				if stored == "" || tc.status == http.StatusUnauthorized {
					wantToken = minted
				}
				if upRead(t, path) != wantToken {
					t.Fatal("up left the wrong token at the token path")
				}
				state := upSnapshot(t, f.state)
				delete(state, filepath.Join("ikigenba", "sandbox", "wip", "token"))
				return observation{stdout: stdout, stderr: stderr, commands: f.calls, state: state, config: upSnapshot(t, f.config)}
			}
			first, second := "ikp_"+strings.Repeat("a", 32), "ikp_"+strings.Repeat("c", 32)
			if tc.absent {
				first, second = "", ""
			}
			before := observe(first, "ikp_"+strings.Repeat("b", 32))
			// Repeat with the same paths and initial filesystem state.
			root, err := os.OpenRoot(f.root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := root.Close(); err != nil {
					t.Error(err)
				}
			})
			for _, dir := range []string{f.state, f.config} {
				if err := root.RemoveAll(filepath.Base(dir)); err != nil {
					t.Fatal(err)
				}
			}
			f.registry()
			after := observe(second, "ikp_"+strings.Repeat("d", 32))
			if before.stdout != after.stdout || before.stderr != after.stderr {
				t.Error("changing token values changed stdout or stderr")
			}
			if !reflect.DeepEqual(before.commands, after.commands) {
				t.Error("changing token values changed runner commands")
			}
			if !reflect.DeepEqual(before.state, after.state) || !reflect.DeepEqual(before.config, after.config) {
				t.Error("changing token values changed files outside the token path")
			}
		})
	}
}

func TestUpTokenDiagnosticRedaction(t *testing.T) {
	// R-B9BI-5HDU
	for _, tc := range []struct {
		name, stored, diagnostic string
		requestErr, buildOutput  string
		tokenOutput, keyring     string
	}{
		{name: "token run echoes stored token", stored: storedDiagnosticToken, tokenOutput: "auth rejected " + storedDiagnosticToken + "\n",
			diagnostic: "sandbox: create token: exit status 1\n\n> auth rejected [secret]\n"},
		{name: "request echoes stored token", stored: storedDiagnosticToken, requestErr: "rejected " + storedDiagnosticToken,
			diagnostic: "sandbox: check token: rejected [secret]\n"},
		{name: "replacement is not rescanned", stored: "ikp_[secret]", requestErr: "rejected ikp_XYZ", keyring: "XYZ",
			diagnostic: "sandbox: check token: rejected ikp_[secret]\n"},
		{name: "build fails before token is read", stored: storedDiagnosticToken, buildOutput: "bad " + storedDiagnosticToken + "\n",
			diagnostic: "sandbox: build dummy: exit status 1\n\n> bad " + storedDiagnosticToken + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			f.put(filepath.Join(f.data, "token"), tc.stored, 0600)
			if tc.keyring != "" {
				f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = 'dummy'\nsecrets = ['FOO']\n", 0644)
				f.secrets = map[string]lookupAnswer{"FOO": {result: seam.Result{Stdout: []byte(tc.keyring + "\n")}}}
			}
			f.request = func(string, *http.Request) (*http.Response, error) {
				if tc.requestErr != "" {
					return nil, errors.New(tc.requestErr)
				}
				return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
			}
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path == filepath.Join(f.data, "bin", "auth") && tc.tokenOutput != "" {
					return seam.Result{ExitCode: 1, Output: []byte(tc.tokenOutput)}, nil
				}
				if c.Path == "go" && c.Dir == filepath.Join(f.worktree, "dummy") && tc.buildOutput != "" {
					return seam.Result{ExitCode: 1, Output: []byte(tc.buildOutput)}, nil
				}
				return f.answer(c)
			}
			if code, out, diagnostic := f.run("up"); code != 1 || out != "" || diagnostic != tc.diagnostic {
				t.Fatalf("up: %d %q %q, want %q", code, out, diagnostic, tc.diagnostic)
			}
		})
	}
}

func TestUpKeepsManifestValueMatchingStoredToken(t *testing.T) {
	// R-B9BI-5HDU
	f := newUpFixture(t, "auth", "dummy")
	f.put(filepath.Join(f.data, "token"), storedDiagnosticToken, 0600)
	f.put(filepath.Join(f.worktree, "auth", "etc", "manifest.toml"), "app = 'auth'\n[env]\nX = '"+storedDiagnosticToken+"'\n", 0644)
	f.request = func(string, *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
	}
	if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" {
		t.Fatalf("up: %d %q", code, diagnostic)
	}
	file := upRead(t, filepath.Join(f.data, "env", "auth.env"))
	if !strings.Contains("\n"+file, "\nX=\""+storedDiagnosticToken+"\"\n") {
		t.Error("auth's env file changed the manifest value")
	}
	last := f.calls[len(f.calls)-1]
	if last.Path != filepath.Join(f.data, "bin", "auth") || !slices.Contains(last.Env, "X="+storedDiagnosticToken) {
		t.Error("the token run did not receive the unchanged manifest value")
	}
}

func TestUpAndURLUseUnlimitedProgramCapture(t *testing.T) {
	// R-ITFW-WWOS
	f := newUpFixture(t, "auth", "dummy")
	f.put(filepath.Join(f.data, "token"), "ikp_b", 0600)
	f.request = func(string, *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
	}
	if code, _, diagnostic := f.run("up"); code != 0 || diagnostic != "" || upRead(t, filepath.Join(f.data, "token")) != "ikp_a" {
		t.Fatalf("up did not make a replacement token: %d %q", code, diagnostic)
	}
	f.active = true
	f.request = rejectTokenRequest(t)
	if code, _, diagnostic := f.run("url"); code != 0 || diagnostic != "" {
		t.Fatalf("url: %d %q", code, diagnostic)
	}
	for _, c := range f.calls {
		if c.Limit != 0 {
			t.Fatalf("command %s: capture limit %d", c.Path, c.Limit)
		}
	}
}
