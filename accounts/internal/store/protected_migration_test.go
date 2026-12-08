package store_test

import (
	"database/sql"
	"io/fs"
	"path/filepath"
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

func migrationsBeforeProtected(t *testing.T) fstest.MapFS {
	t.Helper()
	migrations := accounts.Migrations()
	earlier := fstest.MapFS{}
	for _, entry := range value(t, result(fs.ReadDir(migrations, "."))) {
		if entry.Name() <= "0010_memory_pressure.sql" {
			earlier[entry.Name()] = &fstest.MapFile{Data: value(t, result(fs.ReadFile(migrations, entry.Name())))}
		}
	}
	return earlier
}

// R-VE7T-SQQ6
func TestProtectedMigrationAllocatesAfterPreviousReleaseRecords(t *testing.T) {
	migrations := accounts.Migrations()
	earlier := migrationsBeforeProtected(t)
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

func TestRestoreFromEarlierReleaseKeepsTheAccountPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.db")
	cfg := store.Config{Now: func() time.Time { return baseTime }, Rand: new(counterRandom)}
	d, _ := open(t, path, accounts.Migrations(), cfg)
	h, _ := seedEarlierCreate(t, d.Write, 1)
	a := seedEarlierAccount(t, d, h, "acme", store.FirstID)
	stamp := baseTime.UTC().Truncate(time.Second)
	earlier := store.Restore{ID: "legacy", Host: h.Name, Account: a.Slug, Kind: protocol.RestoreFiles,
		Path: "data/ledger", AsOf: stamp.Add(-time.Minute), State: protocol.StepPending, Asked: stamp, CreatedBy: caller.UserID}
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO restores
			(id, host, host_seq, account, kind, path, user_name, as_of, copy, state, reason, asked, created_by, protected)
			VALUES (?, ?, ?, ?, ?, ?, '', ?, '', ?, '', ?, ?, 1)`,
			earlier.ID, h.Name, h.Seq, earlier.Account, earlier.Kind, earlier.Path, earlier.AsOf.Unix(),
			earlier.State, earlier.Asked.Unix(), earlier.CreatedBy)
		return err
	}), nil)
	checkErr(t, d.Close(), nil)

	_, s := open(t, path, accounts.Migrations(), cfg)
	eq(t, value(t, result(s.Restore(ctx, earlier.ID))), earlier)
	destination := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, destination.Backup.Restores, []protocol.RestoreRequest{
		{ID: earlier.ID, Account: earlier.Account, Kind: earlier.Kind, Path: earlier.Path, AsOf: earlier.AsOf},
	})
}

// R-VRMQ-07VT
func TestStoreWorksWithRetiredProtectionSchemaDropped(t *testing.T) {
	cfg := store.Config{Now: func() time.Time { return baseTime }, Rand: new(counterRandom)}
	migrations := accounts.Migrations()
	_, baseline := open(t, filepath.Join(t.TempDir(), "baseline.db"), migrations, cfg)
	cfg.Rand = new(counterRandom)
	d, contracted := open(t, filepath.Join(t.TempDir(), "contracted.db"), migrations, cfg)
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DROP TABLE protected_members;
			DROP TABLE protected_groups;
			DROP TABLE protected_programs;
			ALTER TABLE restores DROP COLUMN protected;`)
		return err
	}), nil)

	run := func(s *store.Store) []observation {
		h := readyHost(t, s)
		a := activeAccount(t, s, "acme", h.Name)
		u := value(t, result(s.AddUser(ctx, a.Slug, "daffy", firstKey, caller)))
		when := baseTime.UTC().Truncate(time.Second)
		backup := protocol.AccountBackup{Account: a.Slug, Snapshots: []int64{when.Unix()}}
		out := []observation{
			observe(s.ProtectionAs(ctx, u.Name)),
			observe(s.RecordReport(ctx, h.Name, protocol.Report{Backups: []protocol.AccountBackup{backup}}, baseTime)),
		}
		req := store.RestoreRequest{Account: a.Slug, Kind: protocol.RestoreFiles, Path: "data/work", AsOf: when}
		restore, op := requestRestore(t, s, req)
		out = append(out, observe(s.Restore(ctx, restore.ID)), observe2(s.RestoresOn(ctx, h.Name, 1)),
			observe(s.Desired(ctx, h.Name)))
		restored := protocol.Report{Restores: []protocol.RestoreResult{{ID: restore.ID, State: protocol.StepDone, Copy: "data/work.copy"}}}
		out = append(out, observe(s.RecordReport(ctx, h.Name, restored, baseTime)), observe(s.Report(ctx, h.Name)),
			noOutput(s.Finish(ctx, op.ID, store.Update{})), observe(s.Restore(ctx, restore.ID)),
			observe(s.Lock(ctx, a.Slug, u.Name)))
		removed := value(t, result(s.Delete(ctx, a.Slug, u.Name)))
		out = append(out, observe(s.RecordReport(ctx, h.Name, protocol.Report{Applied: removed.Version}, baseTime)))
		_, unplace := remove(t, s, a.Slug)
		out = append(out, observe(s.Desired(ctx, h.Name)), noOutput(s.Finish(ctx, unplace.ID, store.Update{})),
			observe(s.Desired(ctx, h.Name)), observe(s.NameHeld(ctx, a.Slug)), observe(s.NameHeld(ctx, u.Name)))
		for _, call := range out {
			checkErr(t, call.err, nil)
		}
		return out
	}
	eq(t, run(contracted), run(baseline))
}

// R-PK5O-176J R-PGHY-VVYG
func TestLegacyGroupNameStaysHeldAfterUnplace(t *testing.T) {
	d, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	other := readyHost(t, s)
	b := activeAccount(t, s, "elsewhere", other.Name)
	const name = "acme_books"
	checkErr(t, valid.Name(name), nil)
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO names (name) VALUES (?)", name); err != nil {
			return err
		}
		gid := b.GID + 2
		if _, err := tx.ExecContext(ctx, "INSERT INTO protected_groups (name, account, gid, program) VALUES (?, ?, ?, 0)",
			name, a.Slug, gid); err != nil {
			return err
		}
		return advanceEarlierIDs(tx, gid)
	}), nil)
	i, token := invite(t, s, b.Slug, false)
	assertHeld := func() {
		t.Helper()
		before := value(t, result(s.Host(ctx, other.Name)))
		eq(t, value(t, result(s.NameHeld(ctx, name))), true)
		observe2(s.PlaceAccount(ctx, name, other.Name, caller)).assertZero(t, store.ErrTaken)
		observe(s.AddUser(ctx, b.Slug, name, firstKey, caller)).assertZero(t, store.ErrTaken)
		observe2(s.Enroll(ctx, token, name, firstKey)).assertZero(t, store.ErrTaken)
		eq(t, value(t, result(s.InviteByToken(ctx, token))), i)
		eq(t, value(t, result(s.Host(ctx, other.Name))), before)
	}
	assertHeld()
	_, unplace := remove(t, s, a.Slug)
	checkErr(t, s.Finish(ctx, unplace.ID, store.Update{}), nil)
	observe(s.Account(ctx, a.Slug)).assertZero(t, store.ErrNotFound)
	eq(t, value(t, result(s.NameHeld(ctx, a.Slug))), false)
	assertHeld()
	_, enrolled, err := s.Enroll(ctx, token, "free-user", firstKey)
	checkErr(t, err, nil)
	eq(t, enrolled.Name, "free-user")
}
