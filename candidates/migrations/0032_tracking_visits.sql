CREATE TABLE tracking_visits (tracking_id TEXT PRIMARY KEY, candidate TEXT NOT NULL, opened TEXT NOT NULL) WITHOUT ROWID;
CREATE INDEX tracking_visits_candidate ON tracking_visits(candidate,opened);
CREATE INDEX candidates_merged ON candidates(merged_into) WHERE merged_into <> '';
