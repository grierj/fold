-- Slice 4, milestone 7: asking for the audit log (P17, R6, R7, R16, R17, R79).

-- One row per request to open the sealed log: who asked, why, for what,
-- and how it ended. It holds ids and choices, never the log; the pages,
-- the banner and the notices read this table, and only the release job
-- reads audit_log. Erasure leaves it, as the log keeps every uid (R30).
CREATE TABLE audit_requests (
  id         INTEGER PRIMARY KEY,
  uid        TEXT    NOT NULL UNIQUE,
  asker_id   INTEGER NOT NULL REFERENCES people(id),
  purpose    TEXT    NOT NULL CHECK (purpose IN ('safeguarding', 'legal', 'security')),
  scope      TEXT    NOT NULL CHECK (scope IN ('person', 'dates', 'all')),
  person_id  INTEGER REFERENCES people(id),
  from_at    INTEGER,
  to_at      INTEGER,
  -- The church's time zone when it was asked, so its dates read the same
  -- if the zone changes later.
  zone       TEXT    NOT NULL,
  -- Asked as the only admin: no approval, released once the leaders are
  -- told (R16, R17).
  lone       INTEGER NOT NULL CHECK (lone IN (0, 1)),
  state      TEXT    NOT NULL DEFAULT 'open'
    CHECK (state IN ('open', 'approved', 'released', 'downloaded', 'expired', 'refused', 'withdrawn', 'lapsed', 'stopped')),
  decider_id INTEGER REFERENCES people(id),
  decided_at INTEGER,
  ready_at   INTEGER,
  created_at INTEGER NOT NULL,
  CHECK ((scope = 'person') = (person_id IS NOT NULL)),
  CHECK ((scope = 'dates') = (from_at IS NOT NULL AND to_at IS NOT NULL AND from_at < to_at))
) STRICT;
CREATE INDEX audit_requests_asker ON audit_requests(asker_id, created_at);

-- When each admin became one (R99): an admin of less than 30 days neither
-- approves a request nor counts as another admin. An admin now is dated
-- from their latest promotion in the sealed log (setup's, for the first
-- admin), or from this migration when none is found.
ALTER TABLE people ADD COLUMN admin_since INTEGER;
UPDATE people SET admin_since = coalesce(
  (SELECT max(a.at) FROM audit_log a, json_each(a.subjects) s WHERE a.action IN ('admin.make', 'setup.finish') AND s.value = people.uid),
  unixepoch())
WHERE is_admin = 1;

-- A notice about a request names it, and is worded from it when read.
ALTER TABLE notices ADD COLUMN request_id INTEGER REFERENCES audit_requests(id);
