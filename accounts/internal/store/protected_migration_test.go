package store_test

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ikigenba/ikigenba/accounts"
	"github.com/ikigenba/ikigenba/accounts/internal/protocol"
	"github.com/ikigenba/ikigenba/accounts/internal/store"
	"github.com/ikigenba/ikigenba/accounts/internal/valid"
	"github.com/ikigenba/ikigenba/appkit/db"
)

// R-6EKD-IUPB
func TestEmbeddedProtectedMigration(t *testing.T) {
	want := `ALTER TABLE accounts ADD COLUMN protected_uid INTEGER NOT NULL DEFAULT 0;
UPDATE accounts SET protected_uid = (SELECT value FROM counters WHERE name = 'uid_gid') + (SELECT count(*) FROM accounts AS a WHERE a.slug <= accounts.slug);
UPDATE counters SET value = value + (SELECT count(*) FROM accounts) WHERE name = 'uid_gid';
CREATE TABLE protected_groups (name TEXT PRIMARY KEY REFERENCES names(name), account TEXT NOT NULL REFERENCES accounts(slug) ON DELETE CASCADE, gid INTEGER NOT NULL, program INTEGER NOT NULL) WITHOUT ROWID;
CREATE INDEX protected_groups_account ON protected_groups(account, name);
CREATE TABLE protected_members (group_name TEXT NOT NULL REFERENCES protected_groups(name) ON DELETE CASCADE, user_name TEXT NOT NULL REFERENCES ssh_users(name) ON DELETE CASCADE, PRIMARY KEY (group_name, user_name)) WITHOUT ROWID;
CREATE INDEX protected_members_user ON protected_members(user_name, group_name);
CREATE TABLE protected_programs (account TEXT NOT NULL REFERENCES accounts(slug) ON DELETE CASCADE, name TEXT NOT NULL, data TEXT NOT NULL, state TEXT NOT NULL, sha256 TEXT NOT NULL, installed_by TEXT NOT NULL, installed INTEGER NOT NULL, generation INTEGER NOT NULL, source_uid INTEGER NOT NULL, source_path TEXT NOT NULL, discard INTEGER NOT NULL, reason TEXT NOT NULL, PRIMARY KEY (account, name)) WITHOUT ROWID;
ALTER TABLE restores ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
`
	eq(t, string(value(t, result(fs.ReadFile(accounts.Migrations(), "0011_protected.sql")))), want)
}

func advanceEarlierIDs(tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO counters (name, value) VALUES ('uid_gid', ?)
		ON CONFLICT (name) DO UPDATE SET value = excluded.value`, id)
	return err
}

func seedEarlierAccount(t *testing.T, d *db.DB, h store.Host, slug string, gid int64) store.Account {
	t.Helper()
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO names (name) VALUES (?)", slug); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO accounts
			(slug, host, state, reason, gid, version, removed_version, change_id, operation, created, created_by)
			VALUES (?, ?, 'active', '', ?, 1, 0, '', '', ?, ?)`, slug, h.Name, gid, baseTime.Unix(), caller.UserID); err != nil {
			return err
		}
		return advanceEarlierIDs(tx, gid)
	}), nil)
	return store.Account{Slug: slug, GID: gid}
}

func seedEarlierUser(t *testing.T, d *db.DB, account store.Account, name string, uid int64) store.User {
	t.Helper()
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO names (name) VALUES (?)", name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ssh_users
			(name, account, state, uid, version, last_sign_in, created, created_by)
			VALUES (?, ?, 'active', ?, 1, ?, ?, ?)`, name, account.Slug, uid, time.Time{}.Unix(), baseTime.Unix(), caller.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO ssh_keys (name, key_type, body, line) VALUES (?, ?, ?, ?)",
			name, firstKey.Type, firstKey.Body, firstKey.Line); err != nil {
			return err
		}
		return advanceEarlierIDs(tx, uid)
	}), nil)
	return store.User{Name: name, UID: uid}
}

func protectedFixture(t *testing.T) (*db.DB, *store.Store, *time.Time, func(*db.DB) *store.Store) {
	t.Helper()
	now := baseTime
	path := filepath.Join(t.TempDir(), "record.db")
	cfg := store.Config{Now: func() time.Time { return now }, Rand: new(counterRandom)}
	d, s := open(t, path, accounts.Migrations(), cfg)
	return d, s, &now, func(current *db.DB) *store.Store {
		t.Helper()
		checkErr(t, current.Close(), nil)
		_, reopened := open(t, path, accounts.Migrations(), cfg)
		return reopened
	}
}

func migrationsThrough(t *testing.T, last string) fstest.MapFS {
	t.Helper()
	migrations := accounts.Migrations()
	earlier := fstest.MapFS{}
	for _, entry := range value(t, result(fs.ReadDir(migrations, "."))) {
		if entry.Name() <= last {
			earlier[entry.Name()] = &fstest.MapFile{Data: value(t, result(fs.ReadFile(migrations, entry.Name())))}
		}
	}
	return earlier
}

// R-VE7T-SQQ6
func TestProtectedMigrationAllocatesAfterPreviousReleaseRecords(t *testing.T) {
	migrations := accounts.Migrations()
	earlier := migrationsThrough(t, "0010_memory_pressure.sql")
	path := filepath.Join(t.TempDir(), "record.db")
	cfg := store.Config{Now: func() time.Time { return baseTime }, Rand: new(counterRandom)}
	d, _ := open(t, path, earlier, cfg)
	h, _ := seedEarlierCreate(t, d.Write, 1)
	bugs := seedEarlierAccount(t, d, h, "bugs", store.FirstID)
	seedEarlierUser(t, d, bugs, "daffy", store.FirstID+1)
	acme := seedEarlierAccount(t, d, h, "acme", store.FirstID+2)
	checkErr(t, d.Close(), nil)

	_, s := open(t, path, migrations, cfg)
	got := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, got.Accounts, []protocol.Account{
		{Slug: acme.Slug, GID: acme.GID, State: protocol.AccountActive, ProtectedUID: store.FirstID + 3},
		{Slug: bugs.Slug, GID: bugs.GID, State: protocol.AccountActive, ProtectedUID: store.FirstID + 4},
	})
	eq(t, value(t, result(s.AddUser(ctx, acme.Slug, "worker", firstKey, caller))).UID, int64(store.FirstID+5))
}

// R-VFFQ-6IGV R-VHVI-Y1Y9
func TestDesiredAllocatesForAccountsPlacedByPreviousRelease(t *testing.T) {
	d, s, _, reopen := protectedFixture(t)
	h := readyHost(t, s)
	long := strings.Repeat("a", valid.MaxNewSlug+1)
	seedEarlierAccount(t, d, h, "zulu", store.FirstID)
	seedEarlierAccount(t, d, h, long, store.FirstID+1)
	seedEarlierAccount(t, d, h, "beta", store.FirstID+2)

	before := value(t, result(s.Host(ctx, h.Name)))
	got := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, got.Version, before.Version)
	eq(t, got.Accounts, []protocol.Account{
		{Slug: long, GID: store.FirstID + 1, State: protocol.AccountActive},
		{Slug: "beta", GID: store.FirstID + 2, State: protocol.AccountActive, ProtectedUID: store.FirstID + 4},
		{Slug: "zulu", GID: store.FirstID, State: protocol.AccountActive, ProtectedUID: store.FirstID + 5},
	})
	s = reopen(d)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), got)
	u := value(t, result(s.AddUser(ctx, "beta", "bugs", firstKey, caller)))
	eq(t, u.UID, int64(store.FirstID+6))
}

// R-70NR-Z5BG
func TestEmbeddedDropProtectedMigration(t *testing.T) {
	const want = `DROP TABLE protected_members;
DROP TABLE protected_groups;
DROP TABLE protected_programs;
ALTER TABLE restores DROP COLUMN protected;
`
	eq(t, string(value(t, result(fs.ReadFile(accounts.Migrations(), "0012_drop_protected.sql")))), want)
}

// R-71VO-CX25
func TestDropProtectedMigrationKeepsGroupNamesAndRestores(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.db")
	stamp := baseTime.UTC().Truncate(time.Second).Add(time.Hour)
	cfg := store.Config{Now: func() time.Time { return stamp }, Rand: new(counterRandom)}
	d, _ := open(t, path, migrationsThrough(t, "0011_protected.sql"), cfg)
	h, _ := seedEarlierCreate(t, d.Write, 1)
	acme := seedEarlierAccount(t, d, h, "acme", store.FirstID)
	gone := seedEarlierAccount(t, d, h, "gone", store.FirstID+2)
	alice := seedEarlierUser(t, d, acme, "alice", store.FirstID+4)
	earlier := store.Restore{ID: "op_9300000000000000", Host: h.Name, Account: acme.Slug, Kind: protocol.RestoreFiles,
		Path: "data/ledger", AsOf: stamp.Add(-time.Minute), State: protocol.StepPending, Asked: stamp, CreatedBy: caller.UserID}
	seedLegacyProtection(t, d, h, acme, gone, alice, earlier)
	checkErr(t, d.Close(), nil)

	_, s := open(t, path, accounts.Migrations(), cfg)
	for _, name := range []string{"acme_books", "gone_tools"} {
		eq(t, value(t, result(s.NameHeld(ctx, name))), true)
		observe(s.AddUser(ctx, acme.Slug, name, firstKey, caller)).assertZero(t, store.ErrTaken)
	}
	bob := value(t, result(s.AddUser(ctx, acme.Slug, "bob", firstKey, caller)))
	eq(t, bob.Name, "bob")
	eq(t, value(t, result(s.User(ctx, acme.Slug, "bob"))), bob)
	kept := value(t, result(s.Restore(ctx, earlier.ID)))
	eq(t, kept.Account, earlier.Account)
	eq(t, kept.Kind, earlier.Kind)
	eq(t, kept.Path, earlier.Path)
	eq(t, kept.User, earlier.User)
	eq(t, kept.State, earlier.State)
	desired := value(t, result(s.Desired(ctx, h.Name)))
	want := protocol.RestoreRequest{ID: earlier.ID, Account: earlier.Account, Kind: earlier.Kind,
		Path: earlier.Path, User: earlier.User, AsOf: earlier.AsOf}
	if desired.Backup == nil || !slices.Contains(desired.Backup.Restores, want) {
		t.Fatalf("desired backup = %#v, want restore %#v", desired.Backup, want)
	}
}

func seedLegacyProtection(t *testing.T, d *db.DB, h store.Host, acme, gone store.Account, alice store.User, restore store.Restore) {
	t.Helper()
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		running := h.Created.Unix()
		if _, err := tx.ExecContext(ctx, `UPDATE hosts
			SET state = ?, instance_id = ?, data_volume = ?, allocation_id = ?, running_since = ?, version = version + 1
			WHERE name = ?`, store.HostRunning, h.Name+"-instance", h.Name+"-volume", h.Name+"-allocation", running, h.Name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE operations SET status = ?, finished = ? WHERE id = ?", store.OpDone, running, h.Operation); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE accounts SET protected_uid = gid + 1 WHERE slug IN (?, ?)", acme.Slug, gone.Slug); err != nil {
			return err
		}
		for i, group := range []struct {
			name, account string
			program       bool
		}{
			{"acme_books", acme.Slug, false},
			{"gone_tools", gone.Slug, false},
			{"acme_export", acme.Slug, true},
			{"gone_export", gone.Slug, true},
		} {
			if _, err := tx.ExecContext(ctx, "INSERT INTO names (name) VALUES (?)", group.name); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO protected_groups (name, account, gid, program) VALUES (?, ?, ?, ?)",
				group.name, group.account, alice.UID+1+int64(i), group.program); err != nil {
				return err
			}
		}
		if err := advanceEarlierIDs(tx, alice.UID+4); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO protected_members (group_name, user_name) VALUES (?, ?)", "acme_books", alice.Name); err != nil {
			return err
		}
		for i, account := range []string{acme.Slug, gone.Slug} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO protected_programs
				(account, name, data, state, sha256, installed_by, installed, generation, source_uid, source_path, discard, reason)
				VALUES (?, 'export', 'export', 'installed', '', ?, ?, ?, 0, '', 0, '')`, account, alice.Name, restore.Asked.UnixMicro(), i+1); err != nil {
				return err
			}
		}
		asked := restore.Asked.Unix()
		if _, err := tx.ExecContext(ctx, `INSERT INTO backup_operations
			(id, host, account, kind, step, status, generation, target_type, target_root_gb, target_data_gb,
			 resume_state, error, attempts, started, step_started, next_try, finished, supersedes, caller_user, caller_email, caller_request, host_seq)
			VALUES (?, ?, ?, ?, '', ?, 1, '', 0, 0, '', '', 0, ?, ?, ?, ?, '', ?, ?, ?, ?)`, restore.ID, h.Name, restore.Account,
			store.OpRestore, store.OpRunning, asked, asked, asked, time.Time{}.Unix(), restore.CreatedBy, caller.Email, caller.RequestID, h.Seq); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO restores
			(id, host, host_seq, account, kind, path, user_name, as_of, copy, state, reason, asked, created_by, protected)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, '', ?, '', ?, ?, 1)`, restore.ID, h.Name, h.Seq, restore.Account, restore.Kind,
			restore.Path, restore.User, restore.AsOf.Unix(), restore.State, asked, restore.CreatedBy); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM accounts WHERE slug = ?", gone.Slug); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM names WHERE name = ?", gone.Slug)
		return err
	}), nil)
}
