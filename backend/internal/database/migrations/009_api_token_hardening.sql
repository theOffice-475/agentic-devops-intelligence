ALTER TABLE api_tokens
    ADD COLUMN IF NOT EXISTS last_used_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS token_prefix TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_api_tokens_org_active
    ON api_tokens(organization_id, created_at DESC)
    WHERE revoked_at IS NULL;
