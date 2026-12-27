-- =====================================================
-- 024_favorites.sql
-- Video tersimpan / bookmark (issue #65).
--
-- Forward-only, idempotent. (021 dipakai PR #130 dan 023
-- dipakai PR #167.)
--
-- Tidak ada counter favorites_count: jumlahnya tidak
-- ditampilkan di klien mana pun.
-- =====================================================

CREATE TABLE IF NOT EXISTS favorites (
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    video_id   UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, video_id)
);

-- Urutan dan cursor GET /api/me/saved.
CREATE INDEX IF NOT EXISTS idx_favorites_user_created
    ON favorites (user_id, created_at DESC, video_id DESC);

-- ON DELETE CASCADE dari videos.
CREATE INDEX IF NOT EXISTS idx_favorites_video
    ON favorites (video_id);

GRANT SELECT, INSERT, UPDATE, DELETE ON favorites TO tiktok_api;
