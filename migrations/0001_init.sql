-- Initial schema. Every table is STRICT (docs/HAZARDS.md section 9). Times
-- are integer seconds since the Unix epoch, in UTC (*_at); wall-clock times
-- are YYYY-MM-DDTHH:MM beside an IANA time zone (*_local); calendar dates are
-- YYYY-MM-DD (day, until).
--
-- Personal data lives only in the columns marked "personal". Words people
-- write that may mention someone are marked "text". Erasure (internal/accounts)
-- checks its inventory against every column so marked.

-- People: church members, pending account requests, guests who answered a
-- public date by emailed link, and erased tombstones. An erased row stays so
-- foreign keys and the sealed audit log's uid remain valid, with all personal
-- fields blanked and locked against further updates.
CREATE TABLE people (
  id              INTEGER PRIMARY KEY,
  uid             TEXT    NOT NULL UNIQUE,  -- random, never reused, the only id the audit log holds
  name            TEXT    NOT NULL,         -- personal
  email           TEXT    NOT NULL UNIQUE,  -- personal; lower case
  status          TEXT    NOT NULL CHECK (status IN ('setup', 'pending', 'active', 'disabled', 'guest', 'erased')),
  is_admin        INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
  zone            TEXT    NOT NULL DEFAULT '',
  contact_hidden  INTEGER NOT NULL DEFAULT 0 CHECK (contact_hidden IN (0, 1)), -- P5: leaders do not see the email
  requested_at    INTEGER,                  -- a guest asked for an account
  disabled_from   TEXT    CHECK (disabled_from IN ('active', 'guest')),
  feed_hash       BLOB,                     -- standing calendar feed token hash
  version         INTEGER NOT NULL DEFAULT 1,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,
  admin_since     INTEGER,                  -- when the person became an admin (R99)
  teen_birth_date TEXT,                     -- personal; null for adults
  CHECK (teen_birth_date IS NULL OR (length(teen_birth_date) = 10 AND is_admin = 0 AND status IN ('pending','active','disabled'))),
  CHECK (requested_at IS NULL OR status = 'guest'),
  CHECK (status <> 'erased' OR (name = '' AND email = 'erased-' || uid || '@erased.invalid' AND is_admin = 0 AND zone = ''
    AND contact_hidden = 0 AND disabled_from IS NULL AND feed_hash IS NULL))
) STRICT;
CREATE UNIQUE INDEX people_feed ON people(feed_hash) WHERE feed_hash IS NOT NULL;

-- An erased person stays erased: no command can make them anything again.
CREATE TRIGGER people_erased_stay BEFORE UPDATE ON people WHEN OLD.status = 'erased'
BEGIN
  SELECT RAISE(ABORT, 'an erased person stays erased');
END;

-- The signed-in guardian and the administrator each act on the same relationship.
CREATE TABLE teen_guardians (
  teen_id     INTEGER PRIMARY KEY REFERENCES people(id) ON DELETE CASCADE,
  guardian_id INTEGER NOT NULL REFERENCES people(id),
  guardian_at INTEGER,
  admin_id    INTEGER REFERENCES people(id),
  approved_at INTEGER,
  CHECK (teen_id <> guardian_id),
  CHECK ((approved_at IS NULL) = (admin_id IS NULL))
) STRICT;

-- code_at records when a second-factor code was last given in this session.
-- remembered_id links a session signed in from a remembered admin browser.
CREATE TABLE sessions (
  id            INTEGER PRIMARY KEY,
  token_hash    BLOB    NOT NULL UNIQUE,
  person_id     INTEGER NOT NULL REFERENCES people(id),
  created_at    INTEGER NOT NULL,
  renewed_at    INTEGER NOT NULL,
  expires_at    INTEGER NOT NULL,
  ended_at      INTEGER,
  code_at       INTEGER,
  remembered_id INTEGER
) STRICT;
CREATE INDEX sessions_open ON sessions(person_id) WHERE ended_at IS NULL;

-- Admin second factor (R73, R84). The TOTP secret is sealed (keys.SecondFactor)
-- and counts only from live_at. recovery holds ten 32-byte keyed hashes of
-- one-time codes, a used one zeroed.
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

-- A browser where an admin gave their second-factor code is remembered for
-- 30 days (R89). Only the token's hash is kept.
CREATE TABLE remembered_browsers (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id),
  token_hash BLOB    NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
) STRICT;
CREATE INDEX remembered_browsers_person ON remembered_browsers(person_id);

-- A deleted group stays as a row with status 'deleted', so the notices that
-- tell its members can still name it. Nothing shows a deleted group.
CREATE TABLE groups (
  id              INTEGER PRIMARY KEY,
  uid             TEXT    NOT NULL UNIQUE,     -- random: the id in URLs and the audit log
  name            TEXT    NOT NULL,            -- text
  about           TEXT    NOT NULL DEFAULT '', -- text
  visibility      TEXT    NOT NULL CHECK (visibility IN ('public', 'church', 'invite_only')),
  status          TEXT    NOT NULL CHECK (status IN ('pending', 'active', 'archived', 'deleted')),
  version         INTEGER NOT NULL DEFAULT 1,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,
  decision_reason TEXT    NOT NULL DEFAULT '',
  decision_note   TEXT    NOT NULL DEFAULT ''  -- text
) STRICT;
CREATE INDEX groups_status ON groups(status);

-- Leadership is a role on a membership. A person who left may join again;
-- a person a leader removed may not (DEC-35, DEC-86).
CREATE TABLE memberships (
  id         INTEGER PRIMARY KEY,
  group_id   INTEGER NOT NULL REFERENCES groups(id),
  person_id  INTEGER NOT NULL REFERENCES people(id),
  role       TEXT    NOT NULL CHECK (role IN ('member', 'leader')),
  state      TEXT    NOT NULL CHECK (state IN ('active', 'left', 'removed')),
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  UNIQUE (group_id, person_id)
) STRICT;
CREATE INDEX memberships_person ON memberships(person_id);

-- Adding someone to a group, or inviting them by email, is an invitation they
-- accept (R32). teen_agreement records whether the inviting admin agreed or
-- the teen accepted and an admin still needs to decide.
CREATE TABLE invitations (
  id             INTEGER PRIMARY KEY,
  uid            TEXT    NOT NULL UNIQUE,  -- random: the id in URLs
  inviter_id     INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE,
  group_id       INTEGER REFERENCES groups(id),
  person_id      INTEGER REFERENCES people(id) ON DELETE CASCADE,
  name           TEXT,                     -- personal: as the inviter typed it
  email          TEXT,                     -- personal; lower case
  token_hash     BLOB    UNIQUE,
  state          TEXT    NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'accepted', 'declined', 'cancelled')),
  created_at     INTEGER NOT NULL,
  expires_at     INTEGER NOT NULL,
  decided_at     INTEGER,
  teen_agreement TEXT    CHECK (teen_agreement IS NULL OR (teen_agreement IN ('admin', 'teen') AND person_id IS NOT NULL)),
  CHECK ((person_id IS NOT NULL) <> (email IS NOT NULL))
) STRICT;
CREATE INDEX invitations_person ON invitations(person_id, state);
CREATE INDEX invitations_group ON invitations(group_id, state);

-- A repeat is stored as its parts, never as a rule string (R33): once, every
-- week, every other week, or monthly on the Nth weekday of the first date,
-- where month_week is 1 to 4, or -1 for the last (R37). A deleted event stays
-- as a row, marked deleted, and nothing shows it or its dates.
CREATE TABLE events (
  id           INTEGER PRIMARY KEY,
  uid          TEXT    NOT NULL UNIQUE,     -- random: the id in URLs and the audit log
  group_id     INTEGER REFERENCES groups(id), -- NULL is a church-wide event
  title        TEXT    NOT NULL,            -- text
  about        TEXT    NOT NULL DEFAULT '', -- text
  place        TEXT    NOT NULL DEFAULT '', -- text
  visibility   TEXT    NOT NULL CHECK (visibility IN ('public', 'church', 'invite_only')),
  zone         TEXT    NOT NULL,            -- IANA name; the event's own clock (DEC-57)
  starts_local TEXT    NOT NULL,            -- the first date's wall clock, in zone
  minutes      INTEGER NOT NULL CHECK (minutes BETWEEN 1 AND 10080),
  repeat       TEXT    NOT NULL CHECK (repeat IN ('once', 'weekly', 'biweekly', 'monthly')),
  month_week   INTEGER CHECK (month_week IN (1, 2, 3, 4, -1)),
  until        TEXT,                        -- the last day it may fall on, inclusive
  seats        INTEGER CHECK (seats > 0),   -- no limit when NULL
  status       TEXT    NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deleted')),
  created_by   INTEGER REFERENCES people(id),
  version      INTEGER NOT NULL DEFAULT 1,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL,
  open_reason  TEXT    NOT NULL DEFAULT '', -- text
  video_url    TEXT    NOT NULL DEFAULT '', -- text
  remind       TEXT    NOT NULL DEFAULT '1d' CHECK (remind IN ('off', '2h', '1d', '2d', '1w')),
  CHECK ((repeat = 'monthly') = (month_week IS NOT NULL))
) STRICT;
CREATE INDEX events_group ON events(group_id);

-- The hosts of a church-wide event get a leader's rights over that event
-- only (DEC-7). A row on a group's event grants nothing.
CREATE TABLE event_hosts (
  event_id   INTEGER NOT NULL REFERENCES events(id),
  person_id  INTEGER NOT NULL REFERENCES people(id),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (event_id, person_id)
) STRICT;
CREATE INDEX event_hosts_person ON event_hosts(person_id);

-- One row per day an event falls on, stored 18 months ahead and extended
-- nightly. day is the day the repeat puts it on, in the event's zone, and
-- never changes; starts_local is the wall clock it really runs at, which
-- differs when R34 moved it out of a DST gap (moved = 1) or a leader or host
-- customized one date's time (custom_time = 1, R112).
CREATE TABLE dates (
  id             INTEGER PRIMARY KEY,
  uid            TEXT    NOT NULL UNIQUE,     -- random: the id in URLs
  event_id       INTEGER NOT NULL REFERENCES events(id),
  day            TEXT    NOT NULL,
  starts_at      INTEGER NOT NULL,
  ends_at        INTEGER NOT NULL,
  starts_local   TEXT    NOT NULL,
  moved          INTEGER NOT NULL DEFAULT 0 CHECK (moved IN (0, 1)),
  status         TEXT    NOT NULL DEFAULT 'scheduled' CHECK (status IN ('scheduled', 'cancelled')),
  cancelled_by   TEXT    CHECK (cancelled_by IN ('series', 'person')),
  visibility     TEXT    CHECK (visibility IN ('public', 'church', 'invite_only')), -- NULL is the event's (P7)
  open_reason    TEXT    NOT NULL DEFAULT '', -- text
  sequence       INTEGER NOT NULL DEFAULT 0,
  updated_at     INTEGER NOT NULL DEFAULT 0,
  reminded_at    INTEGER,
  visitors       INTEGER NOT NULL DEFAULT 0 CHECK (visitors BETWEEN 0 AND 500),
  place_override TEXT,                        -- text
  note           TEXT    NOT NULL DEFAULT '', -- text
  custom_time    INTEGER NOT NULL DEFAULT 0 CHECK (custom_time IN (0, 1)),
  UNIQUE (event_id, day),
  CHECK ((status = 'cancelled') = (cancelled_by IS NOT NULL))
) STRICT;
CREATE INDEX dates_starts ON dates(starts_at);
CREATE INDEX dates_event_starts ON dates(event_id, starts_at);
CREATE INDEX dates_to_remind ON dates(starts_at) WHERE reminded_at IS NULL AND status = 'scheduled';

-- One answer per person per date. Going, Maybe and Can't go are a person's
-- own (DEC-63); waiting is the waitlist in waiting_since order; cancelled is
-- the system taking an answer back and is never counted (DEC-54).
CREATE TABLE answers (
  id            INTEGER PRIMARY KEY,
  date_id       INTEGER NOT NULL REFERENCES dates(id),
  person_id     INTEGER NOT NULL REFERENCES people(id),
  status        TEXT    NOT NULL CHECK (status IN ('going', 'maybe', 'cant', 'cancelled', 'waiting')),
  waiting_since INTEGER,
  created_at    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL,
  UNIQUE (date_id, person_id)
) STRICT;
CREATE INDEX answers_person ON answers(person_id);

-- One row per person marked present on a date (R75).
CREATE TABLE attendance (
  date_id   INTEGER NOT NULL REFERENCES dates(id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  PRIMARY KEY (date_id, person_id)
) STRICT, WITHOUT ROWID;

-- Everyone a date's reminder was for when it was taken, once each (R58).
CREATE TABLE reminders (
  id        INTEGER PRIMARY KEY,
  date_id   INTEGER NOT NULL REFERENCES dates(id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  state     TEXT    NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'queued', 'sent', 'off')),
  UNIQUE (date_id, person_id)
) STRICT;
CREATE INDEX reminders_waiting ON reminders(date_id) WHERE state = 'waiting';
CREATE INDEX reminders_person ON reminders(person_id);

-- Every emailed secret link is a row here, so restoring a backup or turning an
-- account off cancels them together. Only token_hash (and optional 6-digit
-- sign-in code_hash, R111) is stored; guest, email-change, and teen_request
-- payloads wait sealed until used, expired, or cancelled.
CREATE TABLE links (
  id              INTEGER PRIMARY KEY,
  purpose         TEXT    NOT NULL CHECK (purpose IN ('setup', 'signin', 'welcome', 'guest', 'manage', 'email_current', 'email_new', 'email_undo', 'teen_request')),
  person_id       INTEGER REFERENCES people(id),
  date_id         INTEGER REFERENCES dates(id),
  sealed          BLOB,                     -- personal, sealed: name and email, or an email change's address
  address_mac     BLOB,
  token_hash      BLOB    NOT NULL UNIQUE,
  created_at      INTEGER NOT NULL,
  expires_at      INTEGER NOT NULL,
  used_at         INTEGER,
  cancelled_at    INTEGER,
  code_hash       BLOB,
  code_expires_at INTEGER,
  code_tries      INTEGER NOT NULL DEFAULT 0,
  CHECK ((purpose IN ('guest', 'teen_request')) = (person_id IS NULL)),
  CHECK ((purpose IN ('guest', 'teen_request')) = (address_mac IS NOT NULL)),
  CHECK ((purpose IN ('guest', 'email_current', 'email_new', 'email_undo', 'teen_request')) = (sealed IS NOT NULL)),
  CHECK ((purpose IN ('guest', 'manage')) = (date_id IS NOT NULL))
) STRICT;
CREATE INDEX links_person ON links(person_id, purpose);
CREATE INDEX links_address ON links(address_mac) WHERE address_mac IS NOT NULL;
CREATE UNIQUE INDEX links_teen_request ON links(address_mac) WHERE purpose = 'teen_request';

-- Announcements (R54, R55, R61).
CREATE TABLE messages (
  id         INTEGER PRIMARY KEY,
  uid        TEXT    NOT NULL UNIQUE,      -- random: the id in URLs and the audit log
  author_id  INTEGER NOT NULL REFERENCES people(id),
  audience   TEXT    NOT NULL CHECK (audience IN ('group', 'event', 'date', 'church')),
  group_id   INTEGER REFERENCES groups(id),
  event_id   INTEGER REFERENCES events(id),
  date_id    INTEGER REFERENCES dates(id),
  answers    TEXT    NOT NULL DEFAULT '',  -- an event or date audience: which of going, maybe, waiting
  subject    TEXT    NOT NULL,             -- text
  body       TEXT    NOT NULL,             -- text
  state      TEXT    NOT NULL DEFAULT 'scheduled' CHECK (state IN ('scheduled', 'sent', 'cancelled', 'refused')),
  refused    TEXT    NOT NULL DEFAULT '' CHECK (refused IN ('', 'right', 'limit')),
  send_at    INTEGER NOT NULL,
  sent_at    INTEGER,
  version    INTEGER NOT NULL DEFAULT 1,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CHECK ((audience = 'group') = (group_id IS NOT NULL)),
  CHECK ((audience IN ('event', 'date')) = (event_id IS NOT NULL)),
  CHECK ((audience = 'date') = (date_id IS NOT NULL)),
  CHECK ((state = 'refused') = (refused <> ''))
) STRICT;
CREATE INDEX messages_author ON messages(author_id, sent_at);
CREATE INDEX messages_group ON messages(group_id, sent_at) WHERE group_id IS NOT NULL;
CREATE INDEX messages_event ON messages(event_id, sent_at) WHERE event_id IS NOT NULL;

-- Everyone an announcement was for when it was sent.
CREATE TABLE recipients (
  id         INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL REFERENCES messages(id),
  person_id  INTEGER NOT NULL REFERENCES people(id),
  state      TEXT    NOT NULL CHECK (state IN ('waiting', 'queued', 'sent', 'off')),
  UNIQUE (message_id, person_id)
) STRICT;
CREATE INDEX recipients_waiting ON recipients(message_id) WHERE state = 'waiting';

-- One row per request to open the sealed audit log (P17, R6, R7, R16, R17, R79).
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

-- A notice stores a kind and ids, never words (P12). It is worded when read,
-- through the same visibility rules as any page.
CREATE TABLE notices (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id) ON DELETE CASCADE, -- who it is for
  kind       TEXT    NOT NULL,
  actor_id   INTEGER REFERENCES people(id) ON DELETE SET NULL,         -- who did it
  subject_id INTEGER REFERENCES people(id) ON DELETE CASCADE,          -- the person it is about
  group_id   INTEGER REFERENCES groups(id),
  created_at INTEGER NOT NULL,
  read_at    INTEGER,
  event_id   INTEGER REFERENCES events(id),
  date_id    INTEGER REFERENCES dates(id),
  message_id INTEGER REFERENCES messages(id),
  request_id INTEGER REFERENCES audit_requests(id)
) STRICT;
CREATE INDEX notices_for ON notices(person_id, read_at);

-- The kinds of optional email a person turned off (DEC-115); no row means on.
CREATE TABLE mail_off (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('group', 'event', 'leaders', 'admin', 'all')),
  PRIMARY KEY (person_id, kind)
) STRICT;

-- One row per optional email sent: its unsubscribe link (DEC-114).
CREATE TABLE unsubscribes (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id),
  kind       TEXT    NOT NULL CHECK (kind IN ('group', 'event', 'leaders', 'admin')),
  token_hash BLOB    NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX unsubscribes_person ON unsubscribes(person_id);

-- Per-stream mail stops from Postmark webhooks (R60, R70, R103, R104).
CREATE TABLE mail_stops (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('bounce', 'complaint', 'broadcast', 'blocked')),
  stream    TEXT    NOT NULL CHECK (stream IN ('transactional', 'broadcast')),
  address   TEXT    NOT NULL,  -- personal; lower case
  since     INTEGER NOT NULL,
  PRIMARY KEY (person_id, kind, stream),
  CHECK (kind NOT IN ('broadcast', 'blocked') OR stream = 'broadcast')
) STRICT;

-- Webhook records that changed something, kept 30 days for idempotency.
CREATE TABLE mail_reports (
  key TEXT    PRIMARY KEY,
  at  INTEGER NOT NULL
) STRICT;

-- One row per preview of a people spreadsheet import (R74, R91).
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

-- Values whose key ends in ".sealed" are encrypted (internal/keys).
CREATE TABLE settings (
  key        TEXT    PRIMARY KEY,
  value      TEXT    NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

-- Background jobs with priority lanes so interactive mail preempts bulk mail.
CREATE TABLE jobs (
  id          INTEGER PRIMARY KEY,
  kind        TEXT    NOT NULL,
  ref         INTEGER NOT NULL DEFAULT 0,
  secret      BLOB,                       -- sealed; set to NULL when the job ends
  unique_key  TEXT    UNIQUE,
  run_at      INTEGER NOT NULL,
  attempts    INTEGER NOT NULL DEFAULT 0,
  last_error  TEXT    NOT NULL DEFAULT '', -- addresses are scrubbed before storing
  state       TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'done', 'failed', 'cancelled')),
  created_at  INTEGER NOT NULL,
  finished_at INTEGER,
  priority    INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX jobs_due ON jobs(run_at) WHERE state = 'pending';
CREATE INDEX jobs_due_priority ON jobs(state, priority DESC, run_at, id);
CREATE INDEX jobs_ref ON jobs(kind, ref);

-- The sealed audit log (docs/DECISIONS.md R6, R30, P17). No page reads this
-- table. text holds the exact words one person sent another.
CREATE TABLE audit_log (
  seq       INTEGER PRIMARY KEY,
  at        INTEGER NOT NULL,
  action    TEXT    NOT NULL,
  actor     TEXT    NOT NULL,
  subjects  TEXT    NOT NULL,  -- JSON array of random identifiers
  details   TEXT    NOT NULL,  -- JSON object of short structured values
  format    INTEGER NOT NULL,
  prev_hash BLOB    NOT NULL,
  hash      BLOB    NOT NULL,
  text      TEXT    NOT NULL DEFAULT ''
) STRICT;

CREATE TRIGGER audit_log_no_update BEFORE UPDATE ON audit_log
BEGIN
  SELECT RAISE(ABORT, 'the audit log is sealed');
END;

CREATE TRIGGER audit_log_no_delete BEFORE DELETE ON audit_log
BEGIN
  SELECT RAISE(ABORT, 'the audit log is sealed');
END;

-- A row may only be added at the end, after the row it names as its
-- predecessor. This also refuses INSERT OR REPLACE over an existing row.
CREATE TRIGGER audit_log_append_only BEFORE INSERT ON audit_log
WHEN NEW.seq IS NOT (SELECT coalesce(max(seq), 0) + 1 FROM audit_log)
  OR NEW.prev_hash IS NOT coalesce((SELECT hash FROM audit_log ORDER BY seq DESC LIMIT 1), zeroblob(32))
BEGIN
  SELECT RAISE(ABORT, 'the audit log only grows at its end');
END;

-- Views.

-- The one definition of an active membership: the membership is active, so
-- is its person, and its group is not deleted (DEC-38).
CREATE VIEW active_memberships AS
  SELECT m.id, m.group_id, m.person_id, m.role, m.created_at
  FROM memberships m
  JOIN people p ON p.id = m.person_id
  JOIN groups g ON g.id = m.group_id
  WHERE m.state = 'active' AND p.status = 'active' AND g.status <> 'deleted';

-- The one definition of an answer that counts: a person's own answer or
-- waitlist place, from an active account or guest.
CREATE VIEW counted_answers AS
  SELECT a.id, a.date_id, a.person_id, a.status, a.waiting_since
  FROM answers a JOIN people p ON p.id = a.person_id
  WHERE a.status IN ('going', 'maybe', 'cant', 'waiting') AND p.status IN ('active', 'guest');

-- The same live invitation is shown in the teen's notice, the roster and the
-- admin's queue.
CREATE VIEW live_group_invitations AS
  SELECT i.*, p.name AS invitee_name, g.name AS group_name
  FROM invitations i JOIN groups g ON g.id = i.group_id JOIN people p ON p.id = i.person_id
  JOIN people inviter ON inviter.id = i.inviter_id
  WHERE i.state = 'open' AND p.status = 'active' AND g.status = 'active' AND inviter.status = 'active'
    AND (inviter.is_admin = 1 OR EXISTS (SELECT 1 FROM active_memberships am
      WHERE am.group_id = i.group_id AND am.person_id = i.inviter_id AND am.role = 'leader'));

-- The stops in force: those about the address each person has now.
CREATE VIEW live_mail_stops AS
  SELECT s.person_id, s.kind, s.stream, s.since
  FROM mail_stops s JOIN people p ON p.id = s.person_id AND p.email = s.address;
