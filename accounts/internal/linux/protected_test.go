package linux_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	protectedAcme   = linux.ProtectedRoot + "/acme"
	ledgerBinary    = protectedAcme + "/bin/ledger"
	ledgerStage     = protectedAcme + "/bin/.ledger.new"
	ledgerData      = protectedAcme + "/data/books"
	protectedRecord = linux.ProtectedDir + "/acme"
	finalRecord     = linux.BackupDir + "/data-final/acme/ledger"
)

type protectedFixture struct {
	*hardeningFixture
	state      protocol.DesiredState
	diagnostic bytes.Buffer
	runSource  func(command linux.Command) (linux.Result, error)
	extra      func(command linux.Command) (linux.Result, bool)
}

func newProtectedFixture(t *testing.T) *protectedFixture {
	t.Helper()
	f := &protectedFixture{hardeningFixture: newHardeningFixture(t)}
	gid := fixtureFolderID(t)
	f.state = protocol.DesiredState{
		DataVolume: "vol-12345678",
		Accounts: []protocol.Account{{
			Slug: "acme", GID: gid, ProtectedUID: gid + 100, State: protocol.AccountActive,
			Groups: []protocol.Group{{Name: "acme_ledger", GID: gid + 101}},
		}},
		Users: []protocol.User{{Name: "bob", UID: gid + 200, Account: "acme", State: protocol.UserActive}},
	}
	f.put("/srv/acme/.git/config", "", 0o600)
	f.put("/home/bob/ledger", "program", 0o600)
	f.setMode("/home/bob", 0o700)
	f.put("/etc/group", fmt.Sprintf("shell:x:990:bob\nacme:x:%d:bob\nbob:x:%d:\n", gid, gid+200), 0o644)
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\nbob:x:%d:%d::/home/bob:/bin/bash\n", gid, gid, gid+200, gid+200), 0o644)
	f.putPackageStamps(f.env.Now())
	f.env.Stderr = &f.diagnostic
	base := f.env.Execute
	f.env.Execute = func(ctx context.Context, command linux.Command) (linux.Result, error) {
		call := strings.Join(append([]string{command.Name}, command.Args...), " ")
		if f.extra != nil {
			if result, handled := f.extra(command); handled {
				f.commands = append(f.commands, call)
				return result, nil
			}
		}
		if command.Name == "runuser" && len(command.Args) >= 4 && slices.Contains([]string{"realpath", "stat", "dd"}, command.Args[3]) {
			f.commands = append(f.commands, call)
			if f.runSource != nil {
				return f.runSource(command)
			}
			return f.defaultSource(command, strings.NewReader("program"))
		}
		if command.Name == "mv" && slices.Equal(command.Args, []string{"-T", "--", f.path(ledgerStage), f.path(ledgerBinary)}) {
			f.commands = append(f.commands, call)
			return linux.Result{}, os.Rename(f.path(ledgerStage), f.path(ledgerBinary))
		}
		if command.Name == "chmod" && command.Args[0] == "04750" {
			f.commands = append(f.commands, call)
			return linux.Result{}, os.Chmod(command.Args[1], fs.ModeSetuid|0o750)
		}
		return base(ctx, command)
	}
	f.host = linux.New(f.env)
	return f
}

func (f *protectedFixture) defaultSource(command linux.Command, contents io.Reader) (linux.Result, error) {
	f.t.Helper()
	path := f.path("/home/bob/ledger")
	want := map[string][]string{
		"realpath": {"-u", "bob", "--", "realpath", "-e", "-z", "--", path},
		"stat":     {"-u", "bob", "--", "stat", "--printf=%F", "--", path},
		"dd":       {"-u", "bob", "--", "dd", "if=" + path, "iflag=nonblock,count_bytes", "bs=65536", "count=200000001", "status=none"},
	}
	if expected := want[command.Args[3]]; !slices.Equal(command.Args, expected) {
		f.t.Fatalf("runuser arguments %q, want %q", command.Args, expected)
	}
	switch command.Args[3] {
	case "realpath":
		return hostAnswer(path + "\x00"), nil
	case "stat":
		return hostAnswer("regular file"), nil
	default:
		if command.Stdout == nil {
			f.t.Fatal("dd stdout is not streamed")
		}
		_, err := io.Copy(command.Stdout, contents)
		return linux.Result{}, err
	}
}

func (f *protectedFixture) install() protocol.Program {
	f.t.Helper()
	p := protocol.Program{Name: "ledger", Data: "books", Group: "acme_ledger", Generation: 1, State: protocol.ProgramInstalling,
		SourceUID: f.state.Users[0].UID, SourcePath: "/home/bob/ledger"}
	f.state.Accounts[0].Programs = []protocol.Program{p}
	f.writeGroup("acme_ledger", f.state.Accounts[0].Groups[0].GID, "")
	return p
}

func (f *protectedFixture) writeGroup(name string, gid int64, members string) {
	f.t.Helper()
	data, err := os.ReadFile(f.path("/etc/group"))
	if err != nil {
		f.t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	lines = slices.DeleteFunc(lines, func(line string) bool { return strings.HasPrefix(line, name+":") })
	lines = append(lines, fmt.Sprintf("%s:x:%d:%s", name, gid, members))
	f.put("/etc/group", strings.Join(lines, "\n")+"\n", 0o644)
}

func (f *protectedFixture) applyProtected() {
	f.t.Helper()
	f.apply(f.state)
}

func (f *protectedFixture) report() []protocol.Protected {
	f.t.Helper()
	report, err := f.host.Inspect(f.t.Context(), f.state)
	if err != nil {
		f.t.Fatal(err)
	}
	return report.Protected
}

func (f *protectedFixture) expectCalls(calls ...string) {
	f.t.Helper()
	start := 0
	for _, call := range calls {
		index := slices.Index(f.commands[start:], call)
		if index < 0 {
			f.t.Fatalf("missing ordered command %q in %q", call, f.commands[start:])
		}
		start += index + 1
	}
}

func TestApplyProtectedProfileAndAccountDirectory(t *testing.T) {
	// R-47X8-HX7Q R-4CSU-106I R-AJEO-QTYO R-9SKW-BVNE R-9TSS-PNE3
	const profile = `if [ ! -w /srv/protected ]; then
  for _accountsd_bin in /srv/protected/*/bin; do
    if [ -x "$_accountsd_bin" ]; then
      _accountsd_account=${_accountsd_bin#/srv/protected/}
      _accountsd_account=${_accountsd_account%/bin}
      case ":${PATH-}:" in
        *":$_accountsd_bin:"*) ;;
        *) PATH="$_accountsd_bin:/srv/$_accountsd_account/bin${PATH:+:$PATH}" ;;
      esac
      break
    fi
  done
  unset _accountsd_bin _accountsd_account
fi
`
	if linux.ProtectedRoot != "/srv/protected" || linux.ProfilePath != "/etc/profile.d/accountsd-path.sh" ||
		linux.ProtectedDir != "/var/lib/accountsd/protected" || linux.ProgramBlock != 65536 {
		t.Fatal("protected paths or block size changed")
	}
	f := newProtectedFixture(t)
	stage := linux.ProtectedRoot + "/.acme.new"
	f.put(stage+"/old", "old", 0o600)
	f.setMode(linux.ProtectedRoot, 0o777)
	f.applyProtected()
	f.expectFile(linux.ProfilePath, profile, 0o644)
	f.expectAbsent(stage)
	a := f.state.Accounts[0]
	f.expectCalls(
		"chown --no-dereference root:root "+f.path(linux.ProtectedRoot),
		fmt.Sprintf("groupadd --system --gid %d _acme", a.ProtectedUID),
		fmt.Sprintf("useradd --system --uid %d --gid _acme --home-dir %s --no-create-home --shell /usr/sbin/nologin _acme", a.ProtectedUID, protectedAcme),
		"rm -r -f --one-file-system -- "+f.path(stage),
		"chown --no-dereference root:acme "+f.path(stage),
		"chown --no-dereference root:acme "+f.path(stage+"/bin"),
		"chown --no-dereference root:root "+f.path(stage+"/data"),
	)
	for path, want := range map[string]fs.FileMode{
		linux.ProtectedRoot: 0o755, protectedAcme: 0o750, protectedAcme + "/bin": 0o750, protectedAcme + "/data": 0o711,
	} {
		info := f.stat(path)
		if info.Mode().Perm() != want {
			t.Errorf("%s mode %o, want %o", path, info.Mode().Perm(), want)
		}
	}
	first := f.stat(linux.ProfilePath)
	f.applyProtected()
	assertUnchanged(t, f.path(linux.ProfilePath), first)
}

func TestApplyProtectedFailureIsLocalAndReported(t *testing.T) {
	// R-4954-VOYF R-AI6S-D27Z R-9W8L-H6VH R-7WAI-WQ4I R-ALUH-IDG2
	if linux.DiagProtected == "" || strings.ContainsAny(linux.DiagProtected, "\r\n") {
		t.Fatalf("invalid diagnostic name %q", linux.DiagProtected)
	}
	for _, collision := range []bool{false, true} {
		f := newProtectedFixture(t)
		a := f.state.Accounts[0]
		other := protocol.Account{Slug: "bravo", State: protocol.AccountActive, GID: a.GID + 1, ProtectedUID: a.ProtectedUID + 3}
		f.state.Accounts = []protocol.Account{other, a}
		if collision {
			f.state.Accounts[1].ProtectedUID = f.state.Users[0].UID
		}
		f.extra = func(command linux.Command) (linux.Result, bool) {
			if command.Name == "groupadd" && slices.Contains(command.Args, "_acme") {
				return linux.Result{ExitCode: 1, Stderr: []byte("failed\r\nlocal")}, true
			}
			return linux.Result{}, false
		}
		f.applyProtected()
		f.expectAbsent(protectedAcme)
		f.stat(linux.ProtectedRoot + "/bravo/bin")
		var failure string
		if collision {
			for _, call := range f.commands {
				if strings.HasSuffix(call, " _acme") {
					t.Fatalf("protected identity collision still ran %q", call)
				}
			}
		} else {
			f.expectCalls(fmt.Sprintf("groupadd --system --gid %d _acme", a.ProtectedUID),
				fmt.Sprintf("groupadd --system --gid %d _bravo", other.ProtectedUID))
			failure = "exit status 1"
		}
		line := f.diagnostic.String()
		if !strings.HasPrefix(line, "accountsd: "+linux.DiagProtected+": acme: ") ||
			strings.Count(line, "\n") != 1 || strings.ContainsRune(line, '\r') ||
			(failure != "" && !strings.Contains(line, failure)) {
			t.Fatalf("unexpected diagnostic %q", line)
		}
		report := f.report()
		if len(report) != 2 || report[0].GID != a.GID || report[0].Reason != protocol.ReasonFailed ||
			report[1].GID != other.GID || report[1].Reason != "" {
			t.Fatalf("unexpected reports %+v", report)
		}
		f.state.Accounts = []protocol.Account{a}
		f.extra = nil
		f.applyProtected()
		if report := f.report(); len(report) != 1 || report[0].Reason != "" {
			t.Fatalf("stale account reason %+v", report)
		}
	}
}

func TestApplyRefusesProtectedLinksAndForeignFolders(t *testing.T) {
	// R-AJEO-QTYO R-9TSS-PNE3 R-YI8B-9RV7
	for _, at := range []string{linux.ProtectedRoot, protectedAcme, protectedAcme + "/bin", protectedAcme + "/data"} {
		t.Run(at, func(t *testing.T) {
			f := newProtectedFixture(t)
			f.put("/elsewhere/keep", "retained", 0o600)
			if err := os.MkdirAll(f.path(filepath.Dir(at)), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(f.path("/elsewhere"), f.path(at)); err != nil {
				t.Fatal(err)
			}
			f.applyProtected()
			link, err := os.Readlink(f.path(at))
			if err != nil || link != f.path("/elsewhere") {
				t.Fatalf("link was changed: %q, %v", link, err)
			}
			f.expectFile("/elsewhere/keep", "retained", 0o600)
			report := f.report()
			if len(report) != 1 || report[0].Reason != protocol.ReasonFailed {
				t.Fatalf("unexpected report %+v", report)
			}
		})
	}
	f := newProtectedFixture(t)
	f.put(protectedAcme+"/bin/keep", "retained", 0o600)
	f.state.Accounts[0].GID++
	gid := f.state.Accounts[0].GID
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n", gid, gid), 0o644)
	f.writeGroup("acme", gid, "")
	f.state.Users = nil
	if err := os.RemoveAll(f.path("/srv/acme")); err != nil {
		t.Fatal(err)
	}
	f.applyProtected()
	f.expectFile(protectedAcme+"/bin/keep", "retained", 0o600)
	if report := f.report(); len(report) != 1 || report[0].Reason != protocol.ReasonFailed {
		t.Fatalf("unexpected report %+v", report)
	}
}

func TestApplyRepairsOnlyNamedInstalledProgramPaths(t *testing.T) {
	// R-YI8B-9RV7
	f := newProtectedFixture(t)
	p := f.install()
	p.State = protocol.ProgramInstalled
	f.state.Accounts[0].Programs[0] = p
	f.put(ledgerBinary, "installed", 0o600)
	f.put(ledgerData+"/child", "retained", 0o666)
	f.put(protectedAcme+"/bin/other", "untouched", 0o666)
	f.applyProtected()
	f.expectFile(ledgerBinary, "installed", 0o750)
	if f.stat(ledgerBinary).Mode()&fs.ModeSetuid == 0 {
		t.Fatal("installed file has no set-user-ID bit")
	}
	f.expectFile(ledgerData+"/child", "retained", 0o666)
	f.expectFile(protectedAcme+"/bin/other", "untouched", 0o666)
	f.expectCalls("chown --no-dereference _acme:_acme "+f.path(ledgerData),
		"chown --no-dereference _acme:acme_ledger "+f.path(ledgerBinary),
		"chmod 04750 "+f.path(ledgerBinary))
	for path, mode := range map[string]fs.FileMode{protectedAcme: 0o750, protectedAcme + "/bin": 0o750, protectedAcme + "/data": 0o711, ledgerData: 0o700} {
		if got := f.stat(path).Mode().Perm(); got != mode {
			t.Errorf("%s mode %o, want %o", path, got, mode)
		}
	}
}

func TestApplyInstallsProgramAndRecordsGeneration(t *testing.T) {
	// R-9V0P-3F4S R-EIKC-VW06 R-4OZT-UPLG R-EONU-SQPN
	f := newProtectedFixture(t)
	p := f.install()
	f.put(ledgerBinary, "old", 0o600)
	f.put(ledgerData+"/child", "retained", 0o600)
	f.put("/other", "target", 0o600)
	if err := os.Symlink(f.path("/other"), f.path(ledgerStage)); err != nil {
		t.Fatal(err)
	}
	f.applyProtected()
	f.expectCalls(
		"runuser -u bob -- realpath -e -z -- "+f.path(p.SourcePath),
		"runuser -u bob -- stat --printf=%F -- "+f.path(p.SourcePath),
		"rm -r -f --one-file-system -- "+f.path(ledgerStage),
		"runuser -u bob -- dd if="+f.path(p.SourcePath)+" iflag=nonblock,count_bytes bs=65536 count=200000001 status=none",
		"chown --no-dereference _acme:acme_ledger "+f.path(ledgerStage),
		"chmod 04750 "+f.path(ledgerStage),
		"mv -T -- "+f.path(ledgerStage)+" "+f.path(ledgerBinary),
	)
	f.expectFile(ledgerBinary, "program", 0o750)
	if f.stat(ledgerBinary).Mode()&fs.ModeSetuid == 0 {
		t.Fatal("installed file has no set-user-ID bit")
	}
	f.expectFile(ledgerData+"/child", "retained", 0o600)
	f.expectFile("/other", "target", 0o600)
	f.expectAbsent(ledgerStage)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("program")))
	if mode := f.stat(protectedRecord).Mode().Perm(); mode != 0o600 {
		t.Fatalf("record mode %o", mode)
	}
	if mode := f.stat(linux.ProtectedDir).Mode().Perm(); mode != 0o700 {
		t.Fatalf("record directory mode %o", mode)
	}
	before := f.stat(protectedRecord)
	f.host = linux.New(f.env)
	f.commands = nil
	f.applyProtected()
	assertUnchanged(t, f.path(protectedRecord), before)
	for _, call := range f.commands {
		if strings.HasPrefix(call, "runuser -u bob -- realpath") {
			t.Fatalf("replayed recorded generation: %q", call)
		}
	}
	program := f.report()[0].Programs[0]
	if program != (protocol.ProgramReport{Name: p.Name, Generation: p.Generation, SHA256: digest}) {
		t.Fatalf("unexpected report %+v", program)
	}
}

func TestApplyProtectedGroupsAndLegacyIsolation(t *testing.T) {
	// R-A9NH-OO14 R-4IWB-XUVZ R-4K48-BMMO R-AKML-4LPD R-OD3A-B0JC
	f := newProtectedFixture(t)
	a := &f.state.Accounts[0]
	alice := protocol.User{Name: "alice", UID: f.state.Users[0].UID + 1, Account: "acme", State: protocol.UserLocked}
	f.state.Users = append(f.state.Users, alice)
	f.put("/home/alice/keep", "", 0o600)
	f.writeGroup("alice", alice.UID, "")
	f.writeGroup("shell", 990, "bob,alice")
	f.writeGroup("acme", a.GID, "bob,alice")
	passwd, err := os.ReadFile(f.path("/etc/passwd"))
	if err != nil {
		t.Fatal(err)
	}
	f.put("/etc/passwd", string(passwd)+fmt.Sprintf("alice:x:%d:%d::/home/alice:/bin/bash\ndormant:x:999:977::/nonexistent:/usr/sbin/nologin\n", alice.UID, alice.UID), 0o644)
	a.Groups[0].Members = []string{"bob", "alien", "alice"}
	f.writeGroup("acme_ledger", a.Groups[0].GID, "zeta,wrong")
	f.writeGroup("acme_primary", 977, "")
	f.writeGroup("acme_z", 975, "unlisted")
	f.writeGroup("acme_a", 976, "unlisted")
	f.writeGroup("wheel", 10, "bob")
	f.observe = func(command linux.Command) {
		if command.Name != "gpasswd" || command.Args[2] != "acme_ledger" {
			return
		}
		switch command.Args[1] {
		case "wrong":
			f.writeGroup("acme_ledger", a.Groups[0].GID, "zeta,bob,alice")
		case "zeta":
			f.writeGroup("acme_ledger", a.Groups[0].GID, "bob,alice")
		}
	}
	f.applyProtected()
	f.expectCalls("gpasswd --add alice acme_ledger", "gpasswd --add bob acme_ledger",
		"gpasswd --delete wrong acme_ledger", "gpasswd --delete zeta acme_ledger",
		"groupdel acme_a", "groupdel acme_z", "gpasswd --delete bob wheel")
	if slices.Contains(f.commands, "groupdel acme_primary") || slices.Contains(f.commands, "gpasswd --delete bob acme_ledger") {
		t.Fatal("deleted a protected membership or a primary group")
	}
	f.commands = nil
	f.applyProtected()
	for _, call := range f.commands {
		if strings.HasPrefix(call, "gpasswd ") && strings.HasSuffix(call, " acme_ledger") {
			t.Fatalf("group was reconciled twice: %s", call)
		}
	}
	f.commands = nil
	a.ProtectedUID, a.Groups = 0, nil
	f.applyProtected()
	for _, call := range f.commands {
		if strings.HasPrefix(call, "groupdel acme_") || call == "gpasswd --delete bob acme_ledger" {
			t.Fatalf("legacy state changed protected memberships: %s", call)
		}
	}
}

func TestApplyLimitsStaleGroupRemovalAndRefusesGIDConflict(t *testing.T) {
	// R-AKML-4LPD R-4IWB-XUVZ
	f := newProtectedFixture(t)
	for i := protocol.MaxGroups + 2; i >= 1; i-- {
		f.writeGroup(fmt.Sprintf("acme_old%02d", i), int64(12000+i), "")
	}
	f.applyProtected()
	var stale []string
	for _, call := range f.commands {
		if strings.HasPrefix(call, "groupdel acme_old") {
			stale = append(stale, call)
		}
	}
	var expected []string
	for i := 1; i <= protocol.MaxGroups; i++ {
		expected = append(expected, fmt.Sprintf("groupdel acme_old%02d", i))
	}
	if !slices.Equal(stale, expected) {
		t.Fatalf("stale commands %q, want %q", stale, expected)
	}
	group := f.state.Accounts[0].Groups[0]
	f.writeGroup("conflict", group.GID, "")
	f.commands = nil
	f.applyProtected()
	if slices.Contains(f.commands, fmt.Sprintf("groupadd --gid %d acme_ledger", group.GID)) {
		t.Fatal("attempted to use a conflicting gid")
	}
	if report := f.report(); len(report) != 1 || report[0].Reason != protocol.ReasonFailed {
		t.Fatalf("unexpected report %+v", report)
	}
}

func TestApplyProtectedProgramSourceFailures(t *testing.T) {
	// R-EIKC-VW06 R-4OZT-UPLG R-EONU-SQPN R-AI6S-D27Z R-9V0P-3F4S
	cases := []struct {
		name, reason string
		edit         func(*protocol.Program)
		verb         string
		out          linux.Result
		err          error
	}{
		{name: "bad data", reason: protocol.ReasonFailed, edit: func(p *protocol.Program) { p.Data = "../bad" }},
		{name: "unknown source", reason: protocol.ReasonNoSource, edit: func(p *protocol.Program) { p.SourceUID = 0 }},
		{name: "bad source path", reason: protocol.ReasonNoSource, edit: func(p *protocol.Program) { p.SourcePath = "/etc/shadow" }},
		{name: "wrong group", reason: protocol.ReasonNoGroup, edit: func(p *protocol.Program) { p.Group = "acme_other" }},
		{name: "realpath nonzero", reason: protocol.ReasonNoSource, verb: "realpath", out: linux.Result{ExitCode: 1}},
		{name: "multiple paths", reason: protocol.ReasonNoSource, verb: "realpath", out: hostAnswer("/one\x00/two\x00")},
		{name: "outside home", reason: protocol.ReasonOutsideHome, verb: "realpath", out: hostAnswer("/elsewhere/executable\x00")},
		{name: "stat nonzero", reason: protocol.ReasonNoSource, verb: "stat", out: linux.Result{ExitCode: 1}},
		{name: "not regular", reason: protocol.ReasonNotRegular, verb: "stat", out: hostAnswer("fifo")},
		{name: "dd nonzero", reason: protocol.ReasonNoSource, verb: "dd", out: linux.Result{ExitCode: 1}},
		{name: "launch fails", reason: protocol.ReasonFailed, verb: "dd", err: errors.New("cannot start\r\ncommand")},
		{name: "oversize", reason: protocol.ReasonTooLarge, verb: "dd"},
		{name: "data is not a directory", reason: protocol.ReasonFailed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newProtectedFixture(t)
			p := f.install()
			if tc.edit != nil {
				tc.edit(&p)
			}
			f.state.Accounts[0].Programs[0] = p
			f.put(ledgerBinary, "old", 0o600)
			if tc.name == "data is not a directory" {
				f.put(ledgerData, "do not change", 0o644)
			}
			f.runSource = func(c linux.Command) (linux.Result, error) {
				if c.Args[3] != tc.verb {
					return f.defaultSource(c, strings.NewReader("program"))
				}
				if tc.name == "oversize" {
					return f.defaultSource(c, &zeroChunks{remaining: protocol.MaxProgramBytes + 9})
				}
				return tc.out, tc.err
			}
			f.applyProtected()
			f.expectFile(ledgerBinary, "old", 0o600)
			f.expectAbsent(ledgerStage)
			if got := f.report()[0].Programs[0]; got.Generation != p.Generation || got.Reason != tc.reason {
				t.Fatalf("program result %+v, want generation %d and %q", got, p.Generation, tc.reason)
			}
			if tc.err != nil {
				want := "accountsd: " + linux.DiagProtected + ": acme: ledger: runuser: cannot start  command\n"
				if got := f.diagnostic.String(); got != want {
					t.Fatalf("diagnostic %q, want %q", got, want)
				}
			}
		})
	}
}

type zeroChunks struct {
	remaining int
	buffer    [32 << 10]byte
}

func (z *zeroChunks) Read(p []byte) (int, error) {
	if z.remaining == 0 {
		return 0, io.EOF
	}
	n := min(len(p), len(z.buffer), z.remaining)
	copy(p, z.buffer[:n])
	z.remaining -= n
	return n, nil
}

func TestApplyStreamsProgramAndInspectCachesStreamingDigest(t *testing.T) {
	// R-YN3W-SUTZ R-YOBT-6MKO
	f := newProtectedFixture(t)
	f.install()
	const size = 32 << 20
	f.runSource = func(c linux.Command) (linux.Result, error) { return f.defaultSource(c, &zeroChunks{remaining: size}) }
	checkAllocation := func(label string, run func()) {
		t.Helper()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		run()
		runtime.ReadMemStats(&after)
		if got := after.TotalAlloc - before.TotalAlloc; got >= 4<<20 {
			t.Fatalf("%s allocated %d bytes", label, got)
		}
	}
	checkAllocation("install", f.applyProtected)
	if info := f.stat(ledgerBinary); info.Size() != size {
		t.Fatalf("file size %d", info.Size())
	}
	expected := sha256.New()
	if _, err := io.Copy(expected, &zeroChunks{remaining: size}); err != nil {
		t.Fatal(err)
	}
	sum := fmt.Sprintf("%x", expected.Sum(nil))
	if err := os.Remove(f.path(protectedRecord)); err != nil {
		t.Fatal(err)
	}
	var got string
	checkAllocation("Inspect", func() { got = f.report()[0].Programs[0].SHA256 })
	if got != sum {
		t.Fatalf("hash %q, want %q", got, sum)
	}
	if again := f.report()[0].Programs[0].SHA256; again != sum {
		t.Fatalf("cached hash %q, want %q", again, sum)
	}
	f.put(ledgerBinary, "replaced", 0o750)
	newSum := fmt.Sprintf("%x", sha256.Sum256([]byte("replaced")))
	if changed := f.report()[0].Programs[0].SHA256; changed != newSum {
		t.Fatalf("changed hash %q, want %q", changed, newSum)
	}
}

func TestApplyRemovesProgramOnlyWhenDataMayBeReleased(t *testing.T) {
	// R-7TUQ-56N4
	for _, condition := range []string{"shared", "discarded", "no backup", "no credentials", "held", "wrong program", "failed", "oversized failure", "done", "symlink"} {
		t.Run(condition, func(t *testing.T) {
			f := newProtectedFixture(t)
			p := f.install()
			p.State = protocol.ProgramRemoving
			f.state.Accounts[0].Programs[0] = p
			f.state.Backup = &protocol.Backup{Bucket: "backup-bucket", Region: "us-west-2", Settings: protocol.Settings{EveryMinutes: 60},
				Accounts: []protocol.AccountCredentials{{Account: "acme", Credentials: protocol.Credentials{AccessKeyID: "key", SecretAccessKey: "secret", SessionToken: "token"}}}}
			f.put(ledgerBinary, "installed", 0o750)
			f.put(ledgerData+"/books.db", "data", 0o600)
			record := fmt.Sprintf("done %d\n", p.Generation)
			wantReason := ""
			wantGeneration := p.Generation
			keepBinary, keepData := false, false
			switch condition {
			case "shared":
				f.state.Accounts[0].Programs = append(f.state.Accounts[0].Programs, programSharingData(p))
				keepData = true
			case "discarded":
				f.state.Accounts[0].Programs[0].Discard = true
			case "no backup":
				f.state.Backup = nil
				wantReason, keepBinary, keepData = protocol.ReasonNotBackedUp, true, true
			case "no credentials":
				f.state.Backup.Accounts = nil
				wantReason, keepBinary, keepData = protocol.ReasonNotBackedUp, true, true
			case "held", "wrong program", "symlink":
				wantGeneration, keepBinary, keepData = 0, true, true
				if condition == "wrong program" {
					f.put(filepath.Join(filepath.Dir(finalRecord), p.Data), record, 0o600)
				}
				if condition == "symlink" {
					f.put("/elsewhere/record", record, 0o600)
					if err := os.MkdirAll(f.path(filepath.Dir(finalRecord)), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(f.path("/elsewhere/record"), f.path(finalRecord)); err != nil {
						t.Fatal(err)
					}
				}
			case "failed", "oversized failure":
				detail := "bad"
				if condition == "oversized failure" {
					detail = strings.Repeat("x", linux.MaxCapture)
				}
				f.put(finalRecord, fmt.Sprintf("failed %d %s\n", p.Generation, detail), 0o600)
				wantReason, keepBinary, keepData = protocol.ReasonNotBackedUp, true, true
			case "done":
				f.put(finalRecord, record, 0o600)
				f.put(filepath.Join(protectedAcme, "data", ".books.remove", "old"), "old", 0o600)
			}
			f.applyProtected()
			programs := f.report()[0].Programs
			i := slices.IndexFunc(programs, func(program protocol.ProgramReport) bool { return program.Name == p.Name })
			if i == -1 || programs[i].Generation != wantGeneration || programs[i].Reason != wantReason {
				t.Fatalf("unexpected removal reports %+v", programs)
			}
			if keepBinary {
				f.expectFile(ledgerBinary, "installed", 0o750)
			} else {
				f.expectAbsent(ledgerBinary)
			}
			if keepData {
				f.expectFile(ledgerData+"/books.db", "data", 0o600)
			} else {
				f.expectAbsent(ledgerData)
			}
			if condition == "done" {
				stage := filepath.Join(protectedAcme, "data", ".books.remove")
				call := "rm -r -f --one-file-system -- " + f.path(stage)
				f.expectCalls(call, call)
				f.expectAbsent(stage)
				f.expectFile(finalRecord, record, 0o600)
			}
		})
	}
}

func TestApplyRemovesSharedProgramDataOnce(t *testing.T) {
	// R-7TUQ-56N4
	for _, test := range []struct {
		name   string
		second string
	}{
		{"both results recorded", "done 42\n"},
		{"only first result recorded", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newProtectedFixture(t)
			const peer = protectedAcme + "/bin/peer"
			peerRecord := filepath.Join(filepath.Dir(finalRecord), "peer")
			f.state.Accounts[0].Programs = []protocol.Program{
				{Name: "ledger", Data: "books", State: protocol.ProgramRemoving, Generation: 41},
				{Name: "peer", Data: "books", State: protocol.ProgramRemoving, Generation: 42},
			}
			f.state.Backup = installTestState().Backup
			f.put(ledgerBinary, "ledger", 0o750)
			f.put(peer, "peer", 0o750)
			f.put(ledgerData+"/books.db", "shared data", 0o600)
			f.put(finalRecord, "done 41\n", 0o600)
			if test.second != "" {
				f.put(peerRecord, test.second, 0o600)
			}
			f.applyProtected()
			f.expectCalls("rm -r -f --one-file-system -- " + f.path(protectedAcme+"/data/.books.remove"))
			f.expectAbsent(ledgerData)
			f.expectAbsent(ledgerBinary)
			f.expectAbsent(peer)
			programs := f.report()[0].Programs
			if len(programs) != 2 || programs[0].Generation != 41 || programs[1].Generation != 42 ||
				programs[0].Reason != "" || programs[1].Reason != "" {
				t.Fatalf("removal reports = %+v", programs)
			}
			f.expectFile(finalRecord, "done 41\n", 0o600)
			if test.second != "" {
				f.expectFile(peerRecord, test.second, 0o600)
			}
		})
	}
}

func TestApplyHeldProgramDoesNotUseSharersResult(t *testing.T) {
	// R-7TUQ-56N4
	f := newProtectedFixture(t)
	const peer = protectedAcme + "/bin/peer"
	const peerRecord = linux.BackupDir + "/data-final/acme/peer"
	f.state.Accounts[0].Programs = []protocol.Program{
		{Name: "ledger", Data: "books", State: protocol.ProgramRemoving, Generation: 41},
		{Name: "peer", Data: "books", State: protocol.ProgramRemoving, Generation: 42},
	}
	f.state.Backup = installTestState().Backup
	f.state.Backup.Accounts = []protocol.AccountCredentials{{Account: "acme", Credentials: f.state.Backup.Host}}
	f.put(ledgerBinary, "ledger", 0o750)
	f.put(peer, "peer", 0o750)
	f.put(ledgerData+"/books.db", "shared data", 0o600)
	f.put(peerRecord, "done 42\n", 0o600)
	f.applyProtected()
	f.expectFile(ledgerBinary, "ledger", 0o750)
	f.expectAbsent(peer)
	f.expectAbsent(ledgerData)
	programs := f.report()[0].Programs
	if programs[0].Generation != 0 || programs[1].Generation != 42 || programs[1].Reason != "" {
		t.Fatalf("removal reports = %+v", programs)
	}
	f.applyProtected()
	f.expectAbsent(ledgerBinary)
	if ledger := f.report()[0].Programs[0]; ledger.Generation != 41 || ledger.Reason != "" {
		t.Fatalf("ledger did not converge after the data disappeared: %+v", ledger)
	}
}

func TestApplyPrunesOnlyDepartedProgramsDataFinals(t *testing.T) {
	// R-7TUQ-56N4
	f := newProtectedFixture(t)
	p := f.install()
	p.State = protocol.ProgramInstalled
	f.state.Accounts[0].Programs[0] = p
	dir := filepath.Dir(finalRecord)
	f.put(finalRecord, "done 41\n", 0o600)
	var stale []string
	for i := 0; i <= linux.ReadBatch; i++ {
		path := filepath.Join(dir, fmt.Sprintf("discarded-%d", i))
		f.put(path, "done 42\n", 0o600)
		stale = append(stale, path)
	}
	const otherAccount = linux.BackupDir + "/data-final/bravo/ledger"
	f.put(otherAccount, "done 43\n", 0o600)
	f.put(dir+"/subdir/contents", "keep directory", 0o600)
	if err := os.Symlink(f.path(otherAccount), f.path(dir+"/stale-link")); err != nil {
		t.Fatal(err)
	}
	f.applyProtected()
	for _, path := range stale {
		f.expectAbsent(path)
	}
	f.expectAbsent(dir + "/stale-link")
	f.expectFile(otherAccount, "done 43\n", 0o600)
	f.expectFile(dir+"/subdir/contents", "keep directory", 0o600)
	f.expectFile(finalRecord, "done 41\n", 0o600)
	f.state.Accounts[0].Programs = nil
	f.applyProtected()
	f.expectAbsent(finalRecord)
}

func programSharingData(p protocol.Program) protocol.Program {
	return protocol.Program{Name: "another", Data: p.Data, State: protocol.ProgramInstalled}
}

func TestApplyRemovesProtectedAccountAfterFinalAndBeforeOrdinaryFolder(t *testing.T) {
	// R-9ZWA-MI3K R-7V2M-IYDT
	f := newRemovalApplyFixture(t)
	a := &f.state.Accounts[0]
	a.ProtectedUID = f.gid + 100
	f.state.Backup = installTestState().Backup
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n_acme:x:%d:%d::/srv/protected/acme:/usr/sbin/nologin\n",
		f.gid, f.gid, a.ProtectedUID, a.ProtectedUID), 0o644)
	f.put("/etc/group", fmt.Sprintf("shell:x:990:\nacme:x:%d:\n_acme:x:%d:\nacme_stale:x:%d:\n", f.gid, a.ProtectedUID, a.ProtectedUID+1), 0o644)
	f.put(protectedAcme+"/data/books/keep", "protected", 0o600)
	f.put(removalFolder+"/keep", "ordinary", 0o600)
	f.put(protectedRecord, "old record", 0o600)
	f.put(finalRecord, "done 7\n", 0o600)
	const unrelatedFinal = linux.BackupDir + "/data-final/bravo/ledger"
	f.put(unrelatedFinal, "done 8\n", 0o600)
	if err := f.host.Apply(t.Context(), f.state); !errors.Is(err, machine.ErrRemovalPending) || !strings.Contains(err.Error(), a.Slug) {
		t.Fatalf("expected pending removal, got %v", err)
	}
	f.expectFile(protectedAcme+"/data/books/keep", "protected", 0o600)
	f.expectFile(removalFolder+"/keep", "ordinary", 0o600)
	f.expectFile(finalRecord, "done 7\n", 0o600)
	f.put(acmeRemovalRecord, fmt.Sprintf("done %d\n", a.GID), 0o600)
	stage := linux.ProtectedRoot + "/.acme.new"
	removing := linux.ProtectedRoot + "/.acme.remove"
	f.put(stage+"/old", "old", 0o600)
	f.put(removing+"/old", "old", 0o600)
	f.commands = nil
	f.apply(f.state)
	f.expectSelected(isAccountCleanup, f.rmCall(stage), f.rmCall(removing), f.rmCall(removing), f.rmCall(removalTree),
		"userdel acme", "groupdel acme", "groupdel acme_stale", "userdel _acme", "groupdel _acme",
		f.rmCall(protectedRecord), f.rmCall(filepath.Dir(finalRecord)), f.rmCall(acmeRemovalRecord))
	for _, path := range []string{protectedAcme, stage, removing, protectedRecord, filepath.Dir(finalRecord), removalFolder, acmeRemovalRecord} {
		f.expectAbsent(path)
	}
	f.expectFile(unrelatedFinal, "done 8\n", 0o600)
}

func TestApplyPreservesProtectedTreesForRemovedAccountWithoutProtectedUID(t *testing.T) {
	// R-9ZWA-MI3K R-7V2M-IYDT
	f := newRemovalApplyFixture(t)
	protectedUID := f.gid + 100
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n_acme:x:%d:%d::/srv/protected/acme:/usr/sbin/nologin\n",
		f.gid, f.gid, protectedUID, protectedUID), 0o644)
	f.put("/etc/group", fmt.Sprintf("shell:x:990:\nacme:x:%d:\n_acme:x:%d:\nacme_stale:x:%d:\n",
		f.gid, protectedUID, protectedUID+1), 0o644)
	f.put(removalFolder+"/keep", "ordinary", 0o600)
	protectedFiles := []string{
		protectedAcme + "/data/books/keep",
		linux.ProtectedRoot + "/.acme.new/keep",
		linux.ProtectedRoot + "/.acme.remove/keep",
		protectedRecord,
		finalRecord,
	}
	for _, path := range protectedFiles {
		f.put(path, "protected", 0o600)
	}
	f.apply(f.state)
	for _, path := range protectedFiles {
		f.expectFile(path, "protected", 0o600)
	}
	f.expectAbsent(removalFolder)
	f.expectSelected(isAccountCleanup, f.rmCall(removalTree), "userdel acme", "groupdel acme")
}

func TestApplyRemovesReleasedProtectedFolderAndPreservesForeignEntry(t *testing.T) {
	// R-9ZWA-MI3K
	t.Run("backup settings absent", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Accounts[0].ProtectedUID = f.gid + 100
		f.put(protectedAcme+"/keep", "protected", 0o600)
		f.put(removalFolder+"/keep", "ordinary", 0o600)
		f.apply(f.state)
		f.expectAbsent(protectedAcme)
		f.expectAbsent(removalFolder)
	})
	t.Run("foreign entry with backup configured", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Accounts[0].ProtectedUID = f.gid + 100
		f.state.Backup = installTestState().Backup
		f.put(linux.ProtectedRoot+"/outside/keep", "foreign", 0o600)
		if err := os.Symlink(f.path(linux.ProtectedRoot+"/outside"), f.path(protectedAcme)); err != nil {
			t.Fatal(err)
		}
		f.apply(f.state)
		if got, err := os.Readlink(f.path(protectedAcme)); err != nil || got != f.path(linux.ProtectedRoot+"/outside") {
			t.Fatalf("foreign protected entry = %q, %v", got, err)
		}
		f.expectFile(linux.ProtectedRoot+"/outside/keep", "foreign", 0o600)
		f.expectSelected(isAccountCleanup, "userdel acme", "groupdel acme")
	})
}

func TestApplyIgnoresOversizedAndMalformedProgramRecord(t *testing.T) {
	// R-9V0P-3F4S
	for _, input := range []string{
		"ledger 7 - - - - -\n" + strings.Repeat("x", linux.MaxCapture),
		"ledger 7 - - - - malformed\nwrong 9 - - - - -\n",
		"ledger 7 - - - - -",
	} {
		f := newProtectedFixture(t)
		p := f.install()
		invalid := p
		invalid.Name = "../invalid"
		f.state.Accounts[0].Programs = append(f.state.Accounts[0].Programs, invalid)
		f.put(protectedRecord, input, 0o600)
		f.applyProtected()
		got := f.report()[0].Programs
		if len(got) != 1 || got[0].Name != p.Name || got[0].Generation != p.Generation || got[0].Reason != "" {
			t.Fatalf("unexpected program reports %+v", got)
		}
		record, err := os.ReadFile(f.path(protectedRecord))
		if err != nil {
			t.Fatal(err)
		}
		fields := strings.Fields(string(record))
		if len(fields) != 7 || fields[0] != p.Name || fields[1] != "1" ||
			fields[2] != "-" || fields[3] != "7" || fields[6] != got[0].SHA256 ||
			strings.Count(string(record), "\n") != 1 || !strings.HasSuffix(string(record), "\n") {
			t.Fatalf("unexpected rewritten record %q", record)
		}
	}
}

func TestInspectDropsDigestsForProgramsItNoLongerReports(t *testing.T) {
	// R-YOBT-6MKO R-ALUH-IDG2
	f := newProtectedFixture(t)
	f.install()
	f.put(ledgerBinary, "aa", 0o750)
	before := f.stat(ledgerBinary)
	first := f.report()[0].Programs[0].SHA256
	f.put(ledgerBinary, "bb", 0o750)
	if err := os.Chtimes(f.path(ledgerBinary), before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if got := f.report()[0].Programs[0].SHA256; got != first {
		t.Fatalf("digest with matching file metadata = %s, want %s", got, first)
	}
	a := &f.state.Accounts[0]
	programs := a.Programs
	a.Programs = nil
	if got := f.report()[0].Programs; len(got) != 0 {
		t.Fatalf("unexpected programs %+v", got)
	}
	a.Programs = programs
	next := fmt.Sprintf("%x", sha256.Sum256([]byte("bb")))
	if got := f.report()[0].Programs[0].SHA256; got != next {
		t.Fatalf("digest after eviction = %s, want %s", got, next)
	}
}

func TestInspectReadsProtectedProgramsInOrder(t *testing.T) {
	// R-ALUH-IDG2
	f := newProtectedFixture(t)
	a := f.state.Accounts[0]
	a.Programs = []protocol.Program{{Name: "zulu"}, {Name: "ledger", Generation: 9}, {Name: "../invalid"}, {Name: "alpha"}}
	const ledgerBytes = "installed program"
	f.put(ledgerBinary, ledgerBytes, 0o750)
	info := f.stat(ledgerBinary)
	recorded := fmt.Sprintf("%x", sha256.Sum256([]byte("recorded content")))
	f.put(protectedRecord, fmt.Sprintf("ledger 7 %s %d %d %d %s\n",
		protocol.ReasonNoSource, info.Size(), info.ModTime().UnixNano(), info.Sys().(*syscall.Stat_t).Ino, recorded), 0o600)
	if err := os.Symlink(f.path(ledgerBinary), f.path(protectedAcme+"/bin/alpha")); err != nil {
		t.Fatal(err)
	}
	f.state.Accounts = []protocol.Account{
		{Slug: "zebra", GID: a.GID + 1, State: protocol.AccountActive, ProtectedUID: a.ProtectedUID + 1},
		{Slug: "legacy", GID: a.GID + 2, State: protocol.AccountActive},
		{Slug: "removed", GID: a.GID + 3, State: protocol.AccountRemoved, ProtectedUID: a.ProtectedUID + 3},
		a,
	}
	withoutAccounts := f.state
	withoutAccounts.Accounts = nil
	if _, err := linux.New(f.env).Inspect(t.Context(), withoutAccounts); err != nil {
		t.Fatal(err)
	}
	commandsWithoutProtected := f.commands
	f.commands = nil
	before := snapshotApplyHost(t, f.root)
	want := []protocol.Protected{
		{GID: a.GID, Programs: []protocol.ProgramReport{
			{Name: "alpha"},
			{Name: "ledger", Generation: 7, Reason: protocol.ReasonNoSource, SHA256: recorded},
			{Name: "zulu"},
		}},
		{GID: a.GID + 1},
	}
	if got := f.report(); !reflect.DeepEqual(got, want) {
		t.Fatalf("protected report = %+v, want %+v", got, want)
	}
	if !slices.Equal(f.commands, commandsWithoutProtected) || !reflect.DeepEqual(snapshotApplyHost(t, f.root), before) {
		t.Fatal("Inspect performed commands or changed host files for protected programs")
	}
	const changed = "updated program with a different size"
	f.put(ledgerBinary, changed, 0o750)
	want[0].Programs[1].SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(changed)))
	if got := f.report(); !reflect.DeepEqual(got, want) {
		t.Fatalf("protected report after metadata changed = %+v, want %+v", got, want)
	}
}

func TestApplyLeavesProtectedRootAbsentWithoutProtectedAccounts(t *testing.T) {
	// R-AI6S-D27Z R-AJEO-QTYO
	f := newProtectedFixture(t)
	f.backupDirs("/etc/profile.d")
	f.install()
	a := &f.state.Accounts[0]
	a.ProtectedUID = 0
	a.Groups[0].Members = []string{"bob"}
	f.applyProtected()
	f.expectAbsent(linux.ProtectedRoot)
	f.expectAbsent(protectedRecord)
	f.expectMode(linux.ProfilePath, 0o644)
	for _, call := range f.commands {
		if strings.Contains(call, "_acme") || strings.Contains(call, "acme_ledger") ||
			strings.Contains(call, f.path(linux.ProtectedRoot)) || strings.HasPrefix(call, "runuser ") {
			t.Errorf("account without a protected UID ran %q", call)
		}
	}
}

func TestApplyContinuesProtectedProgramsAfterRecordWriteFailure(t *testing.T) {
	// R-AI6S-D27Z R-9V0P-3F4S
	for _, recoverTarget := range []bool{false, true} {
		t.Run(fmt.Sprintf("target_recovers_%t", recoverTarget), func(t *testing.T) {
			f := newProtectedFixture(t)
			p := f.install()
			const sibling = "zebra"
			f.state.Accounts[0].Programs = append(f.state.Accounts[0].Programs, protocol.Program{
				Name: sibling, Data: sibling, Generation: 2, State: protocol.ProgramRemoving, Discard: true,
			})
			binary := protectedAcme + "/bin/" + sibling
			stage := protectedAcme + "/data/." + sibling + ".remove"
			f.put(binary, "installed", 0o750)
			f.put(protectedAcme+"/data/"+sibling+"/old", "archive", 0o600)
			f.extra = func(command linux.Command) (linux.Result, bool) {
				if command.Name == "mv" &&
					slices.Equal(command.Args, []string{"-T", "--", f.path(ledgerStage), f.path(ledgerBinary)}) {
					f.put(protectedRecord+"/blocker", "unrelated directory", 0o600)
				}
				if recoverTarget && command.Name == "rm" &&
					slices.Equal(command.Args, []string{"-r", "-f", "--one-file-system", "--", f.path(stage)}) {
					if err := os.RemoveAll(f.path(protectedRecord)); err != nil {
						t.Fatal(err)
					}
				}
				return linux.Result{}, false
			}
			f.applyProtected()
			f.expectFile(ledgerBinary, "program", 0o750)
			f.expectAbsent(binary)
			f.expectAbsent(stage)
			report := f.report()[0]
			if report.Reason != "" {
				t.Fatalf("program record failure affected the account: %+v", report)
			}
			lines := strings.Split(strings.TrimSuffix(f.diagnostic.String(), "\n"), "\n")
			prefix := "accountsd: " + linux.DiagProtected + ": acme: "
			if !strings.HasPrefix(lines[0], prefix+p.Name+": ") || !strings.Contains(lines[0], protectedRecord) {
				t.Fatalf("unexpected first diagnostic %q", lines[0])
			}
			if !recoverTarget {
				if len(lines) != 2 || !strings.HasPrefix(lines[1], prefix+sibling+": ") {
					t.Fatalf("unexpected diagnostics %q", lines)
				}
				f.expectFile(protectedRecord+"/blocker", "unrelated directory", 0o600)
				return
			}
			if len(lines) != 1 {
				t.Fatalf("unexpected diagnostics %q", lines)
			}
			want := []protocol.ProgramReport{
				{Name: p.Name, Generation: p.Generation, Reason: protocol.ReasonFailed, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("program")))},
				{Name: sibling, Generation: 2},
			}
			if !slices.Equal(report.Programs, want) {
				t.Fatalf("program reports %+v, want %+v", report.Programs, want)
			}
			record, err := os.ReadFile(f.path(protectedRecord))
			if err != nil {
				t.Fatal(err)
			}
			info := f.stat(ledgerBinary)
			inode := info.Sys().(*syscall.Stat_t).Ino
			first := fmt.Sprintf("%s %d %s %d %d %d %s\n", p.Name, p.Generation, protocol.ReasonFailed,
				info.Size(), info.ModTime().UnixNano(), inode, want[0].SHA256)
			if !strings.HasPrefix(string(record), first) {
				t.Fatalf("recovered record lost installed metadata: %q, want first line %q", record, first)
			}
		})
	}
}

func TestApplyDoesNotRepairMetadataThroughHardLinkedProgram(t *testing.T) {
	// R-YI8B-9RV7 R-AI6S-D27Z
	f := newProtectedFixture(t)
	p := f.install()
	p.State = protocol.ProgramInstalled
	f.state.Accounts[0].Programs[0] = p
	other := ledgerData + "/linked"
	f.put(other, "existing data", 0o600)
	if err := os.MkdirAll(f.path(filepath.Dir(ledgerBinary)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f.path(other), f.path(ledgerBinary)); err != nil {
		t.Fatal(err)
	}
	before := f.stat(other)
	f.applyProtected()
	for _, call := range f.commands {
		if strings.HasSuffix(call, " "+f.path(ledgerBinary)) {
			t.Fatalf("repaired shared inode through %q", call)
		}
	}
	assertUnchanged(t, f.path(other), before)
	f.expectFile(other, "existing data", 0o600)
	f.expectFile(ledgerBinary, "existing data", 0o600)
	if report := f.report()[0]; report.Reason != protocol.ReasonFailed {
		t.Fatalf("expected a protected folder repair failure, got %+v", report)
	}
}
