-- Ban appeals. A user gets exactly one appeal per ban period (unique
-- ban_id); admins review open appeals, and open appeals are superseded
-- when a new ban period starts or closed when the ban ends.

-- name: CreateBanAppeal :one
INSERT INTO ban_appeals (ban_id, user_id, message)
VALUES (sqlc.arg('ban_id')::uuid, sqlc.arg('user_id')::uuid, sqlc.arg('message')::text)
RETURNING *;

-- name: GetBanAppealByID :one
SELECT * FROM ban_appeals
WHERE id = sqlc.arg('id')::uuid;

-- name: GetBanAppealByIDWithUser :one
SELECT a.*, u.username, u.display_name
FROM ban_appeals a
JOIN users u ON u.id = a.user_id
WHERE a.id = sqlc.arg('id')::uuid;

-- name: GetLatestBanAppealForUser :one
SELECT * FROM ban_appeals
WHERE user_id = sqlc.arg('user_id')::uuid
  AND ban_id = sqlc.arg('ban_id')::uuid
ORDER BY created_at DESC
LIMIT 1;

-- name: ListBanAppeals :many
SELECT a.*, u.username, u.display_name
FROM ban_appeals a
JOIN users u ON u.id = a.user_id
WHERE (sqlc.narg('status')::text IS NULL OR a.status = sqlc.narg('status')::text)
  AND (sqlc.narg('cursor_created')::timestamptz IS NULL
       OR (a.created_at, a.id) <
          (sqlc.narg('cursor_created')::timestamptz, sqlc.narg('cursor_id')::uuid))
ORDER BY a.created_at DESC, a.id DESC
LIMIT sqlc.arg('page_limit');

-- name: ReviewBanAppeal :one
UPDATE ban_appeals
SET status = sqlc.arg('status')::text,
    review_reason = sqlc.arg('review_reason')::text,
    reviewed_by = sqlc.arg('reviewed_by')::uuid,
    reviewed_at = NOW(),
    updated_at = NOW()
WHERE id = sqlc.arg('id')::uuid
  AND status = 'open'
RETURNING *;

-- name: SupersedeOpenBanAppealsForUser :exec
UPDATE ban_appeals
SET status = 'superseded', updated_at = NOW()
WHERE user_id = sqlc.arg('user_id')::uuid
  AND status = 'open';

-- name: CloseOpenBanAppealsForBan :exec
UPDATE ban_appeals
SET status = 'closed', updated_at = NOW()
WHERE ban_id = sqlc.arg('ban_id')::uuid
  AND status = 'open';

-- name: CloseStaleBanAppeals :execrows
UPDATE ban_appeals a
SET status = 'closed', updated_at = NOW()
WHERE a.status = 'open'
  AND NOT EXISTS (
      SELECT 1 FROM users u
      WHERE u.ban_id = a.ban_id
        AND u.deleted_at IS NULL
        AND user_is_banned(u.banned_at, u.banned_until)
  );

-- name: DeleteBanAppealsByUser :exec
DELETE FROM ban_appeals
WHERE user_id = sqlc.arg('user_id')::uuid;
