-- Slice 3, milestone 3: reminders (DEC-133, R58).

-- How long before each date its reminder goes: never, two hours, or one,
-- two or seven days at the same wall-clock time in the event's zone (R34).
-- Existing events remind a day before, the default.
ALTER TABLE events ADD COLUMN remind TEXT NOT NULL DEFAULT '1d' CHECK (remind IN ('off', '2h', '1d', '2d', '1w'));

-- When a date's reminders were taken: once, by the first sweep at or after
-- its reminder time. A date retimed afterwards keeps it, so it is not
-- reminded again. The sweep reads the dates still to remind by their start.
ALTER TABLE dates ADD COLUMN reminded_at INTEGER;
CREATE INDEX dates_to_remind ON dates(starts_at) WHERE reminded_at IS NULL AND status = 'scheduled';

-- Everyone a date's reminder was for when it was taken, once each. States
-- as in recipients: 'waiting' has no email job yet (the batch job makes a
-- few at a time), 'queued' has one, and 'sent' or 'off' is what became of
-- it; 'off' is a switch turned off, a day's cap spent, or someone who could
-- no longer see the date, or was no longer signed up, when it went.
CREATE TABLE reminders (
  id        INTEGER PRIMARY KEY,
  date_id   INTEGER NOT NULL REFERENCES dates(id),
  person_id INTEGER NOT NULL REFERENCES people(id),
  state     TEXT    NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'queued', 'sent', 'off')),
  UNIQUE (date_id, person_id)
) STRICT;
CREATE INDEX reminders_waiting ON reminders(date_id) WHERE state = 'waiting';
CREATE INDEX reminders_person ON reminders(person_id);
