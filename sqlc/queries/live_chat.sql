-- Live chat. PostgreSQL is the source of truth; Centrifugo only fans out
-- publications and keeps a short recovery history.

-- Insert atomically only while the stream is active and the author is not
-- banned. ON CONFLICT makes a retried client_msg_id idempotent: the caller
-- gets sql.ErrNoRows and then re-reads the existing row.
-- name: InsertLiveChatMessage :one
INSERT INTO live_chat_messages (
    stream_id, user_id, author_name, author_username, author_role, body, client_msg_id
)
SELECT sqlc.arg(stream_id), sqlc.arg(user_id)::uuid, sqlc.arg(author_name),
       sqlc.arg(author_username), sqlc.arg(author_role), sqlc.arg(body), sqlc.arg(client_msg_id)
FROM live_streams s
WHERE s.id = sqlc.arg(stream_id)
  AND s.status <> 'ended'
  AND NOT EXISTS (
      SELECT 1 FROM users u
      WHERE u.id = sqlc.arg(user_id)::uuid
        AND user_is_banned(u.banned_at, u.banned_until)
  )
  AND NOT EXISTS (
      SELECT 1 FROM live_chat_bans b
      WHERE b.stream_id = sqlc.arg(stream_id)
        AND b.user_id = sqlc.arg(user_id)
        AND (b.expires_at IS NULL OR b.expires_at > NOW())
  )
ON CONFLICT (stream_id, client_msg_id) DO NOTHING
RETURNING *;

-- name: GetLiveChatMessageByClientID :one
SELECT * FROM live_chat_messages
WHERE stream_id = $1 AND client_msg_id = $2;

-- name: GetLiveChatMessage :one
SELECT * FROM live_chat_messages
WHERE id = $1 AND stream_id = $2;

-- Marking is idempotent so a retry after a lost response does not fail.
-- name: MarkLiveChatMessagePublished :one
UPDATE live_chat_messages
SET published_at = COALESCE(published_at, NOW())
WHERE id = $1 AND stream_id = $2
RETURNING *;

-- Cursor pagination: before_id = 0 means "newest". The handler reverses the
-- DESC result into chronological order and expires tombstones as {id,deleted}.
-- Messages written by an account that is now banned are returned as
-- tombstones too, without deleting the row or shifting pagination.
-- name: ListLiveChatMessages :many
SELECT m.id, m.stream_id, m.user_id, m.author_name, m.author_username,
       m.author_role, m.body, m.client_msg_id, m.created_at, m.published_at,
       m.deleted_at, m.deleted_by,
       COALESCE(user_is_banned(u.banned_at, u.banned_until), FALSE)::boolean AS author_banned
FROM live_chat_messages m
LEFT JOIN users u ON u.id = m.user_id
WHERE m.stream_id = sqlc.arg(stream_id)
  AND (sqlc.arg(before_id)::bigint = 0 OR m.id < sqlc.arg(before_id))
ORDER BY m.id DESC
LIMIT sqlc.arg(row_limit);

-- name: SoftDeleteLiveChatMessage :one
UPDATE live_chat_messages
SET deleted_at = COALESCE(deleted_at, NOW()),
    deleted_by = COALESCE(deleted_by, $3)
WHERE id = $1 AND stream_id = $2
RETURNING *;

-- name: GetActiveLiveChatBan :one
SELECT * FROM live_chat_bans
WHERE stream_id = $1
  AND user_id = $2
  AND (expires_at IS NULL OR expires_at > NOW());

-- name: UpsertLiveChatBan :one
INSERT INTO live_chat_bans (stream_id, user_id, created_by, reason, expires_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (stream_id, user_id) DO UPDATE
SET created_by = EXCLUDED.created_by,
    reason = EXCLUDED.reason,
    expires_at = EXCLUDED.expires_at,
    created_at = NOW()
RETURNING *;

-- name: ListActiveLiveChatBans :many
SELECT b.stream_id, b.user_id, b.created_by, b.reason, b.created_at, b.expires_at,
       u.username, u.display_name
FROM live_chat_bans b
JOIN users u ON u.id = b.user_id
WHERE b.stream_id = $1
  AND (b.expires_at IS NULL OR b.expires_at > NOW())
ORDER BY b.created_at DESC;

-- name: DeleteLiveChatBan :exec
DELETE FROM live_chat_bans WHERE stream_id = $1 AND user_id = $2;

-- Retention: delete in bounded batches so a large backlog does not hold a
-- long lock on live_chat_messages. The cutoff is computed in Go from
-- LIVE_CHAT_RETENTION and the ended_at index above.
-- name: DeleteOldLiveChatMessages :execrows
WITH doomed AS (
    SELECT m.id
    FROM live_chat_messages m
    JOIN live_streams s ON s.id = m.stream_id
    WHERE s.status = 'ended' AND s.ended_at < sqlc.arg(cutoff)::timestamptz
    ORDER BY m.id
    LIMIT sqlc.arg(row_limit)
)
DELETE FROM live_chat_messages
WHERE id IN (SELECT id FROM doomed);

-- name: DeleteOldLiveChatBans :execrows
WITH doomed AS (
    SELECT b.stream_id, b.user_id
    FROM live_chat_bans b
    JOIN live_streams s ON s.id = b.stream_id
    WHERE s.status = 'ended' AND s.ended_at < sqlc.arg(cutoff)::timestamptz
    ORDER BY b.created_at
    LIMIT sqlc.arg(row_limit)
)
DELETE FROM live_chat_bans b
USING doomed d
WHERE b.stream_id = d.stream_id AND b.user_id = d.user_id;

-- Account deletion cascade. TombstoneUser keeps the users row; the explicit
-- statements below are required because ON DELETE SET NULL never fires.
-- name: DeleteLiveChatMessagesByUser :exec
DELETE FROM live_chat_messages WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteLiveChatMessagesByHost :exec
DELETE FROM live_chat_messages m
USING live_streams s
WHERE m.stream_id = s.id AND s.host_user_id = $1;

-- name: DeleteLiveChatBansByUser :exec
DELETE FROM live_chat_bans WHERE user_id = $1;

-- name: DeleteLiveChatBansByHost :exec
DELETE FROM live_chat_bans b
USING live_streams s
WHERE b.stream_id = s.id AND s.host_user_id = $1;

-- name: ClearLiveChatMessageDeletedBy :exec
UPDATE live_chat_messages SET deleted_by = NULL WHERE deleted_by = sqlc.arg(user_id)::uuid;

-- name: ClearLiveChatBanCreatedBy :exec
UPDATE live_chat_bans SET created_by = NULL WHERE created_by = sqlc.arg(user_id)::uuid;
