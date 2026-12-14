-- =====================================================
-- 024_account_bans.sql
-- Account ban fields + predicate function + indexes
-- =====================================================

-- Add ban columns to users
ALTER TABLE users
    ADD COLUMN banned_at    TIMESTAMPTZ,
    ADD COLUMN banned_until TIMESTAMPTZ,
    ADD COLUMN ban_reason   TEXT NOT NULL DEFAULT '',
    ADD COLUMN ban_id       UUID;

-- Check constraint: either clean state (all NULL) or valid ban state
ALTER TABLE users
    ADD CONSTRAINT chk_users_ban CHECK (
        (banned_at IS NULL AND banned_until IS NULL AND ban_reason = '' AND ban_id IS NULL)
        OR
        (banned_at IS NOT NULL
         AND ban_reason <> ''
         AND (banned_until IS NULL OR banned_until > banned_at)
         AND ban_id IS NOT NULL)
    );

-- Partial index over banned rows. The predicate cannot call NOW()
-- because index predicates must be IMMUTABLE, so expired bans stay
-- in the index too; they are filtered by user_is_banned() at query
-- time and the index still keeps the ban scan tiny.
CREATE INDEX idx_users_ban
    ON users (id)
    WHERE banned_at IS NOT NULL;

-- SQL function: true when user is currently banned
-- Used in query predicates to filter banned users from public reads
CREATE OR REPLACE FUNCTION user_is_banned(banned_at TIMESTAMPTZ, banned_until TIMESTAMPTZ)
RETURNS BOOLEAN
LANGUAGE sql STABLE
AS $$
    SELECT $1 IS NOT NULL AND ($2 IS NULL OR $2 > NOW());
$$;