-- Slice 4, milestone 3: the people import (R74, R91).

-- One row per preview of a spreadsheet: the file itself is never stored,
-- only its rows as parsed and what the preview said it would do with each,
-- sealed (keys.Import). Only the admin who made it may confirm it, within
-- the hour. Confirming sets confirmed_at; the batches then write rows from
-- done onward, and the last one deletes the row. An unconfirmed row is
-- deleted when its hour is up, a confirmed one a day on if its batches never
-- finished, and every one by a restore.
CREATE TABLE imports (
  id           INTEGER PRIMARY KEY,
  uid          TEXT    NOT NULL UNIQUE,
  person_id    INTEGER NOT NULL REFERENCES people(id),
  sealed       BLOB    NOT NULL,          -- personal, sealed: names, addresses and group ids
  rows         INTEGER NOT NULL,
  done         INTEGER NOT NULL DEFAULT 0,
  created_at   INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL,
  confirmed_at INTEGER,
  CHECK (done <= rows)
) STRICT;
CREATE INDEX imports_person ON imports(person_id);

-- links gains the welcome purpose: the sign-in link in an imported
-- person's welcome email. Nobody's browser asked for it, so it always opens
-- on a page with a button. SQLite cannot change a CHECK constraint in
-- place, so the table is rebuilt, as 0017 did.
CREATE TABLE links_new (
  id           INTEGER PRIMARY KEY,
  purpose      TEXT    NOT NULL CHECK (purpose IN ('setup', 'signin', 'welcome', 'guest', 'manage', 'email_current', 'email_new', 'email_undo')),
  person_id    INTEGER REFERENCES people(id),
  date_id      INTEGER REFERENCES dates(id),
  sealed       BLOB,                     -- personal, sealed: a guest's name and email, or an email change's address
  address_mac  BLOB,
  token_hash   BLOB    NOT NULL UNIQUE,
  created_at   INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL,
  used_at      INTEGER,
  cancelled_at INTEGER,
  CHECK ((purpose = 'guest') = (person_id IS NULL)),
  CHECK ((purpose = 'guest') = (address_mac IS NOT NULL)),
  CHECK ((purpose IN ('guest', 'email_current', 'email_new', 'email_undo')) = (sealed IS NOT NULL)),
  CHECK ((purpose IN ('guest', 'manage')) = (date_id IS NOT NULL))
) STRICT;
INSERT INTO links_new (id, purpose, person_id, date_id, sealed, address_mac, token_hash, created_at, expires_at, used_at, cancelled_at)
  SELECT id, purpose, person_id, date_id, sealed, address_mac, token_hash, created_at, expires_at, used_at, cancelled_at FROM links;
DROP TABLE links;
ALTER TABLE links_new RENAME TO links;
CREATE INDEX links_person ON links(person_id, purpose);
CREATE INDEX links_address ON links(address_mac) WHERE address_mac IS NOT NULL;
