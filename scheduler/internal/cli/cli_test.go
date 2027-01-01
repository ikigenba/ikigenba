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
	"github.com/ikigenba/ikigenba/appkit/events"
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

// R-32PU-T51Z: the conversion compiles only for exactly these fields in this order.
func TestProcessShape(t *testing.T) {
	var out bytes.Buffer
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
		EventSink events.Sink
		MCP       func(w *telemetry.Writer) *mcp.Server
		HTTP      *http.Client
	}(cli.Process{Args: []string{"--version"}, Version: "of this process", Stdout: &out})
	if cli.Run(context.Background(), cli.Process(shape)); out.String() != "of this process\n" {
		t.Fatalf("the version is told as %q", out.String())
	}
}

// R-K8VV-QB41
func TestRunShape(*testing.T) {
	func(func(ctx context.Context, p cli.Process) int) {}(cli.Run)
}

// R-KA3S-42UQ
func TestExchangeTimeout(t *testing.T) {
	const timeout = cli.ExchangeTimeout
	if got := any(timeout); got != any(10*time.Second) {
		t.Fatalf("ExchangeTimeout is the %T %v", got, got)
	}
}

// R-KBBO-HULF
func TestDefaultHTTP(t *testing.T) {
	func(func() *http.Client) {}(cli.DefaultHTTP)
	first, second := cli.DefaultHTTP(), cli.DefaultHTTP()
	if first == second || first.Timeout != cli.ExchangeTimeout || second.Timeout != cli.ExchangeTimeout {
		t.Fatalf("clients %+v, %+v", first, second)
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

// setting is one with a value that is not accepted.
type setting struct{ name, value string }

// wrongSettings are all there are, in the order they are judged in.
func wrongSettings() []setting {
	return []setting{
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
}

// secretSetting says whether no diagnostic shows a setting's value.
func secretSetting(name string) bool {
	return name == "SCHEDULER_MEET_URL" || name == "SCHEDULER_GOOGLE_KEY"
}

// eachWrong hands check a run for each setting in turn whose value is not
// accepted, then, but for the one that is not required, empty, then unset. The
// settings before it are good, and those after it as later says.
func eachWrong(t *testing.T, later func(env map[string]string, s setting), check func(t *testing.T, r *rig, name string)) {
	t.Helper()
	all := wrongSettings()
	for i, s := range all {
		for how, change := range map[string]func(env map[string]string){
			"not accepted": func(env map[string]string) { env[s.name] = s.value },
			"empty":        func(env map[string]string) { env[s.name] = "" },
			"unset":        func(env map[string]string) { delete(env, s.name) },
		} {
			if s.name == "DRAIN_SECONDS" && how != "not accepted" {
				continue
			}
			t.Run(s.name+" "+how, func(t *testing.T) {
				r := newRig(t)
				change(r.env)
				for _, after := range all[i+1:] {
					later(r.env, after)
				}
				check(t, r, s.name)
			})
		}
	}
}

// good leaves a setting as the rig has it, which is accepted.
func good(map[string]string, setting) {}

// R-KG7A-0XK7
func TestARefusedSettingEndsRunWithExitUsage(t *testing.T) {
	eachWrong(t, good, func(t *testing.T, r *rig, _ string) { r.refused(t, cli.ExitUsage) })
}

// R-KHF6-EPAW
func TestARefusedSettingCreatesNothing(t *testing.T) {
	eachWrong(t, good, func(t *testing.T, r *rig, _ string) {
		r.refused(t, cli.ExitUsage)
		assertEmpty(t, r.p.Dir)
	})
}

// R-KIN2-SH1L R-LL03-9UM7
func TestRunNamesTheFirstSettingRefused(t *testing.T) {
	for name, later := range map[string]func(env map[string]string, s setting){
		"every later one not accepted": func(env map[string]string, s setting) { env[s.name] = s.value },
		"every later one unset":        func(env map[string]string, s setting) { delete(env, s.name) },
	} {
		t.Run(name, func(t *testing.T) {
			eachWrong(t, later, func(t *testing.T, r *rig, name string) {
				text := r.refused(t, cli.ExitUsage)
				// One diagnostic is one line, and any detail comes after an empty one.
				if _, detail, _ := strings.Cut(text, "\n"); detail != "" && detail[0] != '\n' || strings.Count(text, "scheduler: ") != 1 {
					t.Errorf("not one diagnostic: %q", text)
				}
				for _, s := range wrongSettings() {
					if strings.Contains(text, s.name) != (s.name == name) {
						t.Errorf("the diagnostic is %q", text)
					}
				}
			})
		})
	}
}

// refusedValue has Run refuse a value that is not accepted, every other setting
// being good, and returns the diagnostic and what settings.Read wants instead.
func refusedValue(t *testing.T, s setting) (text, want string) {
	t.Helper()
	r := newRig(t)
	r.env[s.name] = s.value
	text = r.refused(t, cli.ExitUsage)
	_, err := settings.Read(r.p.LookupEnv)
	var told *settings.Error
	if !errors.As(err, &told) || told.Want == "" {
		t.Fatalf("%s: settings.Read returns %v", s.name, err)
	}
	return text, told.Want
}

// R-KJUZ-68SA
func TestRunSaysWhatAValueShouldHaveBeen(t *testing.T) {
	for _, s := range wrongSettings() {
		if text, want := refusedValue(t, s); !strings.Contains(text, want) {
			t.Errorf("%s: the diagnostic %q does not hold %q", s.name, text, want)
		}
	}
}

// R-KL2V-K0IZ
func TestRunShowsTheValueItRefuses(t *testing.T) {
	for _, s := range append(wrongSettings(),
		setting{"SCHEDULER_TIME_ZONE", `America/"No\where"`},
		setting{"SCHEDULER_SITE_URL", "https://example.com/" + strings.Repeat("no-slash/", 30) + "at-the-end"},
	) {
		if secretSetting(s.name) {
			continue
		}
		// What is wanted instead is no place to find the value in.
		text, want := refusedValue(t, s)
		if !strings.Contains(strings.ReplaceAll(text, want, ""), s.value) {
			t.Errorf("%s: the diagnostic %q does not hold %q", s.name, text, s.value)
		}
	}
}

// R-KMAR-XS9O
func TestRunHidesASecretItRefuses(t *testing.T) {
	const piece = "madeuppiece"
	told := map[string]string{} // the diagnostic of each variable, whatever its value
	for _, s := range []setting{
		{"SCHEDULER_MEET_URL", piece},
		{"SCHEDULER_MEET_URL", "http://meet.example.com/" + piece},
		{"SCHEDULER_MEET_URL", "https:///" + piece},
		{"SCHEDULER_MEET_URL", "https://meet.example.com/" + piece + " and more"},
		{"SCHEDULER_MEET_URL", "https://meet.example.com/%zz" + piece}, // which url.Parse quotes
		{"SCHEDULER_GOOGLE_KEY", piece},
		{"SCHEDULER_GOOGLE_KEY", `{"client_email":"` + piece + `"`},
		{"SCHEDULER_GOOGLE_KEY", `{"client_email":"` + piece + `@example.test","private_key_id":"` + piece + `","private_key":"` + piece + `"}`},
	} {
		text, _ := refusedValue(t, s)
		if !strings.Contains(text, settings.Hidden) || strings.Contains(text, piece) {
			t.Errorf("%s: the diagnostic for %q is %q", s.name, s.value, text)
		}
		if first, ok := told[s.name]; ok && text != first {
			t.Errorf("%s: the diagnostic for %q is %q, and for another value %q", s.name, s.value, text, first)
		}
		told[s.name] = text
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
