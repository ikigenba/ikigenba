package linux_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const backupProtectedAcme = linux.ProtectedRoot + "/acme"

func TestProtectedDatabaseBackupPaths(t *testing.T) {
	// R-LS46-F9MR R-DVE9-M8WZ R-LEPA-7SH4 R-KRJ6-Y5DX R-LTC2-T1DG R-KSR3-BX4M
	f := newBackupPassFixture(t)
	f.state.Accounts[0].ProtectedUID = 20100
	const team = "/srv/acme/data/books.db"
	const protected = backupProtectedAcme + "/data/ledger/books.db"
	const withoutWAL = backupProtectedAcme + "/data/plain.db"
	f.put(team, walSQLite, 0o660)
	f.put(protected, walSQLite, 0o600)
	f.put(withoutWAL, plainSQLite, 0o600)
	// This encoded path fits without "protected/" but is too long with it.
	f.put(backupProtectedAcme+"/data/"+strings.Repeat("\\", 122)+".db", walSQLite, 0o600)
	if err := os.Symlink(f.path(protected), f.path(backupProtectedAcme+"/data/linked.db")); err != nil {
		t.Fatal(err)
	}
	ordinaryBefore := snapshotApplyHost(t, f.path("/srv/acme"))
	protectedBefore := snapshotApplyHost(t, f.path(backupProtectedAcme))
	f.stream()
	if !reflect.DeepEqual(ordinaryBefore, snapshotApplyHost(t, f.path("/srv/acme"))) ||
		!reflect.DeepEqual(protectedBefore, snapshotApplyHost(t, f.path(backupProtectedAcme))) {
		t.Fatal("Stream changed the account or protected tree")
	}
	report := f.report().Backups[0]
	if report.DatabaseTotal != 3 || report.DatabaseErrors != 1 || len(report.Databases) != 3 ||
		report.Databases[0].Path != "data/books.db" || report.Databases[1].Path != "protected/data/ledger/books.db" ||
		report.Databases[2].Path != "protected/data/plain.db" || report.Databases[2].Error != machine.NotWAL {
		t.Fatalf("database report = %+v", report)
	}
	config, err := os.ReadFile(f.path(linux.BackupDir + "/acme.yml"))
	if err != nil || !strings.Contains(string(config), `  - path: "/srv/protected/acme/data/ledger/books.db"`+"\n"+
		`    meta-path: "`+linux.BackupDir+`/meta/acme/protected/data/ledger/books.db"`+"\n"+
		"    replica:\n      type: s3\n"+`      bucket: "fixture-bucket"`+"\n"+
		`      path: "accounts/acme/protected/data/ledger/books.db"`+"\n"+`      region: "us-test-2"`+"\n") ||
		strings.Contains(string(config), "plain.db") {
		t.Fatalf("config = %s, %v", config, err)
	}
	var checks []string
	for _, cmd := range f.commandsFor(f.path(linux.LitestreamPath)) {
		if cmd.Args[len(cmd.Args)-1] == f.path(protected) {
			checks = append(checks, cmd.Args[0])
		}
	}
	if !slices.Equal(checks, []string{"status", "ltx", "ltx"}) {
		t.Fatalf("protected replica health commands = %v", checks)
	}
	f.backup()
	teamIDs := f.stat(team).Sys().(*syscall.Stat_t)
	protectedIDs := f.stat(protected).Sys().(*syscall.Stat_t)
	manifest := linux.BackupDir + "/manifest/acme"
	f.expectFile(manifest, fmt.Sprintf("%d %d 0660 data/books.db\n%d %d 0600 protected/data/ledger/books.db\n",
		teamIDs.Uid, teamIDs.Gid, protectedIDs.Uid, protectedIDs.Gid), 0o600)
	accountBackup := []string{"backup", "--json", "--host", "acme"}
	for _, db := range []string{team, protected} {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			accountBackup = append(accountBackup, "--exclude", f.path(db)+suffix)
		}
	}
	accountBackup = append(accountBackup, f.path("/srv/acme"), f.path(backupProtectedAcme), f.path(manifest))
	commands := f.commandsFor(f.path(linux.ResticPath))
	if len(commands) < 2 || !slices.Equal(commands[1].Args[3:], accountBackup) {
		t.Fatalf("restic commands = %v, want backup arguments %v", commands, accountBackup)
	}
	f.state.Accounts[0].ProtectedUID = 0
	f.stream()
	if got := f.report().Backups[0]; got.DatabaseTotal != 1 || len(got.Databases) != 1 || got.Databases[0].Path != "data/books.db" {
		t.Fatalf("walk discovered an account's dormant protected folder: %+v", got)
	}
}

func TestProtectedDatabaseWalkSharesBounds(t *testing.T) {
	// R-KMNL-F2F5
	f := newBackupPassFixture(t)
	f.state.Accounts[0].ProtectedUID = 20100
	for i := range linux.MaxDatabasesPerAccount {
		f.put(fmt.Sprintf("/srv/acme/data/%d.db", i), walSQLite, 0o600)
	}
	f.put(backupProtectedAcme+"/data/books.db", walSQLite, 0o600)
	f.stream()
	got := f.report().Backups[0]
	if len(got.Databases) != linux.MaxDatabasesPerAccount || got.DatabaseTotal != linux.MaxDatabasesPerAccount+1 ||
		got.DatabaseErrors != 1 || got.Error != machine.TooManyDatabases {
		t.Fatalf("combined account walk = %+v", got)
	}
	deep := backupProtectedAcme + "/data/" + strings.Repeat("deep/", linux.MaxDepth+1)
	if err := os.MkdirAll(f.path(deep), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.path("/srv/acme/data/0.db")); err != nil {
		t.Fatal(err)
	}
	f.stream()
	if got := f.report().Backups[0]; got.Error != machine.DataTooLarge || got.DatabaseTotal != linux.MaxDatabasesPerAccount+1 ||
		!slices.ContainsFunc(got.Databases, func(db protocol.Database) bool { return db.Path == "data/0.db" }) {
		t.Fatalf("walk exceeded protected depth without retaining previous result: %+v", got)
	}
}

func TestProtectedProgramFinal(t *testing.T) {
	// R-J9VM-48RD
	for _, tc := range []struct {
		name       string
		stop       int
		first      int
		second     int
		snapshot   int
		summary    string
		withhold   bool
		wantRecord string
	}{
		{name: "success", first: 3, second: 4, snapshot: 3, summary: `{"message_type":"summary","snapshot_id":"complete"}` + "\n", wantRecord: "done 1\n"},
		{name: "stop failure", stop: 1, wantRecord: "failed 1 systemctl stop: exit status 1\n"},
		{name: "unit still active", wantRecord: "failed 1 systemctl is-active: exit status 0\n"},
		{name: "unit restarted", first: 3, summary: `{"message_type":"summary","snapshot_id":"complete"}` + "\n", wantRecord: "failed 1 systemctl is-active: exit status 0\n"},
		{name: "missing summary", first: 3, second: 3, summary: `{"message_type":"summary","snapshot_id":""}` + "\n", wantRecord: "failed 1 restic backup:"},
		{name: "unrecorded walk", first: 3, second: 3, withhold: true, wantRecord: "failed 1 " + machine.WalkUnrecorded + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBackupPassFixture(t)
			f.state.Accounts[0].ProtectedUID = 20100
			const target = backupProtectedAcme + "/data/ledger/books.db"
			const other = backupProtectedAcme + "/data/other/books.db"
			const manifest = linux.BackupDir + "/manifest/acme"
			f.put(target, walSQLite, 0o600)
			f.put(other, walSQLite, 0o600)
			f.stream()
			f.backup()
			if tc.withhold {
				f.host = linux.New(f.env)
			}
			f.state.Accounts[0].Programs = []protocol.Program{
				{Name: "ledger", Data: "ledger", Generation: 1, State: protocol.ProgramRemoving},
				{Name: "archive", Data: "ledger", Generation: 42, State: protocol.ProgramRemoving},
				{Name: "other", Data: "other", Generation: 2, State: protocol.ProgramRemoving, Discard: true},
			}
			f.backupCommands = nil
			var checks int
			f.execute = func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" {
					switch c.Args[0] {
					case "stop":
						return linux.Result{ExitCode: tc.stop}, nil
					case "is-active":
						checks++
						if checks == 1 {
							return linux.Result{ExitCode: tc.first, Stdout: []byte("active")}, nil
						}
						return linux.Result{ExitCode: tc.second}, nil
					}
				}
				switch c.Args[3] {
				case "cat":
					return linux.Result{ExitCode: 10}, nil
				case "init":
					return linux.Result{}, nil
				case "backup":
					want := []string{"backup", "--json", "--host", "acme"}
					for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
						want = append(want, "--exclude", f.path(other)+suffix)
					}
					want = append(want, f.path("/srv/acme"), f.path(backupProtectedAcme), f.path(manifest))
					if !slices.Equal(c.Args[3:], want) {
						t.Fatalf("program final args = %v, want %v", c.Args[3:], want)
					}
					f.output(c, tc.summary)
					return linux.Result{ExitCode: tc.snapshot}, nil
				}
				t.Fatalf("unexpected final command = %v", c)
				return linux.Result{}, nil
			}
			err := f.host.Backup(t.Context(), f.state)
			if (err == nil) != strings.HasPrefix(tc.wantRecord, "done ") {
				t.Fatalf("program final returned %v", err)
			}
			const finals = linux.BackupDir + "/data-final/acme"
			const record = finals + "/ledger"
			got, err := os.ReadFile(f.path(record))
			if err != nil || !strings.HasPrefix(string(got), tc.wantRecord) || strings.HasSuffix(tc.wantRecord, "\n") && string(got) != tc.wantRecord {
				t.Fatalf("record = %q, %v, want %q", got, err, tc.wantRecord)
			}
			f.expectMode(record, 0o600)
			f.expectMode(filepath.Dir(record), 0o700)
			wantArchive := strings.Replace(string(got), " 1", " 42", 1)
			f.expectFile(finals+"/archive", wantArchive, 0o600)
			f.expectAbsent(finals + "/other")
			var argv []string
			for _, command := range f.backupCommands {
				if command.Name == "systemctl" && !slices.Equal(command.Args[1:], []string{"accountsd-litestream@acme.service"}) {
					t.Fatalf("wrong systemd unit: %v", command.Args)
				}
				if command.Name == "systemctl" {
					argv = append(argv, command.Args[0])
				} else {
					argv = append(argv, command.Args[3])
				}
			}
			want := []string{"stop"}
			if tc.stop == 0 {
				want = append(want, "is-active")
				if tc.first != 0 {
					if !tc.withhold {
						want = append(want, "cat", "init", "backup")
					}
					want = append(want, "is-active")
				}
			}
			if !slices.Equal(argv, want) {
				t.Fatalf("command sequence = %v, want %v", argv, want)
			}
			f.backupCommands = nil
			f.backup()
			if len(f.backupCommands) != 0 {
				t.Fatalf("repeated final for the same generation: %v", f.backupCommands)
			}
			f.state.Accounts[0].Programs[0].Generation++
			checks = 0
			err = f.host.Backup(t.Context(), f.state)
			if (err == nil) != strings.HasPrefix(tc.wantRecord, "done ") || len(f.backupCommands) != len(want) {
				t.Fatalf("new generation ran %d commands, want %d, err = %v", len(f.backupCommands), len(want), err)
			}
			f.expectFile(record, strings.Replace(string(got), " 1", " 2", 1), 0o600)
			f.expectFile(finals+"/archive", wantArchive, 0o600)
		})
	}
}

func TestOlderProtectedFinalPublishesOnlyBeforeCleanup(t *testing.T) {
	// R-JB3I-I0I2 R-JCBE-VS8R
	for _, test := range []struct {
		name           string
		removeAccount  bool
		cleanupPending bool
	}{
		{name: "program pruned"},
		{name: "protected setup failed", cleanupPending: true},
		{name: "account removed", removeAccount: true},
		{name: "account removal pending", removeAccount: true, cleanupPending: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newBackupPassFixture(t)
			gid := fixtureFolderID(t)
			f.state.DataVolume = "vol-12345678"
			f.state.Version = 40
			account := &f.state.Accounts[0]
			account.GID, account.ProtectedUID = gid, gid+100
			account.Programs = []protocol.Program{
				{Name: "ledger", Data: "ledger", Generation: 39, State: protocol.ProgramInstalled},
				{Name: "archive", Data: "ledger", Generation: 40, State: protocol.ProgramInstalled},
			}
			f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n", gid, gid), 0o644)
			f.put("/etc/group", fmt.Sprintf("shell:x:990:\nacme:x:%d:\n", gid), 0o644)
			f.put("/srv/acme/.git/config", "", 0o600)
			f.put(backupProtectedAcme+"/data/ledger/books.db", walSQLite, 0o600)
			f.putPackageStamps(f.at)
			f.apply(f.state)
			f.stream()
			f.backup()

			f.state.Version = 41
			account.Programs = []protocol.Program{
				{Name: "ledger", Data: "ledger", Generation: 41, State: protocol.ProgramRemoving},
				{Name: "archive", Data: "ledger", Generation: 42, State: protocol.ProgramRemoving},
			}
			f.apply(f.state)
			const finals = linux.BackupDir + "/data-final/acme"
			f.put(finals+"/ledger", "done 39\n", 0o600)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			started, release := make(chan struct{}), make(chan struct{})
			f.execute = func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" && c.Args[0] == "is-active" {
					return linux.Result{ExitCode: 3, Stdout: []byte("inactive\n")}, nil
				}
				if c.Name == f.path(linux.ResticPath) && c.Args[3] == "backup" {
					close(started)
					select {
					case <-release:
						f.summary(c)
					case <-ctx.Done():
						return linux.Result{}, ctx.Err()
					}
				}
				return linux.Result{}, nil
			}
			backupDone := make(chan error, 1)
			go func() { backupDone <- f.host.Backup(ctx, f.state) }()
			select {
			case <-started:
			case err := <-backupDone:
				t.Fatalf("older Backup finished before the final snapshot: %v", err)
			case <-ctx.Done():
				t.Fatal("older Backup did not reach the final snapshot")
			}
			next := f.state
			next.Accounts = slices.Clone(next.Accounts)
			next.Version++
			next.Accounts[0].Programs = nil
			if test.removeAccount {
				next.Accounts[0].State = protocol.AccountRemoved
				if !test.cleanupPending {
					next.Backup = nil
				}
			} else {
				archive := account.Programs[1]
				archive.State = protocol.ProgramInstalled
				next.Accounts[0].Programs = []protocol.Program{archive}
				if test.cleanupPending {
					f.answer = func(call string) (linux.Result, bool) {
						return linux.Result{ExitCode: 1}, strings.HasPrefix(call, "groupadd --system --gid ") && strings.HasSuffix(call, " _acme")
					}
				}
			}
			var wantErr error
			if test.removeAccount && test.cleanupPending {
				wantErr = machine.ErrRemovalPending
			}
			if err := f.host.Apply(ctx, next); !errors.Is(err, wantErr) {
				t.Fatalf("newer Apply failed during the snapshot: %v", err)
			}
			if test.cleanupPending {
				f.expectFile(finals+"/ledger", "done 39\n", 0o600)
			} else {
				f.expectAbsent(finals + "/ledger")
			}
			close(release)
			select {
			case err := <-backupDone:
				if err != nil {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("older Backup did not finish")
			}
			switch {
			case test.cleanupPending:
				f.expectFile(finals+"/ledger", "done 41\n", 0o600)
				f.expectFile(finals+"/archive", "done 42\n", 0o600)
			case test.removeAccount:
				f.expectAbsent(finals)
			default:
				f.expectAbsent(finals + "/ledger")
				f.expectFile(finals+"/archive", "done 42\n", 0o600)
			}
		})
	}
}

func TestDelayedProtectedFinalCannotPublishForPriorAccount(t *testing.T) {
	// R-JCBE-VS8R
	for _, test := range []struct {
		name  string
		reuse bool
	}{
		{name: "account omitted"},
		{name: "slug reused", reuse: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newBackupPassFixture(t)
			gid := fixtureFolderID(t)
			f.state.DataVolume = "vol-12345678"
			f.state.Version = 41
			account := &f.state.Accounts[0]
			account.GID, account.ProtectedUID = gid, gid+100
			account.Programs = []protocol.Program{
				{Name: "ledger", Data: "ledger", Generation: 41, State: protocol.ProgramRemoving},
			}
			f.put("/etc/passwd", fmt.Sprintf("acme:x:%d:%d::/srv/acme:/usr/sbin/nologin\n", gid, gid), 0o644)
			f.put("/etc/group", fmt.Sprintf("shell:x:990:\nacme:x:%d:\n", gid), 0o644)
			f.put("/srv/acme/.git/config", "", 0o600)
			const database = backupProtectedAcme + "/data/ledger/books.db"
			f.put(database, walSQLite, 0o600)
			f.putPackageStamps(f.at)
			f.apply(f.state)

			const finals = linux.BackupDir + "/data-final/acme"
			f.put(finals+"/ledger", "done 39\n", 0o600)
			removed := f.state
			removed.Version++
			removed.Backup = nil
			removed.Accounts = []protocol.Account{{
				Slug: "acme", GID: gid, ProtectedUID: gid + 100, State: protocol.AccountRemoved,
			}}
			f.apply(removed)
			f.expectAbsent(finals)

			next := removed
			next.Accounts = nil
			if test.reuse {
				next.Version++
				next.Accounts = []protocol.Account{{
					Slug: "acme", GID: gid + 200, ProtectedUID: gid + 201, State: protocol.AccountActive,
				}}
				f.put("/etc/passwd", "", 0o644)
				f.put("/etc/group", "shell:x:990:\n", 0o644)
			}
			f.apply(next)
			// The old path holds data again, either foreign or a new owner's.
			f.put(database, walSQLite, 0o600)
			if test.reuse {
				f.put(finals+"/ledger", "done 98\n", 0o600)
			}
			stopped := false
			f.execute = func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" && slices.Equal(c.Args, []string{"stop", "accountsd-litestream@acme.service"}) {
					stopped = true
					return linux.Result{ExitCode: 1}, nil
				}
				return linux.Result{}, nil
			}
			if err := f.host.Backup(t.Context(), f.state); err == nil || !stopped {
				t.Fatalf("delayed Backup did not attempt the prior account's final: %v", err)
			}
			if test.reuse {
				f.expectFile(finals+"/ledger", "done 98\n", 0o600)
			} else {
				f.expectAbsent(finals)
			}
		})
	}
}

func TestProtectedProgramFinalSkipsAccountWithoutProtectedUID(t *testing.T) {
	f := newBackupPassFixture(t)
	const data = backupProtectedAcme + "/data/ledger/books.db"
	f.put(data, walSQLite, 0o600)
	f.stream()
	f.backup()
	f.state.Accounts[0].Programs = []protocol.Program{
		{Name: "ledger", Data: "ledger", Generation: 1, State: protocol.ProgramRemoving},
	}
	f.backupCommands = nil
	f.backup()
	if len(f.backupCommands) != 0 {
		t.Fatalf("account without a protected UID ran backup commands: %v", f.backupCommands)
	}
	f.expectAbsent(linux.BackupDir + "/data-final/acme/ledger")
}

func TestProtectedProgramFinalContinuesAfterAnotherFinalFails(t *testing.T) {
	// R-JM2L-XY6B
	for _, tc := range []struct {
		name       string
		firstExit  int
		firstError string
		wantVerbs  []string
		secondDone bool
	}{
		{"unexpected exit", 2, "restic backup: exit status 2", []string{"cat", "backup", "cat", "backup"}, true},
		{"missing summary", 0, "restic backup:", []string{"cat", "backup", "cat", "backup"}, true},
		{"locked repository", 11, "restic backup: exit status 11", []string{"cat", "backup", "unlock"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBackupPassFixture(t)
			account := &f.state.Accounts[0]
			account.ProtectedUID = 20100
			f.put(backupProtectedAcme+"/data/first/books.db", walSQLite, 0o600)
			f.put(backupProtectedAcme+"/data/second/books.db", walSQLite, 0o600)
			f.stream()
			f.backup()
			account.Programs = []protocol.Program{
				{Name: "first", Data: "first", Generation: 1, State: protocol.ProgramRemoving},
				{Name: "second", Data: "second", Generation: 2, State: protocol.ProgramRemoving},
			}
			var verbs []string
			f.execute = func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" {
					if c.Args[0] == "is-active" {
						return linux.Result{ExitCode: 3}, nil
					}
					return linux.Result{}, nil
				}
				verb := c.Args[3]
				verbs = append(verbs, verb)
				if verb == "backup" {
					if slices.Contains(c.Args[4:], f.path(backupProtectedAcme+"/data/second/books.db")) {
						return linux.Result{ExitCode: tc.firstExit}, nil
					}
					if !slices.Contains(c.Args[4:], f.path(backupProtectedAcme+"/data/first/books.db")) {
						t.Fatalf("second final did not exclude first database: %v", c.Args)
					}
					f.summary(c)
				}
				return linux.Result{}, nil
			}
			if err := f.host.Backup(t.Context(), f.state); err == nil {
				t.Fatal("failed first final returned nil")
			}
			if !slices.Equal(verbs, tc.wantVerbs) {
				t.Fatalf("restic commands = %v, want %v", verbs, tc.wantVerbs)
			}
			const directory = linux.BackupDir + "/data-final/acme"
			if record, err := os.ReadFile(f.path(directory + "/first")); err != nil || !strings.HasPrefix(string(record), "failed 1 "+tc.firstError) {
				t.Fatalf("first record = %q, %v", record, err)
			}
			if tc.secondDone {
				f.expectFile(directory+"/second", "done 2\n", 0o600)
			}
		})
	}
}

func TestWholeRestoreUsesProtectedTargetAndManifest(t *testing.T) {
	// R-LVRV-KKUU R-L65Z-JEA9 R-KCWE-CWHL R-KFC7-4FYZ R-J8NP-QH0O
	f := newHardeningFixture(t)
	f.putBackupProgramStamps()
	state := wholeRestoreState()
	state.Backup.Restore.Accounts[0].Databases = []string{
		"data/app.db", "protected/data/ledger/books.db", wholeRestoreProtectedBoundaryPath(),
	}
	const work = linux.ProtectedRoot + "/.accountsd-restore-acme"
	var protectedCommands []string
	f.executeBackupFixtures(func(c linux.Command) (linux.Result, error) {
		if c.Name == f.path(linux.LitestreamPath) {
			f.checkRestoreLitestream(c, state, "-if-replica-exists")
			if want := []string{"-o", f.path(work + "/.database"), f.path(backupProtectedAcme + "/data/ledger/books.db")}; !slices.Equal(c.Args[5:], want) {
				t.Fatalf("protected database command = %v, want %v", c.Args[5:], want)
			}
			f.put(work+"/.database", "restored protected replica", 0o600)
			protectedCommands = append(protectedCommands, "replica")
			return linux.Result{}, nil
		}
		switch args := c.Args[3:]; args[0] {
		case "snapshots":
			if len(args) == 2 {
				return linux.Result{ExitCode: 10}, nil
			}
			row := map[string]any{"id": "snapshot", "time": restoreAsOf, "paths": []string{
				f.path(backupProtectedAcme), f.path(linux.BackupDir + "/manifest/acme"),
			}}
			if err := json.NewEncoder(c.Stdout).Encode([]any{row}); err != nil {
				t.Fatal(err)
			}
		case "restore":
			if args[1] == "snapshot:"+f.path("/srv") {
				f.put("/srv/.accountsd-restore-acme/acme/data/app.db", "team database", 0o600)
				break
			}
			want := []string{"restore", "snapshot:" + f.path(linux.ProtectedRoot), "--target", f.path(work), "--include", "/acme", "--overwrite", "if-changed"}
			if !slices.Equal(args, want) {
				t.Fatalf("protected restore = %v, want %v", args, want)
			}
			f.expectMode(linux.ProtectedRoot, 0o755)
			f.expectMode(work, 0o700)
			f.put(work+"/acme/bin/program", "protected files", 0o750)
			protectedCommands = append(protectedCommands, "files")
		case "dump":
			if want := []string{"dump", "snapshot", f.path(linux.BackupDir + "/manifest/acme")}; !slices.Equal(args, want) {
				t.Fatalf("manifest command = %v, want %v", args, want)
			}
			restoreStdout(t, c, "23456 34567 0640 protected/data/ledger/books.db\n")
			protectedCommands = append(protectedCommands, "manifest")
		default:
			t.Fatalf("unexpected restic command %v", args)
		}
		return linux.Result{}, nil
	})
	f.prepareWholeRestore(state)
	f.backup(state)
	f.backup(state)
	report := f.backupReport(state)
	if report.HostBackup.Restored.State != protocol.StepDone || report.Backups[0].Restored.State != protocol.StepDone {
		t.Fatalf("host restore = %+v, account restore = %+v", report.HostBackup, report.Backups[0])
	}
	if !slices.Equal(protectedCommands, []string{"files", "manifest", "replica"}) {
		t.Fatalf("protected commands = %v", protectedCommands)
	}
	f.expectFile("/srv/acme/data/app.db", "team database", 0o600)
	f.expectFile(backupProtectedAcme+"/bin/program", "protected files", 0o750)
	f.expectFile(backupProtectedAcme+"/data/ledger/books.db", "restored protected replica", 0o640)
	if !slices.Contains(f.commands, "chown --no-dereference 23456:34567 "+f.path(work+"/.database")) {
		t.Fatal("protected replica did not use manifest ownership")
	}
	f.expectAbsent(work)
}

func TestPartialRestoreUsesProtectedFolder(t *testing.T) {
	// R-KFC7-4FYZ R-KV6W-3GM0 R-KWES-H8CP R-EDOR-CT1E R-LWZR-YCLJ
	f := newHardeningFixture(t)
	f.putBackupProgramStamps()
	state := partialRestoreState()
	state.Accounts[0].ProtectedUID = 20100
	state.Backup.Restores = []protocol.RestoreRequest{
		{ID: "a_db", Account: "acme", Kind: protocol.RestoreDatabase, Path: "data/ledger/books.db", AsOf: restoreAsOf, Protected: true},
		{ID: "b_files", Account: "acme", Kind: protocol.RestoreFiles, Path: "bin/prog[1]", AsOf: restoreAsOf, Protected: true},
		{ID: "c_user", Account: "acme", Kind: protocol.RestoreFiles, User: "alice", AsOf: restoreAsOf, Protected: true},
		{ID: "d_disabled", Account: "bravo", Kind: protocol.RestoreDatabase, Path: "data/old.db", AsOf: restoreAsOf, Protected: true},
		{ID: "e_link", Account: "acme", Kind: protocol.RestoreDatabase, Path: "data/linked/old.db", AsOf: restoreAsOf, Protected: true},
	}
	state.Accounts = append(state.Accounts, protocol.Account{Slug: "bravo", GID: 20002, State: protocol.AccountActive})
	state.Users = append(state.Users, protocol.User{Name: "alice", Account: "acme", State: protocol.UserActive})
	f.backupDirs(backupProtectedAcme+"/data/ledger", "/outside")
	if err := os.Symlink(f.path("/outside"), f.path(backupProtectedAcme+"/data/linked")); err != nil {
		t.Fatal(err)
	}
	var commands []linux.Command
	f.executeBackupFixtures(func(c linux.Command) (linux.Result, error) {
		commands = append(commands, c)
		if c.Name == f.path(linux.LitestreamPath) {
			f.checkRestoreLitestream(c, state, "-timestamp")
			if c.Args[8] != f.path(backupProtectedAcme+"/data/ledger/books.db") ||
				filepath.Dir(filepath.Dir(c.Args[7])) != f.path(linux.ProtectedRoot) {
				t.Fatalf("protected database restore command = %v", c.Args)
			}
			f.put(strings.TrimPrefix(c.Args[7], f.root), "database copy", 0o666)
		} else {
			f.checkRestoreRestic(c, state, "acme")
			switch args := c.Args[3:]; args[0] {
			case "snapshots":
				if err := json.NewEncoder(c.Stdout).Encode([]any{map[string]any{"id": "snapshot", "time": restoreAsOf}}); err != nil {
					t.Fatal(err)
				}
			case "restore":
				if args[1] != "snapshot:"+f.path(backupProtectedAcme) || filepath.Dir(filepath.Dir(args[3])) != f.path(linux.ProtectedRoot) ||
					!slices.Equal(args[4:], []string{"--include", `/bin/prog\[1]`}) {
					t.Fatalf("protected files restore command = %v", args)
				}
				f.put(strings.TrimPrefix(args[3], f.root)+"/bin/prog[1]", "protected program copy", 0o750)
			default:
				t.Fatalf("unexpected restic command = %v", args)
			}
		}
		return linux.Result{}, nil
	})
	f.failedBackupPass(state)
	got := f.backupReport(state).Restores
	if len(got) != 5 || got[0].State != protocol.StepDone || got[1].State != protocol.StepDone ||
		got[2].Error != machine.ErrInvalidState.Error() || got[3].Error != machine.ErrInvalidState.Error() ||
		got[4].State != protocol.StepFailed || len(commands) != 3 {
		t.Fatalf("restores = %+v, commands = %v", got, commands)
	}
	f.expectFile(backupProtectedAcme+"/"+got[0].Copy, "database copy", 0o600)
	f.expectFile(backupProtectedAcme+"/"+got[1].Copy, "protected program copy", 0o750)
	f.expectMode(backupProtectedAcme+"/restored", 0o750)
	if want := "chown --no-dereference 20100:20100 " + commands[0].Args[7]; !slices.Contains(f.commands, want) {
		t.Fatalf("protected database did not get %q", want)
	}
	if want := fmt.Sprintf("chown --no-dereference 0:%d %s", state.Accounts[0].GID, commands[2].Args[6]); !slices.Contains(f.commands, want) {
		t.Fatalf("protected files directory did not get %q", want)
	}
	matches, err := filepath.Glob(f.path(linux.ProtectedRoot + "/.accountsd-restore-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("remaining protected restore work = %v, %v", matches, err)
	}
	f.expectAbsent("/outside/old.restored-20261118T120000Z.db")
}
