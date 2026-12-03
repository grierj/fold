-- Priority lanes for background jobs so interactive sign-in and account mail
-- always preempts bulk announcements, reminders, and routine housekeeping.
ALTER TABLE jobs ADD COLUMN priority INTEGER NOT NULL DEFAULT 0;
CREATE INDEX jobs_due_priority ON jobs(state, priority DESC, run_at, id);
