-- =====================================================
-- queries/videos.sql
-- Video-related queries. See sqlc/queries/users.sql header
-- for context on the per-table split.
-- =====================================================

-- name: InsertVideo :one
-- Creates a new PENDING_UPLOAD row. r2_key MUST be unique.
INSERT INTO videos (user_id, r2_key, title, description)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetPendingVideoByUser :one
-- Used by upload-intent to reuse / replace an existing
-- PENDING_UPLOAD record.
SELECT *
FROM videos
WHERE user_id = $1 AND status = 'PENDING_UPLOAD'
LIMIT 1;

-- name: UpdatePendingVideoR2Key :one
-- When upload-intent is called again, rotate r2_key on
-- the existing PENDING_UPLOAD row. The partial unique
-- index makes the r2_key UNIQUE constraint safe.
UPDATE videos
SET r2_key = $2
WHERE id = $1 AND status = 'PENDING_UPLOAD'
RETURNING *;

-- name: UpdatePendingVideoMetadata :one
-- Refresh title/description on an existing
-- PENDING_UPLOAD row when upload-intent is called
-- again. The WHERE guard matches UpdatePendingVideoR2Key
-- so a concurrent state transition (e.g. the user
-- confirmed in another tab) makes the UPDATE a no-op
-- (returns sql.ErrNoRows) instead of overwriting
-- metadata on a row that has already moved to
-- PROCESSING.
UPDATE videos
SET title = $2,
    description = $3
WHERE id = $1 AND status = 'PENDING_UPLOAD'
RETURNING *;

-- name: GetVideoByID :one
SELECT *
FROM videos
WHERE id = $1
LIMIT 1;

-- name: GetVideoByIDForUpdate :one
-- Caller MUST be inside a transaction.
SELECT *
FROM videos
WHERE id = $1
FOR UPDATE;

-- name: ConfirmVideoProcessing :one
-- Atomic transition PENDING_UPLOAD -> PROCESSING. Returns
-- the updated row only when the ownership + r2_key + status
-- all match. Used by POST /api/videos/confirm.
UPDATE videos
SET status = 'PROCESSING', retry_count = 0
WHERE id = $1
  AND user_id = $2
  AND status = 'PENDING_UPLOAD'
  AND r2_key = $3
RETURNING *;

-- name: GetVideoDetail :one
-- Joins the owner user row and adds liked_by_me for the
-- requesting viewer (NULL viewer = not authenticated).
SELECT
    v.*,
    u.id            AS user_id_2,
    u.zitadel_id    AS user_zitadel_id,
    u.username      AS user_username,
    u.display_name  AS user_display_name,
    u.avatar_url    AS user_avatar_url,
    u.avatar_key    AS user_avatar_key,
    u.is_private    AS user_is_private,
    EXISTS (
        SELECT 1 FROM likes l
        WHERE l.video_id = v.id AND l.user_id = sqlc.narg('viewer_id')
    ) AS liked_by_me,
    COALESCE(
        (SELECT array_agg(h.name ORDER BY h.name)
         FROM video_hashtags vh
         JOIN hashtags h ON h.id = vh.hashtag_id
         WHERE vh.video_id = v.id),
        ARRAY[]::text[]
    )::text[] AS hashtags
FROM videos v
JOIN users u ON u.id = v.user_id
WHERE v.id = $1
LIMIT 1;

-- name: GetVideoStatusByID :one
SELECT id, user_id, status, retry_count, created_at, deleted_at
FROM videos
WHERE id = $1
LIMIT 1;

-- name: ListVideosByUser :many
-- Owner sees all rows except DELETED. Non-owner sees only
-- READY. The caller decides which branch by branching on
-- (is_owner). The SELECT list is explicit so the row carries
-- the hashtags array for the VideoObject mapper.
SELECT
    v.id, v.user_id, v.title, v.description, v.r2_key,
    v.hls_prefix, v.thumbnail_key, v.duration_seconds,
    v.status, v.retry_count, v.likes_count, v.views_count,
    v.comments_count, v.created_at, v.deleted_at,
    COALESCE(
        (SELECT array_agg(h.name ORDER BY h.name)
         FROM video_hashtags vh
         JOIN hashtags h ON h.id = vh.hashtag_id
         WHERE vh.video_id = v.id),
        ARRAY[]::text[]
    )::text[] AS hashtags
FROM videos v
WHERE v.user_id = $1
  AND (sqlc.arg('is_owner')::boolean = TRUE  AND v.status <> 'DELETED'
       OR sqlc.arg('is_owner')::boolean = FALSE AND v.status = 'READY')
  AND (sqlc.narg('cursor_created')::timestamptz IS NULL
       OR (v.created_at, v.id) < (sqlc.narg('cursor_created')::timestamptz, sqlc.narg('cursor_id')::uuid))
ORDER BY v.created_at DESC, v.id DESC
LIMIT sqlc.arg('page_limit');

-- name: ListFeedVideos :many
-- FR-FEED-01: status=READY, owner active, exclude self
-- (only when a viewer is present), include public accounts
-- + accounts the viewer follows.
-- Fitur A (auth-optional feed): viewer_id is NULL-aware.
-- Anonymous feed (viewer_id NULL): public READY videos
-- only (u.is_private = FALSE), liked_by_me FALSE for every
-- row, no self-exclusion (an anonymous caller owns
-- nothing). Logged-in viewer: exclude own videos and add
-- followed private accounts, liked_by_me from EXISTS.
SELECT
    v.id, v.user_id, v.title, v.description, v.r2_key,
    v.hls_prefix, v.thumbnail_key, v.duration_seconds,
    v.status, v.retry_count, v.likes_count, v.views_count,
    v.comments_count, v.created_at, v.deleted_at,
    u.id            AS user_id_2,
    u.username      AS user_username,
    u.display_name  AS user_display_name,
    u.avatar_url    AS user_avatar_url,
    u.avatar_key    AS user_avatar_key,
    u.is_private    AS user_is_private,
    EXISTS (
        SELECT 1 FROM likes l
        WHERE l.video_id = v.id AND l.user_id = sqlc.narg('viewer_id')
    ) AS liked_by_me,
    COALESCE(
        (SELECT array_agg(h.name ORDER BY h.name)
         FROM video_hashtags vh
         JOIN hashtags h ON h.id = vh.hashtag_id
         WHERE vh.video_id = v.id),
        ARRAY[]::text[]
    )::text[] AS hashtags
FROM videos v
JOIN users u ON u.id = v.user_id
WHERE v.status = 'READY'
  AND (sqlc.narg('viewer_id')::uuid IS NULL OR v.user_id <> sqlc.narg('viewer_id')::uuid)
  AND u.is_active = TRUE
  AND (u.is_private = FALSE
       OR EXISTS (
           SELECT 1 FROM follows f
           WHERE f.follower_id = sqlc.narg('viewer_id')::uuid AND f.followee_id = u.id
       ))
  AND (sqlc.narg('cursor_created')::timestamptz IS NULL
       OR (v.created_at, v.id) < (sqlc.narg('cursor_created')::timestamptz, sqlc.narg('cursor_id')::uuid))
ORDER BY v.created_at DESC, v.id DESC
LIMIT sqlc.arg('page_limit');

-- name: MarkVideoDeleted :one
-- Soft delete: status -> DELETED, deleted_at -> NOW().
-- chk_videos_deleted_at forces deleted_at to be set.
UPDATE videos
SET status = 'DELETED', deleted_at = NOW()
WHERE id = $1 AND user_id = $2
RETURNING *;

-- name: MarkVideoFailed :one
UPDATE videos
SET status = 'FAILED'
WHERE id = $1
RETURNING *;

-- name: MarkVideoReady :one
-- Called by the worker after a successful transcode. The
-- WHERE clause guards against overwriting a row that has
-- been deleted while the worker was busy (FR-VIDEO-08).
UPDATE videos
SET status = 'READY',
    hls_prefix = $2,
    thumbnail_key = $3,
    duration_seconds = $4
WHERE id = $1 AND status = 'PROCESSING'
RETURNING *;

-- name: IncrementVideoRetry :one
UPDATE videos
SET retry_count = retry_count + 1
WHERE id = $1 AND status IN ('PROCESSING','PENDING_UPLOAD')
RETURNING *;

-- name: UpdateVideoToProcessing :one
-- Used by the retry path: set status back to PROCESSING
-- and reset retry_count.
UPDATE videos
SET status = 'PROCESSING', retry_count = 0
WHERE id = $1
RETURNING *;

-- name: IncrementViews :exec
-- FR-FEED-05: no per-user deduplication, just +1.
UPDATE videos
SET views_count = views_count + 1
WHERE id = $1;

-- name: IncrementLikesCount :exec
-- Called inside the same tx as INSERT INTO likes.
UPDATE videos
SET likes_count = likes_count + 1
WHERE id = $1;

-- name: DecrementLikesCount :exec
-- Called inside the same tx as DELETE FROM likes. Guarded
-- by >= 1 to keep the chk_videos_counters check happy.
UPDATE videos
SET likes_count = likes_count - 1
WHERE id = $1 AND likes_count > 0;

-- name: IncrementCommentsCount :exec
UPDATE videos
SET comments_count = comments_count + 1
WHERE id = $1;

-- name: DecrementCommentsCount :exec
UPDATE videos
SET comments_count = comments_count - 1
WHERE id = $1 AND comments_count > 0;

-- name: DecrementCommentsCountBy :exec
-- Phase 7.B: DeleteComment removes a whole subtree
-- (comment + replies via ON DELETE CASCADE), so the
-- counter must drop by the subtree size in one atomic
-- statement. Guarded by GREATEST so concurrent drift
-- never drives the counter negative (chk_videos_counters).
UPDATE videos
SET comments_count = GREATEST(comments_count - $2, 0)
WHERE id = $1;

-- name: DecrementLikesForUser :exec
-- Called by DeleteUserData to keep the denormalized
-- counter accurate after a user is tombstoned.
UPDATE videos
SET likes_count = GREATEST(likes_count - 1, 0)
WHERE id IN (SELECT l.video_id FROM likes l WHERE l.user_id = $1);

-- name: DecrementCommentsForUser :exec
UPDATE videos
SET comments_count = GREATEST(comments_count - 1, 0)
WHERE id IN (
    SELECT c.video_id FROM comments c WHERE c.user_id = $1
);

-- name: ListVideoKeysByUser :many
-- Returns the r2 object keys that must be deleted from R2
-- when the user is tombstoned. hls_prefix is a folder, so
-- the worker uses it to list + delete every object under
-- that prefix.
SELECT id, r2_key, hls_prefix, thumbnail_key
FROM videos
WHERE user_id = $1;

-- name: DeleteVideosByUser :exec
-- Called from DeleteUserData AFTER the r2 keys are
-- enqueued for cleanup. videos.user_id has ON DELETE
-- CASCADE so this is mostly defensive.
DELETE FROM videos WHERE user_id = $1;

-- name: ListVideosEligibleForCleanup :many
-- NFR-13: 24-hour grace period after DELETED.
SELECT id, user_id, r2_key, hls_prefix, thumbnail_key
FROM videos
WHERE status = 'DELETED'
  AND deleted_at < NOW() - INTERVAL '24 hours'
ORDER BY deleted_at ASC
LIMIT $1;

-- name: DeleteVideoRow :exec
DELETE FROM videos WHERE id = $1;

-- name: ListForYouFeedVideos :many
-- Request-time For-You ranking (FYP). Everything is
-- computed in one SELECT over the existing tables plus the
-- lightweight video_view_events signal table: no Redis, no
-- worker, no precomputed affinity.
--
-- score =
--   (0.45*interest + 0.30*popularity + 0.20*freshness + 0.05*jitter)
--   * seen_penalty
--
-- interest      = 0.8 * (1 - exp(-min(topic_score,50)/10))
--                 + 0.2 * author_affinity
-- topic_score   = sum of the viewer's per-tag engagement,
--                 each source video normalised by its own
--                 hashtag count so a 10-tag video cannot
--                 dominate a 1-tag video.
-- author_affinity = 1 - exp(-sum(source signal for the
--                 candidate's author)/5), saturating at 1.
-- popularity    = clamp01(ln(1 + likes + 2*comments) / ln(51));
--                 deliberately ignores views_count so the
--                 view-tracking endpoint cannot inflate it.
-- freshness     = clamp01(exp(-age_days/7)) using as_of so
--                 every page of one pagination session ranks
--                 against the same clock.
-- jitter        = deterministic 0..1 from
--                 hashtextextended(seed_key || ':' || id, seed).
-- seen_penalty  = 0.30 when the viewer completed the
--                 candidate, 0.85 when the viewer only
--                 watched it partially, else 1.
--
-- Visibility mirrors ListFeedVideos: READY, active owner,
-- public or followed (viewer's own videos excluded). An
-- anonymous caller (viewer_id NULL) gets popularity +
-- freshness + jitter only and seen_penalty = 1.
WITH seen_events AS (
    SELECT e.video_id,
           bool_or(e.completed) AS completed
    FROM video_view_events e
    WHERE e.user_id = sqlc.narg('viewer_id')::uuid
      AND e.created_at <= sqlc.arg('as_of')::timestamptz
      AND e.created_at >= sqlc.arg('as_of')::timestamptz - interval '30 days'
    GROUP BY e.video_id
),
engaged AS (
    SELECT s.video_id,
           MAX(s.like_w)::int AS like_w,
           MAX(s.view_w)::int AS view_w
    FROM (
        SELECT l.video_id, 1 AS like_w, 0 AS view_w
        FROM likes l
        WHERE l.user_id = sqlc.narg('viewer_id')::uuid
          AND l.created_at <= sqlc.arg('as_of')::timestamptz
        UNION ALL
        SELECT se.video_id, 0, 1
        FROM seen_events se
    ) s
    GROUP BY s.video_id
),
source_signal AS (
    SELECT en.video_id,
           (2 * en.like_w + en.view_w)::float8 AS signal,
           GREATEST(
               (SELECT COUNT(*) FROM video_hashtags vh1 WHERE vh1.video_id = en.video_id),
               1
           )::float8 AS tag_count
    FROM engaged en
),
tag_affinity AS (
    SELECT vh2.hashtag_id,
           SUM(ss.signal / ss.tag_count)::float8 AS weight
    FROM source_signal ss
    JOIN video_hashtags vh2 ON vh2.video_id = ss.video_id
    GROUP BY vh2.hashtag_id
),
video_topic AS (
    SELECT vh3.video_id,
           SUM(ta.weight)::float8 AS topic_score
    FROM video_hashtags vh3
    JOIN tag_affinity ta ON ta.hashtag_id = vh3.hashtag_id
    GROUP BY vh3.video_id
),
author_affinity AS (
    SELECT sv.user_id,
           -- LEAST: Postgres raises "value out of range: underflow" for
           -- exp() of a very large negative sum (#141); 1-exp(-20) is
           -- already 1, so the cap does not change ranking.
           (1 - exp(-LEAST(SUM(ss.signal), 100) / 5.0))::float8 AS affinity
    FROM source_signal ss
    JOIN videos sv ON sv.id = ss.video_id
    GROUP BY sv.user_id
),
candidates AS (
    SELECT
        v.id, v.user_id, v.title, v.description, v.r2_key,
        v.hls_prefix, v.thumbnail_key, v.duration_seconds,
        v.status, v.retry_count, v.likes_count, v.views_count,
        v.comments_count, v.created_at, v.deleted_at,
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
             FROM video_hashtags vh
             JOIN hashtags h ON h.id = vh.hashtag_id
             WHERE vh.video_id = v.id),
            ARRAY[]::text[]
        )::text[] AS hashtags,
        COALESCE(vt.topic_score, 0)::float8 AS topic_score,
        COALESCE(aa.affinity, 0)::float8 AS author_affinity,
        -- Per-candidate EXISTS (index idx_video_view_events_user_video)
        -- instead of LEFT JOIN seen_events. With pgx prepared
        -- statements, Postgres switches to a generic plan after
        -- five executions; probing a materialized 30-day CTE per
        -- candidate made that generic plan ~16x slower (4.6s at
        -- 60k videos). The indexed EXISTS stays flat.
        CASE
            WHEN EXISTS (
                SELECT 1 FROM video_view_events se
                WHERE se.user_id = sqlc.narg('viewer_id')::uuid
                  AND se.video_id = v.id
                  AND se.completed
                  AND se.created_at <= sqlc.arg('as_of')::timestamptz
                  AND se.created_at >= sqlc.arg('as_of')::timestamptz - interval '30 days'
            ) THEN 0.30
            WHEN EXISTS (
                SELECT 1 FROM video_view_events se
                WHERE se.user_id = sqlc.narg('viewer_id')::uuid
                  AND se.video_id = v.id
                  AND se.created_at <= sqlc.arg('as_of')::timestamptz
                  AND se.created_at >= sqlc.arg('as_of')::timestamptz - interval '30 days'
            ) THEN 0.85
            ELSE 1.0
        END::float8 AS seen_penalty
    FROM videos v
    JOIN users u ON u.id = v.user_id
    LEFT JOIN author_affinity aa ON aa.user_id = v.user_id
    LEFT JOIN video_topic vt ON vt.video_id = v.id
    WHERE v.status = 'READY'
      AND (sqlc.narg('viewer_id')::uuid IS NULL OR v.user_id <> sqlc.narg('viewer_id')::uuid)
      AND u.is_active = TRUE
      AND v.created_at <= sqlc.arg('as_of')::timestamptz
      AND v.created_at >= sqlc.arg('as_of')::timestamptz - interval '90 days'
      AND (u.is_private = FALSE
           OR EXISTS (
               SELECT 1 FROM follows f
               WHERE f.follower_id = sqlc.narg('viewer_id')::uuid AND f.followee_id = u.id
           ))
)
SELECT
    c.id, c.user_id, c.title, c.description, c.r2_key,
    c.hls_prefix, c.thumbnail_key, c.duration_seconds,
    c.status, c.retry_count, c.likes_count, c.views_count,
    c.comments_count, c.created_at, c.deleted_at,
    c.user_id_2, c.user_username, c.user_display_name,
    c.user_avatar_url, c.user_avatar_key, c.user_is_private,
    c.liked_by_me, c.hashtags,
    (
        (
            0.45 * (
                0.8 * (1 - exp(-LEAST(c.topic_score, 50) / 10.0))
                + 0.2 * c.author_affinity
            )
            + 0.30 * LEAST(1.0, GREATEST(0.0,
                ln(1.0 + c.likes_count::float8 + 2.0 * c.comments_count::float8) / ln(51.0)
            ))
            + 0.20 * LEAST(1.0, GREATEST(0.0,
                exp(-EXTRACT(EPOCH FROM (sqlc.arg('as_of')::timestamptz - c.created_at)) / 86400.0 / 7.0)
            ))
            + 0.05 * (
                (hashtextextended(
                    sqlc.arg('seed_key')::text || ':' || c.id::text,
                    sqlc.arg('seed')::bigint
                ) & 9223372036854775807)::float8 / 9223372036854775807.0
            )
        )
        * c.seen_penalty
    )::float8 AS score
FROM candidates c
ORDER BY score DESC, c.id DESC
LIMIT sqlc.arg('page_limit') OFFSET sqlc.arg('page_offset');

-- name: InsertVideoViewEvent :exec
-- FYP signal capture. Called by POST /api/videos/:id/view
-- AFTER IncrementViews succeeds. watch_time_ms is clamped
-- by the handler; the table CHECK is the backstop.
-- Dedupe (#142): skip when the last 30 minutes already hold an
-- event for this pair that says as much (any event for a partial
-- view, a completed one for a completed view). Rows stay
-- append-only, so the cursor's as_of semantics are unchanged.
INSERT INTO video_view_events (user_id, video_id, watch_time_ms, completed)
SELECT sqlc.arg('user_id')::uuid, sqlc.arg('video_id')::uuid,
       sqlc.arg('watch_time_ms')::int, sqlc.arg('completed')::boolean
WHERE NOT EXISTS (
    SELECT 1 FROM video_view_events e
    WHERE e.user_id = sqlc.arg('user_id')::uuid
      AND e.video_id = sqlc.arg('video_id')::uuid
      AND e.created_at > NOW() - INTERVAL '30 minutes'
      AND (e.completed OR NOT sqlc.arg('completed')::boolean)
);

-- name: DeleteVideoViewEventsByUser :exec
-- Called by DeleteUserData. User row is tombstoned (not hard-deleted),
-- so ON DELETE CASCADE on users.id does not fire for account deletion.
DELETE FROM video_view_events WHERE user_id = $1;
