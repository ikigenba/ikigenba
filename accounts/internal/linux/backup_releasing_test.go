package linux_test

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

func TestStreamLeavesProtectedFinalInControlOfUnit(t *testing.T) {
	// R-KNVH-SU5U R-LEPA-7SH4 R-KP3E-6LWJ
	f := newBackupPassFixture(t)
	account := &f.state.Accounts[0]
	account.ProtectedUID = 20100
	account.Programs = []protocol.Program{
		{Name: "ledger", Data: "ledger", Generation: 1, State: protocol.ProgramInstalled},
	}
	const (
		config = linux.BackupDir + "/acme.yml"
		env    = linux.BackupDir + "/acme.env"
		meta   = linux.BackupDir + "/meta/acme/retained"
		target = backupProtectedAcme + "/data/ledger/books.db"
		other  = "/srv/acme/data/app.db"
	)
	f.put(target, walSQLite, 0o600)
	f.stream()
	f.backup()
	f.put(meta, "replica state", 0o600)
	configBefore, err := os.ReadFile(f.path(config))
	if err != nil {
		t.Fatal(err)
	}
	envBefore, err := os.ReadFile(f.path(env))
	if err != nil {
		t.Fatal(err)
	}
	account.Programs[0].State = protocol.ProgramRemoving
	account.Programs[0].Generation++
	f.put(other, walSQLite, 0o600)
	f.backupCommands = nil
	f.stream()
	if len(f.backupCommands) != 0 {
		t.Fatalf("releasing stream issued commands: %v", f.backupCommands)
	}
	f.expectFile(config, string(configBefore), 0o600)
	f.expectFile(env, string(envBefore), 0o600)

	active := true
	var events []string
	f.execute = func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			events = append(events, c.Args[0])
			switch c.Args[0] {
			case "stop":
				active = false
			case "is-active":
				if !active {
					return linux.Result{ExitCode: 3}, nil
				}
			case "restart":
				active = true
			}
		}
		if c.Name == f.path(linux.ResticPath) && c.Args[3] == "backup" {
			events = append(events, "snapshot")
			if !slices.Contains(c.Args, f.path(other)) || slices.Contains(c.Args, f.path(target)) {
				t.Fatalf("final did not use current walk or excluded the released database: %v", c.Args)
			}
			f.stream()
			f.summary(c)
		}
		return linux.Result{}, nil
	}
	f.backup()
	if !slices.Equal(events, []string{"stop", "is-active", "snapshot", "is-active"}) {
		t.Fatalf("final events = %v", events)
	}
	f.expectFile(linux.BackupDir+"/data-final/acme/ledger", "done 2\n", 0o600)
	f.expectFile(config, string(configBefore), 0o600)
	f.expectFile(env, string(envBefore), 0o600)
	f.expectFile(meta, "replica state", 0o600)

	if err := os.Remove(f.path(target)); err != nil {
		t.Fatal(err)
	}
	account.Programs = nil
	f.backupCommands = nil
	f.stream()
	assertAcmeStreamUnitCalls(t, f, "is-active", "restart")
	configAfter, err := os.ReadFile(f.path(config))
	if err != nil || !strings.Contains(string(configAfter), other) || strings.Contains(string(configAfter), target) {
		t.Fatalf("resumed config = %q, %v", configAfter, err)
	}
	if len(f.commandsFor(f.path(linux.LitestreamPath))) != 3 {
		t.Fatalf("resumed stream did not check the remaining replica: %v", f.backupCommands)
	}
}

func TestStreamKeepsReleasingUnitOutOfValidBackupSweep(t *testing.T) {
	// R-KNVH-SU5U R-KP3E-6LWJ
	f := newBackupPassFixture(t)
	account := &f.state.Accounts[0]
	account.ProtectedUID = 20100
	const db = "/srv/acme/data/app.db"
	const config = linux.BackupDir + "/acme.yml"
	const env = linux.BackupDir + "/acme.env"
	const meta = linux.BackupDir + "/meta/acme/retained"
	f.put(db, walSQLite, 0o600)
	f.stream()
	if err := os.Remove(f.path(db)); err != nil {
		t.Fatal(err)
	}
	account.Programs = []protocol.Program{
		{Name: "ledger", Data: "ledger", Generation: 2, State: protocol.ProgramRemoving},
	}
	f.put(config, "old configuration", 0o600)
	f.put(env, "old environment", 0o600)
	f.put(meta, "old metadata", 0o600)
	f.backupCommands = nil
	f.stream()
	assertAcmeStreamUnitCalls(t, f)
	f.expectFile(config, "old configuration", 0o600)
	f.expectFile(env, "old environment", 0o600)

	backup := f.state.Backup
	f.state.Backup = nil
	f.stream()
	assertAcmeStreamUnitCalls(t, f, "is-active", "stop")
	f.expectAbsent(config)
	f.expectAbsent(env)
	f.expectAbsent(meta)

	// The next valid pass uses the last restart's gid even though the
	// invalid pass had to clear the unit's files.
	f.state.Backup = backup
	account.GID++
	account.Programs = nil
	f.put(db, walSQLite, 0o600)
	f.put(meta, "metadata before restart", 0o600)
	f.backupCommands = nil
	f.stream()
	assertAcmeStreamUnitCalls(t, f, "is-active", "restart")
	f.expectAbsent(meta)
}

func TestStreamReconcilesOtherUnitsDuringProtectedRelease(t *testing.T) {
	// R-KNVH-SU5U R-LEPA-7SH4 R-KP3E-6LWJ
	f := newBackupPassFixture(t)
	f.state.Accounts[0].ProtectedUID = 20100
	f.state.Accounts[0].Programs = []protocol.Program{
		{Name: "ledger", Data: "ledger", Generation: 2, State: protocol.ProgramRemoving},
	}
	f.state.Accounts = append(f.state.Accounts, protocol.Account{Slug: "bravo", GID: 20002, State: protocol.AccountActive})
	credentials := f.state.Backup.Accounts[0].Credentials
	f.state.Backup.Accounts = append(f.state.Backup.Accounts, protocol.AccountCredentials{Account: "bravo", Credentials: credentials})
	const db = "/srv/bravo/data/app.db"
	f.put(db, walSQLite, 0o600)
	f.put(linux.BackupDir+"/acme.yml", "retained", 0o600)
	f.put(linux.BackupDir+"/orphan.yml", "stale", 0o600)
	f.put(linux.BackupDir+"/orphan.env", "stale", 0o600)
	f.stream()
	unitCalls := make(map[string][]string)
	for _, c := range f.commandsFor("systemctl") {
		if len(c.Args) == 2 {
			unitCalls[c.Args[1]] = append(unitCalls[c.Args[1]], c.Args[0])
		}
	}
	if len(unitCalls) != 2 ||
		!slices.Equal(unitCalls["accountsd-litestream@bravo.service"], []string{"is-active", "restart"}) ||
		!slices.Equal(unitCalls["accountsd-litestream@orphan.service"], []string{"is-active", "stop"}) {
		t.Fatalf("unexpected systemctl calls by unit: %v", unitCalls)
	}
	f.expectFile(linux.BackupDir+"/acme.yml", "retained", 0o600)
	f.expectAbsent(linux.BackupDir + "/orphan.yml")
	f.expectAbsent(linux.BackupDir + "/orphan.env")
	replicaCalls := f.commandsFor(f.path(linux.LitestreamPath))
	if len(replicaCalls) != 3 {
		t.Fatalf("bravo replica checks = %v", replicaCalls)
	}
	for _, c := range replicaCalls {
		if c.Args[len(c.Args)-1] != f.path(db) {
			t.Fatalf("replica check does not name bravo's database: %v", c.Args)
		}
	}
}
