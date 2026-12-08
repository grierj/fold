-- name: GetByUID :one
SELECT
    r.id,
    r.uid,
    r.state,
    r.lone,
    r.asker_id,
    a.uid AS asker_uid,
    CAST(coalesce(s.uid, '') AS TEXT) AS person_uid,
    CAST(coalesce(d.uid, '') AS TEXT) AS decider_uid,
    r.purpose,
    r.zone,
    r.scope,
    CAST(coalesce(r.from_at, 0) AS INTEGER) AS from_at,
    CAST(coalesce(r.to_at, 0) AS INTEGER) AS to_at,
    r.created_at,
    CAST(coalesce(r.decided_at, 0) AS INTEGER) AS decided_at,
    CAST(coalesce(r.ready_at, 0) AS INTEGER) AS ready_at
FROM audit_requests r
JOIN people a ON a.id = r.asker_id
LEFT JOIN people s ON s.id = r.person_id
LEFT JOIN people d ON d.id = r.decider_id
WHERE r.uid = ?;

-- name: GetByID :one
SELECT
    r.id,
    r.uid,
    r.state,
    r.lone,
    r.asker_id,
    a.uid AS asker_uid,
    CAST(coalesce(s.uid, '') AS TEXT) AS person_uid,
    CAST(coalesce(d.uid, '') AS TEXT) AS decider_uid,
    r.purpose,
    r.zone,
    r.scope,
    CAST(coalesce(r.from_at, 0) AS INTEGER) AS from_at,
    CAST(coalesce(r.to_at, 0) AS INTEGER) AS to_at,
    r.created_at,
    CAST(coalesce(r.decided_at, 0) AS INTEGER) AS decided_at,
    CAST(coalesce(r.ready_at, 0) AS INTEGER) AS ready_at
FROM audit_requests r
JOIN people a ON a.id = r.asker_id
LEFT JOIN people s ON s.id = r.person_id
LEFT JOIN people d ON d.id = r.decider_id
WHERE r.id = ?;

-- name: GetAskSummary :one
SELECT
    CAST(coalesce((SELECT s.value FROM settings s WHERE s.key = sqlc.arg(office_key)), '') <> '' AS INTEGER) AS has_office,
    CAST(coalesce((SELECT r1.uid FROM audit_requests r1 WHERE r1.state IN (sqlc.arg(state_open), sqlc.arg(state_approved), sqlc.arg(state_released))), '') AS TEXT) AS current_uid,
    CAST(coalesce((SELECT max(r2.created_at) FROM audit_requests r2 WHERE r2.asker_id = sqlc.arg(asker_id)), 0) AS INTEGER) AS last_asked;

-- name: ListActiveAdmins :many
SELECT
    id,
    CAST(coalesce(admin_since, 0) AS INTEGER) AS admin_since
FROM people
WHERE is_admin = 1 AND status = 'active';

-- name: ListOtherLeaders :many
SELECT DISTINCT m.person_id
FROM active_memberships m
JOIN groups g ON g.id = m.group_id
WHERE m.role = 'leader'
  AND g.status = 'active'
  AND m.person_id <> ?
  AND NOT EXISTS (
      SELECT 1
      FROM live_mail_stops s
      WHERE s.person_id = m.person_id
        AND s.kind = 'bounce'
        AND s.stream = 'transactional'
  )
ORDER BY m.person_id;

-- name: GetSettingValue :one
SELECT value
FROM settings
WHERE key = ?;

-- name: GetActivePersonIDByUID :one
SELECT id
FROM people
WHERE uid = ? AND status <> 'erased';

-- name: CreateRequest :execlastid
INSERT INTO audit_requests (uid, asker_id, purpose, scope, person_id, from_at, to_at, zone, lone, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: MoveRequest :exec
UPDATE audit_requests
SET decided_at = CASE state WHEN 'open' THEN sqlc.arg(now_unix) ELSE decided_at END,
    state = sqlc.arg(state),
    decider_id = coalesce(sqlc.narg(decider_id), decider_id)
WHERE id = sqlc.arg(id);

-- name: FindUIDByStates :one
SELECT uid
FROM audit_requests
WHERE state IN (sqlc.arg(state1), sqlc.arg(state2));

-- name: FindAskerUIDByStates :one
SELECT uid
FROM audit_requests
WHERE asker_id = sqlc.arg(asker_id)
  AND state IN (sqlc.arg(state1), sqlc.arg(state2));

-- name: MarkReleased :exec
UPDATE audit_requests
SET state = ?, ready_at = ?
WHERE id = ?;

-- name: CountRequestMails :one
SELECT
    CAST(coalesce(sum(state = 'pending'), 0) AS INTEGER) AS pending,
    CAST(coalesce(sum(state IN ('failed', 'cancelled')), 0) AS INTEGER) AS failed
FROM jobs
WHERE kind = ? AND ref = ?;

-- name: ListRecent :many
SELECT r.uid, a.name, r.purpose, r.created_at
FROM audit_requests r
JOIN people a ON a.id = r.asker_id
WHERE r.created_at > ?
ORDER BY r.id DESC;

-- name: ListUnfinishedIDs :many
SELECT id
FROM audit_requests
WHERE state IN (sqlc.arg(state1), sqlc.arg(state2), sqlc.arg(state3));
