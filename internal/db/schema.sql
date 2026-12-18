-- Code generated from migrations/ via internal/db. DO NOT EDIT.
-- Run `make sqlc` after adding a migration.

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

CREATE TABLE attendance (
  date_id   INTEGER NOT NULL REFERENCES dates(id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  PRIMARY KEY (date_id, person_id)
) STRICT, WITHOUT ROWID;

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
  -- Asked as the only admin: no approval, released once the leaders are told.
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

CREATE TABLE closure_dates (
 closure_id INTEGER NOT NULL REFERENCES room_closures(id) ON DELETE CASCADE,
 starts_at INTEGER NOT NULL,
 ends_at INTEGER NOT NULL,
 PRIMARY KEY(closure_id,starts_at)
) STRICT;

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
  visibility     TEXT    CHECK (visibility IN ('public', 'church', 'invite_only')), -- NULL is the event's
  open_reason    TEXT    NOT NULL DEFAULT '', -- text
  sequence       INTEGER NOT NULL DEFAULT 0,
  updated_at     INTEGER NOT NULL DEFAULT 0,
  reminded_at    INTEGER,
  visitors       INTEGER NOT NULL DEFAULT 0 CHECK (visitors BETWEEN 0 AND 500),
  place_override TEXT,                        -- text
  note           TEXT    NOT NULL DEFAULT '', -- text
  custom_time    INTEGER NOT NULL DEFAULT 0 CHECK (custom_time IN (0, 1)), room_uid TEXT REFERENCES rooms(uid), room_setup INTEGER NOT NULL DEFAULT 0 CHECK(room_setup >= 0), room_teardown INTEGER NOT NULL DEFAULT 0 CHECK(room_teardown >= 0), room_capacity INTEGER CHECK(room_capacity > 0), approved_from INTEGER, approved_until INTEGER, needs_room INTEGER NOT NULL DEFAULT 0 CHECK(needs_room IN (0,1)), seat_limit INTEGER CHECK(seat_limit>0), shared_with INTEGER REFERENCES dates(id), signup_title TEXT NOT NULL DEFAULT '', signup_note TEXT NOT NULL DEFAULT '',
  UNIQUE (event_id, day),
  CHECK ((status = 'cancelled') = (cancelled_by IS NOT NULL))
) STRICT;

CREATE TABLE event_fees (
    event_id INTEGER NOT NULL REFERENCES events(id),
    person_id INTEGER NOT NULL REFERENCES people(id),
    status TEXT NOT NULL CHECK (status IN ('unpaid', 'paid', 'waived')),
    note TEXT NOT NULL DEFAULT '', -- personal
    marked_by INTEGER REFERENCES people(id),
    marked_at INTEGER NOT NULL,
    PRIMARY KEY (event_id, person_id)
) STRICT, WITHOUT ROWID;

CREATE TABLE event_hosts (
  event_id   INTEGER NOT NULL REFERENCES events(id),
  person_id  INTEGER NOT NULL REFERENCES people(id),
  created_at INTEGER NOT NULL,
  PRIMARY KEY (event_id, person_id)
) STRICT;

CREATE TABLE events (
  id           INTEGER PRIMARY KEY,
  uid          TEXT    NOT NULL UNIQUE,     -- random: the id in URLs and the audit log
  group_id     INTEGER REFERENCES groups(id), -- NULL is a church-wide event
  title        TEXT    NOT NULL,            -- text
  about        TEXT    NOT NULL DEFAULT '', -- text
  place        TEXT    NOT NULL DEFAULT '', -- text
  visibility   TEXT    NOT NULL CHECK (visibility IN ('public', 'church', 'invite_only')),
  zone         TEXT    NOT NULL,            -- IANA name; the event's own clock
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
  remind       TEXT    NOT NULL DEFAULT '1d' CHECK (remind IN ('off', '2h', '1d', '2d', '1w')), room_uid TEXT REFERENCES rooms(uid), extra_setup INTEGER NOT NULL DEFAULT 0 CHECK(extra_setup >= 0), extra_teardown INTEGER NOT NULL DEFAULT 0 CHECK(extra_teardown >= 0), online INTEGER NOT NULL DEFAULT 0 CHECK(online IN (0,1)), room_approved INTEGER NOT NULL DEFAULT 1 CHECK(room_approved IN (0,1)), fee_cents INTEGER CHECK (fee_cents IS NULL OR fee_cents > 0), fee_note TEXT NOT NULL DEFAULT '',
  CHECK ((repeat = 'monthly') = (month_week IS NOT NULL))
) STRICT;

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

CREATE TABLE mail_off (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('group', 'event', 'leaders', 'admin', 'all')),
  PRIMARY KEY (person_id, kind)
) STRICT;

CREATE TABLE mail_reports (
  key TEXT    PRIMARY KEY,
  at  INTEGER NOT NULL
) STRICT;

CREATE TABLE mail_stops (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('bounce', 'complaint', 'broadcast', 'blocked')),
  stream    TEXT    NOT NULL CHECK (stream IN ('transactional', 'broadcast')),
  address   TEXT    NOT NULL,  -- personal; lower case
  since     INTEGER NOT NULL,
  PRIMARY KEY (person_id, kind, stream),
  CHECK (kind NOT IN ('broadcast', 'blocked') OR stream = 'broadcast')
) STRICT;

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

CREATE TABLE people (
  id              INTEGER PRIMARY KEY,
  uid             TEXT    NOT NULL UNIQUE,  -- random, never reused, the only id the audit log holds
  name            TEXT    NOT NULL,         -- personal
  email           TEXT    NOT NULL UNIQUE,  -- personal; lower case
  status          TEXT    NOT NULL CHECK (status IN ('setup', 'pending', 'active', 'disabled', 'guest', 'erased')),
  is_admin        INTEGER NOT NULL DEFAULT 0 CHECK (is_admin IN (0, 1)),
  zone            TEXT    NOT NULL DEFAULT '',
  contact_hidden  INTEGER NOT NULL DEFAULT 0 CHECK (contact_hidden IN (0, 1)), -- leaders do not see the email
  requested_at    INTEGER,                  -- a guest asked for an account
  disabled_from   TEXT    CHECK (disabled_from IN ('active', 'guest')),
  feed_hash       BLOB,                     -- standing calendar feed token hash
  version         INTEGER NOT NULL DEFAULT 1,
  created_at      INTEGER NOT NULL,
  updated_at      INTEGER NOT NULL,
  admin_since     INTEGER,                  -- when the person became an admin
  teen_birth_date TEXT,                     -- personal; null for adults
  CHECK (teen_birth_date IS NULL OR (length(teen_birth_date) = 10 AND is_admin = 0 AND status IN ('pending','active','disabled'))),
  CHECK (requested_at IS NULL OR status = 'guest'),
  CHECK (status <> 'erased' OR (name = '' AND email = 'erased-' || uid || '@erased.invalid' AND is_admin = 0 AND zone = ''
    AND contact_hidden = 0 AND disabled_from IS NULL AND feed_hash IS NULL))
) STRICT;

CREATE TABLE recipients (
  id         INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL REFERENCES messages(id),
  person_id  INTEGER NOT NULL REFERENCES people(id),
  state      TEXT    NOT NULL CHECK (state IN ('waiting', 'queued', 'sent', 'off')),
  UNIQUE (message_id, person_id)
) STRICT;

CREATE TABLE remembered_browsers (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id),
  token_hash BLOB    NOT NULL UNIQUE,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
) STRICT;

CREATE TABLE reminders (
  id        INTEGER PRIMARY KEY,
  date_id   INTEGER NOT NULL REFERENCES dates(id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  state     TEXT    NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'queued', 'sent', 'off')),
  UNIQUE (date_id, person_id)
) STRICT;

CREATE TABLE room_closures (
 id INTEGER PRIMARY KEY,
 uid TEXT NOT NULL,
 room_uid TEXT REFERENCES rooms(uid),
 starts_local TEXT NOT NULL,
 minutes INTEGER NOT NULL,
 repeat TEXT NOT NULL,
 until TEXT NOT NULL,
 zone TEXT NOT NULL
) STRICT;

CREATE TABLE room_conflicts (
    event_id INTEGER NOT NULL REFERENCES events(id),
    day TEXT NOT NULL,
    starts_at INTEGER NOT NULL,
    ends_at INTEGER NOT NULL,
    PRIMARY KEY(event_id, day)
) STRICT;

CREATE TABLE room_requests (
 uid TEXT PRIMARY KEY,
 event_id INTEGER NOT NULL REFERENCES events(id),
 day TEXT NOT NULL,
 date_id INTEGER REFERENCES dates(id),
 room_uid TEXT NOT NULL REFERENCES rooms(uid),
 starts_at INTEGER NOT NULL,
 ends_at INTEGER NOT NULL,
 setup INTEGER NOT NULL,
 teardown INTEGER NOT NULL,
 seat_limit INTEGER,
 series_start TEXT, series_minutes INTEGER, extra_setup INTEGER, extra_teardown INTEGER,
 partner INTEGER REFERENCES events(id),
 reason TEXT NOT NULL DEFAULT '',
 UNIQUE(event_id,day)
) STRICT;

CREATE TABLE rooms (
  id INTEGER PRIMARY KEY,
  uid TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL, -- text
  capacity INTEGER NOT NULL CHECK (capacity > 0),
  features TEXT NOT NULL DEFAULT '', -- text
  hidden INTEGER NOT NULL CHECK (hidden IN (0, 1)),
  approval INTEGER NOT NULL CHECK (approval IN (0, 1)),
  setup_minutes INTEGER NOT NULL DEFAULT 0 CHECK (setup_minutes >= 0),
  teardown_minutes INTEGER NOT NULL DEFAULT 0 CHECK (teardown_minutes >= 0),
  version INTEGER NOT NULL DEFAULT 1,
  retired INTEGER NOT NULL DEFAULT 0 CHECK (retired IN (0, 1))
) STRICT;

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

CREATE TABLE settings (
  key        TEXT    PRIMARY KEY,
  value      TEXT    NOT NULL,
  updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE signup_claims (
    id INTEGER PRIMARY KEY,
    uid TEXT NOT NULL UNIQUE,
    slot_id INTEGER NOT NULL REFERENCES signup_slots(id),
    date_id INTEGER NOT NULL REFERENCES dates(id),
    person_id INTEGER REFERENCES people(id),
    guest_name TEXT NOT NULL DEFAULT '', -- personal
    quantity INTEGER NOT NULL DEFAULT 1 CHECK (quantity BETWEEN 1 AND 100),
    note TEXT NOT NULL DEFAULT '', -- text
    added_by INTEGER REFERENCES people(id),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    CHECK ((person_id IS NULL) = (guest_name <> ''))
) STRICT;

CREATE TABLE signup_slots (
    id INTEGER PRIMARY KEY,
    uid TEXT NOT NULL UNIQUE,
    date_id INTEGER NOT NULL REFERENCES dates(id),
    title TEXT NOT NULL, -- text
    note TEXT NOT NULL DEFAULT '', -- text
    needed INTEGER CHECK (needed IS NULL OR needed > 0),
    position INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE teen_guardians (
  teen_id     INTEGER PRIMARY KEY REFERENCES people(id) ON DELETE CASCADE,
  guardian_id INTEGER NOT NULL REFERENCES people(id),
  guardian_at INTEGER,
  admin_id    INTEGER REFERENCES people(id),
  approved_at INTEGER,
  CHECK (teen_id <> guardian_id),
  CHECK ((approved_at IS NULL) = (admin_id IS NULL))
) STRICT;

CREATE TABLE unsubscribes (
  id         INTEGER PRIMARY KEY,
  person_id  INTEGER NOT NULL REFERENCES people(id),
  kind       TEXT    NOT NULL CHECK (kind IN ('group', 'event', 'leaders', 'admin')),
  token_hash BLOB    NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
) STRICT;

CREATE VIEW active_memberships AS
  SELECT m.id, m.group_id, m.person_id, m.role, m.created_at
  FROM memberships m
  JOIN people p ON p.id = m.person_id
  JOIN groups g ON g.id = m.group_id
  WHERE m.state = 'active' AND p.status = 'active' AND g.status <> 'deleted';

CREATE VIEW counted_answers AS
  SELECT a.id, a.date_id, a.person_id, a.status, a.waiting_since
  FROM answers a JOIN people p ON p.id = a.person_id
  WHERE a.status IN ('going', 'maybe', 'cant', 'waiting') AND p.status IN ('active', 'guest');

CREATE VIEW counted_signup_claims AS
    SELECT c.id, c.uid, c.slot_id, c.date_id, c.person_id, c.guest_name, c.quantity,
           c.note, c.added_by, c.created_at, c.updated_at
    FROM signup_claims c LEFT JOIN people p ON p.id = c.person_id
    WHERE c.person_id IS NULL OR p.status IN ('active', 'guest');

CREATE VIEW live_group_invitations AS
  SELECT i.*, p.name AS invitee_name, g.name AS group_name
  FROM invitations i JOIN groups g ON g.id = i.group_id JOIN people p ON p.id = i.person_id
  JOIN people inviter ON inviter.id = i.inviter_id
  WHERE i.state = 'open' AND p.status = 'active' AND g.status = 'active' AND inviter.status = 'active'
    AND (inviter.is_admin = 1 OR EXISTS (SELECT 1 FROM active_memberships am
      WHERE am.group_id = i.group_id AND am.person_id = i.inviter_id AND am.role = 'leader'));

CREATE VIEW live_mail_stops AS
  SELECT s.person_id, s.kind, s.stream, s.since
  FROM mail_stops s JOIN people p ON p.id = s.person_id AND p.email = s.address;

CREATE VIEW room_attention AS
 SELECT x.event_id,x.starts_at,x.lost FROM (
 SELECT event_id,starts_at,0 AS lost FROM room_requests WHERE reason=''
 UNION ALL SELECT event_id,starts_at,1 FROM dates WHERE needs_room=1 AND status='scheduled'
 ) x JOIN events e ON e.id=x.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE e.status='active' AND (g.id IS NULL OR g.status='active');

CREATE VIEW room_slots AS
 SELECT d.room_uid,d.starts_at-60*d.room_setup AS busy_from,d.ends_at+60*d.room_teardown AS busy_until,
 d.event_id,d.id AS date_id,CASE WHEN d.shared_with IS NULL THEN 'booking' ELSE 'shared' END AS kind
 FROM dates d JOIN events e ON e.id=d.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE d.room_uid IS NOT NULL AND d.status='scheduled' AND e.status='active' AND (g.id IS NULL OR g.status='active')
 UNION ALL
 SELECT h.room_uid,h.starts_at-60*h.setup,h.ends_at+60*h.teardown,h.event_id,h.date_id,'hold'
 FROM room_requests h JOIN events e ON e.id=h.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE h.reason='' AND h.partner IS NULL AND e.status='active' AND (g.id IS NULL OR g.status='active')
 UNION ALL
 SELECT r.uid,d.starts_at,d.ends_at,NULL,NULL,'closed'
 FROM closure_dates d JOIN room_closures c ON c.id=d.closure_id
 JOIN rooms r ON c.room_uid IS NULL OR c.room_uid=r.uid;

CREATE INDEX answers_person ON answers(person_id);

CREATE INDEX audit_requests_asker ON audit_requests(asker_id, created_at);

CREATE INDEX dates_event_starts ON dates(event_id, starts_at);

CREATE INDEX dates_room ON dates(room_uid, starts_at) WHERE room_uid IS NOT NULL AND status='scheduled';

CREATE INDEX dates_starts ON dates(starts_at);

CREATE INDEX dates_to_remind ON dates(starts_at) WHERE reminded_at IS NULL AND status = 'scheduled';

CREATE INDEX event_fees_person ON event_fees(person_id);

CREATE INDEX event_hosts_person ON event_hosts(person_id);

CREATE INDEX events_group ON events(group_id);

CREATE INDEX groups_status ON groups(status);

CREATE INDEX imports_person ON imports(person_id);

CREATE INDEX invitations_group ON invitations(group_id, state);

CREATE INDEX invitations_person ON invitations(person_id, state);

CREATE INDEX jobs_due ON jobs(run_at) WHERE state = 'pending';

CREATE INDEX jobs_due_priority ON jobs(state, priority DESC, run_at, id);

CREATE INDEX jobs_ref ON jobs(kind, ref);

CREATE INDEX links_address ON links(address_mac) WHERE address_mac IS NOT NULL;

CREATE INDEX links_person ON links(person_id, purpose);

CREATE UNIQUE INDEX links_teen_request ON links(address_mac) WHERE purpose = 'teen_request';

CREATE INDEX memberships_person ON memberships(person_id);

CREATE INDEX messages_author ON messages(author_id, sent_at);

CREATE INDEX messages_event ON messages(event_id, sent_at) WHERE event_id IS NOT NULL;

CREATE INDEX messages_group ON messages(group_id, sent_at) WHERE group_id IS NOT NULL;

CREATE INDEX notices_for ON notices(person_id, read_at);

CREATE UNIQUE INDEX people_feed ON people(feed_hash) WHERE feed_hash IS NOT NULL;

CREATE INDEX recipients_waiting ON recipients(message_id) WHERE state = 'waiting';

CREATE INDEX remembered_browsers_person ON remembered_browsers(person_id);

CREATE INDEX reminders_person ON reminders(person_id);

CREATE INDEX reminders_waiting ON reminders(date_id) WHERE state = 'waiting';

CREATE UNIQUE INDEX rooms_active_name ON rooms(name COLLATE NOCASE) WHERE retired = 0;

CREATE INDEX sessions_open ON sessions(person_id) WHERE ended_at IS NULL;

CREATE INDEX signup_claims_date ON signup_claims(date_id, person_id);

CREATE INDEX signup_claims_person ON signup_claims(person_id) WHERE person_id IS NOT NULL;

CREATE INDEX signup_claims_slot ON signup_claims(slot_id, created_at, id);

CREATE INDEX signup_slots_date ON signup_slots(date_id, position, id);

CREATE INDEX unsubscribes_person ON unsubscribes(person_id);
