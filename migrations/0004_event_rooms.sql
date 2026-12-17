-- An event stores what the organizer requested. Each confirmed date keeps
-- its own totals so changing a room's minimum cannot move a reservation.
ALTER TABLE events ADD COLUMN room_uid TEXT REFERENCES rooms(uid);
ALTER TABLE events ADD COLUMN extra_setup INTEGER NOT NULL DEFAULT 0 CHECK(extra_setup >= 0);
ALTER TABLE events ADD COLUMN extra_teardown INTEGER NOT NULL DEFAULT 0 CHECK(extra_teardown >= 0);
ALTER TABLE events ADD COLUMN online INTEGER NOT NULL DEFAULT 0 CHECK(online IN (0,1));

ALTER TABLE dates ADD COLUMN room_uid TEXT REFERENCES rooms(uid);
ALTER TABLE dates ADD COLUMN room_setup INTEGER NOT NULL DEFAULT 0 CHECK(room_setup >= 0);
ALTER TABLE dates ADD COLUMN room_teardown INTEGER NOT NULL DEFAULT 0 CHECK(room_teardown >= 0);
ALTER TABLE dates ADD COLUMN room_capacity INTEGER CHECK(room_capacity > 0);
CREATE INDEX dates_room ON dates(room_uid, starts_at) WHERE room_uid IS NOT NULL AND status='scheduled';

-- No attendee date, reminder, calendar entry or RSVP until resolved.
CREATE TABLE room_conflicts (
    event_id INTEGER NOT NULL REFERENCES events(id),
    day TEXT NOT NULL,
    starts_at INTEGER NOT NULL,
    ends_at INTEGER NOT NULL,
    PRIMARY KEY(event_id, day)
) STRICT;
