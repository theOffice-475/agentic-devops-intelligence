CREATE TABLE integration_webhook_tokens (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    integration_id UUID NOT NULL REFERENCES integrations(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_at TIMESTAMPTZ
);

CREATE INDEX idx_webhook_tokens_active_hash
    ON integration_webhook_tokens(token_hash)
    WHERE revoked_at IS NULL;

CREATE UNIQUE INDEX idx_alerts_project_source_fingerprint
    ON alerts(project_id, source, fingerprint)
    WHERE fingerprint IS NOT NULL;

CREATE TABLE event_outbox (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    event_type TEXT NOT NULL,
    subject TEXT NOT NULL,
    payload JSONB NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    available_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    published_at TIMESTAMPTZ
);

CREATE INDEX idx_event_outbox_pending
    ON event_outbox(available_at, created_at)
    WHERE published_at IS NULL;
