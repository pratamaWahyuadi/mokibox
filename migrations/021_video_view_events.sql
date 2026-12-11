-- =====================================================
-- 021_video_view_events.sql
-- For-You feed signal capture (FYP).
--
-- One row per authenticated POST /api/videos/:id/view that
-- carries optional watch telemetry. The existing videos.
-- views_count stays the public counter; this table only
-- records who watched what so the request-time ranking query
-- can personalise the feed without Redis, a worker, or a
-- precomputed affinity table.
--
-- Size control: the API skips repeat events for the same
-- (user, video) within 30 minutes (#142), except the first
-- "completed" one. The ranking query still collapses multiple
-- rows per (user, video) itself.
-- A retention job can trim old rows later without changing
-- the read contract.
--
-- Idempotent by construction so the file can be applied
-- twice against a dev database without error.
-- =====================================================

CREATE TABLE IF NOT EXISTS video_view_events (
    id            BIGSERIAL PRIMARY KEY,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    video_id      UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    watch_time_ms INTEGER NOT NULL DEFAULT 0,
    completed     BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_video_view_events_watch_time
        CHECK (watch_time_ms >= 0)
);

-- Seen penalty: does this viewer already have an event for
-- this candidate?
CREATE INDEX IF NOT EXISTS idx_video_view_events_user_video
    ON video_view_events (user_id, video_id);

-- Engagement source: newest interactions from one viewer.
CREATE INDEX IF NOT EXISTS idx_video_view_events_user_created
    ON video_view_events (user_id, created_at DESC);

-- FK cascade from videos(id) and account deletion.
CREATE INDEX IF NOT EXISTS idx_video_view_events_video
    ON video_view_events (video_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON video_view_events TO tiktok_api;
GRANT USAGE, SELECT ON SEQUENCE video_view_events_id_seq TO tiktok_api;
REVOKE ALL ON video_view_events FROM tiktok_worker;
