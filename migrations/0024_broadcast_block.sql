-- R104: a block the church makes on Postmark's broadcast stream stops only
-- announcements and reminders, as a stop of a fourth kind, 'blocked', which
-- the church lifts in Postmark (R70) and the person cannot. A bounce or a
-- complaint from the broadcast stream holds only the mail that goes on it,
-- so the view now says which stream each stop came from. The table is
-- rebuilt for its CHECK constraints, as 0023 did.
DROP VIEW live_mail_stops;

CREATE TABLE mail_stops_new (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('bounce', 'complaint', 'broadcast', 'blocked')),
  stream    TEXT    NOT NULL CHECK (stream IN ('transactional', 'broadcast')),
  address   TEXT    NOT NULL,  -- personal; lower case
  since     INTEGER NOT NULL,
  PRIMARY KEY (person_id, kind, stream),
  CHECK (kind NOT IN ('broadcast', 'blocked') OR stream = 'broadcast')
) STRICT;
INSERT INTO mail_stops_new (person_id, kind, stream, address, since)
  SELECT person_id, kind, stream, address, since FROM mail_stops;
DROP TABLE mail_stops;
ALTER TABLE mail_stops_new RENAME TO mail_stops;

CREATE VIEW live_mail_stops AS
  SELECT s.person_id, s.kind, s.stream, s.since
  FROM mail_stops s JOIN people p ON p.id = s.person_id AND p.email = s.address;
