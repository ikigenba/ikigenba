package linux_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const (
	removalFolder = "/srv/acme"
	removalStage  = "/srv/.acme.seed"
	removalTree   = "/srv/.acme.remove"
	removalMail   = "/var/spool/mail/acme"
)

type removalApplyFixture struct {
	*hardeningFixture
	state    protocol.DesiredState
	gid      int64
	rm       func(path string) (linux.Result, error)
	gitQuery string
	gitUnset string
}

func newRemovalApplyFixture(t *testing.T) *removalApplyFixture {
	t.Helper()
	if os.Getuid() != os.Getgid() || os.Getuid() < 1000 {
		t.Fatal("account removal tests require matching non-system user and group IDs")
	}
	f := &removalApplyFixture{hardeningFixture: newHardeningFixture(t), gid: int64(os.Getgid())}
	if err := os.Mkdir(f.path("/srv"), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	f.state = protocol.DesiredState{
		Host: "host01", DataVolume: "vol-12345678",
		Accounts: []protocol.Account{{Slug: "acme", GID: f.gid, State: protocol.AccountRemoved}},
	}
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n", f.gid, f.gid), 0o644)
	f.put("/etc/group", fmt.Sprintf("shell:x:990:\nacme:x:%d:\n", f.gid), 0o644)
	git := "git config --file " + f.path("/etc/gitconfig")
	f.gitQuery = git + " --get-all safe.directory"
	f.gitUnset = git + " --fixed-value --unset-all safe.directory /srv/acme"
	base := f.env.Execute
	f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
		if c.Name != "rm" {
			return base(ctx, c)
		}
		f.commands = append(f.commands, "rm "+strings.Join(c.Args, " "))
		if len(c.Args) != 5 || !slices.Equal(c.Args[:4], []string{"-r", "-f", "--one-file-system", "--"}) ||
			!strings.HasPrefix(c.Args[4], f.root+"/") || filepath.Clean(c.Args[4]) != c.Args[4] {
			t.Fatalf("unexpected rm invocation: %q", c.Args)
		}
		path := strings.TrimPrefix(c.Args[4], f.root)
		if path == removalFolder {
			t.Fatalf("rm used the live folder path: %s", path)
		}
		if f.rm != nil {
			return f.rm(path)
		}
		return f.remove(path)
	}
	f.host = linux.New(f.env)
	return f
}

func (f *removalApplyFixture) remove(path string) (linux.Result, error) {
	f.t.Helper()
	root, err := os.OpenRoot(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(strings.TrimPrefix(path, "/")); err != nil {
		f.t.Fatal(err)
	}
	return linux.Result{}, nil
}

func (f *removalApplyFixture) rmCall(path string) string {
	return "rm -r -f --one-file-system -- " + f.path(path)
}

func (f *removalApplyFixture) expectSelected(accept func(string) bool, want ...string) {
	f.t.Helper()
	var got []string
	for _, call := range f.commands {
		if accept(call) {
			got = append(got, call)
		}
	}
	if !slices.Equal(got, want) {
		f.t.Fatalf("selected commands = %q, want %q", got, want)
	}
}

func isAccountCleanup(call string) bool {
	if strings.HasSuffix(call, " --get-all safe.directory") {
		return false
	}
	for _, prefix := range []string{"rm ", "userdel ", "groupdel ", "loginctl ", "git config "} {
		if strings.HasPrefix(call, prefix) {
			return true
		}
	}
	return false
}

func TestApplyRemovalStopsUnitsBeforeOtherWork(t *testing.T) {
	// R-UBO2-9HEQ
	for _, tc := range []struct {
		name, slice, stream   string
		stopSlice, stopStream bool
	}{
		{name: "stopped", slice: "inactive\n", stream: "failed\n"},
		{name: "starting or stopping", slice: "activating\n", stream: "deactivating\n", stopSlice: true, stopStream: true},
		{name: "imprecise output", slice: "inactive\n\n", stream: "failed", stopSlice: true, stopStream: true},
		{name: "case or empty", slice: "Inactive\n", stream: "", stopSlice: true, stopStream: true},
		{name: "active", slice: "active\n", stream: "inactive\n", stopSlice: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			f.put(removalFolder+"/file", "original", 0o600)
			unit := linux.AccountSlice("acme")
			stream := "accountsd-litestream@acme.service"
			sliceQuery := "systemctl is-active " + unit
			streamQuery := "systemctl is-active " + stream
			f.answer = func(call string) (linux.Result, bool) {
				switch call {
				case sliceQuery:
					return linux.Result{ExitCode: 9, Stdout: []byte(tc.slice)}, true
				case streamQuery:
					return linux.Result{ExitCode: 0, Stdout: []byte(tc.stream)}, true
				default:
					return linux.Result{}, false
				}
			}
			expected := []string{sliceQuery}
			if tc.stopSlice {
				expected = append(expected, "systemctl stop "+unit)
			}
			expected = append(expected, streamQuery)
			if tc.stopStream {
				expected = append(expected, "systemctl stop "+stream)
			}
			f.apply(f.state)
			if !slices.Equal(f.commands[:min(len(f.commands), len(expected))], expected) {
				t.Fatalf("Apply began with %q, want %q", f.commands, expected)
			}
			f.expectSelected(func(call string) bool {
				return call == sliceQuery || call == streamQuery || call == "systemctl stop "+unit || call == "systemctl stop "+stream
			}, expected...)
			f.expectAbsent(removalFolder)
		})
	}
}

func TestApplyRemovesAccountResidueInOrder(t *testing.T) {
	// R-WTYF-EALH R-WXM4-JLTK
	f := newRemovalApplyFixture(t)
	f.state.Users = []protocol.User{{Name: "bob", Account: "acme", UID: f.gid + 1, State: protocol.UserDeleted}}
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\nbob:x:%d:%d::/home/bob:/bin/bash\n",
		f.gid, f.gid, f.gid+1, f.gid+1), 0o644)
	paths := []string{
		linux.BackupDir + "/acme.yml", linux.BackupDir + "/acme.env",
		linux.BackupDir + "/meta/acme", linux.BackupDir + "/manifest/acme",
		linux.ResticCache + "/acme", removalMail, acmeRemovalRecord,
	}
	f.put(removalStage+"/stale", "interrupted seed", 0o600)
	f.put(removalTree+"/stale", "interrupted removal", 0o600)
	f.put(removalFolder+"/content", "live folder", 0o600)
	f.put("/fixture/keep", "outside the account", 0o600)
	for _, path := range paths {
		f.put(path, "leftover", 0o600)
	}
	if err := os.Symlink(f.path("/fixture/keep"), f.path(removalFolder+"/link")); err != nil {
		t.Fatal(err)
	}
	f.answer = func(call string) (linux.Result, bool) {
		return hostAnswer("/srv/acme\n/srv/acme/repos/*\n"), call == f.gitQuery
	}
	f.rm = func(path string) (linux.Result, error) {
		if path == removalTree {
			if _, err := os.Lstat(f.path(path + "/stale")); errors.Is(err, fs.ErrNotExist) {
				f.expectAbsent(removalFolder)
				f.expectFile(path+"/content", "live folder", 0o600)
			}
		}
		return f.remove(path)
	}
	f.apply(f.state)
	want := []string{
		"userdel --remove bob",
		f.rmCall(removalStage), f.rmCall(removalTree), f.rmCall(removalTree),
		"userdel acme", "groupdel acme", f.gitUnset, f.gitUnset + "/repos/*",
	}
	for _, path := range paths {
		want = append(want, f.rmCall(path))
		f.expectAbsent(path)
	}
	f.expectSelected(isAccountCleanup, want...)
	f.expectAbsent(removalFolder)
	f.expectAbsent(removalStage)
	f.expectAbsent(removalTree)
	f.expectFile("/fixture/keep", "outside the account", 0o600)
}

func TestApplyRemovalLeavesForeignEntry(t *testing.T) {
	// R-WTYF-EALH
	for _, kind := range []string{"file", "directory", "link"} {
		t.Run(kind, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			f.state.Accounts[0].GID++
			f.put("/fixture/keep", "outside the account", 0o600)
			switch kind {
			case "file":
				f.put(removalFolder, "untouched", 0o601)
			case "directory":
				f.put(removalFolder+"/file", "untouched", 0o601)
			case "link":
				f.state.Accounts[0].GID = f.gid
				if err := os.MkdirAll(f.path("/srv"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(f.path("/fixture"), f.path(removalFolder)); err != nil {
					t.Fatal(err)
				}
			}
			f.put(removalMail, "to remove", 0o600)
			f.answer = func(call string) (linux.Result, bool) {
				return hostAnswer("/srv/acme\n"), call == f.gitQuery
			}
			before, err := os.Lstat(f.path(removalFolder))
			if err != nil {
				t.Fatal(err)
			}
			f.apply(f.state)
			after, err := os.Lstat(f.path(removalFolder))
			if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
				t.Fatalf("%s changed during removal: %v, %v", kind, after, err)
			}
			switch kind {
			case "file":
				f.expectFile(removalFolder, "untouched", 0o601)
			case "directory":
				f.expectFile(removalFolder+"/file", "untouched", 0o601)
			case "link":
				if link, err := os.Readlink(f.path(removalFolder)); link != f.path("/fixture") || err != nil {
					t.Fatalf("link changed: %q, %v", link, err)
				}
			}
			f.expectFile("/fixture/keep", "outside the account", 0o600)
			f.expectAbsent(removalMail)
			f.expectSelected(isAccountCleanup, "userdel acme", "groupdel acme", f.gitUnset, f.rmCall(removalMail))
		})
	}
}

func TestApplyReassignsDeletedUsersFilesOutsideForeignRemovedFolder(t *testing.T) {
	// R-WTYF-EALH
	f := newRemovalApplyFixture(t)
	f.state.Accounts[0].GID = f.gid + 1
	f.state.Users = []protocol.User{{Account: "other", Name: "bob", UID: f.gid, State: protocol.UserDeleted}}
	f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\nbob:x:%d:%d::/home/bob:/bin/bash\n",
		f.gid+1, f.gid+1, f.gid, f.gid), 0o644)
	f.put("/etc/group", fmt.Sprintf("shell:x:990:bob\nacme:x:%d:\nbob:x:%d:\n", f.gid+1, f.gid), 0o644)
	const notes = removalFolder + "/private/notes"
	const elsewhere = "/srv/incoming"
	f.put(notes, "foreign placement", 0o600)
	f.put(elsewhere, "reassign this file", 0o600)
	f.put(removalMail, "remove this account's mail", 0o600)
	protected := []string{removalFolder, removalFolder + "/private", notes}
	before := make(map[string]fs.FileInfo, len(protected))
	for _, path := range protected {
		before[path] = f.stat(path)
	}
	f.observe = func(c linux.Command) {
		if c.Name != "chown" {
			return
		}
		for _, arg := range c.Args {
			if arg == f.path(removalFolder) || strings.HasPrefix(arg, f.path(removalFolder)+"/") {
				t.Fatalf("chown reached a foreign removed folder: %q", c.Args)
			}
		}
	}
	f.apply(f.state)
	f.expectSelected(func(call string) bool {
		return strings.HasPrefix(call, "chown --no-dereference root -- ") || isAccountCleanup(call)
	}, "chown --no-dereference root -- "+f.path(elsewhere), "userdel --remove bob", "groupdel bob",
		"userdel acme", "groupdel acme", f.rmCall(removalMail))
	for _, path := range protected {
		info := f.stat(path)
		oldStat := before[path].Sys().(*syscall.Stat_t)
		newStat := info.Sys().(*syscall.Stat_t)
		if !os.SameFile(before[path], info) || info.Mode() != before[path].Mode() ||
			oldStat.Uid != newStat.Uid || oldStat.Gid != newStat.Gid {
			t.Fatalf("foreign entry %s changed during Apply", path)
		}
	}
	f.expectFile(notes, "foreign placement", 0o600)
	f.expectAbsent(removalTree)
	f.expectAbsent(removalMail)
}

func TestApplyChecksRemovedFolderBeforeHandlingUsers(t *testing.T) {
	// R-WTYF-EALH
	f := newRemovalApplyFixture(t)
	if err := os.Remove(f.path("/srv")); err != nil {
		t.Fatal(err)
	}
	f.put("/srv", "not a directory", 0o600)
	f.state.Users = []protocol.User{{Account: "other", Name: "bob", UID: f.gid + 1, State: protocol.UserDeleted}}
	const keys = linux.KeysDir + "/bob"
	f.put(keys, "previous keys", 0o600)
	err := f.host.Apply(t.Context(), f.state)
	if !errors.Is(err, syscall.ENOTDIR) || !strings.Contains(err.Error(), removalFolder) {
		t.Fatalf("Apply = %v, want a filesystem failure naming %s", err, removalFolder)
	}
	f.expectFile(keys, "previous keys", 0o600)
}

func TestApplyRemovalRetriesFailedTreeAndContinues(t *testing.T) {
	// R-WTYF-EALH R-WV6B-S2C6
	launchErr := errors.New("could not start fake rm")
	for _, tc := range []struct {
		name   string
		result linux.Result
		err    error
	}{
		{name: "exit status", result: linux.Result{ExitCode: 7, Stdout: []byte("output"), Stderr: []byte("unfinished tree")}},
		{name: "launch failure", result: linux.Result{Stderr: []byte("launch diagnostic")}, err: launchErr},
		{name: "surviving entry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: "other", GID: f.gid + 1, State: protocol.AccountRemoved})
			f.put(removalFolder+"/closed/file", "unreadable before rm", 0o600)
			f.setMode(removalFolder+"/closed", 0)
			root, err := os.OpenRoot(f.root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = root.Chmod(strings.TrimPrefix(removalFolder+"/closed", "/"), 0o700)
				_ = root.Chmod(strings.TrimPrefix(removalTree+"/closed", "/"), 0o700)
				_ = root.Close()
			})
			f.put(removalMail, "leave until retry", 0o600)
			f.put("/var/spool/mail/other", "following removal", 0o600)
			f.put("/etc/accountsd.env", "isolation", 0o666)
			f.answer = func(call string) (linux.Result, bool) {
				return hostAnswer("/srv/acme\n/srv/acme/repos/*\n/srv/other\n/srv/other/repos/*\n"), call == f.gitQuery
			}
			failing := true
			f.rm = func(path string) (linux.Result, error) {
				if path == removalTree {
					f.expectAbsent(removalFolder)
					f.expectMode(path+"/closed", 0)
					if failing {
						return tc.result, tc.err
					}
					f.setMode(path+"/closed", 0o700)
					f.expectFile(path+"/closed/file", "unreadable before rm", 0o600)
				}
				return f.remove(path)
			}
			err = f.host.Apply(t.Context(), f.state)
			var command *linux.CommandError
			if tc.result.ExitCode != 0 || tc.err != nil {
				if !errors.As(err, &command) || command.Label != "rm" || !reflect.DeepEqual(command.Result, tc.result) ||
					(tc.err != nil && !errors.Is(err, tc.err)) {
					t.Fatalf("rm failure = %v, want result %+v and cause %v", err, tc.result, tc.err)
				}
			} else if err == nil || errors.As(err, &command) || !strings.Contains(err.Error(), removalTree) {
				t.Fatalf("rm left its argument present: %v", err)
			}
			f.expectAbsent(removalFolder)
			f.expectFile(removalMail, "leave until retry", 0o600)
			f.expectAbsent("/var/spool/mail/other")
			if !slices.Contains(f.commands, "chown --no-dereference root:root "+f.path("/etc/accountsd.env")) {
				t.Fatal("isolation did not run after rm failure")
			}
			otherUnset := strings.ReplaceAll(f.gitUnset, "/srv/acme", "/srv/other")
			f.expectSelected(isAccountCleanup, f.rmCall(removalTree), otherUnset, otherUnset+"/repos/*", f.rmCall("/var/spool/mail/other"))
			failing = false
			f.commands = nil
			f.state.Accounts = f.state.Accounts[:1]
			f.apply(f.state)
			f.expectSelected(isAccountCleanup, f.rmCall(removalTree), "userdel acme", "groupdel acme", f.gitUnset, f.gitUnset+"/repos/*", f.rmCall(removalMail))
			f.expectAbsent(removalTree)
			f.expectAbsent(removalMail)
		})
	}
}

func TestApplyRemovalFinalRecord(t *testing.T) {
	// R-WWE8-5U2V
	for _, kind := range []string{
		"missing", "wrong ID", "failed", "wrong failure ID", "symlink", "parent symlink", "extra bytes", "no newline",
		"oversized", "done", "no backups", "invalid bucket", "invalid region", "invalid interval",
	} {
		t.Run(kind, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			f.state.Backup = installTestState().Backup
			f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: "other", GID: f.gid + 1, State: protocol.AccountRemoved})
			f.state.Users = []protocol.User{{Account: "other", Name: "ellen", UID: f.gid + 2, State: protocol.UserDeleted}}
			f.put(linux.KeysDir+"/ellen", "old authorized key", 0o600)
			f.put(removalFolder+"/keep", "pending backup", 0o600)
			f.put(removalMail, "mail", 0o600)
			f.put("/var/spool/mail/other", "other mail", 0o600)
			record := fmt.Sprintf("done %d\n", f.gid)
			const detail = "unable to read the repository"
			held := true
			switch kind {
			case "wrong ID":
				f.put(acmeRemovalRecord, fmt.Sprintf("done %d\n", f.gid+1), 0o600)
			case "failed":
				f.put(acmeRemovalRecord, fmt.Sprintf("failed %d %s\n", f.gid, detail), 0o600)
			case "wrong failure ID":
				f.put(acmeRemovalRecord, fmt.Sprintf("failed %d %s\n", f.gid+1, detail), 0o600)
			case "symlink":
				f.put("/fixture/final", record, 0o600)
				f.put(linux.BackupDir+"/removed/parent", "", 0o600)
				if err := os.Symlink(f.path("/fixture/final"), f.path(acmeRemovalRecord)); err != nil {
					t.Fatal(err)
				}
			case "parent symlink":
				f.put("/fixture/acme", record, 0o600)
				f.put(linux.BackupDir+"/parent", "", 0o600)
				if err := os.Symlink(f.path("/fixture"), f.path(linux.BackupDir+"/removed")); err != nil {
					t.Fatal(err)
				}
			case "extra bytes":
				f.put(acmeRemovalRecord, record+"\n", 0o600)
			case "no newline":
				f.put(acmeRemovalRecord, strings.TrimSuffix(record, "\n"), 0o600)
			case "oversized":
				f.put(acmeRemovalRecord, record+strings.Repeat("x", linux.MaxCapture), 0o600)
			case "done":
				f.put(acmeRemovalRecord, record, 0o600)
				held = false
			case "no backups":
				f.state.Backup = nil
				held = false
			case "invalid bucket":
				f.state.Backup.Bucket = "InvalidBucket"
				held = false
			case "invalid region":
				f.state.Backup.Region = "test region"
				held = false
			case "invalid interval":
				f.state.Backup.Settings.EveryMinutes = 0
				held = false
			}
			err := f.host.Apply(t.Context(), f.state)
			f.expectAbsent("/var/spool/mail/other")
			f.expectAbsent(linux.KeysDir + "/ellen")
			if !held {
				if err != nil {
					t.Fatal(err)
				}
				f.expectAbsent(removalFolder)
				f.expectAbsent(removalMail)
				f.expectAbsent(acmeRemovalRecord)
				return
			}
			if !errors.Is(err, machine.ErrRemovalPending) || !strings.Contains(err.Error(), "acme") ||
				strings.Contains(err.Error(), detail) != (kind == "failed") {
				t.Fatalf("%s final: %v", kind, err)
			}
			f.expectFile(removalFolder+"/keep", "pending backup", 0o600)
			f.expectFile(removalMail, "mail", 0o600)
			f.expectAbsent(removalTree)
			f.forbidCalls("userdel acme", "groupdel acme", f.gitUnset)

			// A later Apply sees the completed final, even on the same Host instance.
			if kind == "symlink" {
				if err := os.Remove(f.path(acmeRemovalRecord)); err != nil {
					t.Fatal(err)
				}
				f.expectFile("/fixture/final", record, 0o600)
			}
			if kind == "parent symlink" {
				if err := os.Remove(f.path(linux.BackupDir + "/removed")); err != nil {
					t.Fatal(err)
				}
				f.expectFile("/fixture/acme", record, 0o600)
			}
			f.put(acmeRemovalRecord, record, 0o600)
			f.apply(f.state)
			f.expectAbsent(removalFolder)
			f.expectAbsent(removalMail)
			f.expectAbsent(acmeRemovalRecord)
		})
	}
}

func TestApplyRemovalSafeDirectories(t *testing.T) {
	// R-WIZB-YCX8
	t.Run("one lookup for all accounts", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Backup = installTestState().Backup
		f.state.Accounts = append(f.state.Accounts,
			protocol.Account{Slug: "removed-both", GID: f.gid + 1, State: protocol.AccountRemoved},
			protocol.Account{Slug: "absent", GID: f.gid + 2, State: protocol.AccountRemoved},
			protocol.Account{Slug: "host-needed", GID: f.gid + 3, State: protocol.AccountActive},
			protocol.Account{Slug: "repos-needed", GID: f.gid + 4, State: protocol.AccountActive},
			protocol.Account{Slug: "repos-only", GID: f.gid + 5, State: protocol.AccountRemoved},
			protocol.Account{Slug: "settled", GID: f.gid + 6, State: protocol.AccountActive},
		)
		f.put(removalFolder+"/keep", "waiting for final", 0o600)
		const unrelated = "[user]\n\tname = Local Operator\n"
		f.put("/etc/gitconfig", unrelated, 0o644)
		configPath := f.path("/etc/gitconfig")
		base := f.env.Execute
		f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
			if c.Name != "git" || !slices.Equal(c.Args, []string{"config", "--file", configPath, "--get-all", "safe.directory"}) {
				return base(ctx, c)
			}
			f.commands = append(f.commands, f.gitQuery)
			if c.Stdout == nil {
				t.Fatal("Git trust query did not stream stdout")
			}
			for _, chunk := range []string{
				"/srv/acme\n/srv/acme/repos/*\n/srv/removed-both\n/srv/removed-both\n/srv/removed-both/repos/",
				"*\n/srv/absent-child\n/srv/absent/repos/other\n/srv/host-needed/",
				"repos/*\n/srv/repos-needed\n/srv/repos-needed/repos/*", // A matching prefix of an oversized line.
				strings.Repeat("x", 2*linux.MaxCapture),
				"\n/srv/repos-only/repos/*\n/srv/settled\n/srv/settled/repos/*\n",
			} {
				if _, err := io.WriteString(c.Stdout, chunk); err != nil {
					t.Fatal(err)
				}
			}
			return linux.Result{}, nil
		}
		f.host = linux.New(f.env)
		err := f.host.Apply(t.Context(), f.state)
		if !errors.Is(err, machine.ErrRemovalPending) {
			t.Fatal(err)
		}
		git := "git config --file " + configPath
		f.expectSelected(func(call string) bool { return strings.Contains(call, configPath) },
			f.gitQuery,
			git+" --add safe.directory /srv/host-needed",
			git+" --add safe.directory /srv/repos-needed/repos/*",
			git+" --fixed-value --unset-all safe.directory /srv/removed-both",
			git+" --fixed-value --unset-all safe.directory /srv/removed-both/repos/*",
			git+" --fixed-value --unset-all safe.directory /srv/repos-only/repos/*")
		f.expectFile("/etc/gitconfig", unrelated, 0o644)
		f.expectFile(removalFolder+"/keep", "waiting for final", 0o600)
	})
	t.Run("no accounts", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Accounts = nil
		f.apply(f.state)
		f.forbidCalls("git config ")
	})
	t.Run("missing setting and repeat", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Accounts[0].State = protocol.AccountActive
		f.put(removalFolder+"/.git/config", "existing repository", 0o600)
		f.answer = func(call string) (linux.Result, bool) {
			return linux.Result{ExitCode: 1}, call == f.gitQuery
		}
		f.apply(f.state)
		git := "git config --file " + f.path("/etc/gitconfig")
		isGitConfig := func(call string) bool { return strings.HasPrefix(call, "git config ") }
		f.expectSelected(isGitConfig, f.gitQuery, git+" --add safe.directory /srv/acme", git+" --add safe.directory /srv/acme/repos/*")
		f.commands = nil
		f.answer = func(call string) (linux.Result, bool) {
			return hostAnswer("/srv/acme\n/srv/acme/repos/*\n"), call == f.gitQuery
		}
		f.apply(f.state)
		f.expectSelected(isGitConfig, f.gitQuery)
	})
	t.Run("unset must succeed", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.put(removalMail, "kept after error", 0o600)
		unsetRepos := f.gitUnset + "/repos/*"
		f.answer = func(call string) (linux.Result, bool) {
			switch call {
			case f.gitQuery:
				return hostAnswer("/srv/acme\n/srv/acme/repos/*\n"), true
			case unsetRepos:
				return linux.Result{ExitCode: 1}, true
			default:
				return linux.Result{}, false
			}
		}
		err := f.host.Apply(t.Context(), f.state)
		var command *linux.CommandError
		if !errors.As(err, &command) || command.Label != "git" || command.Result.ExitCode != 1 {
			t.Fatalf("Apply = %v, want git unset exit status 1", err)
		}
		isGitConfig := func(call string) bool { return strings.HasPrefix(call, "git config ") }
		f.expectSelected(isGitConfig, f.gitQuery, f.gitUnset, unsetRepos)
		f.expectFile(removalMail, "kept after error", 0o600)
		f.commands = nil
		f.answer = func(call string) (linux.Result, bool) {
			return hostAnswer("/srv/acme/repos/*\n"), call == f.gitQuery
		}
		f.apply(f.state)
		f.expectSelected(isGitConfig, f.gitQuery, unsetRepos)
		f.expectAbsent(removalMail)
	})
}

func TestApplyRemovalDisablesLingerBeforeDeletingUsers(t *testing.T) {
	// R-UHRK-6C47
	for _, kind := range []string{"file", "dangling link", "no linger", "no user", "failure"} {
		t.Run(kind, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			const linger = "/var/lib/systemd/linger/alice"
			f.state.Accounts = nil
			f.state.Users = []protocol.User{{Name: "alice", UID: f.gid + 1, State: protocol.UserDeleted}}
			if kind != "no user" {
				f.put("/etc/passwd", fmt.Sprintf("alice:x:%d:%d::/home/alice:/bin/bash\n", f.gid+1, f.gid+1), 0o644)
			}
			switch kind {
			case "file", "no user", "failure":
				f.put(linger, "", 0o600)
			case "dangling link":
				f.put("/var/lib/systemd/linger/parent", "", 0o600)
				if err := os.Symlink(f.path("/fixture/not-there"), f.path(linger)); err != nil {
					t.Fatal(err)
				}
			}
			const disable = "loginctl disable-linger alice"
			const del = "userdel --remove alice"
			selectLinger := func(call string) bool {
				return strings.HasPrefix(call, "loginctl ") || strings.HasPrefix(call, "userdel ")
			}
			if kind == "failure" {
				f.answer = func(call string) (linux.Result, bool) {
					return linux.Result{ExitCode: 7}, call == disable
				}
				f.applyFails(f.state, disable, "loginctl")
				f.expectSelected(selectLinger, disable)
				return
			}
			f.apply(f.state)
			switch kind {
			case "no user":
				f.expectSelected(selectLinger)
			case "no linger":
				f.expectSelected(selectLinger, del)
			default:
				f.expectSelected(selectLinger, disable, del)
			}
		})
	}
}

func TestApplyRemovalJoinsAccountAndOtherErrors(t *testing.T) {
	// R-WYU0-XDK9
	t.Run("folder refusal, removal holds, and command failure", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Backup = installTestState().Backup
		f.state.Accounts = append(f.state.Accounts,
			protocol.Account{Slug: "foreign", GID: f.gid + 1, State: protocol.AccountActive},
			protocol.Account{Slug: "stuck", GID: f.gid + 2, State: protocol.AccountRemoved},
		)
		f.put("/srv/foreign/data", "different owner", 0o600)
		f.put(removalFolder+"/keep", "waiting for final", 0o600)
		f.put("/srv/.stuck.seed/data", "not removed", 0o600)
		f.put("/etc/accountsd.env", "isolation", 0o666)
		commandCause := errors.New("could not launch fake chown")
		rmCause := errors.New("could not launch fake rm")
		base := f.env.Execute
		f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
			result, err := base(ctx, c)
			if c.Name == "chown" && slices.Contains(c.Args, f.path("/etc/accountsd.env")) {
				return result, commandCause
			}
			return result, err
		}
		f.host = linux.New(f.env)
		f.rm = func(path string) (linux.Result, error) {
			if path != "/srv/.stuck.seed" {
				t.Fatalf("unexpected removal: %s", path)
			}
			return linux.Result{}, rmCause
		}
		err := f.host.Apply(t.Context(), f.state)
		var command *linux.CommandError
		if !errors.Is(err, machine.ErrFolderTaken) || !errors.Is(err, machine.ErrRemovalPending) ||
			!errors.Is(err, commandCause) || !errors.Is(err, rmCause) || !errors.As(err, &command) {
			t.Fatalf("combined error lost a cause: %v", err)
		}
	})
	t.Run("clone failure", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Backup = installTestState().Backup
		f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: "added", GID: f.gid + 1, State: protocol.AccountActive})
		f.put(removalFolder+"/keep", "waiting for final", 0o600)
		f.clone = func(_ context.Context, step string, _ linux.Command) (linux.Result, error) {
			if step != "clone" {
				t.Fatalf("command after failed clone: %s", step)
			}
			return linux.Result{ExitCode: 7}, nil
		}
		err := f.host.Apply(t.Context(), f.state)
		var clone *linux.TemplateError
		if !errors.Is(err, machine.ErrRemovalPending) || !errors.As(err, &clone) {
			t.Fatalf("combined error lost the pending final or failed clone: %v", err)
		}
	})
	t.Run("clone cleanup failure", func(t *testing.T) {
		f := newRemovalApplyFixture(t)
		f.state.Backup = installTestState().Backup
		f.put(removalFolder+"/keep", "waiting for final", 0o600)
		f.put(linux.CloneDir+"/private/keep", "retained", 0o600)
		f.setMode(linux.CloneDir+"/private", 0)
		t.Cleanup(func() { f.setMode(linux.CloneDir+"/private", 0o700) })
		err := f.host.Apply(t.Context(), f.state)
		var pathError *fs.PathError
		if !errors.Is(err, machine.ErrRemovalPending) || !errors.Is(err, fs.ErrPermission) ||
			!errors.As(err, &pathError) || !strings.Contains(err.Error(), linux.CloneDir) {
			t.Fatalf("combined error lost the pending final or failed cleanup: %v", err)
		}
	})
}

func TestApplyRemovesProtectedIdentitiesAfterAccountRemoval(t *testing.T) {
	// R-YV4E-CJ35 R-X19T-OX1N
	for _, scenario := range []string{
		"released", "pending final", "protected userdel failed", "protected groupdel failed",
		"protected group used", "foreign protected uid", "foreign protected gid", "protected group already gone",
	} {
		t.Run(scenario, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			f.putPackageStamps(f.env.Now())
			f.state.Accounts[0].ProtectedUID = 23001
			f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: "bravo", GID: 23002, ProtectedUID: 23003, State: protocol.AccountRemoved})
			uid, gid := 23001, 23001
			if scenario == "foreign protected uid" {
				uid = 23005
			}
			if scenario == "foreign protected gid" {
				gid = 23005
			}
			passwd := fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n", f.gid, f.gid)
			other := "ordinary:x:23007:23007::/home/ordinary:/bin/bash\n"
			if scenario == "protected group used" {
				other = "ordinary:x:23007:23001::/home/ordinary:/bin/bash\n"
			}
			protectedAcme := fmt.Sprintf("_acme:x:%d:23001::/srv/acme:/usr/sbin/nologin\n", uid)
			protectedBravo := "_bravo:x:23003:23003::/srv/bravo:/usr/sbin/nologin\n"
			f.put("/etc/passwd", passwd+protectedAcme+protectedBravo+other, 0o644)
			groups := fmt.Sprintf("shell:x:990:\nacme:x:%d:\n_acme:x:%d:\n_bravo:x:23003:\nacme_legacy:x:23008:\n", f.gid, gid)
			f.put("/etc/group", groups, 0o644)
			f.put(removalFolder+"/bin/program", "protected program", 0o600)
			f.put(removalFolder+"/data/program/file", "protected data", 0o600)
			f.put(removalMail, "mail spool", 0o600)
			var diagnostics strings.Builder
			f.env.Stderr = &diagnostics
			f.host = linux.New(f.env)
			f.answer = func(call string) (linux.Result, bool) {
				switch call {
				case "userdel acme":
					f.expectAbsent(removalFolder)
					f.put("/etc/passwd", protectedAcme+protectedBravo+other, 0o644)
				case "userdel _acme":
					f.expectAbsent(removalMail)
					if scenario == "protected userdel failed" {
						return linux.Result{ExitCode: 1}, true
					}
					f.put("/etc/passwd", protectedBravo+other, 0o644)
					if scenario == "protected group already gone" {
						f.put("/etc/group", strings.Replace(groups, fmt.Sprintf("_acme:x:%d:\n", gid), "", 1), 0o644)
					}
				case "userdel _bravo":
					contents := other
					if scenario == "pending final" || scenario == "protected userdel failed" || scenario == "foreign protected uid" {
						contents += protectedAcme
					}
					f.put("/etc/passwd", contents, 0o644)
				case "groupdel _acme":
					if scenario == "protected groupdel failed" {
						return linux.Result{ExitCode: 1}, true
					}
				}
				return linux.Result{}, false
			}
			if scenario == "pending final" {
				f.state.Backup = installTestState().Backup
			}
			err := f.host.Apply(t.Context(), f.state)
			var want []string
			if scenario == "pending final" {
				if !errors.Is(err, machine.ErrRemovalPending) {
					t.Fatalf("Apply = %v, want removal pending", err)
				}
				f.expectFile(removalFolder+"/bin/program", "protected program", 0o600)
				f.expectFile(removalFolder+"/data/program/file", "protected data", 0o600)
			} else {
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, f.rmCall(removalTree), "userdel acme", "groupdel acme", f.rmCall(removalMail))
				f.expectAbsent(removalFolder)
				if scenario != "foreign protected uid" {
					want = append(want, "userdel _acme")
				}
				if scenario == "released" || scenario == "protected groupdel failed" {
					want = append(want, "groupdel _acme")
				}
			}
			want = append(want, "userdel _bravo", "groupdel _bravo")
			f.expectSelected(isAccountCleanup, want...)
			var diagnostic string
			switch scenario {
			case "protected userdel failed":
				diagnostic = (&linux.CommandError{Label: "userdel", Result: linux.Result{ExitCode: 1}}).Error()
			case "protected groupdel failed":
				diagnostic = (&linux.CommandError{Label: "groupdel", Result: linux.Result{ExitCode: 1}}).Error()
			}
			if diagnostic != "" {
				diagnostic = "accountsd: " + linux.DiagProtected + ": acme: " + diagnostic + "\n"
			}
			if diagnostics.String() != diagnostic {
				t.Fatalf("diagnostics = %q, want %q", diagnostics.String(), diagnostic)
			}
		})
	}
}

func TestApplyProtectedRemovalIdentityReadFailure(t *testing.T) {
	// R-YV4E-CJ35
	for _, identityPath := range []string{"/etc/passwd", "/etc/group"} {
		t.Run(identityPath, func(t *testing.T) {
			f := newRemovalApplyFixture(t)
			f.putPackageStamps(f.env.Now())
			f.state.Accounts[0].ProtectedUID = 23001
			f.state.Accounts = append(f.state.Accounts, protocol.Account{
				Slug: "bravo", GID: 23002, ProtectedUID: 23003, State: protocol.AccountRemoved,
			})
			f.put("/etc/passwd", "_acme:x:23001:23001::/srv/acme:/usr/sbin/nologin\n"+
				"_bravo:x:23003:23003::/srv/bravo:/usr/sbin/nologin\n", 0o644)
			f.put("/etc/group", "shell:x:990:\n_acme:x:23001:\n_bravo:x:23003:\n", 0o644)
			f.put(removalMail, "mail", 0o600)
			const bravoStage = "/srv/.bravo.seed"
			f.put(bravoStage+"/stale", "interrupted seed", 0o600)
			var diagnostics strings.Builder
			f.env.Stderr = &diagnostics
			f.host = linux.New(f.env)
			fullPath := f.path(identityPath)
			savedPath := fullPath + ".saved"
			f.rm = func(path string) (linux.Result, error) {
				switch path {
				case removalMail:
					if err := os.Rename(fullPath, savedPath); err != nil {
						t.Fatal(err)
					}
				case bravoStage:
					if err := os.Rename(savedPath, fullPath); err != nil {
						t.Fatal(err)
					}
				}
				return f.remove(path)
			}
			f.answer = func(call string) (linux.Result, bool) {
				if call == "userdel _bravo" {
					f.put("/etc/passwd", "", 0o644)
				}
				return linux.Result{}, false
			}
			f.apply(f.state)
			want := []string{f.rmCall(removalMail)}
			if identityPath == "/etc/group" {
				want = append(want, "userdel _acme")
			}
			f.expectSelected(isAccountCleanup, append(want, f.rmCall(bravoStage), "userdel _bravo", "groupdel _bravo")...)
			line := diagnostics.String()
			if !strings.HasPrefix(line, "accountsd: "+linux.DiagProtected+": acme: ") ||
				!strings.Contains(line, identityPath) || strings.Count(line, "\n") != 1 || !strings.HasSuffix(line, "\n") {
				t.Fatalf("diagnostics = %q, want one line naming the failed read of %s", line, identityPath)
			}
		})
	}
}
