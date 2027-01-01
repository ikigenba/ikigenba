package cli_test

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/appkit/db"
	"github.com/ikigenba/ikigenba/appkit/page"
	"github.com/ikigenba/ikigenba/appkit/telemetry"
	"github.com/ikigenba/ikigenba/mailbox"
	"github.com/ikigenba/ikigenba/mailbox/internal/cli"
	"github.com/ikigenba/ikigenba/mailbox/internal/pages"
	"github.com/ikigenba/ikigenba/mailbox/internal/settings"
)

// The codes are untyped integer constants, which a float and a byte take alike.
const (
	_ float64 = cli.ExitSuccess + cli.ExitServerFailed + cli.ExitUsage
	_ byte    = cli.ExitSuccess + cli.ExitServerFailed + cli.ExitUsage
	_ string  = cli.Usage
	_ string  = cli.Manifest
	_ string  = cli.NginxConf
)

// command runs the program where serving would fail the test.
func command(t *testing.T, dir string, env map[string]string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errout bytes.Buffer
	code = cli.Run(t.Context(), cli.Process{
		Args: args, Dir: dir, Version: "a release (a commit)", Pid: pid, Stdout: &out, Stderr: &errout,
		LookupEnv: func(key string) (string, bool) { value, ok := env[key]; return value, ok },
		Inherit: func(uintptr) (net.Listener, error) {
			t.Error("the socket was taken")
			return nil, net.ErrClosed
		},
		Sink: &telemetry.Capture{},
	})
	return code, out.String(), errout.String()
}

func empty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s was created", entries[0].Name())
	}
}

// oneLine says whether the text is one whole line of a diagnostic.
func oneLine(text string) bool {
	return strings.HasPrefix(text, "mailbox: ") && len(text) > len("mailbox: \n") && strings.Index(text, "\n") == len(text)-1
}

// R-ICWM-JCGG
func TestSurface(t *testing.T) {
	_ = struct {
		run func(ctx context.Context, p cli.Process) int
	}{cli.Run}
	type field struct {
		name string
		typ  reflect.Type
	}
	want := []field{
		{"Args", reflect.TypeFor[[]string]()},
		{"LookupEnv", reflect.TypeFor[func(string) (string, bool)]()},
		{"Unsetenv", reflect.TypeFor[func(string) error]()},
		{"Pid", reflect.TypeFor[int]()},
		{"Stdout", reflect.TypeFor[io.Writer]()},
		{"Stderr", reflect.TypeFor[io.Writer]()},
		{"Version", reflect.TypeFor[string]()},
		{"Inherit", reflect.TypeFor[func(uintptr) (net.Listener, error)]()},
		{"Now", reflect.TypeFor[func() time.Time]()},
		{"Sleep", reflect.TypeFor[func(context.Context, time.Duration)]()},
		{"After", reflect.TypeFor[func(time.Duration) <-chan time.Time]()},
		{"Rand", reflect.TypeFor[io.Reader]()},
		{"Dir", reflect.TypeFor[string]()},
		{"Banner", reflect.TypeFor[func(page.User) page.Banner]()},
		{"Sink", reflect.TypeFor[telemetry.Sink]()},
	}
	var got []field
	typ := reflect.TypeFor[cli.Process]()
	for i := range typ.NumField() {
		got = append(got, field{typ.Field(i).Name, typ.Field(i).Type})
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fields %v; want %v", got, want)
	}
}

// R-IE4I-X475
func TestConstants(t *testing.T) {
	if cli.ExitSuccess != 0 || cli.ExitServerFailed != 1 || cli.ExitUsage != 2 {
		t.Error("the exit codes are", cli.ExitSuccess, cli.ExitServerFailed, cli.ExitUsage)
	}
	if !strings.HasSuffix(cli.Usage, "\n") || strings.TrimSpace(cli.Usage) == "" {
		t.Errorf("the help text is %q", cli.Usage)
	}
}

// R-IGKB-ONOJ
func TestRefusedSettings(t *testing.T) {
	for _, name := range []string{"DRAIN_SECONDS", "MAILBOX_HOLD_SECONDS", "MAILBOX_SILENT_SECONDS", "MAILBOX_MAX_WAITS"} {
		// The socket is there, so that only the setting is refused.
		env := map[string]string{"LISTEN_PID": strconv.Itoa(pid), "LISTEN_FDS": "1", name: "soon"}
		_, want := settings.Read(func(key string) (string, bool) { value, ok := env[key]; return value, ok })
		if want == nil {
			t.Fatal("the setting is not refused")
		}
		dir := t.TempDir()
		code, stdout, stderr := command(t, dir, env)
		if code != cli.ExitUsage || stdout != "" || strings.TrimSuffix(stderr, "\n") != "mailbox: "+want.Error() {
			t.Errorf("%s: %d, %q, %q", name, code, stdout, stderr)
		}
		empty(t, dir)
	}
}

// R-IHS8-2FF8
func TestProducts(t *testing.T) {
	for arg, want := range map[string]string{"--version": "a release (a commit)\n", "manifest": cli.Manifest, "--help": cli.Usage} {
		code, stdout, stderr := command(t, t.TempDir(), nil, arg)
		if code != cli.ExitSuccess || stdout != want || stderr != "" {
			t.Errorf("%s: %d, %q, %q", arg, code, stdout, stderr)
		}
	}
}

// R-IJ04-G75X
func TestDatabaseStatus(t *testing.T) {
	pending, applied, broken := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "two\nlines")
	path := func(dir string) string { return filepath.Join(dir, "state", "mailbox.db") }
	d, err := db.Open(t.Context(), db.Config{Path: path(applied), Migrations: mailbox.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	// Not a file, which an error says with the path and so on two lines.
	if err := os.MkdirAll(path(broken), 0o700); err != nil {
		t.Fatal(err)
	}
	reports := map[string]bool{}
	for _, dir := range []string{pending, applied, broken} {
		var report bytes.Buffer
		want := db.Status(t.Context(), db.Config{Path: path(dir), Migrations: mailbox.Migrations()}, &report)
		code, stdout, stderr := command(t, dir, nil, "db", "status")
		if stdout != report.String() {
			t.Errorf("report %q; want %q", stdout, report.String())
		}
		reports[stdout] = true
		if dir != broken {
			if want != nil || code != cli.ExitSuccess || stderr != "" {
				t.Errorf("%d, %q; db.Status gives %v", code, stderr, want)
			}
			continue
		}
		if want == nil || !strings.Contains(want.Error(), "\n") {
			t.Fatalf("db.Status gives %v, not an error of two lines", want)
		}
		if code != cli.ExitServerFailed || stderr != "mailbox: "+strings.ReplaceAll(want.Error(), "\n", " ")+"\n" {
			t.Errorf("%d, %q; db.Status gives %v", code, stderr, want)
		}
	}
	if len(reports) != 3 {
		t.Errorf("the reports are not three: %v", reports)
	}
}

// R-IK80-TYWM
func TestRefusedArguments(t *testing.T) {
	for _, tc := range []struct {
		args  []string
		stray string
	}{
		{[]string{"bogus"}, "bogus"},
		{[]string{"bogus", "other"}, "bogus"},
		{[]string{"-v"}, "-v"},
		{[]string{"--VERSION"}, "--VERSION"},
		{[]string{"help me\t\"now\""}, "help me\t\"now\""},
		{[]string{"--version", "extra"}, "extra"},
		{[]string{"manifest", "extra", "more"}, "extra"},
		{[]string{"--help", "manifest"}, "manifest"},
		{[]string{"db"}, "db"},
		{[]string{"db", "migrate"}, "migrate"},
		{[]string{"db", "migrate", "status"}, "migrate"},
		{[]string{"db", "status", "extra"}, "extra"},
		{[]string{"status", "db"}, "status"},
		{[]string{""}, ""},
	} {
		dir := t.TempDir()
		code, stdout, stderr := command(t, dir, nil, tc.args...)
		message, detail, parted := strings.Cut(stderr, "\n\n")
		if code != cli.ExitUsage || stdout != "" || !strings.HasPrefix(message, "mailbox: ") || !strings.Contains(message, tc.stray) {
			t.Errorf("%q: %d, %q, %q", tc.args, code, stdout, stderr)
		}
		for _, other := range tc.args {
			if !strings.Contains(tc.stray, other) && strings.Contains(message, other) {
				t.Errorf("%q: the message names %q: %q", tc.args, other, message)
			}
		}
		if !parted || strings.TrimSpace(detail) == "" || strings.Contains(stderr, cli.Usage) {
			t.Errorf("%q: detail %q", tc.args, detail)
		}
	}
}

// R-ILFX-7QNB
func TestHostFiles(t *testing.T) {
	for name, got := range map[string]string{"manifest.toml": cli.Manifest, "nginx.conf": cli.NginxConf} {
		want, err := fs.ReadFile(mailbox.Etc(), name)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s is %q; the constant %q", name, want, got)
		}
	}
	if cli.NginxConf != "proxy_read_timeout 3600s;\n" {
		t.Errorf("the fragment is %q", cli.NginxConf)
	}
}

// R-IMNT-LIE0
func TestManifest(t *testing.T) {
	// The manifest needs no more of TOML than tables and one key to a line.
	got, table := map[string]string{}, ""
	for line := range strings.Lines(cli.Manifest) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if name, ok := strings.CutPrefix(line, "["); ok {
			table = strings.TrimSuffix(name, "]") + "."
			if _, twice := got[table]; twice || !strings.HasSuffix(name, "]") {
				t.Fatalf("table %q", line)
			}
			got[table] = ""
			continue
		}
		key, value, ok := strings.Cut(line, " = ")
		if _, twice := got[table+key]; twice || !ok {
			t.Fatalf("line %q", line)
		}
		got[table+key] = value
	}
	want := map[string]string{
		"app": `"mailbox"`, "description": `"` + pages.Description + `"`, "default": "false", "mcp": "false", "guests": "false", "secrets": "[]",
		"database.": "", "database.engine": `"sqlite"`, "database.path": `"state/mailbox.db"`,
		"resources.": "", "resources.memory_max": `"128M"`,
		"home.": "", "home.group": `"core"`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("manifest %v; want %v", got, want)
	}
}
