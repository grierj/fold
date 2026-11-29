-- Slice 4, milestone 6: erasure (R76, R82, P10, DEC-144).

-- people gains the 'erased' status: the tombstone left when a person is
-- erased. The row stays, since ids everywhere point at it and the sealed
-- audit log holds its uid, but nothing personal is left in it, and it can
-- never be changed again. The placeholder address is in the .invalid
-- domain, which no real address can be (mail.ValidAddress). SQLite cannot
-- change a CHECK constraint in place, so the table is rebuilt, as 0009 did,
-- with the three views that read it dropped first and made again after.
DROP VIEW counted_answers;
DROP VIEW active_memberships;
DROP VIEW live_mail_stops;

CREATE TABLE people_new (
  id             INTEGER PRIMARY KEY,
  uid            TEXT    NOT NULL UNIQUE,  -- random, never reused, the only id the audit log holds
  name           TEXT    NOT NULL,         -- personal
  email          TEXT    NOT NULL UNIQUE,  -- personal; lower case
  status         TEXT    NOT NULL CHECK (status IN ('setup', 'pending', 'active', 'disabled', 'guest', 'erased')),
  is_admin       INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
  zone           TEXT    NOT NULL DEFAULT '',
  contact_hidden INTEGER NOT NULL DEFAULT 0 CHECK (contact_hidden IN (0, 1)),
  requested_at   INTEGER,
  disabled_from  TEXT    CHECK (disabled_from IN ('active', 'guest')),
  feed_hash      BLOB,
  version        INTEGER NOT NULL DEFAULT 1,
  created_at     INTEGER NOT NULL,
  updated_at     INTEGER NOT NULL,
  CHECK (requested_at IS NULL OR status = 'guest'),
  CHECK (status <> 'erased' OR (name = '' AND email = 'erased-' || uid || '@erased.invalid' AND is_admin = 0 AND zone = ''
    AND contact_hidden = 0 AND disabled_from IS NULL AND feed_hash IS NULL))
) STRICT;
INSERT INTO people_new (id, uid, name, email, status, is_admin, zone, contact_hidden, requested_at, disabled_from, feed_hash, version, created_at, updated_at)
  SELECT id, uid, name, email, status, is_admin, zone, contact_hidden, requested_at, disabled_from, feed_hash, version, created_at, updated_at FROM people;
DROP TABLE people;
ALTER TABLE people_new RENAME TO people;
CREATE UNIQUE INDEX people_feed ON people(feed_hash) WHERE feed_hash IS NOT NULL;

-- An erased person stays erased: no command can make them anything again.
CREATE TRIGGER people_erased_stay BEFORE UPDATE ON people WHEN OLD.status = 'erased'
BEGIN
  SELECT RAISE(ABORT, 'an erased person stays erased');
END;

CREATE VIEW active_memberships AS
  SELECT m.id, m.group_id, m.person_id, m.role, m.created_at
  FROM memberships m
  JOIN people p ON p.id = m.person_id
  JOIN groups g ON g.id = m.group_id
  WHERE m.state = 'active' AND p.status = 'active' AND g.status <> 'deleted';

CREATE VIEW counted_answers AS
  SELECT a.id, a.date_id, a.person_id, a.status, a.waiting_since
  FROM answers a JOIN people p ON p.id = a.person_id
  WHERE a.status IN ('going', 'maybe', 'cant', 'waiting') AND p.status IN ('active', 'guest');

CREATE VIEW live_mail_stops AS
  SELECT s.person_id, s.kind, s.since
  FROM mail_stops s JOIN people p ON p.id = s.person_id AND p.email = s.address;
