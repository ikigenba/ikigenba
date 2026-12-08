package linux_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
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
		slug := b.Accounts[0].Account
		repo := "s3:s3." + b.Region + ".amazonaws.com/" + b.Bucket + "/" + protocol.FilesPrefix(slug)
		creds := b.Accounts[0].Credentials
		env := []string{"AWS_ACCESS_KEY_ID=" + creds.AccessKeyID, "AWS_SECRET_ACCESS_KEY=" + creds.SecretAccessKey,
			"AWS_SESSION_TOKEN=" + creds.SessionToken, "AWS_DEFAULT_REGION=" + b.Region, "RESTIC_CACHE_DIR=" + f.path(linux.ResticCache+"/"+slug)}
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
		return linux.Result{ExitCode: 3, Stdout: []byte("active\n")}
	}
	return linux.Result{ExitCode: 4, Stdout: []byte("activating\n")}
}

func TestRemovalFinalUsesOnlyAccountFolder(t *testing.T) {
	// R-OWZK-RK3C
	for _, includeTeam := range []bool{true, false} {
		t.Run(fmt.Sprintf("team folder %t", includeTeam), func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			f.state.Accounts[0].ProtectedUID = 20100
			f.put("/srv/protected/acme/data/old.db-wal", "legacy wal", 0o600)
			f.put("/srv/acme/bin/run", "protectable program", 0o700)
			f.put("/srv/acme/data/ledger/books.db-wal", "protected data wal", 0o600)
			var paths []string
			if includeTeam {
				paths = append(paths, f.path("/srv/acme"))
			} else if err := os.Rename(f.path("/srv/acme"), f.path("/srv/other")); err != nil {
				t.Fatal(err)
			}
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" {
					return stoppedRemovalUnit(c), nil
				}
				return linux.Result{}, nil
			})
			f.backup()
			if !includeTeam {
				assertRemovalCommands(t, f, *calls)
				f.expectAbsent(acmeRemovalRecord)
				return
			}
			assertRemovalCommands(t, f, *calls, acmeRemovalUnitChecks[0], acmeRemovalUnitChecks[1],
				[]string{"cat", "config"}, append([]string{"backup", "--json", "--host", "acme"}, paths...),
				acmeRemovalUnitChecks[0], acmeRemovalUnitChecks[1])
			f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid), 0o600)
		})
	}
}

func TestProtectedAccountBacksUpThroughRemoval(t *testing.T) {
	// R-OWZK-RK3C R-3EJQ-1316 R-32CQ-7DM8 R-3JFB-K5ZY
	f := newBackupPassFixture(t)
	gid := fixtureFolderID(t)
	f.state.Accounts[0].Slug = "protected"
	f.state.Accounts[0].GID = gid
	f.state.Backup.Accounts[0].Account = "protected"
	f.put("/srv/protected/data/app.db", walSQLite, 0o600)
	f.stream()
	f.backup()
	if got := f.report().Backups; len(got) != 1 || got[0].Account != "protected" ||
		got[0].Snapshot.IsZero() || len(got[0].Databases) != 1 || got[0].Databases[0].Path != "data/app.db" {
		t.Fatalf("active backup report = %+v", got)
	}
	const config = linux.BackupDir + "/protected.yml"
	const manifest = linux.BackupDir + "/manifest/protected"
	f.stat(config)
	f.stat(manifest)

	f.state.Accounts[0].State = protocol.AccountRemoved
	f.stream()
	f.expectAbsent(config)
	f.expectAbsent(manifest)
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			return linux.Result{ExitCode: 3}, nil
		}
		return linux.Result{}, nil
	})
	f.backup()
	slice := []string{"systemctl", "is-active", linux.AccountSlice("protected")}
	unit := []string{"systemctl", "is-active", "accountsd-litestream@protected.service"}
	assertRemovalCommands(t, f, *calls, slice, unit, []string{"cat", "config"},
		[]string{"backup", "--json", "--host", "protected", f.path("/srv/protected")}, slice, unit)
	f.expectFile(linux.BackupDir+"/removed/protected", fmt.Sprintf("done %d\n", gid), 0o600)
}

func TestRemovalFinalSnapshotsTheWholeFolderOnce(t *testing.T) {
	// R-OWZK-RK3C
	for _, status := range []int{0, 3} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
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

func TestRemovalFinalWaitsIfEitherUnitAnswersZero(t *testing.T) {
	// R-OWZK-RK3C
	for _, unit := range acmeRemovalUnitChecks {
		t.Run(unit[2], func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			record := fmt.Sprintf("failed %d previous failure\n", gid)
			f.put(acmeRemovalRecord, record, 0o600)
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" && c.Args[1] == unit[2] {
					return linux.Result{ExitCode: 0, Stdout: []byte("inactive\n")}, nil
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
	// R-OWZK-RK3C
	for _, tc := range []struct {
		name             string
		firstRestart     string
		sliceProbeFailed bool
	}{
		{"both active", acmeRemovalUnitChecks[0][2], false},
		{"only Litestream active", acmeRemovalUnitChecks[1][2], false},
		{"Litestream active after slice probe launch failure", acmeRemovalUnitChecks[1][2], true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			secret := f.state.Backup.Host.SessionToken
			var unitChecks int
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" {
					unitChecks++
					if unitChecks == 3 && tc.sliceProbeFailed {
						return linux.Result{}, errors.New("slice probe did not launch")
					}
					if unitChecks == 4 || unitChecks == 3 && c.Args[1] == tc.firstRestart {
						return linux.Result{
							ExitCode: 0, Stdout: []byte("failed\n" + secret),
							Stderr: []byte("earlier detail\n" + c.Args[1] + " " + secret + "\n \t\n"),
						}, nil
					}
					return stoppedRemovalUnit(c), nil
				}
				return linux.Result{}, nil
			})
			err := f.host.Backup(t.Context(), f.state)
			var failure *linux.CommandError
			if !errors.As(err, &failure) || failure.Label != "systemctl is-active" || failure.Result.ExitCode != 0 || failure.Err != nil {
				t.Fatalf("unit restarted during removal final: %v", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatal("unit check error exposed the host credential")
			}
			wantStdout := "failed\n" + machine.Redacted
			wantStderr := "earlier detail\n" + tc.firstRestart + " " + machine.Redacted + "\n \t\n"
			if string(failure.Result.Stdout) != wantStdout || string(failure.Result.Stderr) != wantStderr {
				t.Fatal("unit check error did not carry the selected probe's redacted output")
			}
			f.expectFile(acmeRemovalRecord, fmt.Sprintf("failed %d %s: %s %s\n", gid, failure, tc.firstRestart, machine.Redacted), 0o600)
			want := slices.Concat(acmeRemovalUnitChecks, [][]string{
				{"cat", "config"}, {"backup", "--json", "--host", "acme", f.path("/srv/acme")},
			}, acmeRemovalUnitChecks)
			assertRemovalCommands(t, f, *calls, want...)
			*calls = nil
			f.backup()
			assertRemovalCommands(t, f, *calls, want...)
			f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid), 0o600)
		})
	}
}

func TestRemovalFinalRecordsResticErrorAndUnlocks(t *testing.T) {
	// R-OWZK-RK3C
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

func TestRemovalFinalStopsResticAfterInitOrBackupFailure(t *testing.T) {
	for _, verb := range []string{"init", "backup"} {
		t.Run(verb, func(t *testing.T) {
			f, gid := newRemovalBackupFixture(t)
			calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
				if c.Name == "systemctl" {
					return stoppedRemovalUnit(c), nil
				}
				switch c.Args[3] {
				case verb:
					return linux.Result{ExitCode: 1, Stderr: []byte("repository error\n")}, nil
				case "cat":
					return linux.Result{ExitCode: 10}, nil
				default:
					return linux.Result{}, nil
				}
			})
			if err := f.host.Backup(t.Context(), f.state); err == nil {
				t.Fatalf("restic %s failed without failing the pass", verb)
			}
			restic := [][]string{{"cat", "config"}, {"init"}}
			if verb == "backup" {
				restic = append(restic, []string{"backup", "--json", "--host", "acme", f.path("/srv/acme")})
			}
			assertRemovalCommands(t, f, *calls, slices.Concat(acmeRemovalUnitChecks, restic, acmeRemovalUnitChecks)...)
			f.expectFile(acmeRemovalRecord, fmt.Sprintf("failed %d restic %s: exit status 1: repository error\n", gid, verb), 0o600)
		})
	}
}

func TestRemovalFinalRequiresUsableCredentials(t *testing.T) {
	// R-OWZK-RK3C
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

func TestRemovalFinalRequiresBackupConfiguration(t *testing.T) {
	f, gid := newRemovalBackupFixture(t)
	record := fmt.Sprintf("failed %d earlier attempt\n", gid)
	f.put(acmeRemovalRecord, record, 0o600)
	calls := recordRemovalCommands(f, func(linux.Command) (linux.Result, error) {
		t.Fatal("unexpected final without usable backup configuration")
		return linux.Result{}, nil
	})
	f.state.Backup.Settings.EveryMinutes = 0
	f.backup()
	f.expectFile(acmeRemovalRecord, record, 0o600)
	f.state.Backup = nil
	f.backup()
	f.expectFile(acmeRemovalRecord, record, 0o600)
	assertRemovalCommands(t, f, *calls)
}

func TestRemovalFinalWaitsForWholeHostRestore(t *testing.T) {
	// R-OWZK-RK3C
	f, gid := newRemovalBackupFixture(t)
	f.state.DataVolume = "vol-12345678"
	f.state.Backup.Restore = &protocol.HostRestore{ID: "replacement"}
	previous := fmt.Sprintf("failed %d earlier attempt\n", gid)
	const sparePath = linux.BackupDir + "/removed/spare"
	const spare = "done 20002\n"
	f.put(acmeRemovalRecord, previous, 0o600)
	f.put(sparePath, spare, 0o600)
	var restoreCalls [][]string
	calls := recordRemovalCommands(f, func(c linux.Command) (linux.Result, error) {
		if c.Name == "systemctl" {
			return stoppedRemovalUnit(c), nil
		}
		if f.state.Backup.Restore != nil {
			restoreCalls = append(restoreCalls, c.Args)
			return linux.Result{ExitCode: 10}, nil
		}
		return linux.Result{}, nil
	})
	withheld := f.state
	withheld.Accounts, withheld.Users = nil, nil
	f.prepareWholeRestore(withheld)
	*calls = nil
	f.backup()
	b := f.state.Backup
	repo := "s3:s3." + b.Region + ".amazonaws.com/" + b.Bucket + "/" + strings.TrimSuffix(b.HostPrefix, "/")
	wantRestore := [][]string{{"-r", repo, "--insecure-no-password", "snapshots", "--json"}}
	if !slices.EqualFunc(restoreCalls, wantRestore, slices.Equal[[]string]) || len(*calls) != 1 {
		t.Fatalf("commands with a restore = %v, expected only %q", *calls, wantRestore)
	}
	if restored := f.report().HostBackup.Restored; restored.State != protocol.StepDone {
		t.Fatalf("host restore did not run: %+v", restored)
	}
	f.expectFile(acmeRemovalRecord, previous, 0o600)
	f.expectFile(sparePath, spare, 0o600)
	f.expectFile("/srv/acme/data/app.db", walSQLite, 0o600)

	f.state.Backup.Restore = nil
	*calls = nil
	f.backup()
	want := slices.Concat(acmeRemovalUnitChecks, [][]string{
		{"cat", "config"}, {"backup", "--json", "--host", "acme", f.path("/srv/acme")},
	}, acmeRemovalUnitChecks)
	assertRemovalCommands(t, f, *calls, want...)
	f.expectFile(acmeRemovalRecord, fmt.Sprintf("done %d\n", gid), 0o600)
	f.expectFile(sparePath, spare, 0o600)
}

func TestBackupPassesPreserveRemovalRecordsAndInspectIgnoresThem(t *testing.T) {
	// R-OZFD-J3KQ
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
	for _, state := range []protocol.DesiredState{active, removed, absent} {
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
