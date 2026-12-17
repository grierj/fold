-- Requests for new invitations have no date row. Moves keep the original
-- date until the admin accepts. A declined request no longer holds space.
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
ALTER TABLE dates ADD COLUMN shared_with INTEGER REFERENCES dates(id);
ALTER TABLE events ADD COLUMN room_approved INTEGER NOT NULL DEFAULT 1 CHECK(room_approved IN (0,1));

DROP VIEW room_slots;
CREATE VIEW room_slots AS
 SELECT d.room_uid,d.starts_at-60*d.room_setup AS busy_from,d.ends_at+60*d.room_teardown AS busy_until,
 d.event_id,d.id AS date_id,CASE WHEN d.shared_with IS NULL THEN 'booking' ELSE 'shared' END AS kind
 FROM dates d JOIN events e ON e.id=d.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE d.room_uid IS NOT NULL AND d.status='scheduled' AND e.status='active' AND (g.id IS NULL OR g.status='active')
 UNION ALL
 SELECT h.room_uid,h.starts_at-60*h.setup,h.ends_at+60*h.teardown,h.event_id,h.date_id,'hold'
 FROM room_requests h JOIN events e ON e.id=h.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE h.reason='' AND h.partner IS NULL AND e.status='active' AND (g.id IS NULL OR g.status='active');
