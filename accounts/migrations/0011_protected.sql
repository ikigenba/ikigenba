ALTER TABLE accounts ADD COLUMN protected_uid INTEGER NOT NULL DEFAULT 0;
UPDATE accounts SET protected_uid = (SELECT value FROM counters WHERE name = 'uid_gid') + (SELECT count(*) FROM accounts AS a WHERE a.slug <= accounts.slug);
UPDATE counters SET value = value + (SELECT count(*) FROM accounts) WHERE name = 'uid_gid';
CREATE TABLE protected_groups (name TEXT PRIMARY KEY REFERENCES names(name), account TEXT NOT NULL REFERENCES accounts(slug) ON DELETE CASCADE, gid INTEGER NOT NULL, program INTEGER NOT NULL) WITHOUT ROWID;
CREATE INDEX protected_groups_account ON protected_groups(account, name);
CREATE TABLE protected_members (group_name TEXT NOT NULL REFERENCES protected_groups(name) ON DELETE CASCADE, user_name TEXT NOT NULL REFERENCES ssh_users(name) ON DELETE CASCADE, PRIMARY KEY (group_name, user_name)) WITHOUT ROWID;
CREATE INDEX protected_members_user ON protected_members(user_name, group_name);
CREATE TABLE protected_programs (account TEXT NOT NULL REFERENCES accounts(slug) ON DELETE CASCADE, name TEXT NOT NULL, data TEXT NOT NULL, state TEXT NOT NULL, sha256 TEXT NOT NULL, installed_by TEXT NOT NULL, installed INTEGER NOT NULL, generation INTEGER NOT NULL, source_uid INTEGER NOT NULL, source_path TEXT NOT NULL, discard INTEGER NOT NULL, reason TEXT NOT NULL, PRIMARY KEY (account, name)) WITHOUT ROWID;
ALTER TABLE restores ADD COLUMN protected INTEGER NOT NULL DEFAULT 0;
