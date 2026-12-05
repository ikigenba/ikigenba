package linux_test

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestApplyRestrictsPlacedUserMemberships(t *testing.T) {
	// R-OD3A-B0JC
	for _, protected := range []bool{false, true} {
		t.Run(fmt.Sprintf("protected=%t", protected), func(t *testing.T) {
			f := newProtectedFixture(t)
			a := &f.state.Accounts[0]
			alice := protocol.User{Name: "acme_alice", UID: a.GID + 201, Account: a.Slug, State: protocol.UserActive}
			f.state.Users = append(f.state.Users, alice)
			passwd, err := os.ReadFile(f.path("/etc/passwd"))
			if err != nil {
				t.Fatal(err)
			}
			f.put("/etc/passwd", string(passwd)+fmt.Sprintf("%s:x:%d:%d::/home/%s:/bin/bash\n",
				alice.Name, alice.UID, alice.UID, alice.Name), 0o644)
			f.writeGroup(linux.ShellGroup, 990, "bob")
			f.writeGroup(a.Slug, a.GID, "bob")
			f.writeGroup("bob", f.state.Users[0].UID, "bob")
			f.writeGroup(alice.Name, alice.UID, "bob")
			f.writeGroup("wheel", 10, "bob")
			f.writeGroup("bravo", a.GID+300, "bob")
			f.writeGroup("acme_", a.GID+301, "bob")
			f.writeGroup("acme_ledger", a.Groups[0].GID, "bob")
			f.writeGroup("acme_other", a.GID+302, "bob")
			wantDeletes := []string{"acme_", alice.Name, "bravo", "wheel"}
			if protected {
				a.Groups[0].Members = []string{"bob", alice.Name}
				a.Groups = append(a.Groups, protocol.Group{Name: "acme_other", GID: a.GID + 302})
				wantDeletes = append(wantDeletes, "acme_other")
			} else {
				a.ProtectedUID, a.Groups = 0, nil
			}
			checkAdd := func(user, group string) {
				if group == linux.ShellGroup || group == a.Slug || group == user || group == "acme_ledger" {
					return
				}
				if suffix, ok := strings.CutPrefix(group, a.Slug+"_"); !protected && ok && suffix != "" && group != alice.Name {
					return
				}
				t.Errorf("added %s to unauthorized group %s", user, group)
			}
			var deleted []string
			f.observe = func(c linux.Command) {
				if c.Name == "gpasswd" && len(c.Args) == 3 {
					switch {
					case c.Args[0] == "--add":
						checkAdd(c.Args[1], c.Args[2])
					case c.Args[0] == "--delete" && c.Args[1] == "bob":
						deleted = append(deleted, c.Args[2])
					}
				}
				if c.Name == "usermod" {
					if i := slices.Index(c.Args, "--groups"); i >= 0 {
						for _, group := range strings.Split(c.Args[i+1], ",") {
							checkAdd(c.Args[len(c.Args)-1], group)
						}
					}
				}
			}
			f.applyProtected()
			slices.Sort(deleted)
			slices.Sort(wantDeletes)
			if !slices.Equal(slices.Compact(deleted), wantDeletes) {
				t.Fatalf("deleted memberships %q, want %q", deleted, wantDeletes)
			}
		})
	}
}

func TestBackupRequiresKeptWalkFromCurrentHost(t *testing.T) {
	// R-KK7S-NIXR
	f := newBackupPassFixture(t)
	f.put("/srv/acme/data/app.db", walSQLite, 0o660)
	f.stream()
	f.host = linux.New(f.env)
	assertNoAccountRestic(t, f, "acme")
	configured := f.state.Backup
	f.state.Backup = nil
	f.stream()
	f.state.Backup = configured
	assertNoAccountRestic(t, f, "acme")

	f.stream()
	f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: "bravo", GID: 20002, State: protocol.AccountActive})
	f.state.Backup.Accounts = append(f.state.Backup.Accounts, protocol.AccountCredentials{
		Account: "bravo", Credentials: configured.Host,
	})
	assertNoAccountRestic(t, f, "bravo")
	f.requireResticConfig("acme")
}

func TestBackupWithholdsFailedWalkUntilCompleteWalkIsKept(t *testing.T) {
	// R-KK7S-NIXR
	f := newBackupPassFixture(t)
	f.put("/srv/acme/data/app.db", walSQLite, 0o660)
	f.stream()
	restore := f.obstructBackupDirectory(linux.BackupDir)
	if err := f.host.Stream(t.Context(), f.state); err == nil {
		t.Fatal("Stream succeeded with BackupDir obstructed")
	}
	restore()
	assertNoAccountRestic(t, f, "acme")
	deep := f.path("/srv/acme/data/deep")
	if err := os.MkdirAll(deep+"/"+strings.Repeat("nested/", linux.MaxDepth), 0o700); err != nil {
		t.Fatal(err)
	}
	f.at = f.at.Add(linux.InstallRetry)
	f.stream()
	assertNoAccountRestic(t, f, "acme")
	if err := os.RemoveAll(deep); err != nil {
		t.Fatal(err)
	}
	f.stream()
	f.put("/srv/acme/data/late.db", walSQLite, 0o660)
	f.backupCommands = nil
	f.backup()
	f.requireResticConfig("acme")
	for _, c := range f.commandsFor(f.path(linux.ResticPath)) {
		if len(c.Args) >= 7 && slices.Equal(c.Args[3:7], []string{"backup", "--json", "--host", "acme"}) {
			var want []string
			for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
				want = append(want, "--exclude", f.path("/srv/acme/data/app.db")+suffix)
			}
			want = append(want, f.path("/srv/acme"), f.path(linux.BackupDir+"/manifest/acme"))
			if !slices.Equal(c.Args[7:], want) {
				t.Fatalf("backup args after the kept walk = %v, want %v", c.Args[7:], want)
			}
			return
		}
	}
	t.Fatal("the kept walk did not admit a backup of acme")
}

func TestBackupWithholdsLimitedWalkWithOversizedPriorRecord(t *testing.T) {
	// R-KK7S-NIXR
	f := newBackupPassFixture(t)
	f.put("/srv/acme/data/app.db", walSQLite, 0o660)
	f.stream()
	const status = linux.BackupDir + "/status/acme.json"
	data, err := os.ReadFile(f.path(status))
	if err != nil {
		t.Fatal(err)
	}
	f.put(status, string(data)+strings.Repeat(" ", linux.MaxCapture), 0o600)
	if err := os.MkdirAll(f.path("/srv/acme/data/"+strings.Repeat("deep/", linux.MaxDepth+1)), 0o700); err != nil {
		t.Fatal(err)
	}
	f.stream()
	assertNoAccountRestic(t, f, "acme")
}

func assertNoAccountRestic(t *testing.T, f *backupPassFixture, slug string) {
	t.Helper()
	f.backupCommands = nil
	f.backup()
	for _, c := range f.commandsFor(f.path(linux.ResticPath)) {
		if strings.HasSuffix(c.Args[1], "/"+protocol.FilesPrefix(slug)) {
			t.Fatalf("restic opened the repository of %s: %v", slug, c.Args)
		}
	}
}

func TestBackupManifestUsesKeptWalkAndCurrentMetadata(t *testing.T) {
	// R-KSR3-BX4M
	for _, databases := range []bool{true, false} {
		t.Run(fmt.Sprintf("streamed=%t", databases), func(t *testing.T) {
			f := newBackupPassFixture(t)
			f.state.Accounts[0].ProtectedUID = 20003
			const manifest = linux.BackupDir + "/manifest/acme"
			const old = "previous manifest\n"
			const ordinary = "/srv/acme/data/A.db"
			const link = "/srv/acme/data/z.db"
			const protected = protectedAcme + "/data/ledger/books.db"
			const missing = "/srv/acme/data/missing.db"
			f.put(manifest, old, 0o600)
			f.put("/srv/acme/data/plain.db", plainSQLite, 0o600)
			var want string
			if databases {
				for _, p := range []string{protected, link, missing, ordinary} {
					f.put(p, walSQLite, 0o600)
				}
			}
			f.stream()
			if databases {
				f.setMode(ordinary, os.ModeSetgid|0o640)
				for _, p := range []string{link, missing} {
					if err := os.Remove(f.path(p)); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(f.path(ordinary), f.path(link)); err != nil {
					t.Fatal(err)
				}
				want = fixtureBackupManifestLine(t, f.path(ordinary), "2640", "data/A.db") +
					fixtureBackupManifestLine(t, f.path(link), "0777", "data/z.db") +
					fixtureBackupManifestLine(t, f.path(protected), "0600", "protected/data/ledger/books.db")
			}
			f.put("/srv/acme/data/late.db", walSQLite, 0o600)
			var operations []string
			f.execute = func(c linux.Command) (linux.Result, error) {
				if c.Name != f.path(linux.ResticPath) || !strings.HasSuffix(c.Args[1], "/"+protocol.FilesPrefix("acme")) {
					return linux.Result{}, nil
				}
				switch c.Args[3] {
				case "cat", "init", "backup":
					operations = append(operations, c.Args[3])
					expected := old
					if c.Args[3] == "backup" {
						expected = want
						f.summary(c)
					}
					got, err := os.ReadFile(f.path(manifest))
					if err != nil || string(got) != expected {
						t.Fatalf("manifest during %s = %q, %v, want %q", c.Args[3], got, err, expected)
					}
				}
				if c.Args[3] == "cat" {
					return linux.Result{ExitCode: 10}, nil
				}
				return linux.Result{}, nil
			}
			f.backup()
			if !slices.Equal(operations, []string{"cat", "init", "backup"}) {
				t.Fatalf("account repository operations = %v", operations)
			}
		})
	}
}

func fixtureBackupManifestLine(t *testing.T, file, mode, path string) string {
	t.Helper()
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("missing ownership information for %s", file)
	}
	return fmt.Sprintf("%d %d %s %s\n", stat.Uid, stat.Gid, mode, path)
}
