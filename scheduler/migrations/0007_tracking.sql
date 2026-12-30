ALTER TABLE bookings ADD COLUMN tracking TEXT;
ALTER TABLE bookings ADD COLUMN confirmed INTEGER;
ALTER TABLE bookings ADD COLUMN cancelled INTEGER;
ALTER TABLE bookings ADD COLUMN told_start INTEGER;
ALTER TABLE bookings ADD COLUMN told_cancelled INTEGER NOT NULL DEFAULT 0 CHECK (told_cancelled IN (0, 1));
ALTER TABLE bookings ADD COLUMN unknown_code INTEGER NOT NULL DEFAULT 0 CHECK (unknown_code IN (0, 1));
CREATE INDEX bookings_untold ON bookings (id) WHERE tracking IS NOT NULL AND unknown_code = 0 AND (state = 'scheduled' OR was_scheduled = 1) AND (told_start IS NOT coalesce(moved, start) OR told_cancelled <> (state = 'cancelled'));
