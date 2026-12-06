-- =====================================================
-- 020_video_downloads.sql
-- Video download support (issue #121).
--
-- Forward-only. Adds:
--   - users.default_allow_download: the per-account
--     default applied to NEW videos at upload-intent.
--   - videos.allow_download: per-video owner switch.
--   - videos.download_key: R2 key of the dedicated
--     H.264/AAC MP4 produced by the worker.
--
-- The API never serves `source.mp4` or the raw r2_key:
-- only the transcoded `downloads/<video_id>/video.mp4`
-- artifact is exposed through a short-lived presigned GET.
--
-- Defaults match the issue #121 product decision:
-- downloads are opt-out (TRUE) for both existing and new
-- videos. Owners can flip an individual video off through
-- PATCH /api/videos/:id/download-permission, or change the
-- account default for future uploads through PATCH
-- /api/users/me.
--
-- Idempotent by construction (IF NOT EXISTS) so the file
-- can be applied twice against a dev database without
-- error.
-- =====================================================

ALTER TABLE users
    ADD COLUMN IF NOT EXISTS default_allow_download BOOLEAN NOT NULL DEFAULT TRUE;

ALTER TABLE videos
    ADD COLUMN IF NOT EXISTS allow_download BOOLEAN NOT NULL DEFAULT TRUE;

ALTER TABLE videos
    ADD COLUMN IF NOT EXISTS download_key TEXT;

-- download_key is written once when the artifact is ready.
-- Keeping the column nullable is intentional: READY rows
-- that predate this migration (or whose remux failed) stay
-- downloadable=false until the backfill or a retry fills it.
COMMENT ON COLUMN videos.download_key IS
    'R2 key of the dedicated MP4 download artifact; NULL until generated.';
