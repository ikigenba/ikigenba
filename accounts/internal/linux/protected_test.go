package linux_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	protectedProfilePath = "/etc/profile.d/accountsd-path.sh"
	protectedFolderPath  = "/srv/protected"
)

func TestApplyCreatesProtectedIdentitiesInOrderAndCleansLegacy(t *testing.T) {
	// R-J6SB-B3X4 R-J807-OVNT R-J984-2NEI R-JAG0-GF57
	f := newHardeningFixture(t)
	state := protocol.DesiredState{DataVolume: "vol-12345678", Accounts: []protocol.Account{
		{Slug: "bravo", GID: 20002, ProtectedUID: 20003, State: protocol.AccountActive},
		{Slug: "acme", GID: 20000, ProtectedUID: 20001, State: protocol.AccountActive},
		{Slug: "charlie", GID: 20004, State: protocol.AccountActive},
		{Slug: "delta", GID: 20006, ProtectedUID: 20007, State: protocol.AccountRemoved},
	}}
	f.put(protectedProfilePath, "# legacy profile\n", 0o644)
	f.put(protectedFolderPath+"/acme/bin/program", "legacy contents", 0o755)
	legacyStat := "stat --printf=%u:%g -- " + f.path(protectedFolderPath)
	legacyRemove := "rm -r -f --one-file-system -- " + f.path(protectedFolderPath)
	f.answer = func(call string) (linux.Result, bool) {
		if call == legacyStat {
			f.expectAbsent(protectedProfilePath)
			return hostAnswer("0:0"), true
		}
		return linux.Result{}, false
	}
	f.apply(state)
	want := []string{
		"groupadd --system --gid 20001 _acme",
		"useradd --system --uid 20001 --gid _acme --home-dir /srv/acme --no-create-home --shell /usr/sbin/nologin _acme",
		"groupadd --system --gid 20003 _bravo",
		"useradd --system --uid 20003 --gid _bravo --home-dir /srv/bravo --no-create-home --shell /usr/sbin/nologin _bravo",
		legacyStat,
		legacyRemove,
	}
	var got []string
	for _, call := range f.commands {
		if strings.Contains(call, f.path(protectedFolderPath)) || strings.HasSuffix(call, " _acme") || strings.HasSuffix(call, " _bravo") {
			got = append(got, call)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("protected commands = %q, want %q", got, want)
	}
	f.expectAbsent(protectedFolderPath)
	f.expectAbsent(protectedProfilePath)
	f.forbidCalls("getent", "id ", "groups ", "groupadd --system --gid 0 _charlie", "groupadd --system --gid 20007 _delta")

	// Use the installed passwd and group fixtures on a host whose account
	// folders do not depend on the recording executor's chown stub.
	f = newHardeningFixture(t)
	f.put("/srv/fixture", "", 0o600)
	f.put("/etc/group", "shell:x:990:\n_acme:x:20001:\n_bravo:x:20003:\n", 0o644)
	loginLines := "_acme:!:20001:20001::/srv/protected/acme:/usr/sbin/nologin\n_bravo:!:20003:20003::/srv/bravo:/usr/sbin/nologin\n"
	f.put("/etc/passwd", loginLines, 0o644)
	f.commands = nil
	f.apply(state)
	for _, call := range f.commands {
		if strings.Contains(call, f.path(protectedFolderPath)) || strings.HasSuffix(call, " _acme") || strings.HasSuffix(call, " _bravo") {
			t.Fatalf("second Apply repeated %q", call)
		}
	}
	f.expectFile("/etc/passwd", loginLines, 0o644)
}

func TestApplyIsolatesProtectedIdentityFailure(t *testing.T) {
	// R-4954-VOYF R-J6SB-B3X4 R-J807-OVNT
	if linux.DiagProtected == "" || strings.ContainsAny(linux.DiagProtected, "\r\n") {
		t.Fatalf("invalid diagnostic name %q", linux.DiagProtected)
	}
	cases := []struct {
		name, groups, loginLines string
		uid                      int64
	}{
		{name: "groupadd status", uid: 20001},
		{name: "groupadd execution failed", uid: 20001},
		{name: "low uid", uid: 999},
		{name: "wrong gid", uid: 20001, groups: "_acme:x:20004:\n"},
		{name: "occupied gid", uid: 20001, groups: "other:x:20001:\n"},
		{name: "wrong uid", uid: 20001, loginLines: "_acme:x:20004:20001::/example:/usr/sbin/nologin\n"},
		{name: "wrong primary group", uid: 20001, loginLines: "_acme:x:20001:20004::/example:/usr/sbin/nologin\n"},
		{name: "occupied uid", uid: 20001, loginLines: "other:x:20001:20001::/example:/usr/sbin/nologin\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newHardeningFixture(t)
			f.put("/srv/fixture", "", 0o600)
			f.putPackageStamps(f.env.Now())
			f.put("/etc/group", "shell:x:990:\n"+tc.groups, 0o644)
			f.put("/etc/passwd", tc.loginLines, 0o644)
			f.put(protectedProfilePath, "old", 0o644)
			var diagnostics bytes.Buffer
			f.env.Stderr = &diagnostics
			base := f.env.Execute
			groupadd := "groupadd --system --gid 20001 _acme"
			f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
				got, err := base(ctx, c)
				if c.Name+" "+strings.Join(c.Args, " ") == groupadd {
					switch tc.name {
					case "groupadd status":
						return linux.Result{ExitCode: 1}, nil
					case "groupadd execution failed":
						return linux.Result{}, errors.New("first\r\nsecond")
					}
				}
				return got, err
			}
			f.host = linux.New(f.env)
			f.apply(protocol.DesiredState{DataVolume: "vol-12345678", Accounts: []protocol.Account{
				{Slug: "bravo", GID: 20002, ProtectedUID: 20003, State: protocol.AccountActive},
				{Slug: "acme", GID: 20000, ProtectedUID: tc.uid, State: protocol.AccountActive},
			}})
			for _, want := range []string{
				"groupadd --system --gid 20003 _bravo",
				"useradd --system --uid 20003 --gid _bravo --home-dir /srv/bravo --no-create-home --shell /usr/sbin/nologin _bravo",
			} {
				if !slices.Contains(f.commands, want) {
					t.Fatalf("Apply did not run %q", want)
				}
			}
			f.expectAbsent(protectedProfilePath)
			var attempted []string
			for _, call := range f.commands {
				if strings.HasSuffix(call, " _acme") {
					attempted = append(attempted, call)
				}
			}
			line := diagnostics.String()
			if !strings.HasPrefix(line, "accountsd: "+linux.DiagProtected+": acme: ") ||
				strings.Count(line, "\n") != 1 || strings.ContainsRune(line, '\r') || !strings.HasSuffix(line, "\n") {
				t.Fatalf("diagnostics = %q", line)
			}
			if strings.HasPrefix(tc.name, "groupadd ") {
				if !slices.Equal(attempted, []string{groupadd}) {
					t.Fatalf("acme commands = %q, want %q", attempted, groupadd)
				}
				if tc.name == "groupadd execution failed" && !strings.HasSuffix(line, "first  second\n") {
					t.Fatalf("diagnostics = %q", line)
				}
				if slices.Index(f.commands, groupadd) >= slices.Index(f.commands, "groupadd --system --gid 20003 _bravo") {
					t.Fatalf("protected identities out of order: %q", f.commands)
				}
			} else if len(attempted) != 0 {
				t.Fatalf("ran commands for conflicting identity: %q", attempted)
			}
		})
	}
}

func TestApplyLeavesIneligibleLegacyProtectedEntries(t *testing.T) {
	// R-J984-2NEI R-JAG0-GF57
	for _, tc := range []struct {
		name     string
		stat     string
		wantStat bool
	}{
		{name: "absent"},
		{name: "file"},
		{name: "symlink"},
		{name: "other owner", stat: "0:1000", wantStat: true},
		{name: "nonexact output", stat: "0:0\n", wantStat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHardeningFixture(t)
			f.put("/fixture/target", "keep", 0o600)
			f.put("/fixture/folder/keep", "keep", 0o600)
			if tc.name == "absent" {
				f.put(protectedProfilePath+"/keep", "keep", 0o600)
			} else {
				f.put(filepath.Dir(protectedProfilePath)+"/keep", "keep", 0o600)
				if err := os.Symlink(f.path("/fixture/target"), f.path(protectedProfilePath)); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "file":
				f.put(protectedFolderPath, "keep", 0o600)
			case "symlink":
				if err := os.MkdirAll(f.path("/srv"), 0o750); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(f.path("/fixture/folder"), f.path(protectedFolderPath)); err != nil {
					t.Fatal(err)
				}
			case "absent":
			default:
				f.put(protectedFolderPath+"/keep", "keep", 0o600)
			}
			state := protocol.DesiredState{DataVolume: "vol-12345678"}
			statCall := "stat --printf=%u:%g -- " + f.path(protectedFolderPath)
			f.answer = func(call string) (linux.Result, bool) { return hostAnswer(tc.stat), call == statCall }
			f.apply(state)
			if ran := slices.Contains(f.commands, statCall); ran != tc.wantStat {
				t.Fatalf("legacy stat ran = %t, want %t", ran, tc.wantStat)
			}
			for _, call := range f.commands {
				if strings.Contains(call, f.path(protectedFolderPath)) && call != statCall {
					t.Fatalf("unexpected legacy path command %q", call)
				}
			}
			if tc.name == "absent" {
				f.expectAbsent(protectedFolderPath)
				f.expectFile(protectedProfilePath+"/keep", "keep", 0o600)
			} else {
				f.expectAbsent(protectedProfilePath)
				f.expectFile("/fixture/target", "keep", 0o600)
			}
			if tc.stat != "" {
				f.expectFile(protectedFolderPath+"/keep", "keep", 0o600)
			}
		})
	}
}

func TestApplyKeepsLegacyDirectoryWhenStateNamesProtected(t *testing.T) {
	// R-JAG0-GF57
	for _, state := range []string{protocol.AccountActive, protocol.AccountRemoved} {
		t.Run(state, func(t *testing.T) {
			f := newHardeningFixture(t)
			f.put(protectedFolderPath+"/legacy", "keep", 0o600)
			f.put(protectedProfilePath, "remove", 0o600)
			f.answer = func(call string) (linux.Result, bool) {
				return hostAnswer("0:0"), call == "stat --printf=%u:%g -- "+f.path(protectedFolderPath)
			}
			s := protocol.DesiredState{DataVolume: "vol-12345678", Accounts: []protocol.Account{
				{Slug: "protected", GID: fixtureFolderID(t) + 1, State: state},
			}}
			err := f.host.Apply(t.Context(), s)
			if state == protocol.AccountActive {
				if !errors.Is(err, machine.ErrFolderTaken) {
					t.Fatalf("Apply = %v, want ErrFolderTaken for the foreign folder", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			f.forbidCalls("stat --printf=%u:%g -- "+f.path(protectedFolderPath), "rm -r -f --one-file-system -- "+f.path(protectedFolderPath))
			f.expectFile(protectedFolderPath+"/legacy", "keep", 0o600)
			f.expectAbsent(protectedProfilePath)
		})
	}
}

func TestApplyUsesProtectedAsAnAccountDirectory(t *testing.T) {
	// R-2X3H-3TR5 R-JAG0-GF57
	f := newHardeningFixture(t)
	f.put(protectedFolderPath+"/.git/config", "existing account repository", 0o600)
	f.put(protectedFolderPath+"/bin/ledger", "program", 0o755)
	s := protocol.DesiredState{DataVolume: "vol-12345678", Accounts: []protocol.Account{
		{Slug: "protected", GID: fixtureFolderID(t), State: protocol.AccountActive},
	}}
	f.apply(s)
	f.expectFile(protectedFolderPath+"/bin/ledger", "program", 0o755)
	f.forbidCalls("stat --printf=%u:%g -- "+f.path(protectedFolderPath), "rm -r -f --one-file-system -- "+f.path(protectedFolderPath))
}

func TestProtectUsesOrdinaryBinForProtectedSlug(t *testing.T) {
	// R-JFBL-ZI3Z R-JGJI-D9UO
	f := newHardeningFixture(t)
	const ledger = "/srv/protected/bin/ledger"
	f.put(ledger, "account program", 0o755)
	f.put("/srv/protected/protected/bin/ledger", "legacy program", 0o755)
	initial := f.stat(ledger).Sys().(*syscall.Stat_t)
	var calls int
	f.env.Fchown = func(fd, uid, gid int) error {
		calls++
		var info syscall.Stat_t
		if err := syscall.Fstat(fd, &info); err != nil {
			return err
		}
		if info.Dev != initial.Dev || info.Ino != initial.Ino || uid != 22001 || gid != 22000 {
			t.Fatalf("Fchown saw inode %d:%d with %d:%d, want %d:%d with 22001:22000",
				info.Dev, info.Ino, uid, gid, initial.Dev, initial.Ino)
		}
		return nil
	}
	host := linux.New(f.env)
	account := protocol.Account{Slug: "protected", GID: 22000, ProtectedUID: 22001}
	if code := host.Protect(t.Context(), account, "ledger"); code != protocol.ProtectDone || calls != 1 {
		t.Fatalf("Protect = %q with %d calls to Fchown", code, calls)
	}
	f.expectFile(ledger, "account program", 0o750)
	if f.stat(ledger).Mode()&os.ModeSetuid == 0 {
		t.Fatal("Protect did not set set-user-ID on the account program")
	}
	f.expectFile("/srv/protected/protected/bin/ledger", "legacy program", 0o755)
}

func TestProtectSetsOwnerThenModeOnTheOpenedInode(t *testing.T) {
	// R-J0OT-E97N R-JGJI-D9UO R-JHRE-R1LD
	f := newHardeningFixture(t)
	const bin = "/srv/acme/bin/"
	const ledger = bin + "ledger"
	const moved = bin + "moved"
	f.put(ledger, "program", 0o755)
	initial := f.stat(ledger).Sys().(*syscall.Stat_t)
	env := f.env
	env.Execute = func(context.Context, linux.Command) (linux.Result, error) {
		t.Fatal("Protect ran a command")
		return linux.Result{}, nil
	}
	env.Fetch = func(context.Context, string) (io.ReadCloser, error) {
		t.Fatal("Protect tried to fetch")
		return nil, nil
	}
	var diagnostics bytes.Buffer
	env.Stderr = &diagnostics
	var calls int
	env.Fchown = func(fd, uid, gid int) error {
		calls++
		var info syscall.Stat_t
		if err := syscall.Fstat(fd, &info); err != nil {
			t.Fatal(err)
		}
		if info.Dev != initial.Dev || info.Ino != initial.Ino || uid != 20001 || gid != 20000 {
			t.Fatalf("Fchown saw inode %d:%d with %d:%d, want %d:%d with 20001:20000",
				info.Dev, info.Ino, uid, gid, initial.Dev, initial.Ino)
		}
		if calls == 1 {
			if err := os.Rename(f.path(ledger), f.path(moved)); err != nil {
				t.Fatal(err)
			}
			f.put(ledger, "replacement", 0o755)
		}
		return syscall.Fchmod(fd, info.Mode&^syscall.S_ISUID)
	}
	account := protocol.Account{Slug: "acme", GID: 20000, ProtectedUID: 20001}
	host := linux.New(env)
	if code := host.Protect(t.Context(), account, "ledger"); code != protocol.ProtectDone {
		t.Fatalf("Protect = %q", code)
	}
	if code := host.Protect(t.Context(), account, "moved"); code != protocol.ProtectDone {
		t.Fatalf("repeated Protect = %q", code)
	}
	f.expectFile(ledger, "replacement", 0o755)
	f.expectFile(moved, "program", 0o750)
	if f.stat(moved).Mode()&os.ModeSetuid == 0 {
		t.Fatal("Protect did not set set-user-ID on the opened inode")
	}
	if calls != 2 || diagnostics.Len() != 0 {
		t.Fatalf("Fchown calls = %d, diagnostics = %q", calls, &diagnostics)
	}

	// An uninjected owner change uses syscall.Fchown. Setting our own ids is
	// allowed in the temporary directory without root.
	account.ProtectedUID, account.GID = int64(os.Getuid()), int64(os.Getgid())
	host = linux.New(f.env)
	if code := host.Protect(t.Context(), account, "ledger"); code != protocol.ProtectDone {
		t.Fatalf("Protect with default Fchown = %q", code)
	}
	f.expectFile(ledger, "replacement", 0o750)
	if f.stat(ledger).Mode()&os.ModeSetuid == 0 {
		t.Fatal("Protect did not set set-user-ID after default Fchown")
	}
}

func TestProtectRefusesUnsafeEntries(t *testing.T) {
	// R-JFBL-ZI3Z R-JGJI-D9UO
	const dir = "/srv/acme/bin"
	cases := []struct {
		name, code, fixture string
	}{
		{"missing srv", protocol.ProtectFailed, "missing srv"},
		{"missing slug", protocol.ProtectFailed, "missing slug"},
		{"missing bin", protocol.ProtectNoFile, "missing bin"},
		{"missing file", protocol.ProtectNoFile, "missing file"},
		{"linked srv", protocol.ProtectFailed, "linked srv"},
		{"linked slug", protocol.ProtectFailed, "linked slug"},
		{"linked bin", protocol.ProtectFailed, "linked bin"},
		{"file at slug", protocol.ProtectFailed, "file at slug"},
		{"file at bin", protocol.ProtectFailed, "file at bin"},
		{"link to file", protocol.ProtectNotRegular, "link to file"},
		{"dangling link", protocol.ProtectNotRegular, "dangling link"},
		{"socket", protocol.ProtectNotRegular, "socket"},
		{"directory", protocol.ProtectNotRegular, "directory"},
		{"fifo", protocol.ProtectNotRegular, "fifo"},
		{"hard linked", protocol.ProtectHardLinked, "hard linked"},
		{"owner error", protocol.ProtectFailed, "regular"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newHardeningFixture(t)
			if tc.fixture == "socket" {
				root, err := os.MkdirTemp("", "acct-protect-")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := os.RemoveAll(root); err != nil {
						t.Error(err)
					}
				})
				f.root, f.env.Root = root, root
			}
			f.put("/outside/ledger", "other", 0o755)
			account := protocol.Account{Slug: "acme", GID: 20000, ProtectedUID: 20001}
			name := "ledger"
			setupProtectEntry(f, tc.fixture, dir)
			var calls int
			f.env.Fchown = func(_ int, _, _ int) error {
				calls++
				return errors.New("simulated ownership failure")
			}
			host := linux.New(f.env)
			if code := host.Protect(t.Context(), account, name); code != tc.code {
				t.Fatalf("Protect = %q, want %q", code, tc.code)
			}
			wantCalls := 0
			if tc.name == "owner error" {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Fatalf("Fchown called %d times, want %d", calls, wantCalls)
			}
			f.expectFile("/outside/ledger", "other", 0o755)
			if tc.fixture == "regular" || tc.fixture == "hard linked" {
				f.expectFile(dir+"/ledger", "program", 0o755)
			}
			f.expectCalls()
		})
	}
}

func TestProtectRejectsInvalidArgumentsBeforeOpeningRoot(t *testing.T) {
	// R-JE3P-LQDA
	validAccount := protocol.Account{Slug: "acme", GID: 20000, ProtectedUID: 20001}
	for _, tc := range []struct {
		name string
		edit func(*protocol.Account, *string)
	}{
		{"invalid slug", func(a *protocol.Account, _ *string) { a.Slug = ".." }},
		{"reserved slug", func(a *protocol.Account, _ *string) { a.Slug = "shell" }},
		{"invalid file name", func(_ *protocol.Account, name *string) { *name = "path/ledger" }},
		{"zero protected uid", func(a *protocol.Account, _ *string) { a.ProtectedUID = 0 }},
		{"low protected uid", func(a *protocol.Account, _ *string) { a.ProtectedUID = 999 }},
		{"low group id", func(a *protocol.Account, _ *string) { a.GID = 999 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newHardeningFixture(t)
			const file = "/srv/acme/bin/ledger"
			f.put(file, "program", 0o755)
			f.env.Fchown = func(_, _, _ int) error {
				t.Fatal("Protect called Fchown")
				return nil
			}
			account, name := validAccount, "ledger"
			tc.edit(&account, &name)
			host := linux.New(f.env)
			fd, err := syscall.InotifyInit1(syscall.IN_NONBLOCK | syscall.IN_CLOEXEC)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = syscall.Close(fd) }()
			if _, err := syscall.InotifyAddWatch(fd, f.root, syscall.IN_OPEN); err != nil {
				t.Fatal(err)
			}
			if code := host.Protect(t.Context(), account, name); code != protocol.ProtectFailed {
				t.Fatalf("Protect = %q, want %q", code, protocol.ProtectFailed)
			}
			var event [256]byte
			if n, err := syscall.Read(fd, event[:]); !errors.Is(err, syscall.EAGAIN) {
				t.Fatalf("expected no filesystem open event, read %d bytes (%v)", n, err)
			}
			f.expectFile(file, "program", 0o755)
			f.expectCalls()
		})
	}
}

func setupProtectEntry(f *hardeningFixture, kind, dir string) {
	f.t.Helper()
	makeDir := func(name string) {
		if err := os.MkdirAll(f.path(name), 0o750); err != nil {
			f.t.Fatal(err)
		}
	}
	symlink := func(target, name string) {
		makeDir(filepath.Dir(name))
		if err := os.Symlink(f.path(target), f.path(name)); err != nil {
			f.t.Fatal(err)
		}
	}
	name := dir + "/ledger"
	switch kind {
	case "missing srv":
	case "missing slug":
		makeDir("/srv")
	case "missing bin":
		makeDir("/srv/acme")
	case "missing file":
		makeDir(dir)
	case "linked srv":
		f.put("/outside/acme/bin/ledger", "other", 0o755)
		symlink("/outside", "/srv")
	case "linked slug":
		f.put("/outside/bin/ledger", "other", 0o755)
		symlink("/outside", "/srv/acme")
	case "linked bin":
		symlink("/outside", dir)
	case "file at slug":
		f.put("/srv/acme", "other", 0o600)
	case "file at bin":
		f.put(dir, "other", 0o600)
	case "link to file":
		symlink("/outside/ledger", name)
	case "dangling link":
		symlink("/outside/missing", name)
	case "socket":
		makeDir(dir)
		listener, err := net.Listen("unix", f.path(name))
		if err != nil {
			f.t.Fatal(err)
		}
		f.t.Cleanup(func() { _ = listener.Close() })
	case "directory":
		makeDir(name)
	case "fifo":
		makeDir(dir)
		if err := syscall.Mkfifo(f.path(name), 0o600); err != nil {
			f.t.Fatal(err)
		}
	case "regular", "hard linked":
		f.put(name, "program", 0o755)
		if kind == "hard linked" {
			if err := os.Link(f.path(name), f.path(dir+"/second")); err != nil {
				f.t.Fatal(err)
			}
		}
	default:
		f.t.Fatalf("unknown fixture: %s", kind)
	}
}

func TestProtectClosesDescriptorsAndKeepsMemoryBounded(t *testing.T) {
	// R-JHRE-R1LD
	f := newHardeningFixture(t)
	f.put("/srv/acme/bin/ledger", "program", 0o755)
	f.env.Fchown = func(_, _, _ int) error { return nil }
	host := linux.New(f.env)
	a := protocol.Account{Slug: "acme", GID: 20000, ProtectedUID: 20001}
	probe := func() int {
		t.Helper()
		fd, err := syscall.Open(f.root, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.Close(fd); err != nil {
			t.Fatal(err)
		}
		return fd
	}
	check := func(name, want string) {
		t.Helper()
		if code := host.Protect(t.Context(), a, name); code != want {
			t.Fatalf("Protect = %q, want %q", code, want)
		}
	}
	fd := probe()
	check("ledger", protocol.ProtectDone)
	check("missing", protocol.ProtectNoFile)
	if got := probe(); got != fd {
		t.Fatalf("lowest available descriptor changed from %d to %d", fd, got)
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for range 10_000 {
		check("ledger", protocol.ProtectDone)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	if after.HeapInuse >= before.HeapInuse+1<<20 {
		t.Fatalf("heap in use grew from %d to %d", before.HeapInuse, after.HeapInuse)
	}
	f.expectCalls()
}

func TestProtectReturnsWhileApplyIsInProgress(t *testing.T) {
	// R-JHRE-R1LD
	f := newHardeningFixture(t)
	f.put("/srv/acme/bin/ledger", "program", 0o755)
	f.env.Fchown = func(_, _, _ int) error { return nil }
	atInstall, releaseInstall := make(chan struct{}), make(chan struct{})
	atInspect, releaseInspect := make(chan struct{}), make(chan struct{})
	var calls atomic.Int64
	f.env.Execute = func(_ context.Context, c linux.Command) (linux.Result, error) {
		calls.Add(1)
		if c.Name == "rpm" {
			return linux.Result{ExitCode: 1}, nil
		}
		if c.Name == "dnf" && c.Args[0] == "install" {
			close(atInstall)
			<-releaseInstall
			return linux.Result{ExitCode: 1}, nil
		}
		if c.Name == "systemctl" && c.Args[0] == "list-units" {
			close(atInspect)
			<-releaseInspect
		}
		return linux.Result{}, nil
	}
	host := linux.New(f.env)
	applied := make(chan error, 1)
	go func() { applied <- host.Apply(t.Context(), protocol.DesiredState{}) }()
	select {
	case <-atInstall:
	case err := <-applied:
		t.Fatalf("Apply exited before install: %v", err)
	}
	defer func() {
		close(releaseInstall)
		if err := <-applied; err == nil {
			t.Error("Apply ignored the simulated install failure")
		}
	}()
	inspected := make(chan error, 1)
	go func() {
		_, err := host.Inspect(t.Context(), protocol.DesiredState{})
		inspected <- err
	}()
	<-atInspect
	before := calls.Load()
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			a := protocol.Account{Slug: "acme", GID: 20000, ProtectedUID: 20001}
			if code := host.Protect(t.Context(), a, "ledger"); code != protocol.ProtectDone {
				t.Errorf("Protect during Apply = %q", code)
			}
		})
	}
	workers.Wait()
	after := calls.Load()
	close(releaseInspect)
	if err := <-inspected; err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("Protect during Apply ran %d commands", after-before)
	}
}

func TestApplyContinuesAfterLegacyProtectedCleanupFailures(t *testing.T) {
	// R-J6SB-B3X4
	f := newRemovalApplyFixture(t)
	f.putPackageStamps(f.env.Now())
	f.put(filepath.Dir(protectedProfilePath), "cannot contain a profile", 0o600)
	f.put(protectedFolderPath+"/keep", "untouched after stat failure", 0o600)
	statCall := "stat --printf=%u:%g -- " + f.path(protectedFolderPath)
	f.answer = func(call string) (linux.Result, bool) { return linux.Result{ExitCode: 1}, call == statCall }
	var diagnostics bytes.Buffer
	f.env.Stderr = &diagnostics
	f.host = linux.New(f.env)
	f.apply(f.state)
	f.expectSelected(isAccountCleanup, "userdel acme", "groupdel acme")
	f.expectFile(protectedFolderPath+"/keep", "untouched after stat failure", 0o600)
	rootCheck := slices.Index(f.commands, statCall)
	if rootCheck < 0 || rootCheck >= slices.Index(f.commands, "userdel acme") {
		t.Fatalf("legacy stat did not run before account removal: %q", f.commands)
	}
	prefix := "accountsd: " + linux.DiagProtected + ": "
	lines := strings.Split(strings.TrimSuffix(diagnostics.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], prefix+protectedProfilePath) ||
		!strings.HasPrefix(lines[1], prefix+"stat:") {
		t.Fatalf("diagnostics = %q", &diagnostics)
	}
}
