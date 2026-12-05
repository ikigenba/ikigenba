package linux_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestBackupUsesOnlyOrdinaryPathsWithLegacyProtectedRoot(t *testing.T) {
	// R-13JN-323S R-0L95-CHZD R-0K18-YQ8O R-0NOY-41GR R-0MH1-Q9Q2 R-0SKJ-N4FJ
	f := newBackupPassFixture(t)
	account := &f.state.Accounts[0]
	account.GID = fixtureFolderID(t)
	account.ProtectedUID = account.GID + 100
	f.put("/srv/acme/data/app.db", walSQLite, 0o660)
	f.put(backupProtectedAcme+"/data/ledger/app.db", walSQLite, 0o600)
	f.stream()

	account.Programs = []protocol.Program{{Name: "ledger", Data: "ledger", State: protocol.ProgramRemoving, Generation: 5}}
	f.state.Accounts = append(f.state.Accounts, protocol.Account{
		Slug: "protected", GID: account.GID + 1, State: protocol.AccountActive,
	})
	f.state.Backup.Restores = []protocol.RestoreRequest{
		{ID: "ambiguous", Account: "acme", Kind: protocol.RestoreDatabase, Path: "data/ledger/app.db", AsOf: restoreAsOf, Protected: true},
	}
	f.backupCommands = nil
	// Backup may still see the walk from the previous state.
	f.backup()
	ordinaryBackup := false
	for _, c := range f.backupCommands {
		if c.Name != f.path(linux.ResticPath) || slices.ContainsFunc(c.Args, func(arg string) bool {
			return strings.HasPrefix(arg, f.path(linux.ProtectedRoot))
		}) {
			t.Fatalf("backup used an ambiguous protected path: %v", c)
		}
		if c.Args[3] == "backup" && slices.Contains(c.Args, f.path("/srv/acme")) {
			ordinaryBackup = true
		}
	}
	if !ordinaryBackup {
		t.Fatal("ordinary restic snapshot did not run")
	}
	manifest, err := os.ReadFile(f.path(linux.BackupDir + "/manifest/acme"))
	if err != nil || !strings.HasSuffix(string(manifest), " data/app.db\n") || strings.Contains(string(manifest), "protected/") {
		t.Fatalf("manifest = %q, %v", manifest, err)
	}
	wantRestore := []protocol.RestoreResult{{ID: "ambiguous", State: protocol.StepFailed, Error: machine.ErrInvalidState.Error()}}
	if got := f.report().Restores; !slices.Equal(got, wantRestore) {
		t.Fatalf("restore results = %+v, want %+v", got, wantRestore)
	}
	f.expectAbsent(linux.BackupDir + "/protected/acme/ledger")

	f.backupCommands = nil
	f.stream()
	if got := f.report().Backups[0].Databases; len(got) != 1 || got[0].Path != "data/app.db" {
		t.Fatalf("stream report = %+v", got)
	}
	config, err := os.ReadFile(f.path(linux.BackupDir + "/acme.yml"))
	if err != nil || !strings.Contains(string(config), "/srv/acme/data/app.db") || strings.Contains(string(config), linux.ProtectedRoot) {
		t.Fatalf("Litestream config = %q, %v", config, err)
	}

	f.state.Accounts[0].State = protocol.AccountRemoved
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			return stoppedRemovalUnit(c), nil
		}
		return linux.Result{}, nil
	})
	f.backup()
	assertRemovalCommands(t, f, *calls, acmeRemovalUnitChecks[0], acmeRemovalUnitChecks[1],
		[]string{"cat", "config"}, []string{"backup", "--json", "--host", "acme", f.path("/srv/acme")},
		acmeRemovalUnitChecks[0], acmeRemovalUnitChecks[1])
	f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", f.state.Accounts[0].GID), 0o600)
	f.expectFile(backupProtectedAcme+"/data/ledger/app.db", walSQLite, 0o600)
}

func TestBackupOfLegacyProtectedAccount(t *testing.T) {
	// R-0K18-YQ8O R-0L95-CHZD R-0MH1-Q9Q2
	f := newBackupPassFixture(t)
	gid := fixtureFolderID(t)
	f.state.Accounts[0] = protocol.Account{Slug: "protected", GID: gid, State: protocol.AccountActive}
	f.state.Backup.Accounts[0].Account = "protected"
	f.put(linux.ProtectedRoot+"/data/app.db", walSQLite, 0o600)
	f.stream()
	if got := f.report().Backups; len(got) != 1 || got[0].Account != "protected" ||
		len(got[0].Databases) != 1 || got[0].Databases[0].Path != "data/app.db" {
		t.Fatalf("ordinary account backup report = %+v", got)
	}
	f.backup()
	program := f.path(linux.ResticPath)
	if commands := f.commandsFor(program); !slices.ContainsFunc(commands, func(c linux.Command) bool {
		return len(c.Args) >= 7 && slices.Equal(c.Args[3:7], []string{"backup", "--json", "--host", "protected"}) &&
			slices.Contains(c.Args[7:], f.path(linux.ProtectedRoot))
	}) {
		t.Fatalf("ordinary snapshot of protected did not run: %v", commands)
	}

	f.state.Accounts[0].State = protocol.AccountRemoved
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			return linux.Result{ExitCode: 3}, nil
		}
		return linux.Result{}, nil
	})
	f.backup()
	if !slices.ContainsFunc(*calls, func(c linux.Command) bool {
		return c.Name == program && slices.Equal(c.Args[3:], []string{"backup", "--json", "--host", "protected", f.path(linux.ProtectedRoot)})
	}) {
		t.Fatalf("ordinary removal final of protected did not run: %v", *calls)
	}
	f.expectFile(linux.BackupDir+"/removed/protected", fmt.Sprintf("done %d\n", gid), 0o600)
}

func TestWholeRestoreRestoresLegacyProtectedAsAnOrdinaryAccount(t *testing.T) {
	// R-2XE7-QO5A R-2YM4-4FVZ
	f := newHardeningFixture(t)
	f.putBackupProgramStamps()
	state := wholeRestoreState()
	state.Backup.Restore.Accounts = append(state.Backup.Restore.Accounts, protocol.RestoreAccount{Slug: "protected", GID: 20200})
	state.Backup.Accounts = append(state.Backup.Accounts, protocol.AccountCredentials{
		Account: "protected", Credentials: state.Backup.Accounts[0].Credentials,
	})
	manifest := f.path(linux.BackupDir + "/manifest/acme")
	var restored []string
	f.executeBackupFixtures(func(c linux.Command) (linux.Result, error) {
		if c.Name == f.path(linux.LitestreamPath) {
			t.Fatalf("restore used a protected replica: %v", c.Args)
		}
		switch args := c.Args[3:]; args[0] {
		case "snapshots":
			if len(args) == 2 {
				return linux.Result{ExitCode: 10}, nil
			}
			slug := args[2]
			paths := []string{f.path("/srv/" + slug)}
			if slug == "acme" {
				paths = append(paths, f.path(backupProtectedAcme), manifest)
			}
			row := map[string]any{"id": "snapshot", "time": restoreAsOf, "paths": paths}
			if err := json.NewEncoder(c.Stdout).Encode([]any{row}); err != nil {
				t.Fatal(err)
			}
		case "restore":
			if args[1] != "snapshot:"+f.path("/srv") {
				t.Fatalf("restic restored a subordinate protected folder: %v", args)
			}
			slug := filepath.Base(args[5])
			restored = append(restored, slug)
			f.put("/srv/.accountsd-restore-"+slug+"/"+slug+"/notes", slug, 0o600)
		case "dump":
			if args[2] != manifest {
				t.Fatalf("unexpected manifest: %v", args)
			}
			restoreStdout(t, c, "20001 20001 0600 protected/data/ledger/books.db\n")
		default:
			t.Fatalf("unexpected restic command: %v", args)
		}
		return linux.Result{}, nil
	})
	f.prepareWholeRestore(state)
	f.backup(state)
	if !slices.Equal(restored, []string{"acme", "protected"}) {
		t.Fatalf("ordinary account restores = %v", restored)
	}
	f.expectFile("/srv/acme/notes", "acme", 0o600)
	f.expectFile(linux.ProtectedRoot+"/notes", "protected", 0o600)
	f.expectAbsent(backupProtectedAcme)
	f.expectAbsent(linux.ProtectedRoot + "/.accountsd-restore-acme")
	report := f.backupReport(state)
	if report.HostBackup.Restored.State != protocol.StepDone || len(report.Backups) != 2 ||
		report.Backups[0].Restored.State != protocol.StepDone || report.Backups[1].Restored.State != protocol.StepDone {
		t.Fatalf("restore report = %+v", report)
	}
}
