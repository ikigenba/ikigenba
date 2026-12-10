package linux_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

// codexCalls are the timeline's fetches and commands that name a Codex path under the root.
func (f *codexFixture) codexCalls() []string {
	var calls []string
	for _, call := range f.timeline {
		if strings.Contains(strings.ReplaceAll(call, f.root, ""), "codex") {
			calls = append(calls, call)
		}
	}
	return calls
}

func (f *codexFixture) chown(path string) string {
	return "chown --no-dereference root:root " + f.path(path)
}

// codexOwnership is the sorted chown of the links, the digest and stamp when present, and every entry of the tree.
func (f *codexFixture) codexOwnership(links bool) []string {
	f.t.Helper()
	var calls []string
	if links {
		for _, program := range linux.CodexPrograms() {
			calls = append(calls, f.chown(filepath.Join(linux.CodexLinkDir, program)))
		}
	}
	for _, path := range []string{linux.CodexDigest, linux.CodexStamp} {
		if _, err := os.Lstat(f.path(path)); err == nil {
			calls = append(calls, f.chown(path))
		}
	}
	if err := filepath.WalkDir(f.path(linux.CodexDir), func(full string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		calls = append(calls, "chown --no-dereference root:root "+full)
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
	slices.Sort(calls)
	return calls
}

// expectOnlyOwnership checks that the cycle's Codex calls are exactly want, in any order.
func (f *codexFixture) expectOnlyOwnership(want []string) {
	f.t.Helper()
	got := slices.Clone(f.codexCalls())
	slices.Sort(got)
	if !slices.Equal(got, want) {
		f.t.Fatalf("Codex calls = %v, want %v", got, want)
	}
}

func (f *codexFixture) expectLinks() []os.FileInfo {
	f.t.Helper()
	var infos []os.FileInfo
	for _, program := range linux.CodexPrograms() {
		link := filepath.Join(linux.CodexLinkDir, program)
		target, err := os.Readlink(f.path(link))
		if err != nil || target != filepath.Join(linux.CodexDir, "bin", program) {
			f.t.Fatalf("%s = %q, %v", link, target, err)
		}
		info, err := os.Lstat(f.path(link))
		if err != nil {
			f.t.Fatal(err)
		}
		infos = append(infos, info)
	}
	return infos
}

func (f *codexFixture) expectDiagnostic(want ...string) {
	f.t.Helper()
	got := f.stderr.String()
	if strings.Count(got, "\n") != 1 || !strings.HasPrefix(got, "accountsd: "+linux.DiagCodex+": ") {
		f.t.Fatalf("diagnostics = %q, want one Codex line", got)
	}
	for _, text := range want {
		if !strings.Contains(got, text) {
			f.t.Fatalf("diagnostic %q lacks %q", got, text)
		}
	}
}

// putInstalled installs entries through InstallCodex and stamps the check at checked.
func (f *codexFixture) putInstalled(entries []codexEntry, checked time.Time) string {
	f.t.Helper()
	digest := f.serve(codexArchive(f.t, entries...))
	if err := f.install(codexTestLimits); err != nil {
		f.t.Fatal(err)
	}
	f.put(linux.CodexStamp, stampText(checked), 0o644)
	return digest
}

func TestApplyCodexInstallsLast(t *testing.T) {
	// R-OGWR-GCS8 R-XH4I-NXOO R-OKKG-LO0B R-XICF-1PFD R-OO85-QZ8E R-VQXN-5MV9 R-VS5J-JELY
	f := newCodexFixture(t, "aarch64\n")
	digest := f.serve(codexArchive(t, codexEntries()...))
	f.now = f.now.Add(1500 * time.Millisecond).In(time.FixedZone("fixture", 5*60*60))
	f.applyCycle()
	f.expectFetches(codexSumsURL, codexAarch64URL)
	if f.stderr.Len() != 0 {
		t.Fatalf("diagnostics = %q", f.stderr.String())
	}
	calls := f.codexCalls()
	first := slices.Index(f.timeline, calls[0])
	for i, call := range f.timeline {
		if strings.Contains(strings.ReplaceAll(call, f.root, ""), "rex") && i > first {
			t.Fatalf("the Rex part's %q ran after the Codex part began", call)
		}
	}
	if calls[0] != "fetch "+codexSumsURL || calls[1] != "fetch "+codexAarch64URL {
		t.Fatalf("Codex calls begin %v", calls)
	}
	if calls[len(calls)-1] != f.timeline[len(f.timeline)-1] {
		t.Fatalf("the Codex part was not last: %v", f.timeline)
	}
	got := slices.Clone(calls[2:])
	slices.Sort(got)
	if want := f.codexOwnership(true); !slices.Equal(got, want) {
		t.Fatalf("Codex commands = %v, want %v", got, want)
	}
	expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
	f.expectFile(linux.CodexDigest, digest+"\n", 0o644)
	f.expectFile(linux.CodexStamp, f.now.UTC().Truncate(time.Second).Format("2006-01-02T15:04:05Z")+"\n", 0o644)
	f.expectNoLeftovers()
	links := f.expectLinks()

	f.applyCycle()
	f.expectFetches()
	f.expectOnlyOwnership(f.codexOwnership(true))
	for i, info := range f.expectLinks() {
		if !os.SameFile(links[i], info) {
			t.Fatalf("a second Apply replaced %s", info.Name())
		}
	}
}

func TestApplyCodexAdoptsHandInstalledTree(t *testing.T) {
	// R-XJKB-FH62
	f := newCodexFixture(t, "aarch64\n")
	f.putTree()
	var links []os.FileInfo
	for _, program := range linux.CodexPrograms() {
		f.link(filepath.Join(linux.CodexLinkDir, program), filepath.Join(linux.CodexDir, "bin", program))
	}
	links = f.expectLinks()
	digest := f.serve(codexArchive(t, codexEntries()...))
	f.applyCycle()
	f.expectFetches(codexSumsURL, codexAarch64URL)
	expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
	f.expectNoLeftovers()
	f.expectFile(linux.CodexDigest, digest+"\n", 0o644)
	f.expectFile(linux.CodexStamp, stampText(f.now), 0o644)
	for i, info := range f.expectLinks() {
		if !os.SameFile(links[i], info) {
			t.Fatalf("adopting the tree replaced %s", info.Name())
		}
	}
	f.applyCycle()
	f.expectFetches()
}

func TestApplyCodexWhenDue(t *testing.T) {
	// R-OI4N-U4IX R-OKKG-LO0B R-XH4I-NXOO
	day := linux.PackageUpgradeInterval
	for name, tc := range map[string]struct {
		stamp *string
		due   bool
	}{
		"an hour old":            {stamp: ptr(stampText(time.Date(2026, 11, 24, 11, 0, 0, 0, time.UTC)))},
		"just under a day old":   {stamp: ptr(stampText(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).Add(-day + time.Second)))},
		"in another zone":        {stamp: ptr("2026-11-24T07:00:00-05:00\n")},
		"a day old":              {stamp: ptr(stampText(time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).Add(-day))), due: true},
		"a day ahead":            {stamp: ptr(stampText(time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC))), due: true},
		"a second ahead":         {stamp: ptr(stampText(time.Date(2026, 11, 24, 12, 0, 1, 0, time.UTC))), due: true},
		"absent":                 {due: true},
		"malformed":              {stamp: ptr("yesterday\n"), due: true},
		"without LF":             {stamp: ptr("2026-11-24T11:00:00Z"), due: true},
		"two times":              {stamp: ptr("2026-11-24T11:00:00Z\n2026-11-24T11:00:00Z\n"), due: true},
		"longer than MaxCapture": {stamp: ptr("2026-11-24T11:00:00Z\n" + strings.Repeat("#", linux.MaxCapture)), due: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t, "aarch64\n")
			f.putInstalled(codexEntries(), f.now)
			if err := os.Remove(f.path(linux.CodexStamp)); err != nil {
				t.Fatal(err)
			}
			if tc.stamp != nil {
				f.put(linux.CodexStamp, *tc.stamp, 0o644)
			}
			f.applyCycle()
			if !tc.due {
				f.expectFetches()
				f.expectOnlyOwnership(f.codexOwnership(true))
				f.expectFile(linux.CodexStamp, *tc.stamp, 0o644)
				return
			}
			f.expectFetches(codexSumsURL)
			f.expectFile(linux.CodexStamp, stampText(f.now), 0o644)
		})
	}
}

func TestApplyCodexChecksDaily(t *testing.T) {
	// R-OKKG-LO0B R-OI4N-U4IX
	f := newCodexFixture(t, "aarch64\n")
	f.putInstalled(codexEntries(), f.now)
	if err := os.Remove(f.path(linux.CodexStamp)); err != nil {
		t.Fatal(err)
	}
	check := f.now
	f.applyCycle()
	f.expectFetches(codexSumsURL)
	for _, tc := range []struct {
		at    time.Time
		fetch bool
	}{
		{at: check.Add(linux.PackageUpgradeInterval - time.Second)},
		{at: check.Add(linux.PackageUpgradeInterval), fetch: true},
	} {
		f.now = tc.at
		f.host = linux.New(f.env)
		f.applyCycle()
		var codexFetches []string
		for _, url := range f.fetches {
			if strings.HasPrefix(url, linux.CodexReleaseURL) {
				codexFetches = append(codexFetches, url)
			}
		}
		if want := []string{codexSumsURL}; tc.fetch && !slices.Equal(codexFetches, want) || !tc.fetch && len(codexFetches) != 0 {
			t.Fatalf("Codex fetches at %v = %v", tc.at, codexFetches)
		}
	}
}

func TestApplyCodexInstalledMeans(t *testing.T) {
	// R-O9LD-5QC2 R-OI4N-U4IX R-OO85-QZ8E
	for name, change := range map[string]func(*codexFixture, string){
		"installed":            func(*codexFixture, string) {},
		"codex is a link":      func(f *codexFixture, _ string) { f.link(linux.CodexDir+"/bin/codex", "codex-exec-server") },
		"codex is a directory": func(f *codexFixture, _ string) { f.replaceWithDir(linux.CodexDir + "/bin/codex") },
		"codex is absent":      func(f *codexFixture, _ string) { f.removePath(linux.CodexDir + "/bin/codex") },
		"digest absent":        func(f *codexFixture, _ string) { f.removePath(linux.CodexDigest) },
		"digest uppercase":     func(f *codexFixture, d string) { f.put(linux.CodexDigest, strings.ToUpper(d)+"\n", 0o644) },
		"digest without LF":    func(f *codexFixture, d string) { f.put(linux.CodexDigest, d, 0o644) },
		"digest with two LF":   func(f *codexFixture, d string) { f.put(linux.CodexDigest, d+"\n\n", 0o644) },
		"digest of 63 digits":  func(f *codexFixture, d string) { f.put(linux.CodexDigest, d[:len(d)-1]+"\n", 0o644) },
		"digest without prefix": func(f *codexFixture, d string) {
			f.put(linux.CodexDigest, strings.TrimPrefix(d, "sha256:")+"\n", 0o644)
		},
		"digest too long": func(f *codexFixture, d string) {
			f.put(linux.CodexDigest, d+"\n"+strings.Repeat("#", linux.MaxCapture), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t, "riscv64\n")
			f.put(linux.CodexArchFile, "aarch64\n", 0o644)
			digest := f.putInstalled(codexEntries(), f.now)
			f.put(linux.CodexArchFile, "riscv64\n", 0o644)
			change(f, digest)
			f.applyCycle()
			if name == "installed" {
				// No work is due: nothing fetched and the tree's ownership kept.
				if f.stderr.Len() != 0 {
					t.Fatalf("diagnostics = %q", f.stderr.String())
				}
				f.expectOnlyOwnership(f.codexOwnership(true))
				return
			}
			// Not installed, so work is due though the stamp is fresh; the tree's entries get no chown.
			f.expectDiagnostic(linux.ErrCodexArch.Error())
			var want []string
			for _, path := range []string{linux.CodexDigest, linux.CodexStamp} {
				if _, err := os.Lstat(f.path(path)); err == nil {
					want = append(want, f.chown(path))
				}
			}
			slices.Sort(want)
			f.expectOnlyOwnership(want)
		})
	}
}

func (f *codexFixture) removePath(path string) {
	f.t.Helper()
	if err := os.RemoveAll(f.path(path)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *codexFixture) replaceWithDir(path string) {
	f.t.Helper()
	f.removePath(path)
	f.put(path+"/inside", "a directory", 0o644)
}

func TestApplyCodexFailures(t *testing.T) {
	// R-OPG2-4QZ3 R-VQXN-5MV9
	t.Run("after a failed Rex install", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		gid := fixtureFolderID(t)
		rex := clientPackages[2]
		f.put("/etc/group", fmt.Sprintf("shell:x:990:alice\ncitron:x:%d:alice\nalice:x:24001:\n", gid), 0o644)
		f.put("/etc/passwd", fmt.Sprintf("citron:x:%d:%d::/srv/citron:/usr/sbin/nologin\nalice:x:24001:24001::/home/alice:/bin/bash\n", gid, gid), 0o644)
		f.put("/srv/citron/.git/config", "git fixture", 0o644)
		f.put("/home/alice/keep", "existing user home", 0o600)
		key := fixtureKey("reader")
		f.answer = func(call string) (linux.Result, bool) {
			switch call {
			case rex.packageQuery(), rex.dnf("install"):
				return linux.Result{ExitCode: 1}, true
			}
			return f.installAnswers(call)
		}
		f.reset()
		err := f.host.Apply(t.Context(), protocol.DesiredState{
			DataVolume: "vol-12345678",
			Accounts:   []protocol.Account{{Slug: "citron", GID: gid, State: protocol.AccountActive}},
			Users:      []protocol.User{{Name: "alice", Account: "citron", UID: 24001, State: protocol.UserActive, Keys: []string{key}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.expectFile(linux.KeysDir+"/alice", key+"\n", 0o644)
		f.expectFile("/home/alice/keep", "existing user home", 0o600)
		expectPackageOrder(t, f.timeline, rex.dnf("install"), "fetch "+codexSumsURL)
		installFailure := &linux.CommandError{Label: "dnf install", Result: linux.Result{ExitCode: 1}}
		lines := strings.SplitAfter(f.stderr.String(), "\n")
		if len(lines) != 3 || lines[0] != rex.diag(installFailure) ||
			!strings.HasPrefix(lines[1], "accountsd: "+linux.DiagCodex+": ") || lines[2] != "" {
			t.Fatalf("diagnostics = %q", f.stderr.String())
		}
		f.expectAbsent(linux.CodexStamp)
	})
	t.Run("after Claude Code and Node fail", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		node := clientPackages[0]
		f.answer = func(call string) (linux.Result, bool) {
			return linux.Result{ExitCode: 7}, call == claudeKeyProbe || call == node.keyQuery()
		}
		f.serve(codexArchive(t, codexEntries()...))
		f.applyCycle()
		f.expectFetches(codexSumsURL, codexAarch64URL)
		expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
	})
	t.Run("after the zram part fails", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.answer = func(call string) (linux.Result, bool) {
			return linux.Result{ExitCode: 1}, call == zramRestart
		}
		f.serve(codexArchive(t, codexEntries()...))
		f.applyCycle()
		if !strings.HasPrefix(f.stderr.String(), "accountsd: "+linux.DiagZram+": ") {
			t.Fatalf("diagnostics = %q, want a zram line", f.stderr.String())
		}
		f.expectFetches(codexSumsURL, codexAarch64URL)
		expectTree(t, codexTree(t, f.path(linux.CodexDir)), wantCodexTree(codexEntries()))
	})
	t.Run("a command that fails", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putInstalled(codexEntries(), f.now)
		first := filepath.Join(linux.CodexLinkDir, linux.CodexPrograms()[0])
		f.answer = func(call string) (linux.Result, bool) {
			return linux.Result{ExitCode: 1}, call == f.chown(first)
		}
		f.applyCycle()
		f.expectDiagnostic("exit status 1")
		for _, program := range linux.CodexPrograms()[1:] {
			f.expectAbsent(filepath.Join(linux.CodexLinkDir, program))
		}
	})
	t.Run("no package for the architecture", func(t *testing.T) {
		f := newCodexFixture(t, "riscv64\n")
		f.applyCycle()
		f.expectDiagnostic(linux.ErrCodexArch.Error())
		f.expectFetches()
	})
	t.Run("line breaks in the failure", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.failures[codexSumsURL] = errors.New("first\r\nsecond\nthird")
		f.applyCycle()
		if want := "accountsd: " + linux.DiagCodex + ": first  second third\n"; f.stderr.String() != want {
			t.Fatalf("diagnostics = %q, want %q", f.stderr.String(), want)
		}
	})
	t.Run("a digest that differs leaves no stamp", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.serve(codexArchive(t, codexEntries()...))
		f.serveBytes(codexSumsURL, []byte(strings.Repeat("0", 64)+"  "+codexAarch64Asset+"\n"))
		f.applyCycle()
		f.expectDiagnostic(machine.ErrDigestMismatch.Error())
		f.expectAbsent(linux.CodexStamp)
		f.expectAbsent(linux.CodexDir)
		for _, program := range linux.CodexPrograms() {
			f.expectAbsent(filepath.Join(linux.CodexLinkDir, program))
		}
	})
	t.Run("a failed check while installed stamps", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putInstalled(codexEntries(), f.now.Add(-linux.PackageUpgradeInterval))
		delete(f.bodies, codexSumsURL)
		f.applyCycle()
		f.expectFetches(codexSumsURL)
		f.expectDiagnostic()
		f.expectFile(linux.CodexStamp, stampText(f.now), 0o644)
	})
}

func TestApplyCodexPacesFailures(t *testing.T) {
	// R-OGWR-GCS8 R-OPG2-4QZ3 R-OKKG-LO0B
	f := newCodexFixture(t, "aarch64\n")
	failedAt := f.now
	f.applyCycle()
	f.expectFetches(codexSumsURL)
	f.expectDiagnostic()
	f.expectAbsent(linux.CodexStamp)

	f.now = failedAt.Add(linux.PackageRetry - time.Second)
	f.serve(codexArchive(t, codexEntries()...))
	before := snapshotApplyHost(t, f.root)
	f.applyCycle()
	f.expectFetches()
	if calls := f.codexCalls(); len(calls) != 0 || f.stderr.Len() != 0 {
		t.Fatalf("a paced cycle ran %v and wrote %q", calls, f.stderr.String())
	}
	for path, file := range snapshotApplyHost(t, f.root) {
		if strings.Contains(path, "codex") && !reflectEqual(before[path], file) {
			t.Fatalf("a paced cycle changed %s", path)
		}
	}

	f.now = failedAt.Add(linux.PackageRetry)
	f.applyCycle()
	f.expectFetches(codexSumsURL, codexAarch64URL)
	if f.stderr.Len() != 0 {
		t.Fatalf("diagnostics = %q", f.stderr.String())
	}

	// A clock moved back before the failure does not pace the part.
	f = newCodexFixture(t, "aarch64\n")
	f.now = f.now.Add(time.Hour)
	failedAt = f.now
	f.applyCycle()
	f.expectFetches(codexSumsURL)
	f.now = failedAt.Add(-time.Second)
	f.serve(codexArchive(t, codexEntries()...))
	f.applyCycle()
	f.expectFetches(codexSumsURL, codexAarch64URL)
	if f.stderr.Len() != 0 {
		t.Fatalf("diagnostics = %q", f.stderr.String())
	}
}

func reflectEqual(a, b applyHostFile) bool {
	return a.mode == b.mode && a.target == b.target && a.inode == b.inode && a.modified == b.modified &&
		string(a.bytes) == string(b.bytes)
}

func TestApplyCodexLinks(t *testing.T) {
	// R-XICF-1PFD
	host, server := filepath.Join(linux.CodexLinkDir, "codex-code-mode-host"), filepath.Join(linux.CodexLinkDir, "codex-exec-server")
	codex := filepath.Join(linux.CodexLinkDir, "codex")
	t.Run("made and replaced", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putInstalled(codexEntries(), f.now)
		f.put(codex, "a wrapper", 0o755)
		f.link(host, "/elsewhere/codex-code-mode-host")
		f.applyCycle()
		links := f.expectLinks()
		f.expectOnlyOwnership(f.codexOwnership(true))
		f.applyCycle()
		for i, info := range f.expectLinks() {
			if !os.SameFile(links[i], info) {
				t.Fatalf("a second Apply replaced %s", info.Name())
			}
		}
		f.expectOnlyOwnership(f.codexOwnership(true))
	})
	t.Run("a directory stays", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putInstalled(codexEntries(), f.now)
		f.put(server+"/keep", "directory contents", 0o600)
		f.applyCycle()
		f.expectDiagnostic(server)
		f.expectFile(server+"/keep", "directory contents", 0o600)
		for _, link := range []string{codex, host} {
			if target, err := os.Readlink(f.path(link)); err != nil || target != filepath.Join(linux.CodexDir, "bin", filepath.Base(link)) {
				t.Fatalf("%s = %q, %v", link, target, err)
			}
		}
	})
	t.Run("untouched when the part fails first", func(t *testing.T) {
		f := newCodexFixture(t, "riscv64\n")
		f.put(codex, "a wrapper", 0o755)
		f.applyCycle()
		f.expectDiagnostic(linux.ErrCodexArch.Error())
		f.expectFile(codex, "a wrapper", 0o755)
		f.expectAbsent(host)
		f.expectAbsent(server)
	})
}

func TestApplyCodexOwnership(t *testing.T) {
	// R-OO85-QZ8E
	t.Run("installed", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putInstalled(codexEntries(), f.now)
		f.put("/opt/outside", "not Codex's", 0o666)
		f.link(linux.CodexDir+"/codex-path/outside", "../../outside")
		f.setMode(linux.CodexDir+"/codex-path/rg", 0o777)
		f.setMode(linux.CodexDir+"/bin", 0o777)
		f.setMode(linux.CodexDigest, 0o666)
		f.setMode(linux.CodexStamp, 0o664)
		f.applyCycle()
		f.expectOnlyOwnership(f.codexOwnership(true))
		f.expectMode(linux.CodexDir+"/codex-path/rg", 0o755)
		f.expectMode(linux.CodexDir+"/bin", 0o755)
		f.expectMode(linux.CodexDigest, 0o644)
		f.expectMode(linux.CodexStamp, 0o644)
		f.expectMode("/opt/outside", 0o666)
		f.applyCycle()
		f.expectOnlyOwnership(f.codexOwnership(true))
	})
	t.Run("not installed", func(t *testing.T) {
		f := newCodexFixture(t, "riscv64\n")
		f.putTree()
		f.setMode(linux.CodexDir+"/bin/codex", 0o777)
		f.applyCycle()
		f.expectOnlyOwnership(nil)
		f.expectMode(linux.CodexDir+"/bin/codex", 0o777)
	})
	t.Run("paced and failed", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.putInstalled(codexEntries(), f.now.Add(-linux.PackageUpgradeInterval))
		delete(f.bodies, codexSumsURL)
		f.applyCycle()
		f.expectDiagnostic()
		calls := f.codexCalls()
		if calls[0] != "fetch "+codexSumsURL {
			t.Fatalf("Codex calls = %v", calls)
		}
		got := slices.Clone(calls[1:])
		slices.Sort(got)
		if want := f.codexOwnership(false); !slices.Equal(got, want) {
			t.Fatalf("ownership after a failure = %v, want %v", got, want)
		}
		f.now = f.now.Add(linux.PackageRetry / 2)
		f.applyCycle()
		f.expectFetches()
		f.expectOnlyOwnership(f.codexOwnership(false))
	})
	t.Run("too many entries", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		// Four entries, the directory extra and the files under it: MaxCodexEntries + 1 in all.
		f.putInstalled(codexEntries()[:4], f.now)
		for i := range linux.MaxCodexEntries - 4 {
			f.put(fmt.Sprintf("%s/extra/%05d", linux.CodexDir, i), "", 0o644)
		}
		f.applyCycle()
		f.expectDiagnostic(linux.CodexDir)
	})
}

type codexContextKey struct{}

func TestApplyCodexBounds(t *testing.T) {
	// R-XH4I-NXOO
	t.Run("with the context Apply was given", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.serve(codexArchive(t, codexEntries()...))
		fetch := f.env.Fetch
		var seen []any
		f.env.Fetch = func(ctx context.Context, url string) (io.ReadCloser, error) {
			if strings.HasPrefix(url, linux.CodexReleaseURL) {
				seen = append(seen, ctx.Value(codexContextKey{}))
			}
			return fetch(ctx, url)
		}
		f.host = linux.New(f.env)
		f.reset()
		ctx := context.WithValue(t.Context(), codexContextKey{}, "Apply's context")
		if err := f.host.Apply(ctx, protocol.DesiredState{DataVolume: "vol-12345678"}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(seen, []any{"Apply's context", "Apply's context"}) {
			t.Fatalf("Codex fetches saw %v", seen)
		}
	})
	t.Run("one entry too many", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		entries := make([]codexEntry, linux.MaxCodexEntries+1)
		for i := range entries {
			entries[i] = codexFile(fmt.Sprintf("f%05d", i), "", 0o644)
		}
		f.serve(codexArchive(t, entries...))
		f.applyCycle()
		f.expectDiagnostic(machine.ErrTooLarge.Error())
		f.expectAbsent(linux.CodexDir)
	})
	t.Run("one byte too many", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		f.serve(codexDeclaring(t, linux.MaxCodexUnpackedBytes+1))
		f.applyCycle()
		f.expectDiagnostic(machine.ErrTooLarge.Error())
		f.expectAbsent(linux.CodexDir)
	})
	t.Run("at the bound", func(t *testing.T) {
		f := newCodexFixture(t, "aarch64\n")
		entries := slices.Clone(codexEntries()[:4])
		for i := range linux.MaxCodexEntries - len(entries) {
			entries = append(entries, codexFile(fmt.Sprintf("f%05d", i), "", 0o644))
		}
		f.serve(codexArchive(t, entries...))
		f.applyCycle()
		if f.stderr.Len() != 0 {
			t.Fatalf("diagnostics = %q", f.stderr.String())
		}
		if tree := codexTree(t, f.path(linux.CodexDir)); len(tree) != linux.MaxCodexEntries {
			t.Fatalf("installed %d entries, want %d", len(tree), linux.MaxCodexEntries)
		}
	})
}
