-- Slice 3, milestone 4: bounces and spam complaints, from Postmark's
-- webhook (R60, DEC-112, DEC-113).

-- A hard bounce stops all email to a person's address and a spam complaint
-- their optional email, until an admin clears it. Each keeps the address it
-- was about: it stops only that address, so a new address (slice 4) starts
-- clean. A table of its own, beside mail_off, so no edit of a person can
-- set or clear one; only the webhook and an admin's Clear write it.
CREATE TABLE mail_stops (
  person_id INTEGER NOT NULL REFERENCES people(id),
  kind      TEXT    NOT NULL CHECK (kind IN ('bounce', 'complaint')),
  address   TEXT    NOT NULL,  -- personal; lower case
  since     INTEGER NOT NULL,
  PRIMARY KEY (person_id, kind)
) STRICT;

-- The stops in force: those about the address each person has now. Every
-- read of a stop goes through this view.
CREATE VIEW live_mail_stops AS
  SELECT s.person_id, s.kind, s.since
  FROM mail_stops s JOIN people p ON p.id = s.person_id AND p.email = s.address;

-- The webhook records that changed something, by Postmark's record id,
-- message id and time, never an address, so a record sent again changes
-- nothing (an admin's Clear stays cleared). Kept 30 days.
CREATE TABLE mail_reports (
  key TEXT    PRIMARY KEY,
  at  INTEGER NOT NULL
) STRICT;
