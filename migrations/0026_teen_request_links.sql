-- Teen account requests wait in a sealed link until the inbox owner submits it.
CREATE TABLE links_new (
  id           INTEGER PRIMARY KEY,
  purpose      TEXT    NOT NULL CHECK (purpose IN ('setup', 'signin', 'welcome', 'guest', 'manage', 'email_current', 'email_new', 'email_undo', 'teen_request')),
  person_id    INTEGER REFERENCES people(id),
  date_id      INTEGER REFERENCES dates(id),
  sealed       BLOB,                     -- personal, sealed: name and email, or an email change's address
  address_mac  BLOB,
  token_hash   BLOB    NOT NULL UNIQUE,
  created_at   INTEGER NOT NULL,
  expires_at   INTEGER NOT NULL,
  used_at      INTEGER,
  cancelled_at INTEGER,
  CHECK ((purpose IN ('guest', 'teen_request')) = (person_id IS NULL)),
  CHECK ((purpose IN ('guest', 'teen_request')) = (address_mac IS NOT NULL)),
  CHECK ((purpose IN ('guest', 'email_current', 'email_new', 'email_undo', 'teen_request')) = (sealed IS NOT NULL)),
  CHECK ((purpose IN ('guest', 'manage')) = (date_id IS NOT NULL))
) STRICT;
INSERT INTO links_new (id, purpose, person_id, date_id, sealed, address_mac, token_hash, created_at, expires_at, used_at, cancelled_at)
  SELECT id, purpose, person_id, date_id, sealed, address_mac, token_hash, created_at, expires_at, used_at, cancelled_at FROM links;
DROP TABLE links;
ALTER TABLE links_new RENAME TO links;
CREATE INDEX links_person ON links(person_id, purpose);
CREATE INDEX links_address ON links(address_mac) WHERE address_mac IS NOT NULL;
CREATE UNIQUE INDEX links_teen_request ON links(address_mac) WHERE purpose = 'teen_request';
