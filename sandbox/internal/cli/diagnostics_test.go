package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

// R-TETU-7WQI R-11I9-YSC0 R-0CKX-GER5 R-TDLX-U4ZT
func TestExternalDiagnostics(t *testing.T) {
	for _, c := range []struct{ output, want string }{{"Failed to connect to bus: No medium found\n", "\n> Failed to connect to bus: No medium found\n"}, {"", ""}, {"a\n\nb", "\n> a\n> \n> b\n"}, {"a\nb\n", "\n> a\n> b\n"}, {"\n", "\n> \n"}, {"s3cr3t\n", "\n> s3cr3t\n"}} {
		t.Run(c.output, func(t *testing.T) {
			state := t.TempDir()
			root := filepath.Join(state, "ikigenba", "sandbox")
			if err := os.MkdirAll(root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "registry.json"), []byte(`{"sandboxes":[{"name":"wip","port":7400,"worktree":"`+state+`","apps":[]}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			deps := seam.Deps{Dir: state, EUID: 1000, Getenv: func(key string) string {
				if key == "XDG_STATE_HOME" {
					return state
				}
				return ""
			}, Exec: func(_ context.Context, cmd seam.Cmd) (seam.Result, error) {
				if cmd.Path != "systemctl" {
					t.Fatalf("unexpected %v", cmd)
				}
				return seam.Result{ExitCode: 1, Output: []byte(c.output)}, nil
			}}
			var out, err bytes.Buffer
			code := runChecked(context.Background(), t, []string{"ls"}, forbiddenReader{t}, &out, &err, deps)
			want := "sandbox: systemctl --user: exit status 1\n" + c.want
			if code != 1 || out.Len() != 0 || err.String() != want {
				t.Fatalf("%d %q %q want %q", code, out.String(), err.String(), want)
			}
		})
	}
}

// R-TG1Q-LOH7
func TestRunnerDiagnostics(t *testing.T) {
	for _, message := range []string{"boom", "chdir /tmp/a\nb: no such file or directory"} {
		deps := seam.Deps{Dir: t.TempDir(), EUID: 1000, Exec: func(context.Context, seam.Cmd) (seam.Result, error) { return seam.Result{}, errors.New(message) }, Getenv: func(string) string { t.Fatal("getenv after failed git"); return "" }}
		var out, err bytes.Buffer
		code := runChecked(context.Background(), t, []string{"url"}, forbiddenReader{t}, &out, &err, deps)
		want := "sandbox: git rev-parse --show-toplevel: " + expectedPrintedName(message) + "\n"
		if code != 1 || out.Len() != 0 || err.String() != want {
			t.Fatalf("%d %q %q", code, out.String(), err.String())
		}
	}
}

// R-TETU-7WQI R-TDLX-U4ZT
func TestUpRestartDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, bar, foo, output, quoted string
	}{
		{name: "no protected value", output: "failed\n", quoted: "> failed\n"},
		{name: "multiline output", foo: "s3cr3t", output: "bad key s3cr3t\nretry\n", quoted: "> bad key [secret]\n> retry\n"},
		{name: "longest prefix", bar: "sk-12", foo: "sk-1", output: "sk-123 sk-1\n", quoted: "> [secret]3 [secret]\n"},
		{name: "longest prefix recorded last", bar: "sk-1", foo: "sk-12", output: "sk-123 sk-1\n", quoted: "> [secret]3 [secret]\n"},
		{name: "marker contains protected values", bar: "ec", foo: "re", output: "ecre\n", quoted: "> [secret][secret]\n"},
		{name: "other bytes stay exact", foo: "s", output: "\xff\ts\rs\x00\n\n", quoted: "> \xff\t[secret]\r[secret]\x00\n> \n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "dummy")
			manifest := "app = \"dummy\"\n"
			f.secrets = map[string]lookupAnswer{}
			if tc.foo != "" {
				manifest += "secrets = [\"FOO\"]\n"
				f.secrets["FOO"] = keyringValue(tc.foo + "\n")
			}
			if tc.bar != "" {
				manifest = "app = \"dummy\"\nsecrets = [\"BAR\", \"FOO\"]\n"
				f.secrets["BAR"] = keyringValue(tc.bar + "\n")
			}
			f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), manifest, 0600)
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path == "systemctl" && slices.Equal(c.Args, []string{"--user", "restart", "sandbox-wip-dummy.service"}) {
					return seam.Result{ExitCode: 1, Output: []byte(tc.output)}, nil
				}
				return f.answer(c)
			}
			want := "sandbox: start sandbox-wip-dummy.service: exit status 1\n\n" + tc.quoted + "\nrun 'sandbox logs dummy' for its journal\n"
			if code, out, got := f.run("up"); code != 1 || out != "" || got != want {
				t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, want)
			}
		})
	}
}

// R-TDLX-U4ZT
func TestUpTokenDiagnosticsRedactStoredToken(t *testing.T) {
	const stored = "ikp_b"
	f := newUpFixture(t, "auth", "dummy")
	f.put(filepath.Join(f.data, "token"), stored, 0600)
	f.put(filepath.Join(f.worktree, "auth", "etc", "manifest.toml"), "app = \"auth\"\n[env]\nMATCH = \""+stored+"\"\n", 0600)
	f.request = func(_ string, req *http.Request) (*http.Response, error) {
		if got := req.Header.Get("Authorization"); got != "Bearer "+stored {
			t.Fatalf("token check used header %q", got)
		}
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: http.NoBody}, nil
	}
	f.exec = func(c seam.Cmd) (seam.Result, error) {
		if c.Path == filepath.Join(f.data, "bin", "auth") {
			if !slices.Contains(c.Env, "MATCH="+stored) {
				t.Fatalf("manifest environment changed: %v", c.Env)
			}
			return seam.Result{ExitCode: 1, Output: []byte(stored + " revoked\n")}, nil
		}
		return f.answer(c)
	}
	want := "sandbox: create token: exit status 1\n\n> [secret] revoked\n"
	if code, out, got := f.run("up"); code != 1 || out != "" || got != want {
		t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, want)
	}
}

// R-TDLX-U4ZT
func TestUpTokenDiagnosticsRedactLookupValuesBeforeEscaping(t *testing.T) {
	const value = "g\ts"
	f := newUpFixture(t, "auth")
	f.put(filepath.Join(f.worktree, "auth", "etc", "manifest.toml"), "app = \"auth\"\nsecrets = [\"GOOGLE_CLIENT_SECRET\"]\n", 0600)
	f.secrets = map[string]lookupAnswer{"GOOGLE_LOCALHOST_CLIENT_SECRET": keyringValue(value + "\n")}
	f.exec = func(c seam.Cmd) (seam.Result, error) {
		if c.Path == filepath.Join(f.data, "bin", "auth") {
			if !slices.Contains(c.Env, "GOOGLE_CLIENT_SECRET="+value) {
				t.Fatalf("lookup environment changed: %v", c.Env)
			}
			return seam.Result{}, errors.New("fork/exec " + value + "\nx")
		}
		return f.answer(c)
	}
	want := "sandbox: create token: fork/exec [secret]\\x0ax\n"
	if code, out, got := f.run("up"); code != 1 || out != "" || got != want {
		t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, want)
	}
}

// R-TDLX-U4ZT
func TestUpRedactionLeavesRunnerArgumentsUnchanged(t *testing.T) {
	f := newUpFixture(t, "auth")
	f.put(filepath.Join(f.worktree, "auth", "etc", "manifest.toml"), "app = \"auth\"\nsecrets = [\"FOO\"]\n", 0600)
	f.secrets = map[string]lookupAnswer{"FOO": keyringValue("agent\n")}
	f.exec = func(c seam.Cmd) (seam.Result, error) {
		if c.Path == filepath.Join(f.data, "bin", "auth") {
			want := []string{"token", "create", "--issuer", "sandbox", "--subject", "agent", "--email", "agent@sandbox.localhost", "--name", "sandbox"}
			if !slices.Equal(c.Args, want) {
				t.Fatalf("token arguments changed: %q, want %q", c.Args, want)
			}
			return seam.Result{ExitCode: 1, Output: []byte("failed agent\n")}, nil
		}
		return f.answer(c)
	}
	want := "sandbox: create token: exit status 1\n\n> failed [secret]\n"
	if code, out, got := f.run("up"); code != 1 || out != "" || got != want {
		t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, want)
	}
}

// R-TDLX-U4ZT
func TestUpRedactionIgnoresEmptyLookupValues(t *testing.T) {
	f := newUpFixture(t, "dummy")
	f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = \"dummy\"\nsecrets = [\"BAR\", \"FOO\"]\n", 0600)
	f.secrets = map[string]lookupAnswer{
		"BAR": keyringValue("\n"),
		"FOO": {result: seam.Result{ExitCode: 1, Output: []byte("failed lookup\n")}},
	}
	want := "sandbox: read secrets from the keyring: exit status 1\n\n> failed lookup\n"
	if code, out, got := f.run("up"); code != 1 || out != "" || got != want {
		t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, want)
	}
}

// R-TDLX-U4ZT
func TestUpDiagnosticsRedactBeforeSplittingLines(t *testing.T) {
	const value = "a\nb"
	f := newUpFixture(t, "dummy")
	f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = \"dummy\"\nsecrets = [\"BAR\", \"FOO\"]\n", 0600)
	f.secrets = map[string]lookupAnswer{
		"BAR": keyringValue(value + "\n"),
		"FOO": {result: seam.Result{ExitCode: 1, Output: []byte("failed " + value + "\nretry\n")}},
	}
	want := "sandbox: read secrets from the keyring: exit status 1\n\n> failed [secret]\n> retry\n"
	if code, out, got := f.run("up"); code != 1 || out != "" || got != want {
		t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, want)
	}
}

func TestUpDiagnosticFormattingSpace(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result seam.Result
		err    error
	}{
		{name: "captured output", result: seam.Result{ExitCode: 1, Output: bytes.Repeat([]byte("s\n"), 1<<20)}},
		{name: "runner error", err: errors.New(strings.Repeat("s\n", 1<<20))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "dummy")
			f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = \"dummy\"\nsecrets = [\"FOO\"]\n", 0600)
			f.secrets = map[string]lookupAnswer{"FOO": keyringValue("s\n")}
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path == "git" && slices.Equal(c.Args, []string{"rev-parse", "HEAD"}) {
					return tc.result, tc.err
				}
				return f.answer(c)
			}
			deps := f.dependencies()
			var before, after runtime.MemStats
			var stdout bytes.Buffer
			runtime.ReadMemStats(&before)
			code := runChecked(context.Background(), t, []string{"up"}, forbiddenReader{t}, &stdout, io.Discard, deps)
			runtime.ReadMemStats(&after)
			if code != 1 || stdout.Len() != 0 {
				t.Fatalf("up: %d with stdout %q, want exit 1 with no stdout", code, stdout.String())
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 1<<20 {
				t.Fatalf("allocated %d bytes formatting a 2 MiB diagnostic", allocated)
			}
		})
	}
}

// R-TDLX-U4ZT
func TestUpStateDiagnosticsRedactLookupValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		result seam.Result
		err    error
		want   string
	}{
		{name: "nonzero", result: seam.Result{ExitCode: 1, Output: []byte("failed agent\n")}, want: "sandbox: systemctl --user: exit status 1\n\n> failed [secret]\n"},
		{name: "runner error", err: errors.New("failed agent\nretry"), want: "sandbox: systemctl --user: failed [secret]\\x0aretry\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newUpFixture(t, "dummy")
			f.put(filepath.Join(f.worktree, "dummy", "etc", "manifest.toml"), "app = \"dummy\"\nsecrets = [\"FOO\"]\n", 0600)
			f.secrets = map[string]lookupAnswer{"FOO": keyringValue("agent\n")}
			f.exec = func(c seam.Cmd) (seam.Result, error) {
				if c.Path == "systemctl" && slices.Equal(c.Args, []string{"--user", "show", "--property=ActiveState", "--value", "sandbox-wip-nginx.service"}) {
					return tc.result, tc.err
				}
				return f.answer(c)
			}
			if code, out, got := f.run("up"); code != 1 || out != "" || got != tc.want {
				t.Fatalf("up: %d %q %q, want 1 with no stdout and %q", code, out, got, tc.want)
			}
		})
	}
}

// R-AE6H-QEEG
func TestFileDiagnostics(t *testing.T) {
	state := t.TempDir()
	registry := filepath.Join(state, "ikigenba", "sandbox", "registry.json")
	if err := os.MkdirAll(registry, 0700); err != nil {
		t.Fatal(err)
	}
	deps := seam.Deps{EUID: 1000, Getenv: func(key string) string {
		if key == "XDG_STATE_HOME" {
			return state
		}
		return ""
	}, Exec: func(context.Context, seam.Cmd) (seam.Result, error) { t.Fatal("exec"); return seam.Result{}, nil }}
	var out, err bytes.Buffer
	code := runChecked(context.Background(), t, []string{"ls"}, forbiddenReader{t}, &out, &err, deps)
	want := "sandbox: " + registry + ": is a directory\n"
	if code != 1 || out.Len() != 0 || err.String() != want {
		t.Fatalf("%d %q %q want %q", code, out.String(), err.String(), want)
	}
}

// R-YBTA-67RN
func TestTypedNamesDiagnostics(t *testing.T) {
	for _, name := range []string{"a\nb", "café"} {
		deps := seam.Deps{EUID: 1000, Dir: t.TempDir(), Getenv: func(string) string { t.Fatal("getenv for invalid name"); return "" }, Exec: func(context.Context, seam.Cmd) (seam.Result, error) { t.Fatal("exec"); return seam.Result{}, nil }}
		var out, err bytes.Buffer
		code := runChecked(context.Background(), t, []string{"down", name}, forbiddenReader{t}, &out, &err, deps)
		want := "sandbox: no sandbox '" + expectedPrintedName(name) + "'\n\nrun 'sandbox ls' to see every sandbox\n"
		if code != 2 || out.Len() != 0 || err.String() != want {
			t.Fatalf("%d %q %q", code, out.String(), err.String())
		}
	}
}
