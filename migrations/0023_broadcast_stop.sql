-- R103: Postmark's own unsubscribe on the broadcast stream stops every
-- announcement and reminder to that person, so the site keeps it as a stop
-- of a third kind, 'broadcast', which only the person lifts.
--
-- Postmark keeps its stops per stream, so each stop now keeps the stream it
-- came from, and a reactivation clears only the stops from its own stream
-- (R70, narrowed): one on the broadcast stream proves nothing about the
-- transactional one. A bounce on each stream is two stops. The stops kept
-- so far came from records the site did not tell apart, and count as the
-- transactional stream's, where sign-in links go.
--
-- SQLite cannot change a CHECK constraint or a primary key in place, so the
-- table is rebuilt, as 0021 did, with the view that reads it dropped first
-- and made again after.
DROP VIEW live_mail_stops;

CREATE TABLE mail_stops_new (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('bounce', 'complaint', 'broadcast')),
  stream    TEXT    NOT NULL CHECK (stream IN ('transactional', 'broadcast')),
  address   TEXT    NOT NULL,  -- personal; lower case
  since     INTEGER NOT NULL,
  PRIMARY KEY (person_id, kind, stream),
  CHECK (kind <> 'broadcast' OR stream = 'broadcast')
) STRICT;
INSERT INTO mail_stops_new (person_id, kind, stream, address, since)
  SELECT person_id, kind, 'transactional', address, since FROM mail_stops;
DROP TABLE mail_stops;
ALTER TABLE mail_stops_new RENAME TO mail_stops;

CREATE VIEW live_mail_stops AS
  SELECT s.person_id, s.kind, s.since
  FROM mail_stops s JOIN people p ON p.id = s.person_id AND p.email = s.address;
