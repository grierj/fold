-- Slice 4, milestone 2: the admins' second factor (R73, R84).

-- One row per person who has begun setting it up. The secret is sealed
-- (keys.SecondFactor) and counts only from live_at, set by a first correct
-- code. Until then only the session that started it (session_id) is shown
-- the secret or may confirm it. last_step is the 30-second step of the
-- newest code accepted, so a code works once. recovery is ten 32-byte keyed
-- hashes of one-time codes, a used one zeroed. Removing an admin, a reset
-- and erasure delete the row.
CREATE TABLE second_factors (
  person_id  INTEGER PRIMARY KEY REFERENCES people(id),
  sealed     BLOB    NOT NULL,
  session_id INTEGER NOT NULL,
  live_at    INTEGER,
  last_step  INTEGER NOT NULL DEFAULT 0,
  recovery   BLOB,
  created_at INTEGER NOT NULL,
  CHECK ((live_at IS NULL) = (recovery IS NULL)),
  CHECK (recovery IS NULL OR length(recovery) = 320)
) STRICT;

-- When the code was last given in this session. It counts only for a
-- second factor live by then (people.BySession), so one set up again later
-- needs the code again in every session.
ALTER TABLE sessions ADD COLUMN code_at INTEGER;

-- A browser where an admin gave the code is remembered for 30 days (R89):
-- a session it signs in counts as having given the code (remembered_id).
-- Only the token's hash is kept. A reset, removing the admin, disabling
-- the account, signing out and a restore delete the rows, and a row from
-- before the second factor went live counts for nothing.
CREATE TABLE remembered_browsers (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id),
  token_hash BLOB    NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
) STRICT;
CREATE INDEX remembered_browsers_person ON remembered_browsers(person_id);

ALTER TABLE sessions ADD COLUMN remembered_id INTEGER;
