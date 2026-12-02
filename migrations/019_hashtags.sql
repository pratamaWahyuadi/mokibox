-- =====================================================
-- 019_hashtags.sql
-- Hashtag backend (P0, issue #110).
--
-- Forward-only. Adds:
--   - hashtags: one row per canonical (lowercase, NFC) tag
--   - video_hashtags: junction between videos and tags
--
-- No denormalised video_count column. The hashtag page
-- counts visible videos with COUNT(*) under the same
-- visibility predicate as the feed, so a private or
-- tombstoned video can never leak through a stale counter.
-- Trending is a 24h window over the junction.
--
-- Idempotent by construction (IF NOT EXISTS) so the file can
-- be applied twice against a dev database without error.
-- =====================================================

CREATE TABLE IF NOT EXISTS hashtags (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name       TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_hashtags_name
        CHECK (char_length(name) BETWEEN 1 AND 100),
    CONSTRAINT chk_hashtags_name_lower
        CHECK (name = lower(name)),
    CONSTRAINT chk_hashtags_name_no_hash
        CHECK (name NOT LIKE '#%')
);

-- Prefix autocomplete (LIKE 'foo%'). The UNIQUE index on
-- name uses the database collation and cannot serve a
-- prefix search under a non-C locale, hence the explicit
-- text_pattern_ops index.
CREATE INDEX IF NOT EXISTS idx_hashtags_name_prefix
    ON hashtags (name text_pattern_ops);

CREATE TABLE IF NOT EXISTS video_hashtags (
    video_id   UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    hashtag_id UUID NOT NULL REFERENCES hashtags(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (video_id, hashtag_id)
);

-- Hashtag page: find every video linked to one tag.
CREATE INDEX IF NOT EXISTS idx_video_hashtags_hashtag
    ON video_hashtags (hashtag_id, video_id);

-- tiktok_api owns the read/write surface. tiktok_worker is
-- deliberately NOT granted anything: the worker never reads
-- or writes hashtag rows.
GRANT SELECT, INSERT, UPDATE, DELETE ON hashtags TO tiktok_api;
GRANT SELECT, INSERT, UPDATE, DELETE ON video_hashtags TO tiktok_api;
REVOKE ALL ON hashtags FROM tiktok_worker;
REVOKE ALL ON video_hashtags FROM tiktok_worker;
