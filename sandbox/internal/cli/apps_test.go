package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"testing/cryptotest"

	"github.com/ikigenba/ikigenba/sandbox/internal/seam"
)

type appFixture struct {
	t                         *testing.T
	root, work, config, state string
	commands                  []seam.Cmd
	streams                   []seam.Cmd
	observeExec               func()
	secrets                   map[string]lookupAnswer
	defaultLookup             lookupAnswer
	environment               map[string]string
	getenvKeys                []string
	getenvOther               string
}

type lookupAnswer struct {
	result seam.Result
	err    error
}

func storedValue(stdout string) lookupAnswer {
	return lookupAnswer{result: seam.Result{Stdout: []byte(stdout), Output: []byte(stdout)}}
}

func newAppFixture(t *testing.T) *appFixture {
	t.Helper()
	r := t.TempDir()
	f := &appFixture{t: t, root: r, work: filepath.Join(r, "wip"), config: filepath.Join(r, "config"), state: filepath.Join(r, "state")}
	for _, p := range []string{f.work, f.config, f.state} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return f
}
func (f *appFixture) write(rel, content string) {
	f.t.Helper()
	p := filepath.Join(f.work, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f *appFixture) manifest(app, body string) { f.write(app+"/etc/manifest.toml", body) }
func (f *appFixture) run() (int, string, string) {
	f.t.Helper()
	f.commands = nil
	f.streams = nil
	f.getenvKeys = nil
	deps := seam.Deps{Dir: f.work, EUID: 1000, Getenv: func(k string) string {
		f.getenvKeys = append(f.getenvKeys, k)
		switch k {
		case "HOME":
			return f.root
		case "XDG_CONFIG_HOME":
			return f.config
		case "XDG_STATE_HOME":
			return f.state
		}
		if v, ok := f.environment[k]; ok {
			return v
		}
		return f.getenvOther
	}, Exec: func(_ context.Context, c seam.Cmd) (seam.Result, error) {
		f.commands = append(f.commands, c)
		if f.observeExec != nil {
			f.observeExec()
		}
		switch c.Path {
		case "git":
			return fixtureGitResult(c, f.work), nil
		case "secret":
			if len(c.Args) != 2 {
				f.t.Fatalf("invalid lookup arguments: %v", c.Args)
			}
			result, ok := f.secrets[c.Args[1]]
			if !ok {
				result = f.defaultLookup
			}
			return result.result, result.err
		case "go":
			if err := os.WriteFile(c.Args[2], []byte("fixture executable"), 0600); err != nil {
				return seam.Result{}, err
			}
		case "systemctl":
			if len(c.Args) > 1 && c.Args[1] == "show" {
				return seam.Result{Stdout: []byte("inactive\n")}, nil
			}
		case filepath.Join(f.state, "ikigenba", "sandbox", "wip", "bin", "auth"):
			return seam.Result{Stdout: []byte("ikp_a\n")}, nil
		}
		return seam.Result{}, nil
	}, Stream: func(_ context.Context, cmd seam.Cmd, _ io.Writer) (seam.Result, error) {
		f.streams = append(f.streams, cmd)
		f.t.Fatalf("unexpected Stream command %q", cmd.Path)
		return seam.Result{}, nil
	}, Request: func(string, *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	}}
	var out, err bytes.Buffer
	code := runChecked(context.Background(), f.t, []string{"up"}, strings.NewReader(""), &out, &err, deps)
	return code, out.String(), err.String()
}
func (f *appFixture) refuse(want string) {
	f.t.Helper()
	code, out, err := f.run()
	if code != 2 || out != "" || err != "sandbox: "+want+"\n" {
		f.t.Fatalf("got (%d,%q,%q), want refusal %q", code, out, err, want)
	}
	if len(f.commands) != 1 || f.commands[0].Path != "git" {
		f.t.Fatalf("commands after refusal: %#v", f.commands)
	}
}
func (f *appFixture) success() {
	f.t.Helper()
	code, _, err := f.run()
	if code != 0 || err != "" {
		f.t.Fatalf("up: %d %s", code, err)
	}
}
func (f *appFixture) read(rel string) string {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Clean(filepath.Join(f.state, "ikigenba/sandbox/wip", rel)))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(b)
}
func appManifest(app string) string { return "app = " + strconv.Quote(app) + "\n" }

// R-AUCL-BZBE R-UE7I-W0Z0 R-UFFF-9SPP R-RKQQ-LM3W R-UP6M-BYN9 R-UNYP-Y6WK R-XEYK-WOUT R-VDKL-ZDH5
func TestAppsDiscovery(t *testing.T) {
	f := newAppFixture(t)
	for _, a := range []string{"dummy", "auth"} {
		f.manifest(a, appManifest(a))
		f.write(a+"/etc/nginx.conf-extra", "fragment sentinel")
	}
	for _, d := range []string{"docs", "sandbox"} {
		if err := os.MkdirAll(filepath.Join(f.work, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.write("notes", "notes")
	f.manifest("tools/widget", appManifest("widget"))
	f.success()
	services := f.read("services.json")
	var obj struct{ Services []struct{ Name string } }
	if err := json.Unmarshal([]byte(services), &obj); err != nil {
		t.Fatal(err)
	}
	if len(obj.Services) != 2 || obj.Services[0].Name != "auth" || obj.Services[1].Name != "dummy" {
		t.Fatal(services)
	}
	var builds []seam.Cmd
	for _, c := range f.commands {
		if c.Path == "go" {
			builds = append(builds, c)
		}
	}
	if len(builds) != 2 {
		t.Fatal(builds)
	}
	for j, a := range []string{"auth", "dummy"} {
		if builds[j].Dir != filepath.Join(f.work, a) || builds[j].Args[3] != "./cmd/"+a {
			t.Fatal(builds[j])
		}
		if !strings.Contains(f.read("nginx/nginx.conf"), filepath.Join(f.work, a, "etc/nginx.conf*")) {
			t.Fatal("fragment missing")
		}
	}
	beforeEnv, beforeServices := f.read("env/auth.env"), services
	f.manifest("auth", appManifest("auth")+"extra = 1\n[database]\nengine = \"sqlite\"\npath = \"state/auth.db\"\n")
	f.success()
	if f.read("env/auth.env") != beforeEnv || f.read("services.json") != beforeServices {
		t.Fatal("ignored keys changed product")
	}
}

// R-URMF-3I4N R-USUB-H9VC
func TestAppsDiscoveryRefusals(t *testing.T) {
	f := newAppFixture(t)
	f.refuse("no apps in " + f.work + "\n\nan app is a directory holding etc/manifest.toml")
	if os.Geteuid() == 0 {
		t.Fatal("permission evidence requires an ordinary user")
	}
	dir, err := os.Open(filepath.Clean(f.work))
	if err != nil {
		t.Fatal(err)
	}
	if err := dir.Chmod(0300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := dir.Chmod(0700); err != nil {
			t.Error(err)
		}
		if err := dir.Close(); err != nil {
			t.Error(err)
		}
	})
	code, out, diagnostic := f.run()
	if code != 1 || out != "" || diagnostic != "sandbox: "+f.work+": permission denied\n" {
		t.Fatalf("up: %d %q %q", code, out, diagnostic)
	}
	if len(f.commands) != 1 || f.commands[0].Path != "git" {
		t.Fatalf("commands after refusal: %#v", f.commands)
	}
}

// R-MCLC-9SME R-MBDF-W0VP R-UVA4-8TCQ
func TestAppNames(t *testing.T) {
	for _, name := range []string{"Dummy_2", "nginx", "-dummy", strings.Repeat("a", 64), "a\nb", "a\tb", "a\x7fb", "a\xffb"} {
		t.Run(strconv.Quote(name), func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest(name, appManifest(name))
			printed := strings.NewReplacer("\n", "\\x0a", "\t", "\\x09", "\x7f", "\\x7f").Replace(name)
			f.refuse("'" + printed + "' is not a usable app name")
		})
	}
}

// R-UXPX-0CU4 R-UYXT-E4KT R-V05P-RWBI R-XHED-O8C7 R-V2LI-JFSW R-AY0A-HAJH
func TestManifestRefusals(t *testing.T) {
	cases := []struct{ body, want string }{{"app = \"dummy\n", "line 1 (last key \"app\"): strings cannot contain newlines"}, {"port = 8080\napp = \"demo\"\n", "'port' is not allowed; the sandbox gives the app its socket"}, {"port = \"8080\"\n", "'port' is not allowed; the sandbox gives the app its socket"}, {"", "'app' is missing"}, {"app = \"demo\"\n", "app 'demo' does not match its directory 'dummy'"}, {"app = \"\"\n", "app '' does not match its directory 'dummy'"}, {"app = \"de\\nmo\"\n", "app 'de\\x0amo' does not match its directory 'dummy'"}}
	for _, c := range []struct{ k, v, kind string }{{"app", "5", "a string"}, {"description", "5", "a string"}, {"default", "1", "a boolean"}, {"mcp", "\"yes\"", "a boolean"}, {"guests", "\"yes\"", "a boolean"}, {"secrets", "\"A\"", "an array of strings"}, {"secrets", "[1]", "an array of strings"}, {"env", "\"x\"", "a table of strings"}, {"env", "{X = 4}", "a table of strings"}, {"resources", "5", "a table"}, {"resources", "\"x\"", "a table"}, {"home", "\"core\"", "a table"}, {"pages", "\"x\"", "a table"}} {
		body := appManifest("dummy")
		if c.k == "app" {
			body = ""
		}
		cases = append(cases, struct{ body, want string }{body + c.k + " = " + c.v + "\n", "'" + c.k + "' must be " + c.kind})
	}
	for _, c := range cases {
		t.Run(c.want+c.body, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", c.body)
			f.refuse("dummy: etc/manifest.toml: " + c.want)
		})
	}
	for _, kind := range []string{"directory", "unreadable"} {
		t.Run(kind, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy"))
			p := filepath.Join(f.work, "dummy/etc/manifest.toml")
			reason := "permission denied"
			if kind == "directory" {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(p, 0700); err != nil {
					t.Fatal(err)
				}
				reason = "is a directory"
			} else {
				if os.Geteuid() == 0 {
					t.Fatal("requires nonroot")
				}
				if err := os.Chmod(p, 0000); err != nil {
					t.Fatal(err)
				}
			}
			f.refuse("dummy: etc/manifest.toml: " + reason)
		})
	}
}

// R-U5K4-3PRI R-NXZ4-ITFR
func TestAppDescriptions(t *testing.T) {
	for _, s := range []string{"Demo widgets\nto list and create", "ends\n", "a\rb", "a\tb", "a\x00b", "a\x1fb", "a\x7fb", "\n"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"description = "+appTOMLString(s)+"\nmcp = true\n")
		f.refuse("dummy: etc/manifest.toml: 'description' must be one line of text")
	}
	for _, s := range []string{"", "   ", "\u0085", "é"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"description = "+appTOMLString(s)+"\n")
		f.success()
	}
	for _, s := range []string{"absent", "", "   ", "\u00a0\u3000"} {
		f := newAppFixture(t)
		body := appManifest("dummy") + "mcp = true\n"
		if s != "absent" {
			body += "description = " + appTOMLString(s) + "\n"
		}
		f.manifest("dummy", body)
		f.refuse("dummy: etc/manifest.toml: 'mcp' is true but 'description' is empty; an MCP service must say what it offers")
	}
	f := newAppFixture(t)
	f.manifest("auth", appManifest("auth"))
	f.manifest("dummy", appManifest("dummy")+"mcp = false\ndescription = \"\"\n")
	f.success()
}

// R-UKB0-SVOH R-ULIX-6NF6 R-NUBF-DI7O R-UMQT-KF5V R-NZ70-WL6G R-AZ86-V2A6 R-V7H4-2IRO R-V8P0-GAID R-O0EX-ACX5
func TestAppVariables(t *testing.T) {
	for _, k := range []string{"A B", "1X", "", "A\nB", "A-B", "é"} {
		for _, secret := range []bool{false, true} {
			f := newAppFixture(t)
			body := appManifest("dummy")
			if secret {
				body += "secrets = [" + appTOMLString(k) + "]\n"
			} else {
				body += "[env]\n" + appTOMLString(k) + " = \"x\"\n"
			}
			f.manifest("dummy", body)
			f.refuse("dummy: etc/manifest.toml: '" + strings.ReplaceAll(k, "\n", "\\x0a") + "' is not a variable name")
		}
	}
	for _, k := range []string{"DRAIN_SECONDS", "LISTEN_FDS", "LISTEN_FDNAMES", "LISTEN_PID", "NOTIFY_SOCKET", "IKIGENBA_X", "IKIGENBA_SERVICES"} {
		for _, secret := range []bool{false, true} {
			f := newAppFixture(t)
			body := appManifest("dummy")
			if secret {
				body += "secrets = [\"" + k + "\"]\n"
			} else {
				body += "[env]\n" + k + " = \"x\"\n"
			}
			f.manifest("dummy", body)
			f.refuse("dummy: etc/manifest.toml: '" + k + "' is set by the sandbox")
		}
	}
	f := newAppFixture(t)
	f.manifest("dummy", appManifest("dummy")+"secrets = [\"X\"]\n[env]\nX = \"x\"\n")
	f.refuse("dummy: etc/manifest.toml: 'X' is both in [env] and in secrets")
	bad := []string{"line one\nline two", "line one\r", "line one\n", "a\x00b", "\ufeff", "\ufdd0", "\U0001ffff"}
	for r := rune(0xfdd0); r <= 0xfdef; r++ {
		bad = append(bad, string(r))
	}
	for plane := rune(0); plane <= 16; plane++ {
		bad = append(bad, string(plane<<16|0xfffe), string(plane<<16|0xffff))
	}
	for _, v := range bad {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[env]\nBANNER = "+appTOMLString(v)+"\n")
		f.refuse("dummy: etc/manifest.toml: 'BANNER' holds a character an env file cannot hold")
	}
	f = newAppFixture(t)
	f.manifest("dummy", appManifest("dummy")+"[env]\nA1_ = \"\t\u0085é\"\n_ = \"x\"\nport = \"8080\"\nIKIGENBA = \"x\"\n")
	f.success()
	for _, body := range []string{"secrets=[\"Z Z\",\"A A\"]\n", "secrets=[\"A A\"]\n[env]\n\"Z Z\"=\"x\"\n\"B B\"=\"x\"\n", "secrets=[\"IKIGENBA_X\"]\n[env]\nA=\"\\n\"\n"} {
		f = newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+body)
		want := "'Z Z' is not a variable name"
		if strings.Contains(body, "B B") {
			want = "'B B' is not a variable name"
		}
		if strings.Contains(body, "IKIGENBA_X") {
			want = "'A' holds a character an env file cannot hold"
		}
		f.refuse("dummy: etc/manifest.toml: " + want)
	}
}
func appTOMLString(s string) string {
	q := strconv.Quote(s)
	for i := 0; i < 256; i++ {
		q = strings.ReplaceAll(q, fmt.Sprintf("\\x%02x", i), fmt.Sprintf("\\u%04x", i))
	}
	return q
}

// R-XG6H-AGLI R-VCCP-LLQG
func TestManifestPrecedence(t *testing.T) {
	cases := []struct {
		body, want string
		icon       bool
	}{{"app=\"demo\"\nport=8080\n", "'port' is not allowed; the sandbox gives the app its socket", false}, {"app=\"dummy\"\nmcp=true\nport=8080\n", "'port' is not allowed; the sandbox gives the app its socket", false}, {"app=\"dummy\"\nmcp=true\ndefault=1\n", "'default' must be a boolean", false}, {"app=\"dummy\"\nmcp=true\ndescription=\"\\n\"\n", "'description' must be one line of text", false}, {"app=\"dummy\"\nmcp=true\ndescription=\"a\\nb\"\n[env]\nIKIGENBA_X=\"x\"\n", "'description' must be one line of text", false}, {"app=\"dummy\"\nmcp=true\n[env]\nIKIGENBA_X=\"x\"\n", "'IKIGENBA_X' is set by the sandbox", false}, {"app=\"dummy\"\nmcp=true\n", "'mcp' is true but 'description' is empty; an MCP service must say what it offers", true}, {"app=5\ndescription=5\ndefault=1\nmcp=1\nsecrets=1\nenv=1\n", "'app' must be a string", false}}
	for _, c := range []struct{ body, want string }{
		{"app=\"dummy\"\ndescription=1\ndefault=1\n", "'description' must be a string"},
		{"app=\"dummy\"\ndefault=1\nmcp=1\n", "'default' must be a boolean"},
		{"app=\"dummy\"\nmcp=1\nsecrets=1\n", "'mcp' must be a boolean"},
		{"app=\"dummy\"\nmcp=\"yes\"\nguests=\"yes\"\n", "'mcp' must be a boolean"},
		{"app=\"dummy\"\nguests=\"yes\"\nsecrets=\"A\"\n", "'guests' must be a boolean"},
		{"app=\"dummy\"\nsecrets=1\nenv=1\n", "'secrets' must be an array of strings"},
		{"app=\"demo\"\nenv=1\n", "'env' must be a table of strings"},
		{"app=\"dummy\"\nenv=1\nresources=1\n", "'env' must be a table of strings"},
		{"app=\"demo\"\nresources=1\n", "'resources' must be a table"},
		{"resources=1\n", "'resources' must be a table"},
		{"app=\"dummy\"\nresources=5\nhome=\"core\"\n", "'resources' must be a table"},
		{"app=\"demo\"\nhome=\"core\"\n", "'home' must be a table"},
		{"app=\"dummy\"\nhome=\"core\"\npages=1\n", "'home' must be a table"},
		{"app=\"demo\"\npages=1\n", "'pages' must be a table"},
		{"app=\"dummy\"\n[env]\nIKIGENBA_X=\"x\"\n[pages]\norigin=\"*\"\n", "'IKIGENBA_X' is set by the sandbox"},
		{"app=\"dummy\"\n[pages]\norigin=\"*\"\n[resources]\ncpu_weight=0\n", pagesOriginFault},
		{"app=\"dummy\"\n[resources]\ncpu_weight=0\n[home]\ngroup=\"apps\"\n", "'resources.cpu_weight' must be a whole number from 1 to 10000"},
		{"app=\"dummy\"\nmcp=true\n[home]\ngroup=\"apps\"\n", "'home.group' must be \"core\" or \"application\""},
		{"app=\"dummy\"\nmcp=true\n[env]\nIKIGENBA_X=\"x\"\n[resources]\ncpu_weight=0\n", "'IKIGENBA_X' is set by the sandbox"},
		{"app=\"dummy\"\nmcp=true\n[resources]\ncpu_weight=0\n", "'resources.cpu_weight' must be a whole number from 1 to 10000"},
	} {
		cases = append(cases, struct {
			body, want string
			icon       bool
		}{c.body, c.want, false})
	}

	for _, c := range cases {
		f := newAppFixture(t)
		f.manifest("dummy", c.body)
		if c.icon {
			if err := os.MkdirAll(filepath.Join(f.work, "dummy/share/icon.svg"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		f.refuse("dummy: etc/manifest.toml: " + c.want)
	}
	f := newAppFixture(t)
	f.manifest("dummy", "app=\"dummy\"\nmcp=true\n[resources]\ncpu_weight=50\n")
	if err := os.MkdirAll(filepath.Join(f.work, "dummy/share/icon.svg"), 0700); err != nil {
		t.Fatal(err)
	}
	f.refuse("dummy: etc/manifest.toml: 'mcp' is true but 'description' is empty; an MCP service must say what it offers")
	f = newAppFixture(t)
	f.manifest("auth", appManifest("auth")+"port=8080\n")
	f.manifest("dummy", appManifest("demo"))
	f.refuse("auth: etc/manifest.toml: 'port' is not allowed; the sandbox gives the app its socket")
	f = newAppFixture(t)
	f.manifest("auth", appManifest("auth")+"default=true\n")
	f.manifest("dummy", appManifest("dummy")+"default=true\n")
	f.refuse("more than one default app: auth, dummy")
	f.manifest("dummy", appManifest("demo")+"default=true\n")
	f.refuse("dummy: etc/manifest.toml: app 'demo' does not match its directory 'dummy'")
}

// R-XEYK-WOUT
func TestManifestReadKeys(t *testing.T) {
	f := newAppFixture(t)
	f.manifest("dummy", appManifest("dummy"))
	f.success()
	beforeEnv, beforeServices := f.read("env/dummy.env"), f.read("services.json")
	f.manifest("dummy", appManifest("dummy")+"description=\"\"\ndefault=false\nmcp=false\nguests=false\nsecrets=[]\nenv={}\nresources={}\nhome={}\npages={}\n")
	f.success()
	if f.read("env/dummy.env") != beforeEnv || f.read("services.json") != beforeServices {
		t.Fatal("absent keys did not use empty defaults")
	}
	f.secrets = map[string]lookupAnswer{"TOKEN": storedValue("from-store\n")}
	f.manifest("dummy", appManifest("dummy")+"description=\"Demo service\"\ndefault=true\nmcp=true\nsecrets=[\"TOKEN\"]\n[env]\nSETTING=\"configured\"\n[resources]\ncpu_weight=50\n")
	code, out, stderr := f.run()
	if code != 0 || stderr != "" || !strings.Contains(out, "http://wip.localhost:7400\n") {
		t.Fatalf("default app: %d %q %q", code, out, stderr)
	}
	var services struct {
		Services []struct {
			Name, Description string
			MCP               bool
		}
	}
	if err := json.Unmarshal([]byte(f.read("services.json")), &services); err != nil {
		t.Fatal(err)
	}
	if len(services.Services) != 1 || services.Services[0].Name != "dummy" || services.Services[0].Description != "Demo service" || !services.Services[0].MCP {
		t.Fatalf("read keys missing from services: %#v", services)
	}
	env := f.read("env/dummy.env")
	if !strings.Contains(env, "SETTING=\"configured\"\n") || !strings.Contains(env, "TOKEN=\"from-store\"\n") {
		t.Fatal("manifest env or secret was not read")
	}
}

// R-GGL0-2P99
func TestResourceWeights(t *testing.T) {
	for _, value := range []string{"0", "-1", "10001", "20000", "\"50\"", "50.0", "true", "[]", "{}"} {
		t.Run("cpu_weight="+value, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"[resources]\ncpu_weight="+value+"\n")
			f.refuse("dummy: etc/manifest.toml: 'resources.cpu_weight' must be a whole number from 1 to 10000")
		})
	}
	for _, value := range []string{"1", "50", "10000"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[resources]\ncpu_weight="+value+"\n")
		f.success()
	}
}

// R-8B3P-TPAH
func TestResourceMemoryMax(t *testing.T) {
	for _, value := range []string{"\"0\"", "\"512MB\"", "\"512m\"", "\"1.5G\"", "\"50%\"", "\"\"", "\"9999999999G\"", "\"17179869185G\"", "536870912", "\"9223372036854775808\"", "\"8589934592G\"", "\"K\"", "\"+1\"", "\"-1\"", "\" 1\"", "\"1 \"", "\"١\"", "true", "{}"} {
		t.Run(value, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"[resources]\nmemory_max="+value+"\n")
			f.refuse("dummy: etc/manifest.toml: 'resources.memory_max' must be a whole number of bytes, optionally followed by K, M, or G")
		})
	}
	for _, value := range []string{"512M", "1G", "1048576", "1", "1K", "0001", "9223372036854775807", "8589934591G", "8796093022207M", "9007199254740991K"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[resources]\nmemory_max="+appTOMLString(value)+"\n")
		f.success()
	}
}

// R-GLGL-LS81
func TestResourceUnknownKeys(t *testing.T) {
	for _, key := range []string{"cpu_quota", "io_weight"} {
		for _, value := range []string{"50", "\"50\"", "false", "[]", "{}"} {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"[resources]\n"+key+"="+value+"\n")
			f.refuse("dummy: etc/manifest.toml: 'resources." + key + "' is not allowed; the resources are slice, memory_max, go_memory_limit, cpu_weight, delegate, and oom_policy")
		}
	}
	f := newAppFixture(t)
	f.manifest("dummy", appManifest("dummy")+"[resources]\n\"bad\\nkey\\t\\u007f\"=1\n")
	f.refuse("dummy: etc/manifest.toml: 'resources.bad\\x0akey\\x09\\x7f' is not allowed; the resources are slice, memory_max, go_memory_limit, cpu_weight, delegate, and oom_policy")
}

// R-JOJF-OZTJ
func TestResourcesPrecedence(t *testing.T) {
	for _, c := range []struct{ entries, want string }{
		{"slice=\"system\"\nmemory_max=\"512MB\"\n", `'resources.slice' must be "core" or "apps"`},
		{"memory_max=\"512MB\"\ngo_memory_limit=\"1.5G\"\n", "'resources.memory_max' must be a whole number of bytes, optionally followed by K, M, or G"},
		{"go_memory_limit=\"1.5G\"\ncpu_weight=0\n", "'resources.go_memory_limit' must be a whole number of bytes, optionally followed by K, M, or G"},
		{"go_memory_limit=\"512M\"\ncpu_weight=0\n", "'resources.go_memory_limit' must not be larger than 'resources.memory_max'"},
		{"cpu_weight=0\ndelegate=\"yes\"\n", "'resources.cpu_weight' must be a whole number from 1 to 10000"},
		{"delegate=\"yes\"\noom_policy=\"stop\"\n", "'resources.delegate' must be true or false"},
		{"oom_policy=\"stop\"\nio_weight=50\n", `'resources.oom_policy' must be "continue"`},
		{"zz=1\ncpu_quota=1\n", "'resources.cpu_quota' is not allowed; the resources are slice, memory_max, go_memory_limit, cpu_weight, delegate, and oom_policy"},
	} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[resources]\n"+c.entries)
		f.refuse("dummy: etc/manifest.toml: " + c.want)
	}
}

// R-GMOH-ZJYQ
func TestResourcesDoNotChangeDeployment(t *testing.T) {
	f := newAppFixture(t)
	f.manifest("auth", appManifest("auth"))
	f.manifest("dummy", appManifest("dummy"))
	f.success()
	files := func() map[string]string {
		result := map[string]string{}
		for _, rel := range []string{"env/auth.env", "env/dummy.env", "services.json", "nginx/nginx.conf"} {
			result[rel] = f.read(rel)
		}
		for key, value := range upSnapshot(t, filepath.Join(f.config, "systemd/user")) {
			result[key] = value
		}
		result["registry.json"] = upRead(t, filepath.Join(f.state, "ikigenba/sandbox/registry.json"))
		return result
	}
	code, beforeOut, stderr := f.run()
	if code != 0 || stderr != "" {
		t.Fatalf("baseline: %d %s", code, stderr)
	}
	beforeFiles := files()
	beforeCommands := append([]seam.Cmd(nil), f.commands...)
	f.manifest("dummy", appManifest("dummy")+"[resources]\nslice=\"apps\"\nmemory_max=\"256M\"\ngo_memory_limit=\"128M\"\ncpu_weight=50\ndelegate=false\noom_policy=\"continue\"\n")
	code, afterOut, stderr := f.run()
	if code != 0 || stderr != "" {
		t.Fatalf("with resources: %d %s", code, stderr)
	}
	afterFiles := files()
	if beforeOut != afterOut || !reflect.DeepEqual(beforeCommands, f.commands) || !reflect.DeepEqual(beforeFiles, afterFiles) {
		t.Fatal("resources changed deployment output or commands")
	}
	for _, setting := range []string{"CPUWeight=", "MemoryMax=", "MemoryHigh=", "OOMPolicy="} {
		if strings.Contains(afterFiles["sandbox-wip-dummy.service"], setting) {
			t.Fatalf("resource setting applied: %s", setting)
		}
	}
	if strings.Contains(afterFiles["env/dummy.env"], "GOMEMLIMIT") {
		t.Fatal("resources added GOMEMLIMIT")
	}
}

const (
	pagesOriginFault = "'pages.origin' must be https:// and a lowercase host name, with no port, path, or wildcard"
	pagesPathFault   = "'pages.path' must begin and end with /, with only letters, digits, - and _ between slashes, and not be / or be under /api/ or /mcp/"
	pagesPairFault   = "'pages' must have both origin and path"
	pagesGuestsFault = "'pages' needs 'guests' to be true"
	pagesPair        = "origin = \"https://www.example.com\"\npath = \"/visitor/\"\n"
)

// R-Y3CK-K3OP R-Y709-PEWS
func TestPagesPrecedence(t *testing.T) {
	unknown := func(key string) string {
		return "'pages." + key + "' is not allowed; the pages keys are origin and path"
	}
	for _, c := range []struct{ guests, entries, want string }{
		{"guests = true\n", "origin = \"*\"\npath = \"/\"\n", pagesOriginFault},
		{"guests = true\n", "path = \"/\"\n", pagesPathFault},
		{"guests = true\n", "origin = \"https://www.example.com\"\nzz = 1\n", pagesPairFault},
		{"guests = true\n", "path = \"/visitor/\"\nzz = 1\n", pagesPairFault},
		{"guests = true\n", "origin = \"https://www.example.com\"\n", pagesPairFault},
		{"guests = true\n", "path = \"/visitor/\"\n", pagesPairFault},
		{"", "origin = \"https://www.example.com\"\n", pagesPairFault},
		{"", "path = \"/visitor/\"\n", pagesPairFault},
		{"", pagesPair + "zz = 1\naa = 1\n", unknown("aa")},
		{"guests = true\n", "zz = 1\naa = 1\n", unknown("aa")},
		{"", pagesPair, pagesGuestsFault},
		{"guests = false\n", pagesPair, pagesGuestsFault},
	} {
		t.Run(c.guests+c.entries, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+c.guests+"[pages]\n"+c.entries)
			f.refuse("dummy: etc/manifest.toml: " + c.want)
		})
	}
	for _, guests := range []string{"", "guests = false\n", "guests = true\n"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+guests+"[pages]\n")
		f.success()
	}
}

// R-Y4KG-XVFE
func TestPagesOrigin(t *testing.T) {
	label := strings.Repeat("a", 63)
	longest := strings.Repeat(label+".", 3) + strings.Repeat("a", 61)
	for _, value := range []string{
		`"http://example.com"`, `"https://example.com/"`, `"https://example.com:443"`, `"https://*.example.com"`,
		`"https://Example.com"`, `"https://example.com https://example.org"`, `"https://1.2.3.4"`, `"https://-a.com"`,
		`"https://a..com"`, `"https://"`, `"*"`, `""`, `["https://example.com"]`, `1`,
		`"https://a-.com"`, `"https://.example.com"`, `"https://example.com."`, `"https://a_b.com"`, `"https://é.com"`,
		`"https://example.com\n"`, `"https://443"`, `"HTTPS://example.com"`, `"example.com"`, `true`, `{}`,
		strconv.Quote("https://" + label + "a.com"), strconv.Quote("https://" + longest + "a"),
	} {
		t.Run(value, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"guests = true\n[pages]\npath = \"/visitor/\"\norigin = "+value+"\n")
			f.refuse("dummy: etc/manifest.toml: " + pagesOriginFault)
		})
	}
	for _, value := range []string{
		"https://example.com", "https://www.example.com", "https://localhost", "https://1.example.4a", "https://a--b.com",
		"https://" + label + ".com", "https://" + longest,
	} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"guests = true\n[pages]\npath = \"/visitor/\"\norigin = "+strconv.Quote(value)+"\n")
		f.success()
	}
}

// R-Y5SD-BN63
func TestPagesPath(t *testing.T) {
	for _, value := range []string{
		`"/"`, `"//"`, `"/visitor"`, `"visitor/"`, `"/visitor//x/"`, `"/visitor/../"`, `"/visitor/%2e/"`, `"/visitor/*/"`,
		`"/visitor /"`, `"/api/"`, `"/api/visitor/"`, `"/mcp"`, `"/mcp/"`, `"/mcp/x/"`, `""`, `1`,
		`"//visitor/"`, `"/visitor/\n"`, `"/é/"`, `true`, `["/visitor/"]`, `{}`,
	} {
		t.Run(value, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"guests = true\n[pages]\norigin = \"https://www.example.com\"\npath = "+value+"\n")
			f.refuse("dummy: etc/manifest.toml: " + pagesPathFault)
		})
	}
	for _, value := range []string{"/visitor/", "/v1/open_calls/", "/apix/", "/x/api/", "/x/mcp/", "/API/", "/A-z_09/"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"guests = true\n[pages]\norigin = \"https://www.example.com\"\npath = "+strconv.Quote(value)+"\n")
		f.success()
	}
}

// R-Y886-36NH
func TestPagesUnknownKeys(t *testing.T) {
	for _, c := range []struct{ entry, printed string }{
		{"credentials = true", "credentials"}, {"port = 1", "port"}, {"Origin = \"https://www.example.com\"", "Origin"},
		{"methods = []", "methods"}, {"headers = {}", "headers"}, {"\"bad\\nkey\\t\\u007f\" = \"x\"", `bad\x0akey\x09\x7f`},
	} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"guests = true\n[pages]\n"+pagesPair+c.entry+"\n")
		f.refuse("dummy: etc/manifest.toml: 'pages." + c.printed + "' is not allowed; the pages keys are origin and path")
	}
}

// R-Y9G2-GYE6
func TestPagesDoNotChangeDeployment(t *testing.T) {
	f := newAppFixture(t)
	f.manifest("auth", appManifest("auth"))
	f.manifest("dummy", appManifest("dummy")+"guests = true\n")
	f.success()
	files := func() map[string]map[string]string {
		data := upSnapshot(t, filepath.Join(f.state, "ikigenba/sandbox/wip"))
		delete(data, "nginx/nginx.conf")
		return map[string]map[string]string{
			"data":     data,
			"units":    upSnapshot(t, filepath.Join(f.config, "systemd/user")),
			"registry": {"content": upRead(t, filepath.Join(f.state, "ikigenba/sandbox/registry.json"))},
		}
	}
	code, beforeOut, stderr := f.run()
	if code != 0 || stderr != "" {
		t.Fatalf("baseline: %d %s", code, stderr)
	}
	beforeFiles := files()
	beforeCommands := append([]seam.Cmd(nil), f.commands...)
	f.manifest("dummy", appManifest("dummy")+"guests = true\n[pages]\n"+pagesPair)
	code, afterOut, stderr := f.run()
	if code != 0 || stderr != "" {
		t.Fatalf("with pages: %d %s", code, stderr)
	}
	if beforeOut != afterOut || !reflect.DeepEqual(beforeCommands, f.commands) || !reflect.DeepEqual(beforeFiles, files()) {
		t.Fatal("pages changed deployment output, commands, or files other than nginx configuration")
	}
}

// R-GM3J-OAJX
func TestGuestsDoNotChangeDeployment(t *testing.T) {
	f := newAppFixture(t)
	f.manifest("auth", appManifest("auth"))
	f.manifest("dummy", appManifest("dummy"))
	f.success()
	files := func() map[string]map[string]string {
		data := upSnapshot(t, filepath.Join(f.state, "ikigenba/sandbox/wip"))
		delete(data, "nginx/nginx.conf")
		return map[string]map[string]string{
			"data":     data,
			"units":    upSnapshot(t, filepath.Join(f.config, "systemd/user")),
			"registry": {"content": upRead(t, filepath.Join(f.state, "ikigenba/sandbox/registry.json"))},
		}
	}
	code, beforeOut, stderr := f.run()
	if code != 0 || stderr != "" {
		t.Fatalf("baseline: %d %s", code, stderr)
	}
	beforeFiles := files()
	beforeCommands := append([]seam.Cmd(nil), f.commands...)
	f.manifest("dummy", appManifest("dummy")+"guests = true\n")
	code, afterOut, stderr := f.run()
	if code != 0 || stderr != "" {
		t.Fatalf("with guests: %d %s", code, stderr)
	}
	if beforeOut != afterOut || !reflect.DeepEqual(beforeCommands, f.commands) || !reflect.DeepEqual(beforeFiles, files()) {
		t.Fatal("guests changed deployment output, commands, or files other than nginx configuration")
	}
	var services struct{ Services []map[string]any }
	if err := json.Unmarshal([]byte(f.read("services.json")), &services); err != nil {
		t.Fatal(err)
	}
	for _, service := range services.Services {
		if _, present := service["guests"]; present {
			t.Fatal("service carries guests member")
		}
	}
}

// R-XG6H-AGLI R-UGNB-NKGE R-O6IF-77MM R-O7QB-KZDB R-O8Y7-YR40 R-OA64-CIUP R-OBE0-QALE R-U4C7-PY0T
func TestAppIcons(t *testing.T) {
	for _, emptyShare := range []bool{false, true} {
		f := newAppFixture(t)
		f.manifest("auth", appManifest("auth"))
		if emptyShare {
			if err := os.MkdirAll(filepath.Join(f.work, "auth/share"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		f.success()
		if strings.Contains(f.read("services.json"), "\"icon\"") {
			t.Fatal("absent icon published")
		}
	}
	t.Run("inaccessible share", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Fatal("permission evidence requires ordinary user")
		}
		f := newAppFixture(t)
		f.manifest("auth", appManifest("auth"))
		f.write("auth/share/icon.svg", "<svg/>")
		share := filepath.Join(f.work, "auth/share")
		dir, err := os.Open(filepath.Clean(share))
		if err != nil {
			t.Fatal(err)
		}
		if err := dir.Chmod(0000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := dir.Chmod(0700); err != nil {
				t.Error(err)
			}
			if err := dir.Close(); err != nil {
				t.Error(err)
			}
		})
		if _, err := os.Lstat(filepath.Join(share, "icon.svg")); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("need genuine inaccessible icon: %v", err)
		}
		f.success()
		if strings.Contains(f.read("services.json"), "\"icon\"") {
			t.Fatal("failed lstat must mean no icon")
		}
	})

	for _, kind := range []string{"directory", "symlink", "dangling", "fifo", "socket"} {
		t.Run(kind, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy"))
			p := filepath.Join(f.work, "dummy/share/icon.svg")
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "directory":
				err = os.Mkdir(p, 0700)
			case "symlink":
				f.write("valid.svg", "<svg/>")
				err = os.Symlink(filepath.Join(f.work, "valid.svg"), p)
			case "dangling":
				err = os.Symlink("missing", p)
			case "fifo":
				err = syscall.Mkfifo(p, 0600)
			case "socket":
				short, makeErr := os.MkdirTemp("", "icon-")
				if makeErr != nil {
					t.Fatal(makeErr)
				}
				t.Cleanup(func() { _ = os.RemoveAll(short) })
				socket := filepath.Join(short, "s")
				listener, listenErr := net.Listen("unix", socket)
				if listenErr != nil {
					t.Fatal(listenErr)
				}
				defer func() {
					if err := listener.Close(); err != nil {
						t.Error(err)
					}
				}()
				if err = os.Rename(socket, p); err != nil {
					t.Fatal(err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			f.refuse("dummy: share/icon.svg is not a regular file")
		})
	}
	for _, size := range []int{6, 65537} {
		f := newAppFixture(t)
		f.manifest("auth", appManifest("auth"))
		f.manifest("dummy", appManifest("demo"))
		f.write("auth/share/icon.svg", svgOfSize(size))
		if os.Geteuid() == 0 {
			t.Fatal("requires nonroot")
		}
		if err := os.Chmod(filepath.Join(f.work, "auth/share/icon.svg"), 0000); err != nil {
			t.Fatal(err)
		}
		f.refuse("auth: share/icon.svg: permission denied")
	}
	for _, content := range []string{svgOfSize(65537), strings.Repeat("x", 65536) + "\xe9"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy"))
		f.write("dummy/share/icon.svg", content)
		f.refuse("dummy: share/icon.svg is larger than 64 KiB")
	}
	for _, content := range []string{"caf\xe9", "<svg><title>Caf\xe9</title></svg>", "<svg><!--\xed\xa0\x80--></svg>"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy"))
		f.write("dummy/share/icon.svg", content)
		f.refuse("dummy: share/icon.svg is not valid UTF-8")
	}
	for _, content := range []string{"", "widget icon", "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><svg/>", "<svg>", "<svg>&foo;</svg>", "<svg xmlns=\"http://www.w3.org/2000/svg\"><circle r=\"1\" r=\"2\"/></svg>", "<svg xmlns:p=\"u\" xmlns:q=\"u\" p:a=\"1\" q:a=\"2\"/>", "<html/>", "<svg/><svg/>", "<svg/>text"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy"))
		f.write("dummy/share/icon.svg", content)
		f.refuse("dummy: share/icon.svg is not an SVG image")
	}
	for _, content := range []string{svgOfSize(65536), "<?xml version=\"1.0\" encoding=\"UTF-8\"?><!DOCTYPE svg><!-- icon --><svg xmlns=\"http://www.w3.org/2000/svg\"/>\n", "<s:svg xmlns:s=\"http://www.w3.org/2000/svg\"/>", "<svg a=\"1\" xmlns:p=\"u\" p:a=\"2\"/>", "\xef\xbb\xbf<svg/>"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy"))
		f.write("dummy/share/icon.svg", content)
		f.success()
		var obj struct{ Services []struct{ Icon string } }
		if err := json.Unmarshal([]byte(f.read("services.json")), &obj); err != nil {
			t.Fatal(err)
		}
		if obj.Services[0].Icon != content {
			t.Fatal("icon bytes changed")
		}
	}
}
func svgOfSize(n int) string {
	if n == 6 {
		return "<svg/>"
	}
	return "<svg>" + strings.Repeat(" ", n-11) + "</svg>"
}

const (
	lookupID              = "GOOGLE_LOCALHOST_CLIENT_ID"
	lookupSecret          = "GOOGLE_LOCALHOST_CLIENT_SECRET"
	storeUnavailable      = "sandbox: read secrets: secret could not be run\n\n> exec: \"secret\": executable file not found in $PATH\n"
	storeFailed           = "sandbox: read secrets: exit status 1\n\n> secret: cannot decrypt the bundle\n"
	storeFailedLine       = "sandbox: read secrets: exit status 1\n"
	missingSecrets        = "sandbox: secrets missing\n\n"
	missingAuthID         = "auth GOOGLE_CLIENT_ID from secret GOOGLE_LOCALHOST_CLIENT_ID\n"
	missingAuthOAuthValue = "auth GOOGLE_CLIENT_SECRET from secret GOOGLE_LOCALHOST_CLIENT_SECRET\n"
	missingDummyID        = "dummy GOOGLE_CLIENT_ID from secret GOOGLE_LOCALHOST_CLIENT_ID\n"
	missingFoo            = "dummy FOO from secret FOO\n"
	badSecret             = "sandbox: secret GOOGLE_LOCALHOST_CLIENT_SECRET, read for auth's GOOGLE_CLIENT_SECRET, holds a character an env file cannot hold\n"
	longSecret            = "sandbox: secret GOOGLE_LOCALHOST_CLIENT_SECRET, read for auth's GOOGLE_CLIENT_SECRET, is longer than 65536 bytes\n"
	badFoo                = "sandbox: secret FOO, read for dummy's FOO, holds a character an env file cannot hold\n"
)

func unavailableLookup() lookupAnswer {
	return lookupAnswer{err: errors.New("exec: \"secret\": executable file not found in $PATH")}
}

func failedLookup() lookupAnswer {
	return lookupAnswer{result: seam.Result{ExitCode: 1, Output: []byte("secret: cannot decrypt the bundle\n")}}
}

func (f *appFixture) requireLookups(variables ...string) {
	f.t.Helper()
	var lookups []seam.Cmd
	for _, command := range f.commands {
		if command.Path == "secret" {
			lookups = append(lookups, command)
		}
	}
	var want []seam.Cmd
	for _, variable := range variables {
		want = append(want, seam.Cmd{Path: "secret", Args: []string{"get", variable}, Dir: f.work, Limit: 65537})
	}
	if !reflect.DeepEqual(lookups, want) || len(f.streams) != 0 {
		f.t.Fatalf("lookups: %+v, want %+v; streamed: %+v", lookups, want, f.streams)
	}
}

func (f *appFixture) expectLookupRefusal(code int, diagnostic string) {
	f.t.Helper()
	got, out, stderr := f.run()
	if got != code || out != "" || stderr != diagnostic {
		f.t.Fatalf("up: (%d, %q, %q), want (%d, empty, %q)", got, out, stderr, code, diagnostic)
	}
}

func (f *appFixture) googleSecrets() {
	f.t.Helper()
	f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_CLIENT_SECRET\",\"GOOGLE_CLIENT_ID\"]\n")
	f.secrets = map[string]lookupAnswer{
		lookupID:     storedValue("1234-abc.apps.googleusercontent.com\n"),
		lookupSecret: storedValue("local-secret\n"),
	}
}

func shellGoogleSecrets() map[string]string {
	const desktopValue = "GOCSPX-shell"
	const webValue = "production-secret"
	return map[string]string{
		lookupID: "9999-shell.apps.googleusercontent.com", lookupSecret: desktopValue,
		"GOOGLE_CLIENT_ID": "9999-web.apps.googleusercontent.com", "GOOGLE_CLIENT_SECRET": webValue,
	}
}

// R-RV7C-47QX R-4E8X-9F36
func TestAppGetenvDoesNotConsultSecrets(t *testing.T) {
	for _, withSecrets := range []bool{false, true} {
		t.Run(strconv.FormatBool(withSecrets), func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy"))
			f.getenvOther = "non-empty"
			f.defaultLookup = unavailableLookup()
			if withSecrets {
				f.googleSecrets()
				f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\"]\n")
				f.secrets["FOO"] = storedValue("bar\n")
			}
			f.success()
			for _, key := range f.getenvKeys {
				if key != "HOME" && key != "XDG_CONFIG_HOME" && key != "XDG_STATE_HOME" {
					t.Fatalf("unexpected getenv key: %s", key)
				}
			}
			if !withSecrets {
				f.requireLookups()
			}
		})
	}
}

// R-Z28K-XGD7 R-4E8X-9F36 R-4FGT-N6TV R-RYV1-9IZ0
func TestAppSecretLookupOrderAndPrecedence(t *testing.T) {
	longID := "sandbox: secret GOOGLE_LOCALHOST_CLIENT_ID, read for auth's GOOGLE_CLIENT_ID, is longer than 65536 bytes\n"
	badID := "sandbox: secret GOOGLE_LOCALHOST_CLIENT_ID, read for auth's GOOGLE_CLIENT_ID, holds a character an env file cannot hold\n"
	full := []string{"FOO", lookupID, lookupSecret}
	long := storedValue(strings.Repeat("x", 65537))
	badCharacter := storedValue("bad\r\n")
	notFound := lookupAnswer{result: seam.Result{ExitCode: 1}}
	for _, test := range []struct {
		name       string
		answers    map[string]lookupAnswer
		variables  []string
		code       int
		diagnostic string
	}{
		{"all found", nil, full, 0, ""},
		{"unavailable after missing", map[string]lookupAnswer{"FOO": notFound, lookupID: unavailableLookup()}, full[:2], 1, storeUnavailable},
		{"failed before last lookup", map[string]lookupAnswer{lookupID: failedLookup()}, full[:2], 1, storeFailed},
		{"unavailable first", map[string]lookupAnswer{"FOO": unavailableLookup()}, full[:1], 1, storeUnavailable},
		{"failed after bad value", map[string]lookupAnswer{"FOO": badCharacter, lookupSecret: failedLookup()}, full, 1, storeFailed},
		{"missing first", map[string]lookupAnswer{"FOO": notFound}, full, 2, missingSecrets + missingFoo},
		{"too long first", map[string]lookupAnswer{"FOO": long}, full, 2, "sandbox: secret FOO, read for dummy's FOO, is longer than 65536 bytes\n"},
		{"long after missing", map[string]lookupAnswer{"FOO": notFound, lookupSecret: long}, full, 2, longSecret},
		{"first value fault", map[string]lookupAnswer{"FOO": badCharacter, lookupID: long}, full, 2, badFoo},
		{"length before character", map[string]lookupAnswer{lookupID: storedValue("\x00" + strings.Repeat("x", 65536))}, full, 2, longID},
		{"first app for source", map[string]lookupAnswer{lookupID: badCharacter}, full, 2, badID},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.googleSecrets()
			f.manifest("dummy", appManifest("dummy")+"secrets=[\"GOOGLE_CLIENT_ID\",\"FOO\"]\n")
			f.secrets["FOO"] = storedValue("bar\n")
			for name, answer := range test.answers {
				f.secrets[name] = answer
			}
			if test.code == 0 {
				f.success()
			} else {
				f.expectLookupRefusal(test.code, test.diagnostic)
			}
			f.requireLookups(test.variables...)
		})
	}
	f := newAppFixture(t)
	f.googleSecrets()
	f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_LOCALHOST_CLIENT_ID\",\"GOOGLE_CLIENT_ID\",\"GOOGLE_CLIENT_SECRET\"]\n")
	f.secrets[lookupID] = badCharacter
	f.expectLookupRefusal(2, badID)
	f.requireLookups(lookupID, lookupSecret)
}

// R-Z8C2-UB2O R-ZQMK-KV73 R-ZT2D-CEOH
func TestAppSecretLookupResult(t *testing.T) {
	for _, test := range []struct {
		name       string
		answer     lookupAnswer
		code       int
		diagnostic string
	}{
		{"start error", unavailableLookup(), 1, storeUnavailable},
		{"silent nonzero", lookupAnswer{result: seam.Result{ExitCode: 1}}, 2, missingSecrets + missingAuthOAuthValue},
		{"stderr with status 1", failedLookup(), 1, storeFailed},
		{"stderr with status 3", lookupAnswer{result: seam.Result{ExitCode: 3, Output: []byte("secret: failed\n")}}, 1, "sandbox: read secrets: exit status 3\n\n> secret: failed\n"},
		{"nonzero with stdout", lookupAnswer{result: seam.Result{ExitCode: 1, Stdout: []byte("sentinel-value\n"), Output: []byte("sentinel-value\nsecret: failed\n")}}, 1, storeFailedLine},
		{"nonzero with overflowing stdout", lookupAnswer{result: seam.Result{ExitCode: 1, Stdout: []byte(strings.Repeat("x", 65537)), Overflow: true, Output: []byte("secret: failed\n")}}, 1, storeFailedLine},
		{"zero with stderr", lookupAnswer{result: seam.Result{Stdout: []byte("value\n"), Output: []byte("value\nsecret: message\n")}}, 0, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.googleSecrets()
			f.secrets[lookupSecret] = test.answer
			if test.code == 0 {
				f.success()
				if !strings.Contains(f.read("env/auth.env"), "GOOGLE_CLIENT_SECRET=\"value\"\n") {
					t.Fatal("the env file did not receive the value from stdout")
				}
			} else {
				f.expectLookupRefusal(test.code, test.diagnostic)
			}
		})
	}
}

// R-ZQMK-KV73 R-ZT2D-CEOH
func TestAppSecretLookupRedactsPreviousValue(t *testing.T) {
	for _, test := range []struct {
		name       string
		answer     lookupAnswer
		diagnostic string
	}{
		{
			"unavailable",
			lookupAnswer{err: errors.New("failed with store-sentinel")},
			"sandbox: read secrets: secret could not be run\n\n> failed with [secret]\n",
		},
		{
			"failed",
			lookupAnswer{result: seam.Result{ExitCode: 1, Output: []byte("failed with store-sentinel\n")}},
			storeFailedLine + "\n> failed with [secret]\n",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_CLIENT_ID\"]\n")
			f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\"]\n")
			f.secrets = map[string]lookupAnswer{"FOO": storedValue("store-sentinel\n"), lookupID: test.answer}
			f.expectLookupRefusal(1, test.diagnostic)
		})
	}
}

// R-ZMYV-FJZ0
func TestAppSecretProtectsRefusedAndLaterValues(t *testing.T) {
	long := strings.Repeat("x", 65537)
	for _, test := range []struct {
		name   string
		first  string
		later  string
		output string
		quoted string
	}{
		{"bad character", "ks-1\rx\n", "", "bad ks-1\rx\n", "> bad [secret]\n"},
		{"too long", long, "", long, "> [secret]\n"},
		{"found after value fault", "ks-1\rx\n", "later-value\n", "ks-1\rx later-value\n", "> [secret] [secret]\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\"]\n")
			f.secrets = map[string]lookupAnswer{"FOO": storedValue(test.first)}
			failed := lookupAnswer{result: seam.Result{ExitCode: 1, Output: []byte(test.output)}}
			if test.later == "" {
				f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_CLIENT_ID\"]\n")
				f.secrets[lookupID] = failed
			} else {
				f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_CLIENT_ID\",\"GOOGLE_CLIENT_SECRET\"]\n")
				f.secrets[lookupID] = storedValue(test.later)
				f.secrets[lookupSecret] = failed
			}
			f.expectLookupRefusal(1, storeFailedLine+"\n"+test.quoted)
		})
	}
}

// R-ZMYV-FJZ0
func TestAppSecretProtectsOnlyFoundStdout(t *testing.T) {
	f := newAppFixture(t)
	f.googleSecrets()
	f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\"]\n")
	f.secrets["FOO"] = lookupAnswer{result: seam.Result{
		Stdout: []byte("found-value\n"),
		Output: []byte("found-value\nseparate-stderr\n"),
	}}
	f.secrets[lookupID] = lookupAnswer{result: seam.Result{ExitCode: 1, Stdout: []byte("unfound-stdout\n")}}
	f.secrets[lookupSecret] = lookupAnswer{result: seam.Result{
		ExitCode: 1,
		Output:   []byte("found-value separate-stderr unfound-stdout\n"),
	}}
	f.expectLookupRefusal(1, storeFailedLine+"\n> [secret] separate-stderr unfound-stdout\n")
}

// R-RSRJ-CO9J R-ZI39-WH08
func TestAppSecretTrimsOneLineFeed(t *testing.T) {
	for _, value := range []string{"GOCSPX-example\n", "GOCSPX-example"} {
		f := newAppFixture(t)
		f.googleSecrets()
		f.secrets[lookupSecret] = storedValue(value)
		f.success()
		if !strings.Contains(f.read("env/auth.env"), "GOOGLE_CLIENT_SECRET=\"GOCSPX-example\"\n") {
			t.Fatal("the env file did not receive the trimmed secret")
		}
	}
	for _, value := range []string{"local-secret\n\n", "local-secret\r\n", "local-\rsecret\n", "local-secret\x00\n", "local-secret\ufffe\n"} {
		f := newAppFixture(t)
		f.googleSecrets()
		f.secrets[lookupSecret] = storedValue(value)
		f.expectLookupRefusal(2, badSecret)
	}
	f := newAppFixture(t)
	f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\"]\n")
	f.secrets = map[string]lookupAnswer{"FOO": storedValue("x\n\n")}
	f.expectLookupRefusal(2, badFoo)
}

// R-RTZF-QG08 R-ZEFK-R5S5 R-ZVI6-3Y5V
func TestAppSecretLookupLength(t *testing.T) {
	value := strings.Repeat("zq", 32768)
	for _, test := range []struct {
		name, stdout      string
		overflow, tooLong bool
	}{
		{"max with newline", value + "\n", false, false},
		{"max without newline", value, false, false},
		{"too long", value + "z", false, true},
		{"overflow with newline", value + "\n", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.googleSecrets()
			answer := storedValue(test.stdout)
			answer.result.Overflow = test.overflow
			f.secrets[lookupSecret] = answer
			if test.tooLong {
				f.expectLookupRefusal(2, longSecret)
			} else {
				f.success()
				if !strings.Contains(f.read("env/auth.env"), "GOOGLE_CLIENT_SECRET=\""+value+"\"\n") {
					t.Fatal("expected the full 65536-byte value in the env file")
				}
			}
			f.requireLookups(lookupID, lookupSecret)
		})
	}
}

// R-S2IQ-EU73 R-ZKJ2-O0HM
func TestAppMissingSecrets(t *testing.T) {
	notFound := lookupAnswer{result: seam.Result{ExitCode: 1}}
	for _, test := range []struct {
		name, dummy, diagnostic string
		answers                 map[string]lookupAnswer
	}{
		{"both absent", "", missingAuthID + missingAuthOAuthValue, map[string]lookupAnswer{lookupID: notFound, lookupSecret: notFound}},
		{"only secret absent", "", missingAuthOAuthValue, map[string]lookupAnswer{lookupSecret: notFound}},
		{"three missing", "FOO", missingAuthID + missingAuthOAuthValue + missingFoo, map[string]lookupAnswer{lookupID: notFound, lookupSecret: notFound, "FOO": notFound}},
		{"shared missing", "GOOGLE_CLIENT_ID", missingAuthID + missingDummyID, map[string]lookupAnswer{lookupID: notFound}},
		{"single line feed", "", missingAuthID + missingAuthOAuthValue, map[string]lookupAnswer{lookupID: notFound, lookupSecret: storedValue("\n")}},
		{"empty stdout", "", missingAuthID + missingAuthOAuthValue, map[string]lookupAnswer{lookupID: storedValue(""), lookupSecret: storedValue("")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.googleSecrets()
			if test.dummy != "" {
				f.manifest("dummy", appManifest("dummy")+"secrets=["+strconv.Quote(test.dummy)+"]\n")
			}
			f.environment = shellGoogleSecrets()
			for name, answer := range test.answers {
				f.secrets[name] = answer
			}
			f.expectLookupRefusal(2, missingSecrets+test.diagnostic)
		})
	}
}

// R-4D10-VNCH R-S9U4-PGN9
func TestAppSecretEnvironment(t *testing.T) {
	f := newAppFixture(t)
	f.googleSecrets()
	f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\",\"GOOGLE_CLIENT_ID\"]\n")
	f.environment = shellGoogleSecrets()
	f.secrets["FOO"] = storedValue("bar\n")
	f.success()
	f.requireLookups("FOO", lookupID, lookupSecret)
	for _, app := range []string{"auth", "dummy"} {
		env := f.read("env/" + app + ".env")
		if !strings.Contains(env, "GOOGLE_CLIENT_ID=\"1234-abc.apps.googleusercontent.com\"\n") {
			t.Fatal("wrong Google source")
		}
		for _, value := range f.environment {
			if strings.Contains(env, value) {
				t.Fatalf("%s env file contains a shell value", app)
			}
		}
	}
	if !strings.Contains(f.read("env/auth.env"), "GOOGLE_CLIENT_SECRET=\"local-secret\"\n") || !strings.Contains(f.read("env/dummy.env"), "FOO=\"bar\"\n") {
		t.Fatal("secret not delivered")
	}
	f.secrets[lookupSecret] = storedValue("rotated-secret\n")
	f.success()
	f.requireLookups("FOO", lookupID, lookupSecret)
	if !strings.Contains(f.read("env/auth.env"), "GOOGLE_CLIENT_SECRET=\"rotated-secret\"\n") {
		t.Fatal("secret not refreshed")
	}
}

// R-4D10-VNCH
func TestAppStandInKeySource(t *testing.T) {
	for listed, source := range map[string]string{
		"SCHEDULER_GOOGLE_KEY": "SCHEDULER_LOCALHOST_GOOGLE_KEY",
		"CAMPAIGNS_GOOGLE_KEY": "CAMPAIGNS_LOCALHOST_GOOGLE_KEY",
	} {
		for _, found := range []bool{true, false} {
			t.Run(listed+" "+strconv.FormatBool(found), func(t *testing.T) {
				f := newAppFixture(t)
				f.manifest("dummy", appManifest("dummy")+"secrets=["+strconv.Quote(listed)+"]\n")
				f.secrets = map[string]lookupAnswer{
					listed: storedValue("real\n"),
					source: {result: seam.Result{ExitCode: 1}},
				}
				if found {
					f.secrets[source] = storedValue("stand-in\n")
					f.success()
					if !strings.Contains("\n"+f.read("env/dummy.env"), "\n"+listed+"=\"stand-in\"\n") {
						t.Fatal("the env file did not receive the stand-in key")
					}
				} else {
					f.expectLookupRefusal(2, missingSecrets+"dummy "+listed+" from secret "+source+"\n")
				}
				f.requireLookups(source)
			})
		}
	}
}

// R-VESI-D57U R-O2UQ-1WEJ R-R23U-IUXG R-B43S-E58Y R-SB21-38DY R-W0QP-90KC R-MFOP-UHMV
func TestAppDeploymentFiles(t *testing.T) {
	for _, def := range []bool{false, true} {
		f := newAppFixture(t)
		f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_CLIENT_ID\",\"GOOGLE_CLIENT_SECRET\"]\n[env]\nWORKSPACE_DOMAIN=\"michaelgreenly.dev\"\n")
		f.manifest("dummy", appManifest("dummy")+fmt.Sprintf("default=%t\nmcp=true\ndescription=\"Demo widgets to list and create\"\n", def))
		icon := "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 24 24\"><circle cx=\"12\" cy=\"12\" r=\"10\"/></svg>\n"
		f.write("dummy/share/icon.svg", icon)
		f.environment = shellGoogleSecrets()
		for _, name := range []string{"SIGNING_KEY", "STRIPE_KEY", "IKIGENBA_RELEASE"} {
			f.environment[name] = "ignored"
		}
		f.secrets = map[string]lookupAnswer{
			lookupID:     storedValue("1234-abc.apps.googleusercontent.com\n"),
			lookupSecret: storedValue("local-secret\n"),
		}
		f.success()
		servicesPath := filepath.Join(f.state, "ikigenba/sandbox/wip/services.json")
		base := func(app string) string {
			return "IKIGENBA_CALLBACK_URL=\"http://localhost:7400\"\nIKIGENBA_COMMIT=\"" + fixtureCommit + "\"\nIKIGENBA_PUBLIC_URL=\"http://" + app + ".wip.localhost:7400\"\nIKIGENBA_SANDBOX=\"wip\"\nIKIGENBA_SERVICES=\"" + servicesPath + "\"\n"
		}
		authEnv := "DRAIN_SECONDS=\"5\"\nGOOGLE_CLIENT_ID=\"1234-abc.apps.googleusercontent.com\"\nGOOGLE_CLIENT_SECRET=\"local-secret\"\n" + base("auth") + "WORKSPACE_DOMAIN=\"michaelgreenly.dev\"\n"
		if got := f.read("env/auth.env"); got != authEnv {
			t.Fatalf("auth env %q", got)
		}
		if got := f.read("env/dummy.env"); got != "DRAIN_SECONDS=\"5\"\n"+base("dummy") {
			t.Fatalf("dummy env %q", got)
		}
		want := "{\n  \"services\": [\n    { \"name\": \"auth\", \"url\": \"http://auth.wip.localhost:7400\", \"description\": \"\", \"socket\": \"/run/user/1000/sandbox/7400/auth.sock\", \"enabled\": true, \"mcp\": false, \"group\": \"application\" },\n    { \"name\": \"dummy\", \"url\": \"http://dummy.wip.localhost:7400\", \"description\": \"Demo widgets to list and create\", \"socket\": \"/run/user/1000/sandbox/7400/dummy.sock\", \"enabled\": true, \"mcp\": true, \"icon\": \"<svg xmlns=\\\"http://www.w3.org/2000/svg\\\" viewBox=\\\"0 0 24 24\\\"><circle cx=\\\"12\\\" cy=\\\"12\\\" r=\\\"10\\\"/></svg>\\n\", \"group\": \"application\" }\n  ]\n}\n"
		if got := f.read("services.json"); got != want {
			t.Fatalf("services differs\ngot %s\nwant %s", got, want)
		}
		b, err := os.ReadFile(filepath.Clean(filepath.Join(f.state, "ikigenba/sandbox/registry.json")))
		if err != nil {
			t.Fatal(err)
		}
		var reg struct {
			Sandboxes []struct {
				Apps []struct {
					Name    string
					Default bool
				}
			}
		}
		if err := json.Unmarshal(b, &reg); err != nil {
			t.Fatal(err)
		}
		if len(reg.Sandboxes) != 1 || len(reg.Sandboxes[0].Apps) != 2 {
			t.Fatalf("registry %s", b)
		}
		for _, a := range reg.Sandboxes[0].Apps {
			if a.Default != (a.Name == "dummy" && def) {
				t.Fatalf("registry default %s", b)
			}
		}
	}
	f := newAppFixture(t)
	v := "a\"b\\c$d`e\t  "
	f.manifest("dummy", appManifest("dummy")+"description=\"<widget>& é\"\n[env]\nX="+appTOMLString(v)+"\n")
	f.success()
	if !strings.HasSuffix(f.read("env/dummy.env"), "X=\"a\\\"b\\\\c\\$d\\`e\t  \"\n") {
		t.Fatal(f.read("env/dummy.env"))
	}
	if !strings.Contains(f.read("services.json"), "\"description\": \"<widget>& é\"") {
		t.Fatal(f.read("services.json"))
	}
}

// R-0G3I-SG2B
func TestAppSecretNonLeakage(t *testing.T) {
	cryptotest.SetGlobalRandom(t, 25)
	sentinels := make([]string, 3)
	for index := range sentinels {
		var letters strings.Builder
		for letters.Len() < 16 {
			for _, c := range []byte(rand.Text()) {
				if c >= 'A' && c <= 'Z' {
					letters.WriteByte(c)
				}
			}
		}
		sentinels[index] = letters.String()[:16]
	}
	for _, test := range []struct {
		name string
		code int
	}{
		{"success", 0}, {"invalidValue", 2}, {"tooLong", 2}, {"missing", 2}, {"lookupFailed", 1}, {"lookupUnavailable", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("auth", appManifest("auth")+"secrets=[\"TOKEN\",\"Z\"]\n")
			f.manifest("dummy", appManifest("dummy")+"secrets=[\"DUMMY_TOKEN\"]\n")
			f.secrets = map[string]lookupAnswer{
				"TOKEN":       storedValue(sentinels[0] + "\n"),
				"DUMMY_TOKEN": storedValue(sentinels[1] + "\n"),
				"Z":           storedValue(sentinels[2] + "\n"),
			}
			switch test.name {
			case "invalidValue":
				f.secrets["Z"] = storedValue(sentinels[2] + "\n\n")
			case "tooLong":
				f.secrets["Z"] = storedValue(sentinels[2] + strings.Repeat("z", 65537-len(sentinels[2])))
			case "missing":
				f.secrets["Z"] = lookupAnswer{result: seam.Result{ExitCode: 1}}
			case "lookupFailed", "lookupUnavailable":
				f.manifest("auth", appManifest("auth")+"secrets=[\"GOOGLE_CLIENT_ID\"]\n")
				f.manifest("dummy", appManifest("dummy")+"secrets=[\"FOO\"]\n")
				f.secrets = map[string]lookupAnswer{"FOO": storedValue(sentinels[0] + "\n")}
				outsideText := "failed with " + sentinels[0]
				if test.name == "lookupFailed" {
					f.secrets[lookupID] = lookupAnswer{result: seam.Result{ExitCode: 1, Output: []byte(outsideText + "\n")}}
				} else {
					f.secrets[lookupID] = lookupAnswer{err: errors.New(outsideText)}
				}
			}
			hasSentinel := func(s string) bool {
				for _, sentinel := range sentinels {
					if strings.Contains(s, sentinel) {
						return true
					}
				}
				return false
			}
			data := filepath.Join(f.state, "ikigenba", "sandbox", "wip")
			envFiles := map[string]bool{
				filepath.Join(data, "env", "auth.env"):           true,
				filepath.Join(data, "env", "dummy.env"):          true,
				filepath.Join(data, "stage", "env", "auth.env"):  true,
				filepath.Join(data, "stage", "env", "dummy.env"): true,
			}
			checkFiles := func() {
				for rel, contents := range upSnapshot(t, f.root) {
					if hasSentinel(contents) && !envFiles[filepath.Join(f.root, rel)] {
						t.Fatalf("secret leaked into %s", rel)
					}
				}
			}
			f.observeExec = checkFiles
			environment := os.Environ()
			code, out, stderr := f.run()
			if code != test.code {
				t.Fatalf("up exited %d, want %d: %s", code, test.code, stderr)
			}
			if hasSentinel(out) || hasSentinel(stderr) {
				t.Fatal("secret in process output")
			}
			if !reflect.DeepEqual(os.Environ(), environment) {
				t.Fatal("the caller's environment changed")
			}
			for _, command := range append(f.commands, f.streams...) {
				if hasSentinel(command.Path) || hasSentinel(command.Dir) || hasSentinel(strings.Join(command.Args, "\n")) {
					t.Fatalf("secret in command %q", command.Path)
				}
				tokenRun := command.Path == filepath.Join(data, "bin", "auth") && len(command.Args) >= 2 && command.Args[0] == "token" && command.Args[1] == "create"
				if !tokenRun && hasSentinel(strings.Join(command.Env, "\n")) {
					t.Fatalf("secret in command environment for %q", command.Path)
				}
			}
			checkFiles()
		})
	}
}

// R-GCXA-XE16 R-GHSW-GGZY R-GJ0S-U8QN
func TestResourceChoices(t *testing.T) {
	for _, c := range []struct {
		key, reason string
		bad, good   []string
	}{
		{"slice", `'resources.slice' must be "core" or "apps"`, []string{`"system"`, `"Core"`, `""`, `1`, `true`, `[]`, `{}`}, []string{`"core"`, `"apps"`}},
		{"delegate", "'resources.delegate' must be true or false", []string{`"yes"`, `"true"`, `1`, `[]`, `{}`}, []string{"true", "false"}},
		{"oom_policy", `'resources.oom_policy' must be "continue"`, []string{`"stop"`, `"kill"`, `"Continue"`, `""`, `true`, `1`, `[]`, `{}`}, []string{`"continue"`}},
	} {
		for _, value := range c.bad {
			t.Run(c.key+"="+value, func(t *testing.T) {
				f := newAppFixture(t)
				f.manifest("dummy", appManifest("dummy")+"[resources]\n"+c.key+"="+value+"\n")
				f.refuse("dummy: etc/manifest.toml: " + c.reason)
			})
		}
		for _, value := range c.good {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"[resources]\n"+c.key+"="+value+"\n")
			f.success()
		}
	}
}

// R-JM3M-XGC5
func TestResourceGoMemoryForm(t *testing.T) {
	for _, value := range []string{`"0"`, `"512MB"`, `"512m"`, `"1.5G"`, `"50%"`, `""`, `"9999999999G"`, `"17179869185G"`, `134217728`, `"9223372036854775808"`, `"8589934592G"`, `"K"`, `"+1"`, `"-1"`, `" 1"`, `"1 "`, `"١"`, `true`, `{}`} {
		t.Run(value, func(t *testing.T) {
			f := newAppFixture(t)
			f.manifest("dummy", appManifest("dummy")+"[resources]\nmemory_max=\"1G\"\ngo_memory_limit="+value+"\n")
			f.refuse("dummy: etc/manifest.toml: 'resources.go_memory_limit' must be a whole number of bytes, optionally followed by K, M, or G")
		})
	}
	for _, value := range []string{"128M", "1G", "1048576", "1", "1K", "0001", "9223372036854775807", "8589934591G", "8796093022207M", "9007199254740991K"} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[resources]\nmemory_max=\"9223372036854775807\"\ngo_memory_limit="+appTOMLString(value)+"\n")
		f.success()
	}
}

// R-JNBJ-B82U
func TestResourceGoMemoryCeiling(t *testing.T) {
	for _, body := range []string{
		"memory_max=\"256M\"\ngo_memory_limit=\"512M\"\n",
		"go_memory_limit=\"256M\"\n",
		"go_memory_limit=\"134217729\"\n",
		"memory_max=\"1G\"\ngo_memory_limit=\"1048577K\"\n",
	} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[resources]\n"+body)
		f.refuse("dummy: etc/manifest.toml: 'resources.go_memory_limit' must not be larger than 'resources.memory_max'")
	}
	for _, body := range []string{
		"memory_max=\"256M\"\ngo_memory_limit=\"256M\"\n",
		"go_memory_limit=\"128M\"\n",
		"go_memory_limit=\"134217728\"\n",
		"memory_max=\"1G\"\ngo_memory_limit=\"1048576K\"\n",
		"memory_max=\"64M\"\n",
	} {
		f := newAppFixture(t)
		f.manifest("dummy", appManifest("dummy")+"[resources]\n"+body)
		f.success()
	}
}

// R-G81P-EB2E R-G99L-S2T3
func TestResourcePlacementAndDelegation(t *testing.T) {
	for _, c := range []struct {
		body, placement string
		delegate        bool
	}{
		{"", "apps", false},
		{"[resources]\n", "apps", false},
		{"[resources]\nslice=\"apps\"\n", "apps", false},
		{"[resources]\nslice=\"core\"\n", "core", false},
		{"[resources]\ndelegate=true\n", "apps", true},
		{"[resources]\ndelegate=false\n", "apps", false},
		{"[resources]\nslice=\"core\"\ndelegate=true\n", "core", true},
	} {
		for _, name := range []string{"auth", "dummy"} {
			f := newAppFixture(t)
			f.manifest(name, appManifest(name)+c.body)
			apps, err := discoverApps(f.work)
			if err != nil {
				t.Fatal(err)
			}
			if err := checkManifests(f.work, apps); err != nil {
				t.Fatal(err)
			}
			if len(apps) != 1 || apps[0].Placement != c.placement || apps[0].Delegate != c.delegate {
				t.Fatalf("resources %q: got %#v", c.body, apps)
			}
		}
	}
}
