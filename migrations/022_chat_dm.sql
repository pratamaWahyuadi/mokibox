-- =====================================================
-- 022_chat_dm.sql
-- Chat DM berbasis user_id (Matrix application service).
--
-- Forward-only, idempotent. (021 dipakai migrasi
-- video_view_events di PR #130.)
--
--   - chat_dm_rooms: satu baris per pasangan user, supaya
--     POST /api/chat/dm idempotent dan tidak ada room ganda.
--     user_low < user_high menjaga urutan kanonik.
--   - indeks lower(zitadel_id): POST /api/chat/resolve
--     mencocokkan localpart Matrix (sub huruf kecil).
-- =====================================================

CREATE TABLE IF NOT EXISTS chat_dm_rooms (
    user_low   UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    user_high  UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    room_id    TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_low, user_high),
    CONSTRAINT chk_chat_dm_rooms_order CHECK (user_low < user_high)
);

CREATE INDEX IF NOT EXISTS idx_chat_dm_rooms_user_high
    ON chat_dm_rooms (user_high);

CREATE INDEX IF NOT EXISTS idx_users_lower_zitadel_id
    ON users (lower(zitadel_id));

GRANT SELECT, INSERT, UPDATE, DELETE ON chat_dm_rooms TO tiktok_api;
