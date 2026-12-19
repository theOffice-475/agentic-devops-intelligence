CREATE TABLE remediation_plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    incident_id UUID NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    title TEXT NOT NULL,
    summary TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'draft',
    actions JSONB NOT NULL DEFAULT '[]'::JSONB,
    result JSONB,
    approval_note TEXT,
    approved_at TIMESTAMPTZ,
    rejected_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    cancelled_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT remediation_plans_status_check
        CHECK (status IN ('draft', 'approved', 'rejected', 'dry_run', 'completed', 'cancelled')),
    CONSTRAINT remediation_plans_title_check
        CHECK (CHAR_LENGTH(title) BETWEEN 1 AND 200)
);

CREATE INDEX idx_remediation_plans_incident_created
    ON remediation_plans(incident_id, created_at DESC);

CREATE INDEX idx_remediation_plans_status
    ON remediation_plans(status, created_at DESC);
