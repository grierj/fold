CREATE VIEW room_slots AS
 SELECT d.room_uid,d.starts_at-60*d.room_setup AS busy_from,d.ends_at+60*d.room_teardown AS busy_until,
 d.event_id,d.id AS date_id,'booking' AS kind
 FROM dates d JOIN events e ON e.id=d.event_id LEFT JOIN groups g ON g.id=e.group_id
 WHERE d.room_uid IS NOT NULL AND d.status='scheduled' AND e.status='active' AND (g.id IS NULL OR g.status='active');
