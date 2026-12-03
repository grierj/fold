-- Single-date overrides (R112): a leader or host may override one date's
-- place, note, or same-day start/end time without changing the series or
-- losing RSVPs. NULL place_override falls back to events.place; custom_time
-- marks a date whose time was customized so series edits preserve it.
ALTER TABLE dates ADD COLUMN place_override TEXT; -- text
ALTER TABLE dates ADD COLUMN note TEXT NOT NULL DEFAULT ''; -- text
ALTER TABLE dates ADD COLUMN custom_time INTEGER NOT NULL DEFAULT 0 CHECK (custom_time IN (0, 1));
