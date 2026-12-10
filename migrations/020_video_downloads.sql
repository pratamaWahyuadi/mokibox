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
-- Product decision (review 2026-12): downloads are opt-IN
-- for the pre-existing catalogue and opt-OUT for new videos.
-- The column is added with DEFAULT FALSE so every existing
-- row becomes allow_download = FALSE in one pass, then the
-- column default is switched to TRUE so uploads created
-- after this migration are downloadable by default. This is
-- idempotent: on a second run the ADD COLUMN is a no-op and
-- the ALTER COLUMN merely re-asserts the default, so an
-- owner's explicit toggle is never overwritten.
--
-- Owners can flip an individual video through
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
    ADD COLUMN IF NOT EXISTS allow_download BOOLEAN NOT NULL DEFAULT FALSE;

-- Existing rows were created by the statement above with
-- FALSE; new rows must default to TRUE.
ALTER TABLE videos
    ALTER COLUMN allow_download SET DEFAULT TRUE;

ALTER TABLE videos
    ADD COLUMN IF NOT EXISTS download_key TEXT;

-- download_key is written once when the artifact is ready.
-- Keeping the column nullable is intentional: READY rows
-- that predate this migration (or whose remux failed) stay
-- downloadable=false until the backfill or a retry fills it.
COMMENT ON COLUMN videos.download_key IS
    'R2 key of the dedicated MP4 download artifact; NULL until generated.';
