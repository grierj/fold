-- NULL room covers the whole church, including rooms added later.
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
CREATE TABLE closure_dates (
 closure_id INTEGER NOT NULL REFERENCES room_closures(id) ON DELETE CASCADE,
 starts_at INTEGER NOT NULL,
 ends_at INTEGER NOT NULL,
 PRIMARY KEY(closure_id,starts_at)
) STRICT;

DROP VIEW room_slots;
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

-- One source for the admin badge, notices and daily follow-up.
CREATE VIEW room_attention AS
 SELECT x.event_id,x.starts_at,x.lost FROM (
 SELECT event_id,starts_at,0 AS lost FROM room_requests WHERE reason=''
 UNION ALL SELECT event_id,starts_at,1 FROM dates WHERE needs_room=1 AND status='scheduled'
 ) x JOIN events e ON e.id=x.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE e.status='active' AND (g.id IS NULL OR g.status='active');
