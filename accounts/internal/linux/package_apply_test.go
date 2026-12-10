package linux_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const browserDefaults = "/etc/default/google-chrome"
const browserDefaultsBody = "repo_add_once=\"false\"\n"

type packageSpec struct {
	name, id, url, fingerprint, key, stamp, repo, repoBody, option, gpgkey, diagnostic string
	keyError                                                                           error
}

var clientPackages = []packageSpec{
	{
		name: "nodejs", id: "nodesource-nodejs", url: linux.NodeKeyURL, fingerprint: linux.NodeKeyFingerprint,
		key: linux.NodeKeyFile, stamp: linux.NodeStamp, repo: "/etc/yum.repos.d/nodesource-nodejs.repo",
		repoBody: fmt.Sprintf("[nodesource-nodejs]\nname=Node.js\nbaseurl=https://rpm.nodesource.com/pub_%d.x/nodistro/nodejs/$basearch\n"+
			"priority=9\nenabled=1\ngpgcheck=1\ngpgkey=https://rpm.nodesource.com/gpgkey/ns-operations-public.key\n", linux.NodeLine),
		diagnostic: linux.DiagNode, keyError: linux.ErrNodeKey,
	},
	{
		name: "google-chrome-stable", id: "google-chrome", url: linux.ChromeKeyURL, fingerprint: linux.ChromeKeyFingerprint,
		key: linux.ChromeKeyFile, stamp: linux.ChromeStamp, repo: "/etc/yum.repos.d/google-chrome.repo",
		repoBody: "[google-chrome]\nname=google-chrome\nbaseurl=https://dl.google.com/linux/chrome/rpm/stable/$basearch\n" +
			"enabled=1\ngpgcheck=1\ngpgkey=https://dl.google.com/linux/linux_signing_key.pub\n",
		option: "--setopt=install_weak_deps=False", diagnostic: linux.DiagBrowser, keyError: linux.ErrBrowserKey,
	},
	{
		name: "rex", id: "rex", url: linux.RexKeyURL, fingerprint: linux.RexKeyFingerprint,
		key: linux.RexKeyFile, stamp: linux.RexStamp, repo: "/etc/yum.repos.d/rex.repo",
		repoBody: "[rex]\nname=Rex (stable)\nbaseurl=https://pkgs.superlogical.com/rex/rpm/stable/$basearch\n" +
			"enabled=1\ngpgcheck=1\nrepo_gpgcheck=1\ngpgkey=https://pkgs.superlogical.com/rex/keys/rex.asc\n",
		gpgkey: "file:///var/lib/accountsd/rex.asc", diagnostic: linux.DiagRex, keyError: linux.ErrRexKey,
	},
}

func (p packageSpec) keyPackage() string {
	return "gpg-pubkey-" + strings.ToLower(p.fingerprint[len(p.fingerprint)-8:])
}

func (p packageSpec) keyQuery() string     { return "rpm -q " + p.keyPackage() }
func (p packageSpec) packageQuery() string { return "rpm -q " + p.name }
func (p packageSpec) erase() string        { return "rpm -e --allmatches " + p.keyPackage() }
func (p packageSpec) listing() string {
	return "pub:fixture\nfpr:::::::::" + p.fingerprint + ":\nsub:fixture\nfpr:::::::::SUBKEY:\n"
}

func (p packageSpec) dnf(verb string) string {
	return strings.Join(p.dnfCommand(verb), " ")
}

func (p packageSpec) dnfCommand(verb string) []string {
	args := []string{"dnf", verb, "-y", "--setopt=" + p.id + ".gpgkey=" + p.gpgkey}
	if p.option != "" {
		args = append(args, p.option)
	}
	return append(args, p.name)
}

func (p packageSpec) diag(err error) string {
	text := strings.NewReplacer("\r", " ", "\n", " ").Replace(err.Error())
	return "accountsd: " + p.diagnostic + ": " + text + "\n"
}

type packageFixture struct {
	*hardeningFixture
	now      time.Time
	stderr   bytes.Buffer
	fetches  []string
	dnfCalls [][]string
	body     func(string) (io.ReadCloser, error)
	launch   func(linux.Command) error
}

func newPackageFixture(t *testing.T) *packageFixture {
	t.Helper()
	f := &packageFixture{hardeningFixture: newHardeningFixture(t),
		now: time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)}
	f.env.Now = func() time.Time { return f.now }
	f.env.Stderr = &f.stderr
	f.env.Fetch = func(ctx context.Context, url string) (io.ReadCloser, error) {
		f.fetches = append(f.fetches, url)
		checkPackageDeadline(ctx, t, linux.FetchTimeout)
		if f.body != nil {
			return f.body(url)
		}
		return io.NopCloser(strings.NewReader("fixture key")), nil
	}
	execute := f.env.Execute
	f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
		if c.Name == "dnf" {
			f.dnfCalls = append(f.dnfCalls, slices.Concat([]string{c.Name}, c.Args))
		}
		res, err := execute(ctx, c)
		if f.launch != nil {
			if launchErr := f.launch(c); launchErr != nil {
				return res, launchErr
			}
		}
		return res, err
	}
	f.put(linux.ClaudeStamp, stampText(f.now), 0o644)
	f.put(claudeRepoPath, wantClaudeRepo, 0o644)
	for _, p := range clientPackages {
		f.put(p.stamp, stampText(f.now), 0o644)
	}
	f.maskRexUnits()
	f.putCodex(f.now)
	f.host = linux.New(f.env)
	return f
}

func checkPackageDeadline(ctx context.Context, t *testing.T, bound time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	now := time.Now()
	if !ok || deadline.After(now.Add(bound)) {
		t.Fatalf("fetch deadline = %v (set %t), want at most %s from %v", deadline, ok, bound, now)
	}
}

func stampText(now time.Time) string { return now.UTC().Format(time.RFC3339) + "\n" }

func (f *packageFixture) gpg(p packageSpec) string {
	return "gpg --homedir " + f.path(linux.GnupgHome) + " --batch --show-keys --with-colons " + f.path(p.key)
}

func (f *packageFixture) importKey(p packageSpec) string {
	return "rpmkeys --import " + f.path(p.key)
}

func (f *packageFixture) installAnswers(call string) (linux.Result, bool) {
	for _, p := range clientPackages {
		if call == f.gpg(p) {
			return hostAnswer(p.listing()), true
		}
	}
	return linux.Result{}, false
}

func (f *packageFixture) resetCycle() {
	f.commands = nil
	f.fetches = nil
	f.dnfCalls = nil
	f.stderr.Reset()
}

func (f *packageFixture) cycle() {
	f.t.Helper()
	f.resetCycle()
	f.apply(protocol.DesiredState{DataVolume: "vol-12345678"})
}

func (f *packageFixture) expectFetches(urls ...string) {
	f.t.Helper()
	if !slices.Equal(f.fetches, urls) {
		f.t.Fatalf("fetches = %v, want %v", f.fetches, urls)
	}
}

func (f *packageFixture) expectDNF(commands ...[]string) {
	f.t.Helper()
	if !slices.EqualFunc(f.dnfCalls, commands, slices.Equal[[]string]) {
		f.t.Fatalf("DNF calls = %q, want %q", f.dnfCalls, commands)
	}
}

func (f *packageFixture) expectWork(p packageSpec, want ...string) {
	f.t.Helper()
	var got []string
	for _, call := range f.commands {
		switch call {
		case p.keyQuery(), p.packageQuery(), p.erase(), f.gpg(p), f.importKey(p), p.dnf("install"), p.dnf("upgrade"):
			got = append(got, call)
		}
	}
	if !slices.Equal(got, want) {
		f.t.Fatalf("%s command trace = %v, want %v\nall commands: %v", p.name, got, want, f.commands)
	}
}

func TestApplyMachinePackagePlan(t *testing.T) {
	// R-HT2H-ABQC R-XB10-R2Z7 R-G2OM-AEO1
	f := newPackageFixture(t)
	node, browser, rex := clientPackages[0], clientPackages[1], clientPackages[2]
	for _, p := range clientPackages {
		f.put(p.repo, "stale repository", 0o600)
	}
	f.put(browserDefaults, "stale defaults", 0o600)
	f.now = f.now.In(time.FixedZone("local", -5*60*60)).Add(750 * time.Millisecond)
	f.answer = func(call string) (linux.Result, bool) {
		switch call {
		case node.keyQuery(), node.packageQuery(), browser.packageQuery(), rex.packageQuery():
			return linux.Result{ExitCode: 1}, true
		case node.dnf("install"):
			f.expectFile(node.repo, node.repoBody, 0o644)
			f.expectFile(browserDefaults, "stale defaults", 0o600)
		case browser.keyQuery():
			f.expectFile(browserDefaults, browserDefaultsBody, 0o644)
		case browser.dnf("install"):
			f.expectFile(browser.repo, browser.repoBody, 0o644)
			f.expectFile(rex.repo, "stale repository", 0o600)
		case rex.dnf("install"):
			f.expectFile(rex.repo, rex.repoBody, 0o644)
		}
		return f.installAnswers(call)
	}
	f.cycle()
	f.expectFetches(node.url, browser.url, rex.url)
	f.expectWork(node, node.keyQuery(), node.packageQuery(), f.gpg(node), f.importKey(node), node.dnf("install"))
	for _, p := range clientPackages[1:] {
		f.expectWork(p, p.keyQuery(), p.packageQuery(), f.gpg(p), p.erase(), f.importKey(p), p.dnf("install"))
	}
	f.expectDNF(node.dnfCommand("install"), browser.dnfCommand("install"), rex.dnfCommand("install"))
	expectPackageOrder(t, f.commands, claudePackageProbe, node.keyQuery(), node.dnf("install"),
		browser.keyQuery(), browser.dnf("install"), rex.keyQuery(), rex.dnf("install"))
	if f.stderr.Len() != 0 {
		t.Fatalf("install diagnostics = %q", f.stderr.String())
	}
	for _, p := range clientPackages {
		f.expectFile(p.stamp, stampText(f.now), 0o644)
		f.expectAbsent(p.key)
	}
	expectChromiumLink(t, f)

	f.answer = nil
	for _, p := range clientPackages {
		f.put(p.repo, "stale again", 0o600)
		f.setMode(p.stamp, 0o666)
		f.put(p.key, "stale key", 0o600)
	}
	f.setMode(linux.GnupgHome, 0o722)
	f.cycle()
	f.expectFetches()
	from := slices.Index(f.commands, claudePackageProbe)
	if from < 0 {
		t.Fatal("Claude package query did not run")
	}
	var queries []string
	ownership := map[string]int{}
	for _, call := range f.trimQuietCodex(f.commands[from+1:]) {
		if strings.HasPrefix(call, "chown ") {
			ownership[call]++
		} else {
			queries = append(queries, call)
		}
	}
	wantQueries := []string{node.keyQuery(), node.packageQuery(), browser.keyQuery(), browser.packageQuery(), rex.keyQuery(), rex.packageQuery()}
	if !slices.Equal(queries, wantQueries) {
		t.Errorf("fresh package trace = %v, want %v", queries, wantQueries)
	}
	for _, path := range []string{node.repo, node.stamp, linux.GnupgHome, browserDefaults, browser.repo, browser.stamp, linux.ChromiumPath, rex.repo, rex.stamp} {
		call := f.ownershipCall(path)
		if call != "" {
			maxCalls := 1
			if path == linux.GnupgHome {
				maxCalls = 3 // Every part can see the same owner because Execute is a recorder.
			}
			if count := ownership[call]; count < 1 || count > maxCalls {
				t.Errorf("fresh-state ownership command %q occurred %d times, want 1 to %d", call, count, maxCalls)
			}
		}
		delete(ownership, call)
	}
	if len(ownership) != 0 {
		t.Errorf("unexpected fresh-state ownership commands %v", ownership)
	}
	for _, p := range clientPackages {
		f.expectFile(p.repo, p.repoBody, 0o644)
		f.expectFile(p.stamp, stampText(f.now), 0o644)
		f.expectAbsent(p.key)
	}
	f.expectMode(linux.GnupgHome, 0o700)
}

func expectPackageOrder(t *testing.T, commands []string, ordered ...string) {
	t.Helper()
	for _, call := range ordered {
		index := slices.Index(commands, call)
		if index < 0 {
			t.Fatalf("%q missing or out of order in %v", call, commands)
		}
		commands = commands[index+1:]
	}
}

func (f *packageFixture) ownershipCall(path string) string {
	f.t.Helper()
	info, err := os.Lstat(f.path(path))
	if err != nil {
		f.t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		f.t.Fatalf("cannot determine ownership of %s", path)
	}
	if stat.Uid == 0 && stat.Gid == 0 {
		return ""
	}
	return "chown --no-dereference root:root " + f.path(path)
}

func TestPackageStampEligibility(t *testing.T) {
	// R-FXT0-RBP9
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			for _, tc := range []struct {
				name    string
				prepare func(f *packageFixture)
				missing bool
				verb    string
			}{
				{"absent", func(f *packageFixture) {
					if err := os.Remove(f.path(p.stamp)); err != nil {
						t.Fatal(err)
					}
				}, false, "upgrade"},
				{"unreadable final entry", func(f *packageFixture) {
					if err := os.Remove(f.path(p.stamp)); err != nil {
						t.Fatal(err)
					}
					if err := os.Mkdir(f.path(p.stamp), 0o700); err != nil {
						t.Fatal(err)
					}
				}, false, "upgrade"},
				{"malformed", func(f *packageFixture) { f.put(p.stamp, "invalid\n", 0o644) }, false, "upgrade"},
				{"no newline", func(f *packageFixture) { f.put(p.stamp, f.now.Format(time.RFC3339), 0o644) }, false, "upgrade"},
				{"multiple times", func(f *packageFixture) {
					f.put(p.stamp, stampText(f.now)+stampText(f.now), 0o644)
				}, false, "upgrade"},
				{"fractional seconds", func(f *packageFixture) {
					f.put(p.stamp, "2026-11-24T12:00:00.0Z\n", 0o644)
				}, false, "upgrade"},
				{"future", func(f *packageFixture) { f.put(p.stamp, stampText(f.now.Add(time.Second)), 0o644) }, false, "upgrade"},
				{"fresh", func(f *packageFixture) {
					f.put(p.stamp, stampText(f.now.Add(-linux.PackageUpgradeInterval+time.Second)), 0o644)
				}, false, ""},
				{"valid offset", func(f *packageFixture) {
					at := f.now.In(time.FixedZone("offset", -5*60*60))
					f.put(p.stamp, at.Format(time.RFC3339)+"\n", 0o644)
				}, false, ""},
				{"exact expiry", func(f *packageFixture) {
					f.put(p.stamp, stampText(f.now.Add(-linux.PackageUpgradeInterval)), 0o644)
				}, false, "upgrade"},
				{"oversize", func(f *packageFixture) {
					stamp := stampText(f.now)
					f.put(p.stamp, stamp+strings.Repeat("x", linux.MaxCapture-len(stamp)+1), 0o644)
				}, false, "upgrade"},
				{"missing package with fresh stamp", nil, true, "install"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f := newPackageFixture(t)
					if tc.prepare != nil {
						tc.prepare(f)
					}
					f.answer = func(call string) (linux.Result, bool) {
						if tc.missing && call == p.packageQuery() {
							return linux.Result{ExitCode: 1}, true
						}
						return f.installAnswers(call)
					}
					want := []string{p.keyQuery(), p.packageQuery()}
					f.cycle()
					if tc.verb != "" {
						want = append(want, f.gpg(p), p.erase(), f.importKey(p), p.dnf(tc.verb))
						f.expectFetches(p.url)
						f.expectDNF(p.dnfCommand(tc.verb))
					} else {
						f.expectFetches()
						f.expectDNF()
					}
					f.expectWork(p, want...)
				})
			}
		})
	}
}

func TestApplyPackageValidationRunsFirst(t *testing.T) {
	// R-VQXN-5MV9
	f := newPackageFixture(t)
	f.put("/etc/group", "shell:x:990:alice\n", 0o644)
	f.put("/etc/passwd", "alice:x:24001:24001::/home/alice:/bin/bash\n", 0o644)
	f.put("/etc/shadow", "alice:!:1::::::\n", 0o600)
	before := snapshotApplyHost(t, f.root)
	err := f.host.Apply(t.Context(), protocol.DesiredState{DataVolume: "not-a-volume"})
	if !errors.Is(err, machine.ErrInvalidState) || len(f.commands) != 0 {
		t.Fatalf("invalid state returned %v and ran %v", err, f.commands)
	}
	assertHostChanges(t, before, snapshotApplyHost(t, f.root), nil)
	f.expectFetches()
}
