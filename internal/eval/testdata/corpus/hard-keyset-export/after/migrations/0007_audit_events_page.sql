-- audit_events (id BIGSERIAL PRIMARY KEY, tenant_id TEXT NOT NULL, actor,
-- action, target, created_at TIMESTAMPTZ NOT NULL) was created in 0003.
CREATE INDEX IF NOT EXISTS audit_events_tenant_created
    ON audit_events (tenant_id, created_at);
