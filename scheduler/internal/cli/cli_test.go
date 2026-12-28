package cli_test

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/mcp"
	"github.com/ikigenba/ikigenba/appkit/services"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/scheduler"
	"github.com/ikigenba/ikigenba/scheduler/internal/cli"
	"github.com/ikigenba/ikigenba/scheduler/internal/settings"
)

type writes struct {
	body  bytes.Buffer
	calls int
}

func (w *writes) Write(p []byte) (int, error) { w.calls++; return w.body.Write(p) }

type unusedSink struct{}

func (unusedSink) Deliver(context.Context, telemetry.Event) error { panic("command used sink") }

type unusedReader struct{}

func (unusedReader) Read([]byte) (int, error) { panic("command used randomness") }

// commandProcess returns a process every part of which panics when used but
// its streams, its version and its empty directory.
func commandProcess(t *testing.T, args []string) (cli.Process, *writes, *writes) {
	t.Helper()
	out, errout := new(writes), new(writes)
	p := cli.Process{
		Args: args, Stdout: out, Stderr: errout, Version: "test-display", Dir: t.TempDir(), Pid: 241,
		LookupEnv: func(string) (string, bool) { panic("command read environment") },
		Unsetenv:  func(string) error { panic("command removed environment") },
		Inherit:   func(uintptr) (net.Listener, error) { panic("command inherited descriptor") },
		Now:       func() time.Time { panic("command read clock") },
		Sleep:     func(context.Context, time.Duration) { panic("command paused") },
		After:     func(time.Duration) <-chan time.Time { panic("command set a timer") },
		Rand:      unusedReader{}, Sink: unusedSink{},
		MCP: func(*telemetry.Writer) *mcp.Server { panic("command made MCP server") },
	}
	return p, out, errout
}

// R-F36Y-JSLJ R-F4EU-XKC8
func TestProcessAndRunShape(t *testing.T) {
	p, out, errout := commandProcess(t, []string{"--version"})
	shape := struct {
		Args      []string
		LookupEnv func(key string) (string, bool)
		Unsetenv  func(key string) error
		Pid       int
		Stdout    io.Writer
		Stderr    io.Writer
		Version   string
		Inherit   func(fd uintptr) (net.Listener, error)
		Now       func() time.Time
		Sleep     func(ctx context.Context, d time.Duration)
		After     func(d time.Duration) <-chan time.Time
		Rand      io.Reader
		Dir       string
		Sink      telemetry.Sink
		MCP       func(w *telemetry.Writer) *mcp.Server
		HTTP      *http.Client
	}(p)
	invoke := func(run func(context.Context, cli.Process) int) int {
		return run(context.Background(), cli.Process(shape))
	}
	if got := invoke(cli.Run); got != cli.ExitSuccess || out.body.String() != p.Version+"\n" || errout.calls != 0 {
		t.Fatalf("Run = %d; output %q / %q", got, out.body.String(), errout.body.String())
	}
}

// R-F6UN-P3TM
func TestDefaultHTTP(t *testing.T) {
	const timeout time.Duration = cli.ExchangeTimeout
	first, second := cli.DefaultHTTP(), cli.DefaultHTTP()
	if timeout != 10*time.Second || first == second || first == http.DefaultClient || second == http.DefaultClient {
		t.Fatalf("timeout %s; clients %p, %p", timeout, first, second)
	}
	for _, client := range []*http.Client{first, second} {
		if client.Timeout != timeout {
			t.Fatalf("client timeout = %s", client.Timeout)
		}
	}
}

// R-G4ZU-EOL2
func TestExitConstants(t *testing.T) {
	small := [3]int8{cli.ExitSuccess, cli.ExitServerFailed, cli.ExitUsage}
	large := [3]int64{cli.ExitSuccess, cli.ExitServerFailed, cli.ExitUsage}
	if small != [3]int8{0, 1, 2} || large != [3]int64{0, 1, 2} {
		t.Fatalf("exit constants = %v, %v", small, large)
	}
}

// R-G67Q-SGBR R-G8NJ-JZT5 R-GDJ5-32RX
func TestProductCommands(t *testing.T) {
	const help string = cli.Usage
	if help == "" || help[len(help)-1] != '\n' {
		t.Fatal("Usage must be non-empty and end in a newline")
	}
	for _, tc := range []struct{ arg, version, want string }{
		{"--version", "display from caller", "display from caller\n"},
		{"--version", "", "\n"},
		{"manifest", "unused", cli.Manifest},
		{"--help", "unused", cli.Usage},
	} {
		t.Run(tc.arg+tc.version, func(t *testing.T) {
			p, out, errout := commandProcess(t, []string{tc.arg})
			p.Version = tc.version
			code := cli.Run(context.Background(), p)
			assertCode(t, code)
			if code != cli.ExitSuccess || out.body.String() != tc.want || errout.calls != 0 {
				t.Fatalf("Run = %d, stdout %q, stderr %q", code, out.body.String(), errout.body.String())
			}
			assertEmpty(t, p.Dir)
		})
	}
}

// R-GB3C-BJAJ R-GDJ5-32RX
func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		arg  string
	}{
		{[]string{"bogus"}, "bogus"},
		{[]string{"--bogus"}, "--bogus"},
		{[]string{""}, ""},
		{[]string{"-"}, "-"},
		{[]string{"db"}, "db"},
		{[]string{"db", "bogus"}, "bogus"},
		{[]string{"db", "-bogus"}, "-bogus"},
		{[]string{"db", "other", "status"}, "other"},
		{[]string{"db", "status", "extra"}, "extra"},
		{[]string{"db", "status", "-extra", "ignored"}, "-extra"},
		{[]string{"manifest", "extra"}, "extra"},
		{[]string{"--version", "-v"}, "-v"},
		{[]string{"--help", "--help"}, "--help"},
		{[]string{"bogus", "--version"}, "bogus"},
	} {
		t.Run(strings.Join(tc.args, "/"), func(t *testing.T) {
			p, out, errout := commandProcess(t, tc.args)
			code := cli.Run(context.Background(), p)
			assertCode(t, code)
			kind := "command"
			if strings.HasPrefix(tc.arg, "-") {
				kind = "option"
			}
			want := "scheduler: unknown " + kind + " '" + tc.arg + "'\n\nsee 'scheduler --help' for usage\n"
			if code != cli.ExitUsage || out.calls != 0 || errout.calls != 1 || errout.body.String() != want {
				t.Fatalf("Run = %d; writes %d/%d, stderr %q; want %q", code, out.calls, errout.calls, errout.body.String(), want)
			}
			assertEmpty(t, p.Dir)
		})
	}
}

// R-G9VF-XRJU R-GDJ5-32RX
func TestDatabaseStatus(t *testing.T) {
	t.Setenv(services.Variable, "")
	for _, state := range []string{"absent", "applied", "invalid", "newline"} {
		t.Run(state, func(t *testing.T) {
			p, out, errout := commandProcess(t, []string{"db", "status"})
			if state == "newline" {
				p.Dir = filepath.Join(p.Dir, "missing\ncomponent", "child")
				if err := os.WriteFile(filepath.Dir(p.Dir), []byte("the parent is a file"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := db.Config{Path: filepath.Join(p.Dir, "state", "scheduler.db"), Migrations: scheduler.Migrations()}
			switch state {
			case "applied":
				cfg.Now = func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) }
				d, err := db.Open(context.Background(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				if err = d.Close(); err != nil {
					t.Fatal(err)
				}
			case "invalid":
				if err := os.Mkdir(filepath.Dir(cfg.Path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(cfg.Path, []byte("this is not a SQLite database"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var want bytes.Buffer
			expected := db.Status(context.Background(), cfg, &want)
			if fails := state == "invalid" || state == "newline"; (expected != nil) != fails {
				t.Fatalf("fixture status error: %v", expected)
			}
			code := cli.Run(context.Background(), p)
			assertCode(t, code)
			if out.body.String() != want.String() {
				t.Fatalf("stdout %q; want %q", out.body.String(), want.String())
			}
			if expected == nil {
				if want.Len() == 0 || code != cli.ExitSuccess || errout.calls != 0 {
					t.Fatalf("success = %d, %q", code, errout.body.String())
				}
			} else {
				line := "scheduler: " + strings.ReplaceAll(expected.Error(), "\n", " ") + "\n"
				if code != cli.ExitServerFailed || errout.calls != 1 || errout.body.String() != line {
					t.Fatalf("failure = %d, %d writes, %q; want %q", code, errout.calls, errout.body.String(), line)
				}
			}
			if state == "absent" {
				assertEmpty(t, p.Dir)
			}
		})
	}
}

// R-FSSU-KZ64 R-4OB1-6YVR
func TestRefusedSettingsStopBeforeAnything(t *testing.T) {
	for _, tc := range []struct{ name, key, value, want string }{
		{"no owner", "SCHEDULER_OWNER_EMAIL", "", "scheduler: SCHEDULER_OWNER_EMAIL is not set\n"},
		{"zero drain", "DRAIN_SECONDS", "05", ""},
		{"meet link", "SCHEDULER_MEET_URL", "http://meet.example.com/not-https", ""},
		{"key cut short", "SCHEDULER_GOOGLE_KEY", keyText()[:len(keyText())/2], "scheduler: SCHEDULER_GOOGLE_KEY is '[secret]', not " + settings.WantKey + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := settingsEnv()
			env[tc.key] = tc.value
			lookup := func(key string) (string, bool) { v, ok := env[key]; return v, ok }
			_, err := settings.Read(lookup)
			if err == nil {
				t.Fatal("the settings were accepted")
			}
			p, out, errout := commandProcess(t, nil)
			p.LookupEnv = lookup
			code := cli.Run(context.Background(), p)
			assertCode(t, code)
			want := "scheduler: " + err.Error() + "\n"
			if code != cli.ExitUsage || out.calls != 0 || errout.calls != 1 || errout.body.String() != want || tc.want != "" && want != tc.want {
				t.Fatalf("Run = %d, %q, %q; want %q", code, out.body.String(), errout.body.String(), want)
			}
			assertEmpty(t, p.Dir)
		})
	}
}

// R-XWUL-X03R
func TestManifest(t *testing.T) {
	const manifest string = cli.Manifest
	want := strings.Join([]string{
		`app = "scheduler"`,
		`description = "Lets visitors schedule a video call with the owner."`,
		`default = false`,
		`mcp = true`,
		`guests = true`,
		`secrets = ["SCHEDULER_GOOGLE_KEY", "SCHEDULER_MEET_URL"]`,
		``,
		`[env]`,
		`SCHEDULER_OWNER_NAME = "Michael Greenly"`,
		`SCHEDULER_OWNER_EMAIL = "mike@michaelgreenly.dev"`,
		`SCHEDULER_OWNER_PHONE = "(218) 380-7803"`,
		`SCHEDULER_HOURS = "9-17"`,
		`SCHEDULER_DAYS = "monday-friday"`,
		`SCHEDULER_TIME_ZONE = "America/Chicago"`,
		`SCHEDULER_GOOGLE_ACCOUNT = "mike@michaelgreenly.dev"`,
		`SCHEDULER_NOTICE_HOURS = "48"`,
		`SCHEDULER_REQUESTS_PER_HOUR = "5"`,
		`SCHEDULER_MAX_HOLDS = "5"`,
		`SCHEDULER_EMAILS_PER_DAY = "30"`,
		`SCHEDULER_SITE_URL = "https://michaelgreenly.dev/schedule/"`,
		``,
		`[database]`,
		`engine = "sqlite"`,
		`path = "state/scheduler.db"`,
		``,
		`[resources]`,
		`memory_max = "128M"`,
		``,
		`[home]`,
		`group = "application"`,
		``,
		`[pages]`,
		`origin = "https://michaelgreenly.dev"`,
		`path = "/visitor/"`,
		``,
	}, "\n")
	if manifest != want {
		t.Fatalf("manifest = %q; want %q", manifest, want)
	}
}

// R-676I-EN90
func TestManifestSettingsAreAccepted(t *testing.T) {
	env := map[string]string{"SCHEDULER_MEET_URL": meetURL, "SCHEDULER_GOOGLE_KEY": keyText()}
	_, section, found := strings.Cut(cli.Manifest, "\n[env]\n")
	if !found {
		t.Fatal("the manifest has no [env]")
	}
	section, _, _ = strings.Cut(section, "\n\n")
	for line := range strings.Lines(section) {
		name, value, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if !ok {
			t.Fatalf("line %q", line)
		}
		env[name] = strings.Trim(value, `"`)
	}
	got, err := settings.Read(func(key string) (string, bool) { v, ok := env[key]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if got.OwnerName != env["SCHEDULER_OWNER_NAME"] || got.MeetURL != meetURL || got.GoogleAccount != env["SCHEDULER_GOOGLE_ACCOUNT"] || !got.GoogleKey.Private.Equal(private()) {
		t.Fatal("other settings than the manifest's and the two secrets")
	}
}

func assertEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("directory changed: %v", entries)
	}
}

// assertCode is asked of every return of Run a test sees: R-G4ZU-EOL2.
func assertCode(t *testing.T, code int) {
	t.Helper()
	if code != cli.ExitSuccess && code != cli.ExitServerFailed && code != cli.ExitUsage {
		t.Fatalf("unrecognized exit code %d", code)
	}
}
