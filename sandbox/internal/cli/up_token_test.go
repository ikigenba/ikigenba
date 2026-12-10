package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

const upAuthAndDummyURLs = "auth   http://auth.wip.localhost:7400\ndummy  http://dummy.wip.localhost:7400\n"

func TestUpTokenOrderAndExistingEntries(t *testing.T) {
	// R-21JS-PBIB R-23ZL-GUZP R-AZOF-LY3K R-257H-UMQE
	for _, tc := range []struct {
		name, entry, content string
		active               bool
	}{
		{name: "down and absent"},
		{name: "up and absent", active: true},
		{name: "down and stored", entry: "file", content: "ikp_a"},
		{name: "up and stored", active: true, entry: "file", content: "ikp_a"},
		{name: "empty", entry: "file"},
		{name: "invalid", entry: "file", content: "hunter2"},
		{name: "directory", entry: "directory", content: "kept"},
		{name: "dangling symlink", entry: "symlink", content: "absent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "dummy", "auth")
			f.active = tc.active
			path := filepath.Join(f.data, "token")
			switch tc.entry {
			case "file":
				f.put(path, tc.content, 0640)
			case "directory":
				f.put(filepath.Join(path, "sentinel"), tc.content, 0600)
			case "symlink":
				if err := os.MkdirAll(f.data, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(tc.content, path); err != nil {
					t.Fatal(err)
				}
			}
			var before os.FileInfo
			if tc.entry != "" {
				var err error
				before, err = os.Lstat(path)
				if err != nil {
					t.Fatal(err)
				}
			}

			if code, out, diagnostic := f.run("up"); code != 0 || out != upAuthAndDummyURLs || diagnostic != "" {
				t.Fatalf("up: %d %q %q", code, out, diagnostic)
			}
			nginx := "start"
			if tc.active {
				nginx = "reload"
			}
			want := []seam.Cmd{
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "start", "sandbox-wip-auth.socket"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "start", "sandbox-wip-dummy.socket"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "restart", "sandbox-wip-auth.service"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", "restart", "sandbox-wip-dummy.service"}},
				{Path: "systemctl", Dir: "/", Args: []string{"--user", nginx, "sandbox-wip-nginx.service"}},
			}
			state := seam.Cmd{Path: "systemctl", Dir: "/", Args: []string{"--user", "show", "--property=ActiveState", "--value", "sandbox-wip-nginx.service"}}
			stateIndex := -1
			var authRuns []int
			authBinary := filepath.Join(f.data, "bin", "auth")
			for n, c := range f.calls {
				if reflect.DeepEqual(c, state) {
					if stateIndex != -1 {
						t.Fatal("repeated state run")
					}
					stateIndex = n
				}
				if c.Path == authBinary {
					authRuns = append(authRuns, n)
				}
			}
			if stateIndex == -1 {
				t.Fatal("missing state run")
			}
			calls := f.calls[stateIndex+1:]
			if tc.entry == "" {
				if len(calls) != len(want)+1 || !reflect.DeepEqual(authRuns, []int{len(f.calls) - 1}) {
					t.Fatalf("want exactly one final auth run: %+v", f.calls)
				}
				calls = calls[:len(want)]
				if got := upRead(t, path); got != "ikp_a" {
					t.Fatalf("stored token %q", got)
				}
			} else if len(authRuns) != 0 {
				t.Fatalf("ran auth with a stored token entry: %+v", f.calls)
			}
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("runs after state: %+v, want %+v", calls, want)
			}
			if before != nil {
				after, err := os.Lstat(path)
				if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
					t.Fatalf("existing token entry changed: %v", err)
				}
			}
			switch tc.entry {
			case "file":
				if got := upRead(t, path); got != tc.content {
					t.Fatalf("existing token content changed to %q", got)
				}
			case "directory":
				if got := upRead(t, filepath.Join(path, "sentinel")); got != tc.content {
					t.Fatalf("existing token directory contents changed to %q", got)
				}
			case "symlink":
				if target, err := os.Readlink(path); err != nil || target != tc.content {
					t.Fatalf("existing token symlink changed: %q %v", target, err)
				}
			}
		})
	}
}

func TestUpStoresAuthToken(t *testing.T) {
	// R-AW0Q-GMVH R-NM6G-59J5
	oldUmask := syscall.Umask(022)
	defer syscall.Umask(oldUmask)
	for _, tc := range []struct {
		name, ending string
		symlink      bool
	}{
		{name: "LF", ending: "\n"},
		{name: "CRLF", ending: "\r\n"},
		{name: "no ending"},
		{name: "replace symlink", ending: "\n", symlink: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			target := filepath.Join(f.root, "outside")
			f.put(target, "outside sentinel", 0600)
			var before map[string]string
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path != filepath.Join(f.data, "bin", "auth") {
					return f.answer(c)
				}
				upMissing(t, path)
				before = upStable(t, f, false)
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
	// R-DS4E-MLQZ R-DUK7-E58D R-AW0Q-GMVH R-DX00-5OPR R-DY7W-JGGG
	const invalid = "sandbox: create token: auth did not print a bearer token\n\na bearer token is one line beginning 'ikp_'\n"
	type tokenFailure struct {
		name, want string
		result     seam.Result
		err        error
		directory  bool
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
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "auth", "dummy")
			path := filepath.Join(f.data, "token")
			var before map[string]string
			var directory os.FileInfo
			var tokenRun int
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path != filepath.Join(f.data, "bin", "auth") {
					return f.answer(c)
				}
				upMissing(t, path)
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
			if tc.directory {
				after, err := os.Lstat(path)
				if err != nil || !os.SameFile(directory, after) || !after.IsDir() {
					t.Fatalf("token directory changed: %v", err)
				}
			} else {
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
