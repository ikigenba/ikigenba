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

func TestBackupRequiresKeptWalkFromCurrentHost(t *testing.T) {
	// R-2TTF-IZFD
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
	// R-2TTF-IZFD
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
	// R-2TTF-IZFD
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
	// R-360F-COUB
	for _, databases := range []bool{true, false} {
		t.Run(fmt.Sprintf("streamed=%t", databases), func(t *testing.T) {
			f := newBackupPassFixture(t)
			f.state.Accounts[0].ProtectedUID = 20003
			const manifest = linux.BackupDir + "/manifest/acme"
			const old = "previous manifest\n"
			const ordinary = "/srv/acme/data/A.db"
			const link = "/srv/acme/data/z.db"
			const protected = "/srv/acme/data/ledger/books.db"
			const missing = "/srv/acme/data/missing.db"
			f.put(manifest, old, 0o600)
			f.put("/srv/acme/data/plain.db", plainSQLite, 0o600)
			f.put("/srv/protected/acme/data/legacy.db", walSQLite, 0o600)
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
					fixtureBackupManifestLine(t, f.path(protected), "0600", "data/ledger/books.db") +
					fixtureBackupManifestLine(t, f.path(link), "0777", "data/z.db")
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
