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
