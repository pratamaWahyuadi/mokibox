-- Live streaming chat (Centrifugo + PostgreSQL). Forward-only.
--
-- PostgreSQL is the source of truth for chat history. Centrifugo keeps a
-- bounded 100-message / 1-hour history only to recover publications after a
-- short reconnect. Messages are soft-deleted so the history endpoint can
-- return a tombstone even when the realtime delete event was missed.
--
-- The author identity is stored as a snapshot: account deletion must delete
-- the rows explicitly because tombstoned users stay in the users table.

CREATE TABLE live_chat_messages (
    id              BIGSERIAL PRIMARY KEY,
    stream_id       UUID NOT NULL REFERENCES live_streams(id) ON DELETE CASCADE,
    user_id         UUID REFERENCES users(id) ON DELETE SET NULL,
    author_name     TEXT NOT NULL,
    author_username TEXT NOT NULL,
    author_role     TEXT NOT NULL DEFAULT 'viewer'
                    CHECK (author_role IN ('viewer', 'host', 'moderator')),
    body            TEXT NOT NULL CHECK (char_length(body) BETWEEN 1 AND 500),
    client_msg_id   UUID NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at    TIMESTAMPTZ,
    deleted_at      TIMESTAMPTZ,
    deleted_by      UUID REFERENCES users(id) ON DELETE SET NULL,
    UNIQUE (stream_id, client_msg_id)
);

CREATE INDEX idx_live_chat_messages_stream_id
    ON live_chat_messages (stream_id, id DESC);

CREATE INDEX idx_live_chat_messages_user
    ON live_chat_messages (user_id)
    WHERE user_id IS NOT NULL;

CREATE TABLE live_chat_bans (
    stream_id  UUID NOT NULL REFERENCES live_streams(id) ON DELETE CASCADE,
    user_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_by UUID REFERENCES users(id) ON DELETE SET NULL,
    reason     TEXT NOT NULL DEFAULT '' CHECK (char_length(reason) <= 200),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at TIMESTAMPTZ,
    PRIMARY KEY (stream_id, user_id),
    CHECK (expires_at IS NULL OR expires_at > created_at)
);

CREATE INDEX idx_live_chat_bans_stream_created
    ON live_chat_bans (stream_id, created_at DESC);

CREATE INDEX idx_live_chat_bans_user
    ON live_chat_bans (user_id);

-- Retention sweep: find ended streams older than the cutoff without a seq
-- scan on the whole live_streams table.
CREATE INDEX idx_live_streams_ended_at
    ON live_streams (ended_at)
    WHERE status = 'ended';

GRANT SELECT, INSERT, UPDATE, DELETE ON live_chat_messages TO tiktok_api;
GRANT USAGE, SELECT ON SEQUENCE live_chat_messages_id_seq TO tiktok_api;
GRANT SELECT, INSERT, UPDATE, DELETE ON live_chat_bans TO tiktok_api;
