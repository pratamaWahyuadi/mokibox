-- =====================================================
-- 025_ban_appeals.sql
-- Appeal submissions against a ban period
-- =====================================================

CREATE TABLE ban_appeals (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    ban_id        UUID NOT NULL,
    user_id       UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    message       TEXT NOT NULL,
    status        TEXT NOT NULL DEFAULT 'open'
                  CHECK (status IN ('open', 'accepted', 'rejected', 'closed', 'superseded')),
    review_reason TEXT NOT NULL DEFAULT '',
    reviewed_by   UUID REFERENCES users(id) ON DELETE SET NULL,
    reviewed_at   TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_ban_appeals_review CHECK (
        (status = 'open' AND reviewed_at IS NULL AND reviewed_by IS NULL AND review_reason = '')
        OR
        (status IN ('accepted', 'rejected') AND reviewed_at IS NOT NULL AND review_reason <> '')
        OR
        (status IN ('closed', 'superseded'))
    )
);

-- One appeal per ban period. Every new ban mints a fresh ban_id, so
-- the user gets exactly one appeal opportunity per ban.
CREATE UNIQUE INDEX idx_ban_appeals_ban
    ON ban_appeals (ban_id);

CREATE INDEX idx_ban_appeals_user
    ON ban_appeals (user_id, created_at DESC);

CREATE INDEX idx_ban_appeals_status
    ON ban_appeals (status, created_at DESC);
