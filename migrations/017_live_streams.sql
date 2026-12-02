-- Live streaming (MediaMTX) v1. Forward-only.
--
-- One row per broadcast. `path` is the MediaMTX path name and is
-- the only value bound into the short-lived publish token, so a
-- token for stream A cannot be replayed against stream B.
-- Liveness is derived from the MediaMTX control API, not from a
-- DB column, so an unclean publisher disconnect cannot leave a
-- stale "live" flag behind.

CREATE TABLE live_streams (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    host_user_id  UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    path          TEXT NOT NULL UNIQUE CHECK (path ~ '^[a-z0-9_]{8,64}$'),
    title         TEXT NOT NULL DEFAULT '' CHECK (char_length(title) <= 140),
    status        TEXT NOT NULL DEFAULT 'created' CHECK (status IN ('created', 'ended')),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    ended_at      TIMESTAMPTZ,
    CONSTRAINT chk_live_stream_ended
        CHECK ((status = 'created' AND ended_at IS NULL) OR
               (status = 'ended' AND ended_at IS NOT NULL))
);

CREATE INDEX idx_live_streams_host_created
    ON live_streams (host_user_id, created_at DESC);

CREATE INDEX idx_live_streams_active_created
    ON live_streams (created_at DESC)
    WHERE status <> 'ended';

-- Explicit grants (belt-and-braces on top of the default privileges
-- configured in 001_init.sql). The worker must not read live rows.
GRANT SELECT, INSERT, UPDATE, DELETE ON live_streams TO tiktok_api;
