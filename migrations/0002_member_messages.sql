-- Short-lived routing for individual emails. Words live only in the sealed
-- job while waiting and in the audit record, never on a group's news page.
CREATE TABLE member_messages (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  group_id      INTEGER NOT NULL REFERENCES groups(id),
  author_id     INTEGER NOT NULL REFERENCES people(id),
  person_id     INTEGER NOT NULL REFERENCES people(id),
  guardian_id   INTEGER REFERENCES people(id),
  guardian_sent INTEGER NOT NULL DEFAULT 0 CHECK (guardian_sent IN (0, 1)),
  created_at    INTEGER NOT NULL,
  CHECK (author_id <> person_id)
) STRICT;
