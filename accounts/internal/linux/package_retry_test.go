package linux_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestPackageRetryClocksAreIndependent(t *testing.T) {
	// R-X9T4-DB8I R-X8L7-ZJHT
	f := newPackageFixture(t)
	node, browser, rex := clientPackages[0], clientPackages[1], clientPackages[2]
	start := f.now
	f.answer = func(call string) (linux.Result, bool) {
		return linux.Result{ExitCode: 7}, call == node.keyQuery()
	}
	f.cycle()
	f.expectWork(node, node.keyQuery())
	f.expectWork(browser, browser.keyQuery(), browser.packageQuery())

	f.now = start.Add(linux.PackageRetry / 2)
	f.answer = func(call string) (linux.Result, bool) {
		return linux.Result{ExitCode: 7}, call == browser.keyQuery()
	}
	f.cycle()
	f.expectWork(node)
	f.expectWork(browser, browser.keyQuery())

	f.answer = nil
	f.now = start.Add(linux.PackageRetry - time.Second)
	f.put(browserDefaults, "changed while waiting", 0o600)
	f.put(node.repo, "wait leaves repo alone", 0o644)
	f.put(linux.GnupgHome+"/keep", "preserved", 0o600)
	f.setMode(linux.GnupgHome, 0o700)
	if err := os.Remove(f.path(linux.ChromiumPath)); err != nil {
		t.Fatal(err)
	}
	f.put(linux.ChromiumPath, "local wrapper", 0o755)
	for _, p := range []packageSpec{node, browser} {
		f.put(p.stamp, "wait leaves stamp alone", 0o644)
	}
	before := snapshotApplyHost(t, f.root)
	f.cycle()
	f.expectFetches()
	assertHostChanges(t, before, snapshotApplyHost(t, f.root), []string{browserDefaults})
	f.expectFile(linux.ChromiumPath, "local wrapper", 0o755)
	assertChromiumCommands(t, f, "")
	f.expectFile(browserDefaults, browserDefaultsBody, 0o644)
	f.expectWork(node)
	f.expectWork(browser)
	if f.stderr.Len() != 0 {
		t.Fatalf("paced package cycle wrote a diagnostic: %q", f.stderr.String())
	}
	from := slices.Index(f.commands, claudePackageProbe)
	if from < 0 {
		t.Fatal("missing Claude package query")
	}
	// The Rex part is not paced; its quiet cycle runs its two queries.
	requiredOwnership := []string{rex.keyQuery(), rex.packageQuery()}
	for _, path := range []string{node.repo, node.stamp, browser.repo, browser.stamp, browserDefaults, linux.GnupgHome, rex.repo, rex.stamp} {
		if call := f.ownershipCall(path); call != "" {
			requiredOwnership = append(requiredOwnership, call)
		}
	}
	got := slices.Clone(f.trimQuietCodex(f.commands[from+1:]))
	for _, want := range requiredOwnership {
		i := slices.Index(got, want)
		if i < 0 {
			t.Fatalf("paced cycle did not run %q, got %v", want, got)
		}
		got = slices.Delete(got, i, i+1)
	}
	// Every part can see the same owner of the shared directory because Execute is a recorder.
	if shared := f.ownershipCall(linux.GnupgHome); shared != "" {
		got = slices.DeleteFunc(got, func(call string) bool { return call == shared })
	}
	if len(got) != 0 {
		t.Fatalf("unexpected paced cycle commands %v", got)
	}

	for _, p := range clientPackages {
		f.put(p.stamp, stampText(start), 0o644)
	}
	f.now = start.Add(linux.PackageRetry)
	f.cycle()
	f.expectFetches()
	f.expectWork(node, node.keyQuery(), node.packageQuery())
	f.expectWork(browser)

	f.now = start.Add(linux.PackageRetry + linux.PackageRetry/2)
	f.cycle()
	f.expectFetches()
	f.expectWork(node, node.keyQuery(), node.packageQuery())
	f.expectWork(browser, browser.keyQuery(), browser.packageQuery())
}

func TestPackageRetryDoesNotSuppressBackwardTime(t *testing.T) {
	// R-X9T4-DB8I
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			f := newPackageFixture(t)
			f.answer = func(call string) (linux.Result, bool) {
				return linux.Result{ExitCode: 7}, call == p.keyQuery()
			}
			f.cycle()
			f.now = f.now.Add(-time.Second)
			f.answer = nil
			for _, stamp := range []string{linux.NodeStamp, linux.ChromeStamp, linux.RexStamp, linux.ClaudeStamp} {
				f.put(stamp, stampText(f.now), 0o644)
			}
			f.cycle()
			f.expectFetches()
			f.expectWork(p, p.keyQuery(), p.packageQuery())
		})
	}
}

func TestPackageUpgradeWritesPersistentStampOnEveryAttempt(t *testing.T) {
	// R-G2OM-AEO1
	launchFailure := errors.New("cannot launch upgrade")
	for _, p := range clientPackages {
		t.Run(p.name, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				exit int
				err  error
			}{
				{"success", 0, nil},
				{"nonzero status", 1, nil},
				{"launch error", 0, launchFailure},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f := newPackageFixture(t)
					f.now = f.now.In(time.FixedZone("local", +5*60*60))
					f.put(p.stamp, stampText(f.now.Add(-linux.PackageUpgradeInterval)), 0o600)
					f.answer = func(call string) (linux.Result, bool) {
						if call == p.dnf("upgrade") {
							f.now = f.now.Add(time.Second + 900*time.Millisecond)
							return linux.Result{ExitCode: tc.exit}, true
						}
						return f.installAnswers(call)
					}
					f.launch = func(c linux.Command) error {
						if c.Name == "dnf" && c.Args[0] == "upgrade" && c.Args[len(c.Args)-1] == p.name {
							return tc.err
						}
						return nil
					}
					f.cycle()
					f.expectFetches(p.url)
					f.expectWork(p, p.keyQuery(), p.packageQuery(), f.gpg(p), p.erase(), f.importKey(p), p.dnf("upgrade"))
					f.expectFile(p.stamp, stampText(f.now), 0o644)
					next := f.now.Truncate(time.Second).Add(linux.PackageUpgradeInterval)
					f.launch = nil
					f.answer = f.installAnswers
					f.host = linux.New(f.env)
					for _, point := range []struct {
						now time.Time
						due bool
					}{{next.Add(-time.Nanosecond), false}, {next, true}} {
						f.now = point.now
						f.put(linux.ClaudeStamp, stampText(f.now), 0o644)
						for _, other := range clientPackages {
							if other.name != p.name {
								f.put(other.stamp, stampText(f.now), 0o644)
							}
						}
						f.cycle()
						if point.due {
							f.expectFetches(p.url)
							f.expectWork(p, p.keyQuery(), p.packageQuery(), f.gpg(p), p.erase(), f.importKey(p), p.dnf("upgrade"))
						} else {
							f.expectFetches()
							f.expectWork(p, p.keyQuery(), p.packageQuery())
						}
					}
				})
			}
		})
	}
}

func TestPackageFailuresPreserveDoneWorkAndRunLaterParts(t *testing.T) {
	// R-XDGT-IMGL R-VPPQ-RV4K
	f := newPackageFixture(t)
	gid := fixtureFolderID(t)
	node, browser, rex := clientPackages[0], clientPackages[1], clientPackages[2]
	const acct = "citron"
	const name = "alice"
	f.put("/etc/group", fmt.Sprintf("shell:x:990:alice\ncitron:x:%d:alice\nalice:x:24001:\n", gid), 0o644)
	f.put("/etc/passwd", fmt.Sprintf("citron:x:%d:%d::/srv/citron:/usr/sbin/nologin\nalice:x:24001:24001::/home/alice:/bin/bash\n", gid, gid), 0o644)
	f.put("/srv/citron/.git/config", "git fixture", 0o644)
	f.put("/home/alice/keep", "existing user home", 0o600)
	key := fixtureKey("reader")
	f.put(node.key, "stale download", 0o600)
	f.put(node.stamp, "prior install stamp\n", 0o644)
	f.answer = func(call string) (linux.Result, bool) {
		switch call {
		case claudeKeyProbe:
			return linux.Result{ExitCode: 7}, true
		case node.packageQuery(), node.dnf("install"), browser.packageQuery(), browser.dnf("install"):
			return linux.Result{ExitCode: 1}, true
		}
		return f.installAnswers(call)
	}
	f.apply(protocol.DesiredState{
		DataVolume: "vol-12345678",
		Accounts:   []protocol.Account{{Slug: acct, GID: gid, State: protocol.AccountActive}},
		Users:      []protocol.User{{Name: name, Account: acct, UID: 24001, State: protocol.UserActive, Keys: []string{key}}},
	})
	f.expectFile(linux.KeysDir+"/"+name, key+"\n", 0o644)
	f.expectFile("/home/alice/keep", "existing user home", 0o600)
	f.expectFile(node.repo, node.repoBody, 0o644)
	f.expectFile(node.stamp, "prior install stamp\n", 0o644)
	f.expectAbsent(node.key)
	expectPackageOrder(t, f.commands, claudeKeyProbe, node.keyQuery(), node.dnf("install"),
		browser.keyQuery(), browser.dnf("install"), rex.keyQuery(), rex.packageQuery())
	f.expectFetches(node.url, browser.url)
	claudeFailure := &linux.CommandError{Label: "rpm", Result: linux.Result{ExitCode: 7}}
	installFailure := &linux.CommandError{Label: "dnf install", Result: linux.Result{ExitCode: 1}}
	want := fmt.Sprintf("accountsd: %s: %s\n", linux.DiagClaudeCode, claudeFailure) + node.diag(installFailure) + browser.diag(installFailure)
	if f.stderr.String() != want {
		t.Fatalf("diagnostics = %q, want %q", f.stderr.String(), want)
	}
}

func TestBrowserDefaultsAndChromiumLink(t *testing.T) {
	// R-X8L7-ZJHT R-XC8X-4UPW
	browser, rex := clientPackages[1], clientPackages[2]
	for _, kind := range []string{"absent", "regular file", "stale link", "directory"} {
		t.Run(kind, func(t *testing.T) {
			f := newPackageFixture(t)
			f.put(browserDefaults, "keep this until browser", 0o600)
			link := f.path(linux.ChromiumPath)
			if err := os.MkdirAll(filepath.Dir(link), 0o750); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "regular file":
				f.put(linux.ChromiumPath, "old wrapper", 0o644)
			case "stale link":
				if err := os.Symlink("/old-chrome", link); err != nil {
					t.Fatal(err)
				}
			case "directory":
				f.put(linux.ChromiumPath+"/keep", "directory contents", 0o600)
			}
			f.answer = func(call string) (linux.Result, bool) {
				switch call {
				case clientPackages[0].keyQuery():
					f.expectFile(browserDefaults, "keep this until browser", 0o600)
				case browser.keyQuery():
					f.expectFile(browserDefaults, browserDefaultsBody, 0o644)
				case rex.keyQuery():
					// The Rex part, after the browser's, must not write the file.
					f.put(browserDefaults, "left by hand", 0o600)
				}
				return linux.Result{}, false
			}
			f.cycle()
			f.expectFile(browserDefaults, "left by hand", 0o600)
			if kind == "directory" {
				f.expectFile(linux.ChromiumPath+"/keep", "directory contents", 0o600)
				if got := f.stderr.String(); !strings.HasPrefix(got, "accountsd: "+browser.diagnostic+": ") ||
					!strings.Contains(got, linux.ChromiumPath) || strings.Count(got, "\n") != 1 {
					t.Fatalf("directory diagnostic = %q", got)
				}
				assertChromiumCommands(t, f, "")
				return
			}
			initial := expectChromiumLink(t, f)
			assertChromiumCommands(t, f, f.ownershipCall(linux.ChromiumPath))
			f.answer = nil
			f.cycle()
			if current := expectChromiumLink(t, f); !os.SameFile(initial, current) {
				t.Fatal("a second Apply replaced the Chromium link")
			}
			assertChromiumCommands(t, f, f.ownershipCall(linux.ChromiumPath))
		})
	}
}

func expectChromiumLink(t *testing.T, f *packageFixture) os.FileInfo {
	t.Helper()
	if target, err := os.Readlink(f.path(linux.ChromiumPath)); err != nil || target != linux.ChromeBinary {
		t.Fatalf("Chromium link target = %q, %v", target, err)
	}
	info, err := os.Lstat(f.path(linux.ChromiumPath))
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func assertChromiumCommands(t *testing.T, f *packageFixture, expected string) {
	t.Helper()
	var want, got []string
	if expected != "" {
		want = []string{expected}
	}
	for _, call := range f.commands {
		if strings.HasSuffix(call, " "+f.path(linux.ChromiumPath)) {
			got = append(got, call)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("Chromium commands = %v, want %v", got, want)
	}
}

func TestFailedBrowserInstallLeavesChromiumAlone(t *testing.T) {
	// R-XC8X-4UPW R-XDGT-IMGL
	browser := clientPackages[1]
	f := newPackageFixture(t)
	f.put(linux.ChromiumPath, "existing launcher", 0o755)
	f.answer = func(call string) (linux.Result, bool) {
		switch call {
		case browser.packageQuery(), browser.dnf("install"):
			return linux.Result{ExitCode: 1}, true
		}
		return f.installAnswers(call)
	}
	f.cycle()
	f.expectWork(browser, browser.keyQuery(), browser.packageQuery(), f.gpg(browser), browser.erase(), f.importKey(browser), browser.dnf("install"))
	f.expectFile(linux.ChromiumPath, "existing launcher", 0o755)
	assertChromiumCommands(t, f, "")
}
