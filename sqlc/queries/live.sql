-- Live streaming (MediaMTX). Path is the MediaMTX stream name.

-- name: CreateLiveStream :one
INSERT INTO live_streams (host_user_id, path, title)
VALUES ($1, $2, $3)
RETURNING *;

-- name: GetLiveStream :one
SELECT * FROM live_streams WHERE id = $1;

-- name: GetLiveStreamByPath :one
SELECT s.* FROM live_streams s
JOIN users u ON u.id = s.host_user_id AND u.is_active = TRUE
WHERE s.path = $1;

-- name: ListActiveLiveStreams :many
SELECT s.id, s.host_user_id, s.path, s.title, s.status, s.created_at, s.ended_at,
       u.username, u.display_name
FROM live_streams s
JOIN users u ON u.id = s.host_user_id
WHERE s.status <> 'ended' AND u.is_active = TRUE
ORDER BY s.created_at DESC
LIMIT $1;

-- name: ListRecentLiveStreams :many
SELECT s.id, s.host_user_id, s.path, s.title, s.status, s.created_at, s.ended_at,
       u.username, u.display_name
FROM live_streams s
JOIN users u ON u.id = s.host_user_id
WHERE u.is_active = TRUE
ORDER BY s.created_at DESC
LIMIT $1;

-- name: GetLiveStreamWithHost :one
SELECT s.id, s.host_user_id, s.path, s.title, s.status, s.created_at, s.ended_at,
       u.username, u.display_name
FROM live_streams s
JOIN users u ON u.id = s.host_user_id
WHERE s.id = $1;

-- name: EndLiveStream :one
UPDATE live_streams
SET status = 'ended', ended_at = NOW()
WHERE id = $1 AND host_user_id = $2 AND status <> 'ended'
RETURNING *;

-- name: ListLiveStreamPathsForHost :many
SELECT path FROM live_streams WHERE host_user_id = $1;

-- name: EndLiveStreamsForHost :many
UPDATE live_streams
SET status = 'ended', ended_at = NOW()
WHERE host_user_id = $1 AND status <> 'ended'
RETURNING id;

-- Janitor candidates are selected without changing the row. The handler
-- checks MediaMTX liveness first and only ends a row after its publisher
-- has been kicked successfully, so a failed kick stays retryable and a
-- stream that is still broadcasting past 24h is not killed.
-- name: ListAbandonedLiveStreams :many
SELECT id, path FROM live_streams
WHERE status <> 'ended' AND created_at <= NOW() - INTERVAL '24 hours';

-- name: EndAbandonedLiveStreamPath :execrows
UPDATE live_streams
SET status = 'ended', ended_at = NOW()
WHERE path = $1 AND status <> 'ended';
