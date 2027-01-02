-- A row of addresses is the mailbox of one session, and messages go by its id. A
-- session keeps its row when it changes its name, and the release before finds it
-- there by that name. A row no name belongs to, such as that of a session without
-- one, has the user '', whom no caller is, and its id as its name.
-- first is what was confirmed there before its session began. todo is what
-- Store.Settle has to do: 1 find out who holds the name, 2 delete the unread
-- messages, 3 compare the name with those that differ in case, 0 nothing.
ALTER TABLE addresses ADD COLUMN first INTEGER NOT NULL DEFAULT 0;
ALTER TABLE addresses ADD COLUMN todo INTEGER NOT NULL DEFAULT 1;
CREATE INDEX addresses_label ON addresses (user, host COLLATE NOCASE, name COLLATE NOCASE);
CREATE INDEX addresses_held ON addresses (user, name COLLATE NOCASE, host) WHERE session IS NOT NULL;
CREATE INDEX addresses_todo ON addresses (todo, heard) WHERE todo > 0;

-- Only the release before leaves these marks standing. This one clears todo after
-- it has set a session, puts first back when that had begun before, and sends
-- nothing to a name nobody holds.
CREATE TRIGGER addresses_changed AFTER UPDATE OF session ON addresses BEGIN
    UPDATE addresses SET todo = 1, first = CASE WHEN session IS NULL THEN first ELSE confirmed END WHERE id = NEW.id;
END;
CREATE TRIGGER messages_ended AFTER INSERT ON messages BEGIN
    UPDATE addresses SET todo = 2 WHERE id = NEW.address AND session IS NULL AND user <> '' AND todo <> 1;
END;

-- key is the session id with its ASCII letters in lower case. The release before
-- leaves it out.
ALTER TABLE names ADD COLUMN key TEXT;
CREATE INDEX names_key ON names (user, host COLLATE NOCASE, key);
CREATE INDEX names_todo ON names (user) WHERE key IS NULL;
ALTER TABLE taken ADD COLUMN key TEXT;
CREATE INDEX taken_key ON taken (user, host COLLATE NOCASE, key);
CREATE INDEX taken_todo ON taken (user) WHERE key IS NULL;

-- The live sessions. A number is never used again.
CREATE TABLE sessions (
    number INTEGER PRIMARY KEY AUTOINCREMENT,
    user TEXT NOT NULL,
    host TEXT NOT NULL,
    id TEXT NOT NULL,
    key TEXT NOT NULL,
    process TEXT NOT NULL,
    mailbox INTEGER NOT NULL REFERENCES addresses (id)
);
CREATE INDEX sessions_host ON sessions (user, host COLLATE NOCASE, key);
CREATE INDEX sessions_key ON sessions (user, key, host);
CREATE INDEX sessions_id ON sessions (user, id, host);
CREATE INDEX sessions_process ON sessions (user, process, host COLLATE NOCASE);
CREATE INDEX sessions_mailbox ON sessions (mailbox);

-- The session that last lost each name or id, in the order of the numbers. Its id
-- is absent when the release before ended it, and holder is its number in sessions.
CREATE TABLE lost (
    number INTEGER PRIMARY KEY,
    user TEXT NOT NULL,
    label TEXT NOT NULL,
    host TEXT NOT NULL,
    session TEXT,
    holder INTEGER NOT NULL
);
CREATE INDEX lost_label ON lost (user, label COLLATE NOCASE);
CREATE INDEX lost_host ON lost (user, label COLLATE NOCASE, host COLLATE NOCASE);

-- Who watches whom, by their numbers in sessions, and the address first watched,
-- which is a name when named is set and an id otherwise.
-- session is the id of a watched session that ended and is not yet signalled.
CREATE TABLE watches (
    watcher INTEGER NOT NULL,
    watched INTEGER NOT NULL,
    address TEXT NOT NULL,
    named INTEGER NOT NULL,
    session TEXT,
    PRIMARY KEY (watcher, watched)
) WITHOUT ROWID;
CREATE INDEX watches_watched ON watches (watched);
CREATE INDEX watches_due ON watches (watcher) WHERE session IS NOT NULL;

-- What an exit signal says, and absent in every other message.
ALTER TABLE messages ADD COLUMN exit TEXT;
ALTER TABLE messages ADD COLUMN exit_session TEXT;
