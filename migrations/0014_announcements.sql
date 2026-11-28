-- Slice 3, milestone 2: announcements (R54, R55, R61).

-- One announcement: who wrote it, the people it is for, and its words. It
-- waits 'scheduled' until its send job runs, which checks the author's right
-- and R61's daily limit again and then marks it 'sent', or 'refused' with
-- the reason. The send takes its list as it stands then, into recipients.
-- An event or date audience keeps the event, so the daily limit counts a
-- date's announcements with its event's.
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

-- Everyone an announcement was for when it was sent. 'off' is someone who
-- turned messages from leaders off; 'waiting' is someone whose email job is
-- not made yet (the batch job makes a few at a time), 'queued' someone whose
-- job is made. A waiting or queued row whose job is gone failed, and Try
-- again takes it back to waiting.
CREATE TABLE recipients (
  id         INTEGER PRIMARY KEY,
  message_id INTEGER NOT NULL REFERENCES messages(id),
  person_id  INTEGER NOT NULL REFERENCES people(id),
  state      TEXT    NOT NULL CHECK (state IN ('waiting', 'queued', 'sent', 'off')),
  UNIQUE (message_id, person_id)
) STRICT;
CREATE INDEX recipients_waiting ON recipients(message_id) WHERE state = 'waiting';

-- A notice about an announcement: its author told it was not sent.
ALTER TABLE notices ADD COLUMN message_id INTEGER REFERENCES messages(id);
