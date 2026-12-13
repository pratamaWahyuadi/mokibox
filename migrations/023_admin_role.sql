-- =====================================================
-- 023_admin_role.sql
-- Single permanent admin role + audit log
-- =====================================================

-- Role column. Exactly one admin is enforced by the partial
-- unique index below; there is intentionally no API to mutate
-- this column. The permanent admin is seeded manually with SQL
-- (see HANDOFF.md / VPS-CHECKLIST.md).
ALTER TABLE users
    ADD COLUMN role TEXT NOT NULL DEFAULT 'user'
                    CHECK (role IN ('user', 'admin'));

CREATE UNIQUE INDEX idx_users_single_admin
    ON users (role)
    WHERE role = 'admin';

-- Admin audit log. actor_user_id is nullable for system actions
-- (e.g. janitors); actor_type records which kind of actor ran
-- the action so historical rows survive a hard-deleted actor.
CREATE TABLE admin_audit_log (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_user_id   UUID REFERENCES users(id) ON DELETE SET NULL,
    actor_type      TEXT NOT NULL DEFAULT 'admin'
                    CHECK (actor_type IN ('admin', 'system')),
    action          TEXT NOT NULL,
    target_type     TEXT,
    target_id       UUID,
    metadata        JSONB NOT NULL DEFAULT '{}',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX idx_admin_audit_log_actor
    ON admin_audit_log (actor_user_id, created_at DESC);
CREATE INDEX idx_admin_audit_log_target
    ON admin_audit_log (target_type, target_id, created_at DESC);
CREATE INDEX idx_admin_audit_log_action
    ON admin_audit_log (action, created_at DESC);
