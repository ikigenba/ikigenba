-- Times are UTC Unix milliseconds. An ended address has no session or process.
CREATE TABLE addresses (
    id INTEGER PRIMARY KEY,
    user TEXT NOT NULL,
    name TEXT NOT NULL,
    host TEXT NOT NULL,
    state TEXT NOT NULL,
    heard INTEGER NOT NULL,
    session TEXT,
    process TEXT,
    confirmed INTEGER NOT NULL,
    UNIQUE (user, name, host)
);
CREATE UNIQUE INDEX addresses_session ON addresses (user, host, session) WHERE session IS NOT NULL;
CREATE INDEX addresses_process ON addresses (user, host, process) WHERE process IS NOT NULL;

-- The name a session id on a host was last called.
CREATE TABLE names (
    user TEXT NOT NULL,
    host TEXT NOT NULL,
    session TEXT NOT NULL,
    name TEXT NOT NULL,
    PRIMARY KEY (user, host, session)
) WITHOUT ROWID;

-- The sessions that lost their name to another and have not registered since.
CREATE TABLE taken (
    user TEXT NOT NULL,
    host TEXT NOT NULL,
    session TEXT NOT NULL,
    process TEXT NOT NULL,
    PRIMARY KEY (user, host, session, process)
) WITHOUT ROWID;

CREATE TABLE messages (
    number INTEGER PRIMARY KEY AUTOINCREMENT,
    address INTEGER NOT NULL REFERENCES addresses (id),
    sender TEXT NOT NULL,
    sent INTEGER NOT NULL,
    text TEXT NOT NULL
);
CREATE INDEX messages_address ON messages (address, number);
