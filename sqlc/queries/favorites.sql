-- =====================================================
-- queries/favorites.sql
-- Saved videos (issue #65). See sqlc/queries/users.sql
-- header for context on the per-table split.
-- =====================================================

-- name: InsertFavorite :exec
-- Idempotent: saving twice keeps the original created_at.
INSERT INTO favorites (user_id, video_id)
VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: DeleteFavorite :exec
DELETE FROM favorites
WHERE user_id = $1 AND video_id = $2;

-- name: DeleteFavoritesByUser :exec
DELETE FROM favorites WHERE user_id = $1;

-- name: ListFavoriteVideos :many
-- SELECT list matches ListFeedVideos plus saved_at (the
-- cursor key). Only videos the viewer can still watch are
-- listed: a tombstoned video, a deactivated owner, or a
-- private owner the viewer no longer follows disappears.
SELECT
    v.id, v.user_id, v.title, v.description, v.r2_key,
    v.hls_prefix, v.thumbnail_key, v.duration_seconds,
    v.status, v.retry_count, v.likes_count, v.views_count,
    v.comments_count, v.created_at, v.deleted_at,
    v.allow_download, v.download_key,
    u.id            AS user_id_2,
    u.username      AS user_username,
    u.display_name  AS user_display_name,
    u.avatar_url    AS user_avatar_url,
    u.avatar_key    AS user_avatar_key,
    u.is_private    AS user_is_private,
    EXISTS (
        SELECT 1 FROM likes l
        WHERE l.video_id = v.id AND l.user_id = fav.user_id
    ) AS liked_by_me,
    COALESCE(
        (SELECT array_agg(h.name ORDER BY h.name)
         FROM video_hashtags vh
         JOIN hashtags h ON h.id = vh.hashtag_id
         WHERE vh.video_id = v.id),
        ARRAY[]::text[]
    )::text[] AS hashtags,
    fav.created_at  AS saved_at
FROM favorites fav
JOIN videos v ON v.id = fav.video_id
JOIN users u ON u.id = v.user_id
WHERE fav.user_id = sqlc.arg('viewer_id')::uuid
  AND v.status = 'READY'
  AND u.is_active = TRUE
  AND (u.is_private = FALSE
       OR v.user_id = fav.user_id
       OR EXISTS (
           SELECT 1 FROM follows f
           WHERE f.follower_id = fav.user_id AND f.followee_id = u.id
       ))
  AND (sqlc.narg('cursor_saved')::timestamptz IS NULL
       OR (fav.created_at, fav.video_id) < (sqlc.narg('cursor_saved')::timestamptz, sqlc.narg('cursor_id')::uuid))
ORDER BY fav.created_at DESC, fav.video_id DESC
LIMIT sqlc.arg('page_limit');
