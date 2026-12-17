-- name: ListDueDates :many
SELECT
    d.id,
    d.event_id,
    d.starts_at,
    d.starts_local,
    e.remind,
    e.zone,
    CAST(e.status = 'active' AS INTEGER) AS event_active,
    CAST(coalesce(g.status, 'active') = 'active' AS INTEGER) AS group_active
FROM dates d
JOIN events e ON e.id = d.event_id
LEFT JOIN groups g ON g.id = e.group_id
WHERE d.reminded_at IS NULL
  AND d.status = 'scheduled' AND d.needs_room = 0
  AND (d.starts_at, d.id) > (sqlc.arg(after_starts_at), sqlc.arg(after_id))
  AND d.starts_at <= sqlc.arg(until_starts_at)
ORDER BY d.starts_at, d.id
LIMIT sqlc.arg(limit_rows);

-- name: GetDateStartsAt :one
SELECT starts_at
FROM dates
WHERE id = ?;

-- name: MarkDateReminded :exec
UPDATE dates
SET reminded_at = ?
WHERE id = ?;

-- name: ListWaitingReminders :many
SELECT id, person_id
FROM reminders
WHERE date_id = ? AND state = 'waiting'
ORDER BY id
LIMIT ?;

-- name: SetReminderState :exec
UPDATE reminders
SET state = ?
WHERE id = ?;

-- name: MarkReminderDelivered :exec
UPDATE reminders
SET state = ?
WHERE id = ? AND state = 'queued';

-- name: GetQueuedReminder :one
SELECT date_id, person_id
FROM reminders
WHERE id = ? AND state = 'queued';
