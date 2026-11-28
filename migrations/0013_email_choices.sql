-- Slice 3, milestone 1: email choices and unsubscribe links.

-- The kinds of optional email a person turned off (DEC-115); no row means
-- on. 'all' is "Turn off all optional email". The other rows stay under it,
-- so turning it back on gives back each choice as it was.
CREATE TABLE mail_off (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('group', 'event', 'leaders', 'admin', 'all')),
  PRIMARY KEY (person_id, kind)
) STRICT;

-- One row per optional email sent: its unsubscribe link (DEC-114). Only the
-- token's hash is kept; the token waits sealed in the job that emails it. A
-- link turns its own kind off, and nothing else, while its person is active,
-- or is a guest with a date still to come, for a year. An email not sent,
-- or turning the account off, deletes them. A restore keeps them, since one
-- can only turn mail off, though choices made since the backup are lost
-- (R65).
CREATE TABLE unsubscribes (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id),
  kind       TEXT    NOT NULL CHECK (kind IN ('group', 'event', 'leaders', 'admin')),
  token_hash BLOB    NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX unsubscribes_person ON unsubscribes(person_id);
