-- =====================================================
-- queries/hashtags.sql
-- Hashtag read/write queries (issue #110).
--
-- Visibility rule mirrors the feed: READY videos, an active
-- owner, and private accounts only for the owner or a
-- follower. Unlike the feed, the hashtag page DOES include
-- the viewer's own videos (a user may browse their own tag).
-- Anonymous callers get public videos only.
--
-- There is no denormalised counter: videos_count is a
-- COUNT(*) over the visible set so a stale counter can never
-- expose a private/tombstoned video.
-- =====================================================

-- name: UpsertHashtag :one
-- Insert-or-return in one statement. The previous form
-- (ON CONFLICT DO NOTHING + UNION ALL SELECT) returned ZERO rows
-- under READ COMMITTED when another transaction inserted the
-- same name and committed after this statement took its
-- snapshot: the conflict skipped the insert, but the SELECT
-- could not see the new row. DO UPDATE always yields a row (it
-- waits for the concurrent inserter, then returns the committed
-- tuple). The no-op SET leaves a dead tuple per call on a hot
-- tag; autovacuum handles that and the table is small. The name
-- is already canonical (lowercase, NFC) when it reaches here.
INSERT INTO hashtags (name)
VALUES ($1)
ON CONFLICT (name) DO UPDATE SET name = EXCLUDED.name
RETURNING id, name, created_at;

-- name: InsertVideoHashtag :exec
INSERT INTO video_hashtags (video_id, hashtag_id)
VALUES ($1, $2)
ON CONFLICT DO NOTHING;

-- name: ListVideoHashtagLinks :many
-- Current links of one video with the tag name, so the backfill
-- tool can diff against the parsed caption and write only the
-- rows that differ.
SELECT h.id AS hashtag_id, h.name
FROM video_hashtags vh
JOIN hashtags h ON h.id = vh.hashtag_id
WHERE vh.video_id = $1
ORDER BY h.name;

-- name: DeleteVideoHashtagLinks :execrows
-- Removes the given links of one video (backfill diff: links
-- whose tag is no longer in the caption).
DELETE FROM video_hashtags
WHERE video_id = $1
  AND hashtag_id = ANY(sqlc.arg('hashtag_ids')::uuid[]);

-- name: GetHashtagByName :one
SELECT *
FROM hashtags
WHERE name = $1
LIMIT 1;

-- name: CountVisibleVideosByHashtag :one
SELECT COUNT(*)::bigint AS videos_count
FROM video_hashtags vh
JOIN videos v ON v.id = vh.video_id
JOIN users u ON u.id = v.user_id
WHERE vh.hashtag_id = $1
  AND v.status = 'READY'
  AND u.is_active = TRUE
  AND NOT user_is_banned(u.banned_at, u.banned_until)
  AND (u.is_private = FALSE
       OR v.user_id = sqlc.narg('viewer_id')::uuid
       OR EXISTS (
           SELECT 1 FROM follows f
           WHERE f.follower_id = sqlc.narg('viewer_id')::uuid
             AND f.followee_id = u.id
       ));

-- name: ListVideosByHashtag :many
-- SELECT list intentionally matches ListFeedVideos (plus
-- hashtags) so the same VideoObject mapper fields are
-- available.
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
        WHERE l.video_id = v.id AND l.user_id = sqlc.narg('viewer_id')::uuid
    ) AS liked_by_me,
    COALESCE(
        (SELECT array_agg(h.name ORDER BY h.name)
         FROM video_hashtags vh2
         JOIN hashtags h ON h.id = vh2.hashtag_id
         WHERE vh2.video_id = v.id),
        ARRAY[]::text[]
    )::text[] AS hashtags
FROM video_hashtags vh
JOIN videos v ON v.id = vh.video_id
JOIN users u ON u.id = v.user_id
WHERE vh.hashtag_id = sqlc.arg('hashtag_id')::uuid
  AND v.status = 'READY'
  AND u.is_active = TRUE
  AND NOT user_is_banned(u.banned_at, u.banned_until)
  AND (u.is_private = FALSE
       OR v.user_id = sqlc.narg('viewer_id')::uuid
       OR EXISTS (
           SELECT 1 FROM follows f
           WHERE f.follower_id = sqlc.narg('viewer_id')::uuid
             AND f.followee_id = u.id
       ))
  AND (sqlc.narg('cursor_created')::timestamptz IS NULL
       OR (v.created_at, v.id) < (sqlc.narg('cursor_created')::timestamptz, sqlc.narg('cursor_id')::uuid))
ORDER BY v.created_at DESC, v.id DESC
LIMIT sqlc.arg('page_limit');

-- name: SearchHashtags :many
-- Prefix autocomplete. prefix must already be lowercased and
-- have LIKE metacharacters escaped by the caller.
SELECT h.name, COUNT(*)::bigint AS videos_count
FROM hashtags h
JOIN video_hashtags vh ON vh.hashtag_id = h.id
JOIN videos v ON v.id = vh.video_id
JOIN users u ON u.id = v.user_id
WHERE h.name LIKE sqlc.arg('prefix')::text || '%'
  AND v.status = 'READY'
  AND u.is_active = TRUE
  AND NOT user_is_banned(u.banned_at, u.banned_until)
  AND (u.is_private = FALSE
       OR v.user_id = sqlc.narg('viewer_id')::uuid
       OR EXISTS (
           SELECT 1 FROM follows f
           WHERE f.follower_id = sqlc.narg('viewer_id')::uuid
             AND f.followee_id = u.id
       ))
GROUP BY h.id, h.name
ORDER BY videos_count DESC, h.name ASC
LIMIT sqlc.arg('page_limit');

-- name: ListTrendingHashtags :many
-- 24-hour window over video creation time. Grouping by id
-- keeps names stable while ORDER BY uses the count.
SELECT h.name, COUNT(*)::bigint AS videos_count
FROM video_hashtags vh
JOIN hashtags h ON h.id = vh.hashtag_id
JOIN videos v ON v.id = vh.video_id
JOIN users u ON u.id = v.user_id
WHERE v.created_at >= NOW() - INTERVAL '24 hours'
  AND v.status = 'READY'
  AND u.is_active = TRUE
  AND NOT user_is_banned(u.banned_at, u.banned_until)
  AND (u.is_private = FALSE
       OR v.user_id = sqlc.narg('viewer_id')::uuid
       OR EXISTS (
           SELECT 1 FROM follows f
           WHERE f.follower_id = sqlc.narg('viewer_id')::uuid
             AND f.followee_id = u.id
       ))
GROUP BY h.id, h.name
ORDER BY videos_count DESC, h.name ASC
LIMIT sqlc.arg('page_limit');
