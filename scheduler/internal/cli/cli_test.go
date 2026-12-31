package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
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

// command runs args on a host that gives the program nothing: no variable, no
// socket and an empty directory, unless dir names another.
func command(t *testing.T, dir string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errout bytes.Buffer
	code = cli.Run(context.Background(), cli.Process{
		Args: args, Stdout: &out, Stderr: &errout, Version: "test-display", Dir: dir, Pid: 241,
		LookupEnv: func(string) (string, bool) { return "", false },
		Inherit:   func(uintptr) (net.Listener, error) { return nil, errors.New("no socket") },
		Now:       func() time.Time { return runInstant },
		Sleep:     func(context.Context, time.Duration) {},
		Rand:      new(countingReader), Sink: new(telemetry.Capture),
	})
	return code, out.String(), errout.String()
}

// R-6RH6-UAOV R-A8CT-AVAG
func TestProcessAndRunShape(t *testing.T) {
	var out, errout bytes.Buffer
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
	}(cli.Process{Args: []string{"--version"}, Stdout: &out, Stderr: &errout})
	invoke := func(run func(context.Context, cli.Process) int) int {
		return run(context.Background(), cli.Process(shape))
	}
	if got := invoke(cli.Run); got != cli.ExitSuccess {
		t.Fatalf("Run = %d, %q", got, errout.String())
	}
}

// R-A8CT-AVAG
func TestDefaultHTTP(t *testing.T) {
	const timeout time.Duration = cli.ExchangeTimeout
	first, second := cli.DefaultHTTP(), cli.DefaultHTTP()
	if timeout != 10*time.Second || first == second || first.Timeout != timeout || second.Timeout != timeout {
		t.Fatalf("timeout %s; clients %+v, %+v", timeout, first, second)
	}
}

// R-14YV-0QWQ
func TestExitConstantsAndUsage(t *testing.T) {
	small := [3]int8{cli.ExitSuccess, cli.ExitServerFailed, cli.ExitUsage}
	large := [3]int64{cli.ExitSuccess, cli.ExitServerFailed, cli.ExitUsage}
	if small != [3]int8{0, 1, 2} || large != [3]int64{0, 1, 2} {
		t.Fatalf("exit constants = %v, %v", small, large)
	}
	const help string = cli.Usage
	if !strings.HasSuffix(help, "\n") {
		t.Fatal("Usage does not end in a newline")
	}
}

// R-G8NJ-JZT5
func TestProductCommands(t *testing.T) {
	for arg, want := range map[string]string{"--version": "test-display\n", "manifest": cli.Manifest, "--help": cli.Usage} {
		if code, out, errout := command(t, t.TempDir(), arg); code != cli.ExitSuccess || out != want || errout != "" {
			t.Errorf("%s = %d, stdout %q, stderr %q", arg, code, out, errout)
		}
	}
}

// R-17EN-SAE4
func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		arg  string
	}{
		{[]string{"bogus"}, "bogus"},
		{[]string{"--bogus", "later"}, "--bogus"},
		{[]string{"db"}, "db"},
		{[]string{"db", "other", "later"}, "other"},
		{[]string{"db", "status", "extra", "later"}, "extra"},
		{[]string{"manifest", "extra", "later"}, "extra"},
		{[]string{"--version", "-x"}, "-x"},
		{[]string{"--help", "line\nbreak"}, "line\nbreak"},
	} {
		code, out, errout := command(t, t.TempDir(), tc.args...)
		_, after, named := strings.Cut(errout, tc.arg)
		_, detail, parted := strings.Cut(after, "\n\n")
		if code != cli.ExitUsage || out != "" || !strings.HasPrefix(errout, "scheduler: ") || !named || !parted || strings.TrimSpace(detail) == "" ||
			strings.Contains(errout, "later") || strings.Contains(errout, cli.Usage) {
			t.Errorf("%q = %d, stdout %q, stderr %q", tc.args, code, out, errout)
		}
	}
}

// R-166R-EINF
func TestDatabaseStatus(t *testing.T) {
	t.Setenv(services.Variable, "")
	for _, state := range []string{"absent", "applied", "unreadable"} {
		t.Run(state, func(t *testing.T) {
			dir := t.TempDir()
			if state == "unreadable" {
				// The error names the path, so it holds a newline.
				dir = filepath.Join(dir, "a file\nand no directory", "child")
				if err := os.WriteFile(filepath.Dir(dir), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg := db.Config{Path: filepath.Join(dir, "state", "scheduler.db"), Migrations: scheduler.Migrations()}
			if state == "applied" {
				cfg.Now = func() time.Time { return runInstant }
				d, err := db.Open(context.Background(), cfg)
				if err != nil {
					t.Fatal(err)
				}
				if err = d.Close(); err != nil {
					t.Fatal(err)
				}
			}
			var want bytes.Buffer
			wantCode, wantErr := cli.ExitSuccess, ""
			if err := db.Status(context.Background(), cfg, &want); err != nil {
				wantCode, wantErr = cli.ExitServerFailed, "scheduler: "+strings.ReplaceAll(err.Error(), "\n", " ")+"\n"
			}
			if (wantErr != "") != (state == "unreadable") {
				t.Fatalf("the fixture's status fails with %q", wantErr)
			}
			if code, out, errout := command(t, dir, "db", "status"); code != wantCode || out != want.String() || errout != wantErr {
				t.Fatalf("db status = %d, stdout %q, stderr %q; want %d, %q, %q", code, out, errout, wantCode, want.String(), wantErr)
			}
		})
	}
}

// R-LL03-9UM7 R-LM7Z-NMCW
func TestRunRefusesTheFirstWrongSetting(t *testing.T) {
	r := newRig(t)
	wrong := []struct{ name, value string }{
		{"DRAIN_SECONDS", "none"},
		{"SCHEDULER_OWNER_NAME", "  "},
		{"SCHEDULER_OWNER_EMAIL", "owner-without-a-host"},
		{"SCHEDULER_OWNER_PHONE", "555-0100"},
		{"SCHEDULER_MEET_URL", "http://meet.example.com/not-https"},
		{"SCHEDULER_HOURS", "17-9"},
		{"SCHEDULER_DAYS", "friday-monday"},
		{"SCHEDULER_TIME_ZONE", "America/Nowhere"},
		{"SCHEDULER_GOOGLE_ACCOUNT", "account-without-a-host"},
		{"SCHEDULER_GOOGLE_KEY", keyText()[:len(keyText())/2]},
		{"SCHEDULER_NOTICE_DAYS", "soon"},
		{"SCHEDULER_REQUESTS_PER_HOUR", "few"},
		{"SCHEDULER_MAX_HOLDS", "some"},
		{"SCHEDULER_EMAILS_PER_DAY", "many"},
		{"SCHEDULER_SITE_URL", "https://example.com/no-slash"},
	}
	good := settingsEnv()
	good["DRAIN_SECONDS"] = "1"
	for _, s := range wrong {
		r.env[s.name] = s.value
	}
	// refused has Run refuse the setting i while every later one is wrong too.
	refused := func(i int) string {
		t.Helper()
		text := r.refused(t, cli.ExitUsage)
		// One diagnostic is one line, and any detail comes after an empty one.
		if _, detail, _ := strings.Cut(text, "\n"); detail != "" && detail[0] != '\n' || strings.Count(text, "scheduler: ") != 1 {
			t.Errorf("%s is wrong first; not one diagnostic: %q", wrong[i].name, text)
		}
		for j, s := range wrong {
			if strings.Contains(text, s.name) != (i == j) {
				t.Errorf("%s is wrong first; the diagnostic is %q", wrong[i].name, text)
			}
		}
		assertEmpty(t, r.p.Dir)
		return text
	}
	for i, s := range wrong {
		text := refused(i)
		_, err := settings.Read(r.p.LookupEnv)
		var told *settings.Error
		if !errors.As(err, &told) || told.Want == "" || !strings.Contains(text, told.Want) {
			t.Errorf("%s: the diagnostic %q does not say what is wanted, %v", s.name, text, err)
		}
		shown := s.value
		if s.name == "SCHEDULER_MEET_URL" || s.name == "SCHEDULER_GOOGLE_KEY" {
			shown = settings.Hidden
			if strings.Contains(text, s.value) {
				t.Errorf("%s is shown", s.name)
			}
		}
		if !strings.Contains(text, shown) {
			t.Errorf("%s: the diagnostic %q does not hold %q", s.name, text, shown)
		}
		if s.name != "DRAIN_SECONDS" {
			r.env[s.name] = ""
			refused(i)
			delete(r.env, s.name)
			refused(i)
		}
		r.env[s.name] = good[s.name]
	}
}

// R-LL03-9UM7
func TestDrainSecondsIsFiveByDefault(t *testing.T) {
	env := settingsEnv()
	lookup := func(key string) (string, bool) { v, ok := env[key]; return v, ok }
	unset, err := settings.Read(lookup)
	env["DRAIN_SECONDS"] = ""
	empty, emptyErr := settings.Read(lookup)
	if err != nil || emptyErr != nil || unset.DrainSeconds != 5 || empty.DrainSeconds != 5 {
		t.Fatalf("%d, %v; %d, %v", unset.DrainSeconds, err, empty.DrainSeconds, emptyErr)
	}
}

// R-SFTV-BUKG
func TestManifestAndNginxConfAreTheFiles(t *testing.T) {
	const manifest, nginx string = cli.Manifest, cli.NginxConf
	for name, want := range map[string]string{"manifest.toml": manifest, "nginx.conf": nginx} {
		if got, err := fs.ReadFile(scheduler.Etc(), name); err != nil || string(got) != want {
			t.Errorf("%s holds %q, %v; the constant is %q", name, got, err, want)
		}
	}
	if nginx != "location = /events { return 404; }\nlocation = /declarations { return 404; }\n" {
		t.Errorf("NginxConf = %q", nginx)
	}
}

// R-SH1R-PMB5
func TestManifest(t *testing.T) {
	// The TOML this reads is comments, tables and a key and a value on a line,
	// the values strings, booleans and arrays, which JSON writes the same way.
	got, table := map[string]any{}, ""
	for line := range strings.Lines(cli.Manifest) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		if line[0] == '[' {
			name, closed := strings.CutSuffix(line[1:], "]")
			if !closed || strings.ContainsAny(name, "[]") {
				t.Fatalf("line %q is no table's header", line)
			}
			table = name + "."
			continue
		}
		key, text, _ := strings.Cut(line, "=")
		key = table + strings.TrimSpace(key)
		var value any
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		if _, twice := got[key]; twice {
			t.Fatalf("%s stands twice", key)
		}
		got[key] = value
	}
	if description, _ := got["description"].(string); description == "" || strings.Contains(description, "\n") {
		t.Errorf("description %q", got["description"])
	}
	delete(got, "description")
	want := map[string]any{
		"app": "scheduler", "default": false, "mcp": true, "guests": true,
		"secrets":                         []any{"SCHEDULER_GOOGLE_KEY", "SCHEDULER_MEET_URL"},
		"env.SCHEDULER_OWNER_NAME":        "Michael Greenly",
		"env.SCHEDULER_OWNER_EMAIL":       "mike@michaelgreenly.dev",
		"env.SCHEDULER_OWNER_PHONE":       "(218) 380-7803",
		"env.SCHEDULER_HOURS":             "9-17",
		"env.SCHEDULER_DAYS":              "monday-friday",
		"env.SCHEDULER_TIME_ZONE":         "America/Chicago",
		"env.SCHEDULER_GOOGLE_ACCOUNT":    "mike@michaelgreenly.dev",
		"env.SCHEDULER_NOTICE_DAYS":       "2",
		"env.SCHEDULER_REQUESTS_PER_HOUR": "5",
		"env.SCHEDULER_MAX_HOLDS":         "5",
		"env.SCHEDULER_EMAILS_PER_DAY":    "30",
		"env.SCHEDULER_SITE_URL":          "https://michaelgreenly.dev/schedule/",
		"database.engine":                 "sqlite",
		"database.path":                   "state/scheduler.db",
		"resources.memory_max":            "128M",
		"home.group":                      "application",
		"pages.origin":                    "https://michaelgreenly.dev",
		"pages.path":                      "/visitor/",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the manifest holds %v; want %v", got, want)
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
