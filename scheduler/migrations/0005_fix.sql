ALTER TABLE bookings ADD COLUMN fix TEXT;
CREATE UNIQUE INDEX bookings_fix ON bookings (fix);
