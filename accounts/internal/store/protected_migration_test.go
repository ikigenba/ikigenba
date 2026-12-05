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

// R-9GA0-FZ1P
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
		{Slug: acme.Slug, GID: acme.GID, State: protocol.AccountActive, ProtectedUID: store.FirstID + 3, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
		{Slug: bugs.Slug, GID: bugs.GID, State: protocol.AccountActive, ProtectedUID: store.FirstID + 4, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
	})
	for _, slug := range []string{acme.Slug, bugs.Slug} {
		eq(t, value(t, result(s.Groups(ctx, slug))), []store.Group{})
		eq(t, value(t, result(s.Programs(ctx, slug))), []store.Program{})
	}
	eq(t, value(t, result(s.AddUser(ctx, acme.Slug, "worker", firstKey, caller))).UID, int64(store.FirstID+5))
}

// R-SNY9-7BD3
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
		{Slug: long, GID: store.FirstID + 1, State: protocol.AccountActive, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
		{Slug: "beta", GID: store.FirstID + 2, State: protocol.AccountActive, ProtectedUID: store.FirstID + 4, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
		{Slug: "zulu", GID: store.FirstID, State: protocol.AccountActive, ProtectedUID: store.FirstID + 5, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
	})
	s = reopen(d)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), got)
	u := value(t, result(s.AddUser(ctx, "beta", "bugs", firstKey, caller)))
	eq(t, u.UID, int64(store.FirstID+6))
}

// R-SNY9-7BD3
func TestLegacyProtectedAccountDisablesProtectedWorkUntilUnplaceFinishes(t *testing.T) {
	d, s, _, reopen := protectedFixture(t)
	h, other := readyHost(t, s), readyHost(t, s)
	legacy := activeAccount(t, s, "protected", h.Name)
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "UPDATE accounts SET protected_uid = 0 WHERE slug = ?", legacy.Slug)
		return err
	}), nil)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	p := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	g := value(t, result(s.AddGroupMemberAs(ctx, admin.Name, p.Group, admin.Name)))
	independent := activeAccount(t, s, "elsewhere", other.Name)
	independentState := value(t, result(s.Desired(ctx, other.Name)))
	eq(t, independentState.Accounts[0].ProtectedUID, independent.GID+1)

	before := value(t, result(s.Host(ctx, h.Name))).Version
	disabled := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, disabled.Version, before)
	eq(t, disabled.Accounts, []protocol.Account{
		{Slug: a.Slug, GID: a.GID, State: protocol.AccountActive, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
		{Slug: legacy.Slug, GID: legacy.GID, State: protocol.AccountActive, Groups: []protocol.Group{}, Programs: []protocol.Program{}},
	})
	next := value(t, result(s.AddUser(ctx, independent.Slug, "daffy", firstKey, caller)))
	eq(t, next.UID, independent.GID+3)
	s = reopen(d)
	eq(t, value(t, result(s.Desired(ctx, h.Name))), disabled)

	_, op := remove(t, s, legacy.Slug)
	removing := value(t, result(s.Desired(ctx, h.Name)))
	disabled.Accounts[1].State = protocol.AccountRemoved
	eq(t, removing.Accounts, disabled.Accounts)
	otherBefore := value(t, result(s.Desired(ctx, other.Name)))
	checkErr(t, s.Finish(ctx, op.ID, store.Update{}), nil)
	after := value(t, result(s.Desired(ctx, h.Name)))
	eq(t, after.Accounts, []protocol.Account{{
		Slug: a.Slug, GID: a.GID, State: protocol.AccountActive, ProtectedUID: a.GID + 1,
		Groups: []protocol.Group{{Name: g.Name, GID: g.GID, Members: []string{admin.Name}}},
		Programs: []protocol.Program{{Name: p.Name, Group: p.Group, Data: p.Data,
			State: p.State, Generation: p.Generation, SourceUID: admin.UID, SourcePath: ledgerSource}},
	}})
	observe(s.Account(ctx, legacy.Slug)).assertZero(t, store.ErrNotFound)
	eq(t, value(t, result(s.NameHeld(ctx, legacy.Slug))), false)
	eq(t, value(t, result(s.Desired(ctx, other.Name))), otherBefore)
}

// R-ZALY-O582
func TestProtectedMigrationReadsEarlierRestoreWithoutProtectedScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.db")
	cfg := store.Config{Now: func() time.Time { return baseTime }, Rand: new(counterRandom)}
	d, _ := open(t, path, migrationsBeforeProtected(t), cfg)
	h, _ := seedEarlierCreate(t, d.Write, 1)
	a := seedEarlierAccount(t, d, h, "acme", store.FirstID)
	stamp := baseTime.UTC().Truncate(time.Second)
	earlier := store.Restore{ID: "legacy", Host: h.Name, Account: a.Slug, Kind: protocol.RestoreFiles,
		Path: "data/ledger", AsOf: stamp.Add(-time.Minute), State: protocol.StepPending, Asked: stamp, CreatedBy: caller.UserID}
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO restores
			(id, host, host_seq, account, kind, path, user_name, as_of, copy, state, reason, asked, created_by)
			VALUES (?, ?, ?, ?, ?, ?, '', ?, '', ?, '', ?, ?)`,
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

func TestEarlierReleaseDeletionCascadesRowsAndLeavesGroupNames(t *testing.T) {
	d, s, _ := fixture(t)
	h := readyHost(t, s)
	a := activeAccount(t, s, "acme", h.Name)
	admin := addAdmin(t, s, a.Slug, "bugs")
	g := value(t, result(s.CreateGroupAs(ctx, admin.Name, "books")))
	p := value(t, result(s.InstallProgramAs(ctx, admin.Name, "ledger", "", ledgerSource)))
	for _, name := range []string{g.Name, p.Group} {
		value(t, result(s.AddGroupMemberAs(ctx, admin.Name, name, admin.Name)))
	}
	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM ssh_users WHERE name = ?", admin.Name); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM names WHERE name = ?", admin.Name)
		return err
	}), nil)
	for _, row := range value(t, result(s.Groups(ctx, a.Slug))) {
		eq(t, row.Members, []string{})
	}

	checkErr(t, d.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM accounts WHERE slug = ?", a.Slug); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM names WHERE name = ?", a.Slug)
		return err
	}), nil)
	for _, name := range []string{g.Name, p.Group} {
		eq(t, value(t, result(s.NameHeld(ctx, name))), true)
	}
	activeAccount(t, s, a.Slug, h.Name)
	eq(t, value(t, result(s.Groups(ctx, a.Slug))), []store.Group{})
	eq(t, value(t, result(s.Programs(ctx, a.Slug))), []store.Program{})
}
