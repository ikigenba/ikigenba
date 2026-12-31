ALTER TABLE bookings ADD COLUMN moved_at INTEGER;
ALTER TABLE bookings ADD COLUMN followed INTEGER NOT NULL DEFAULT 0 CHECK (followed IN (0, 1));
ALTER TABLE bookings ADD COLUMN corrects TEXT;
ALTER TABLE bookings ADD COLUMN withdrawn INTEGER NOT NULL DEFAULT 0 CHECK (withdrawn IN (0, 1));
ALTER TABLE mails ADD COLUMN refused INTEGER NOT NULL DEFAULT 0 CHECK (refused IN (0, 1));
UPDATE mails SET refused = 1 WHERE kind = 'scheduled' AND booking IN (SELECT id FROM bookings WHERE not_sent = 1);
CREATE TRIGGER bookings_not_sent AFTER UPDATE OF not_sent ON bookings WHEN NEW.not_sent = 1 AND NOT EXISTS (SELECT 1 FROM mails WHERE booking = NEW.id AND refused = 1) BEGIN UPDATE mails SET refused = 1 WHERE kind = 'scheduled' AND booking = NEW.id; END;
CREATE TRIGGER bookings_moved AFTER UPDATE OF moved ON bookings WHEN NEW.moved IS NOT OLD.moved BEGIN UPDATE bookings SET moved_at = NULL WHERE id = NEW.id; END;
