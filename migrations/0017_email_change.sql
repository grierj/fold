-- Slice 4, milestone 1: changing your own email (R81, P3).

-- links gains a purpose for each step of an email change:
--   email_current: to the address the account has, proving it is them;
--   email_new:     to the new address, confirming it;
--   email_undo:    to the old address once it is changed, putting it back
--                  (a standing link, seven days).
-- Each keeps the one address it is about sealed (keys.EmailChange). The row
-- is deleted when it is used, and within the hour once it expires or is
-- cancelled, so the address goes with it. SQLite cannot change a CHECK
-- constraint in place, so the table is rebuilt, as 0009 did.
CREATE TABLE links_new (
  id           INTEGER PRIMARY KEY,
  purpose      TEXT    NOT NULL CHECK (purpose IN ('setup', 'signin', 'guest', 'manage', 'email_current', 'email_new', 'email_undo')),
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
