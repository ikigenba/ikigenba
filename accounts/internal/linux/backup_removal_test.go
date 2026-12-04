package linux_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/ikigenba/ikigenba/accounts/internal/linux"
	"github.com/ikigenba/ikigenba/accounts/internal/machine"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
)

const acmeRemovalRecord = linux.BackupDir + "/removed/acme"

func newRemovalBackupFixture(t *testing.T) (*backupPassFixture, int64) {
	t.Helper()
	f := newBackupPassFixture(t)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		f.put("/srv/acme/data/app.db"+suffix, walSQLite, 0o600)
	}
	f.put("/home/alice/file", "home file\n", 0o600)
	f.state.Users = []protocol.User{{Name: "alice", Account: "acme", State: protocol.UserLocked}}
	gid := fixtureFolderID(t)
	f.state.Accounts[0].GID = gid
	f.state.Accounts[0].State = protocol.AccountRemoved
	return f, gid
}

func recordRemovalCommands(f *backupPassFixture, answer func(linux.Command) (linux.Result, error)) *[]linux.Command {
	base := f.env.Execute
	var calls []linux.Command
	f.env.Execute = func(ctx context.Context, c linux.Command) (linux.Result, error) {
		if c.Name == f.path(linux.ResticPath) || c.Name == "systemctl" && c.Args[0] == "is-active" {
			calls = append(calls, c)
			return answer(c)
		}
		return base(ctx, c)
	}
	f.host = linux.New(f.env)
	return &calls
}

func assertRemovalCommands(t *testing.T, f *backupPassFixture, calls []linux.Command, want ...[]string) {
	t.Helper()
	var got [][]string
	b := f.state.Backup
	for _, c := range calls {
		if c.Name == "systemctl" {
			got = append(got, append([]string{c.Name}, c.Args...))
			if len(c.Env) != 0 {
				t.Fatalf("systemctl inherited backup credentials: %v", c.Env)
			}
			continue
		}
		if len(c.Args) < 4 || c.Name != f.path(linux.ResticPath) {
			t.Fatalf("unexpected command: %+v", c)
		}
		repo := "s3:s3." + b.Region + ".amazonaws.com/" + b.Bucket + "/" + protocol.FilesPrefix("acme")
		creds := b.Accounts[0].Credentials
		env := []string{"AWS_ACCESS_KEY_ID=" + creds.AccessKeyID, "AWS_SECRET_ACCESS_KEY=" + creds.SecretAccessKey,
			"AWS_SESSION_TOKEN=" + creds.SessionToken, "AWS_DEFAULT_REGION=" + b.Region, "RESTIC_CACHE_DIR=" + f.path(linux.ResticCache+"/acme")}
		if !slices.Equal(c.Args[:3], []string{"-r", repo, "--insecure-no-password"}) || !slices.Equal(c.Env, env) || c.Stdout == nil {
			t.Fatalf("invalid restic invocation: %+v", c)
		}
		got = append(got, c.Args[3:])
	}
	if !slices.EqualFunc(got, want, slices.Equal[[]string]) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

var acmeRemovalUnitChecks = [][]string{
	{"systemctl", "is-active", linux.AccountSlice("acme")},
	{"systemctl", "is-active", "accountsd-litestream@acme.service"},
}

func stoppedRemovalUnit(c linux.Command) linux.Result {
	if c.Args[1] == linux.AccountSlice("acme") {
		return linux.Result{ExitCode: 3, Stdout: []byte("inactive\n")}
	}
	return linux.Result{ExitCode: 6, Stdout: []byte("failed\n")}
}

func TestRemovalFinalSnapshotsTheWholeFolderOnce(t *testing.T) {
	for _, status := range []int{0, 3} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			// A credential with the same bytes as a stop state is valid.
			f.state.Backup.Accounts[0].Credentials.SessionToken = "inactive"
			f.put(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid+1), 0o600)
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" {
					return stoppedRemovalUnit(c), nil
				}
				switch c.Args[3] {
				case "cat":
					return linux.Result{ExitCode: 10}, nil
				case "backup":
					return linux.Result{ExitCode: status}, nil
				default:
					return linux.Result{}, nil
				}
			})
			f.backup()
			want := slices.Concat(acmeRemovalUnitChecks, [][]string{
				{"cat", "config"}, {"init"}, {"backup", "--json", "--host", "acme", f.path("/srv/acme")},
			}, acmeRemovalUnitChecks)
			assertRemovalCommands(t, f, *calls, want...)
			f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid), 0o600)
			*calls = nil
			f.host = linux.New(f.env)
			f.backup()
			assertRemovalCommands(t, f, *calls)
		})
	}
}

func TestRemovalFinalDoesNotFollowRecordSymlink(t *testing.T) {
	f, gid := newRemovalBackupFixture(t)
	done := fmt.Sprintf("done %d\n", gid)
	const target = linux.BackupDir + "/other-record"
	f.put(target, done, 0o644)
	if err := os.MkdirAll(f.path(linux.BackupDir+"/removed"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.path(target), f.path(acmeRemovalRecord)); err != nil {
		t.Fatal(err)
	}
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			return stoppedRemovalUnit(c), nil
		}
		return linux.Result{}, nil
	})
	f.backup()
	want := slices.Concat(acmeRemovalUnitChecks, [][]string{
		{"cat", "config"}, {"backup", "--json", "--host", "acme", f.path("/srv/acme")},
	}, acmeRemovalUnitChecks)
	assertRemovalCommands(t, f, *calls, want...)
	f.expectFile(acmeRemovalRecord, done, 0o600)
	f.expectFile(target, done, 0o644)
}

func TestRemovalFinalWaitsForExactStoppedStates(t *testing.T) {
	for _, output := range []string{"deactivating\n", "inactive", "inactive\n\n", " failed\n", ""} {
		t.Run(fmt.Sprintf("%q", output), func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			record := fmt.Sprintf("failed %d previous failure\n", gid)
			f.put(acmeRemovalRecord, record, 0o600)
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" && c.Args[1] == "accountsd-litestream@acme.service" {
					return linux.Result{ExitCode: 3, Stdout: []byte(output)}, nil
				}
				return stoppedRemovalUnit(c), nil
			})
			f.backup()
			assertRemovalCommands(t, f, *calls, acmeRemovalUnitChecks...)
			f.expectFile(acmeRemovalRecord, record, 0o600)
		})
	}
}

func TestRemovalFinalLeavesRecordOnInitialUnitCheckFailure(t *testing.T) {
	f, gid := newRemovalBackupFixture(t)
	record := fmt.Sprintf("failed %d earlier failure\n", gid)
	f.put(acmeRemovalRecord, record, 0o600)
	launch := errors.New("systemctl could not start")
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" && c.Args[1] == "accountsd-litestream@acme.service" {
			return linux.Result{}, launch
		}
		return stoppedRemovalUnit(c), nil
	})
	if err := f.host.Backup(t.Context(), f.state); !errors.Is(err, launch) {
		t.Fatalf("expected the unit check launch error, got %v", err)
	}
	assertRemovalCommands(t, f, *calls, acmeRemovalUnitChecks...)
	f.expectFile(acmeRemovalRecord, record, 0o600)
}

func TestRemovalFinalOnlyRunsForOwnedDirectory(t *testing.T) {
	for _, entry := range []string{"missing", "file", "link", "other-gid"} {
		t.Run(entry, func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			account := f.path("/srv/acme")
			if entry == "other-gid" {
				f.state.Accounts[0].GID = gid + 1
			} else {
				target := f.path("/srv/other")
				if err := os.Rename(account, target); err != nil {
					t.Fatal(err)
				}
				switch entry {
				case "file":
					f.put("/srv/acme", "unrelated file", 0o600)
				case "link":
					if err := os.Symlink(target, account); err != nil {
						t.Fatal(err)
					}
				}
			}
			calls := recordRemovalCommands(f, func(linux.Command) (linux.Result, error) {
				t.Fatal("unexpected final for an unowned entry")
				return linux.Result{}, nil
			})
			f.backup()
			assertRemovalCommands(t, f, *calls)
			f.expectAbsent(acmeRemovalRecord)
		})
	}
}

func TestRemovalFinalRetriesAfterUnitRestarts(t *testing.T) {
	f, gid := newRemovalBackupFixture(t)
	var unitChecks int
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			unitChecks++
			if unitChecks == 4 {
				return linux.Result{ExitCode: 0, Stdout: []byte("active\n"), Stderr: []byte("not part of the record\n")}, nil
			}
			return stoppedRemovalUnit(c), nil
		}
		return linux.Result{}, nil
	})
	err := f.host.Backup(t.Context(), f.state)
	var failure *linux.CommandError
	if !errors.As(err, &failure) || failure.Label != "systemctl is-active" || string(failure.Result.Stdout) != "active\n" {
		t.Fatalf("unit restarted during removal final: %v", err)
	}
	f.expectFile(acmeRemovalRecord, fmt.Sprintf("failed %d %s\n", gid, failure), 0o600)
	want := slices.Concat(acmeRemovalUnitChecks, [][]string{
		{"cat", "config"}, {"backup", "--json", "--host", "acme", f.path("/srv/acme")},
	}, acmeRemovalUnitChecks)
	assertRemovalCommands(t, f, *calls, want...)
	*calls = nil
	f.backup()
	assertRemovalCommands(t, f, *calls, want...)
	f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid), 0o600)
}

func TestRemovalFinalRecordsResticErrorAndUnlocks(t *testing.T) {
	f, gid := newRemovalBackupFixture(t)
	failing := true
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			return stoppedRemovalUnit(c), nil
		}
		if c.Args[3] == "cat" && failing {
			secret := f.state.Backup.Accounts[0].Credentials.SecretAccessKey
			return linux.Result{ExitCode: 11, Stderr: []byte("earlier detail\n" + secret + "\rlocked\n \t\n")}, nil
		}
		return linux.Result{}, nil
	})
	if err := f.host.Backup(t.Context(), f.state); err == nil {
		t.Fatal("locked repository did not fail the removal final")
	}
	want := slices.Concat(acmeRemovalUnitChecks, [][]string{{"cat", "config"}, {"unlock"}}, acmeRemovalUnitChecks)
	assertRemovalCommands(t, f, *calls, want...)
	f.expectFile(acmeRemovalRecord, fmt.Sprintf("failed %d restic cat: exit status 11: %s locked\n", gid, machine.Redacted), 0o600)
	*calls, failing = nil, false
	f.backup()
	want = slices.Concat(acmeRemovalUnitChecks, [][]string{
		{"cat", "config"}, {"backup", "--json", "--host", "acme", f.path("/srv/acme")},
	}, acmeRemovalUnitChecks)
	assertRemovalCommands(t, f, *calls, want...)
	f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid), 0o600)
}

func TestRemovalFinalRequiresUsableCredentials(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(fmt.Sprint(missing), func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			if missing {
				f.state.Backup.Accounts = nil
			} else {
				f.state.Backup.Accounts[0].Credentials.SessionToken = "invalid token"
			}
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name != "systemctl" {
					t.Fatalf("restic ran with unusable credentials: %v", c.Args)
				}
				return stoppedRemovalUnit(c), nil
			})
			if err := f.host.Backup(t.Context(), f.state); err == nil {
				t.Fatal("missing credentials did not fail the removal final")
			}
			assertRemovalCommands(t, f, *calls, slices.Concat(acmeRemovalUnitChecks, acmeRemovalUnitChecks)...)
			f.expectFile(acmeRemovalRecord, fmt.Sprintf("failed %d %s\n", gid, machine.NoCredentials), 0o600)
		})
	}
}

func TestBackupPassesPreserveRemovalRecordsAndInspectIgnoresThem(t *testing.T) {
	// R-UK7C-XVLL
	f := newBackupPassFixture(t)
	f.put("/srv/acme/data/app.db", walSQLite, 0o600)
	f.stream()
	f.backup()
	active := f.state
	before := f.report()
	if len(before.Backups) != 1 || before.Backups[0].Snapshot.IsZero() {
		t.Fatalf("expected an active backup to drop: %+v", before.Backups)
	}
	removed := active
	removed.Accounts = []protocol.Account{{Slug: "acme", State: protocol.AccountRemoved, GID: active.Accounts[0].GID}}
	f.state = removed
	beforeRemoved := f.report()
	first := fmt.Sprintf("done %d\n", f.state.Accounts[0].GID)
	const sparePath = linux.BackupDir + "/removed/spare"
	const spare = "failed 20002 earlier attempt\n"
	f.put(acmeRemovalRecord, first, 0o600)
	f.put(sparePath, spare, 0o600)
	assertSameRemovalBackupReport(t, beforeRemoved, f.report())
	f.state = active
	assertSameRemovalBackupReport(t, before, f.report())
	absent := active
	absent.Backup = nil
	absent.Accounts = nil
	for _, state := range []protocol.DesiredState{removed, absent} {
		f.state = state
		for _, pass := range []func(){f.backup, f.stream} {
			pass()
			f.expectFile(acmeRemovalRecord, first, 0o600)
			f.expectFile(sparePath, spare, 0o600)
		}
	}
	f.state = active
	f.host = linux.New(f.env)
	report := f.report()
	if len(report.Backups) != 1 || !report.Backups[0].Snapshot.IsZero() || report.Backups[0].Error != "" {
		t.Fatalf("Inspect did not drop the other backup facts: %+v", report.Backups)
	}
}

func assertSameRemovalBackupReport(t *testing.T, before, after protocol.Report) {
	t.Helper()
	if !reflect.DeepEqual(before.Backups, after.Backups) || before.HostBackup != after.HostBackup ||
		!slices.Equal(before.Restores, after.Restores) {
		t.Fatalf("Inspect changed backup facts after adding removal records: accounts=%+v host=%+v restores=%+v", after.Backups, after.HostBackup, after.Restores)
	}
}
