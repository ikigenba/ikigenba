package linux_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestBackupUsesOnlyOrdinaryPathsWithLegacyProtectedRoot(t *testing.T) {
	f := newBackupPassFixture(t)
	account := &f.state.Accounts[0]
	account.GID = fixtureFolderID(t)
	account.ProtectedUID = account.GID + 100
	f.put("/srv/acme/data/app.db", walSQLite, 0o660)
	f.put(backupProtectedAcme+"/data/ledger/app.db", walSQLite, 0o600)
	f.stream()

	account.Programs = []protocol.Program{
		{Name: "ledger", Data: "ledger", Generation: 1, State: protocol.ProgramRemoving},
	}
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

func TestWholeRestorePreservesLegacyProtectedRoot(t *testing.T) {
	for _, legacyInRestore := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy in restore %t", legacyInRestore), func(t *testing.T) {
			f := newHardeningFixture(t)
			f.putBackupProgramStamps()
			state := wholeRestoreState()
			var restored bool
			f.executeBackupFixtures(func(c linux.Command) (linux.Result, error) {
				if legacyInRestore {
					t.Fatalf("invalid restore list ran a backup program: %v", c.Args)
				}
				if c.Name == f.path(linux.LitestreamPath) {
					t.Fatalf("legacy root was used for a protected replica: %v", c.Args)
				}
				switch args := c.Args[3:]; args[0] {
				case "snapshots":
					if len(args) == 2 {
						return linux.Result{ExitCode: 10}, nil
					}
					row := map[string]any{"id": "snapshot", "time": restoreAsOf, "paths": []string{f.path(backupProtectedAcme)}}
					if err := json.NewEncoder(c.Stdout).Encode([]any{row}); err != nil {
						t.Fatal(err)
					}
				case "restore":
					if args[1] != "snapshot:"+f.path("/srv") {
						t.Fatalf("legacy root was passed to restic: %v", args)
					}
					restored = true
					f.put("/srv/.accountsd-restore-acme/acme/notes", "ordinary account", 0o600)
				default:
					t.Fatalf("unexpected restic command: %v", args)
				}
				return linux.Result{}, nil
			})
			f.prepareWholeRestore(state)
			f.put(backupProtectedAcme+"/legacy", "legacy account", 0o600)
			f.setMode(linux.ProtectedRoot, 0o770)
			if legacyInRestore {
				state.Backup.Restore.Accounts = append(state.Backup.Restore.Accounts, protocol.RestoreAccount{Slug: "protected", GID: 20200})
			} else {
				state.Accounts = []protocol.Account{{Slug: "protected", GID: 20200, State: protocol.AccountActive}}
				if err := f.host.Apply(t.Context(), state); !errors.Is(err, machine.ErrInvalidState) {
					t.Fatalf("state with legacy slug returned %v", err)
				}
			}
			f.backup(state)
			f.expectMode(linux.ProtectedRoot, 0o770)
			f.expectFile(backupProtectedAcme+"/legacy", "legacy account", 0o600)
			f.expectAbsent(linux.ProtectedRoot + "/.accountsd-restore-acme")
			if legacyInRestore {
				if status := f.backupReport(state).HostBackup; status.Restored.State != protocol.StepFailed || status.Error != machine.ErrInvalidState.Error() {
					t.Fatalf("invalid restore report = %+v", status)
				}
			} else if !restored {
				t.Fatal("ordinary account was not restored")
			}
		})
	}
}
