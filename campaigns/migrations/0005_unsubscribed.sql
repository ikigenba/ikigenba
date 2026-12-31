CREATE TABLE unsubscribed (address TEXT PRIMARY KEY, added TEXT NOT NULL);
CREATE INDEX unsubscribed_window ON unsubscribed(added,address);
