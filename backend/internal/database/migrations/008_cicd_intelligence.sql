CREATE TABLE pipeline_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    service_id UUID,
    provider TEXT NOT NULL,
    external_id TEXT NOT NULL,
    pipeline_name TEXT NOT NULL,
    commit_sha TEXT NOT NULL DEFAULT '',
    ref TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    duration_ms INTEGER,
    metadata JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT pipeline_runs_status_check
        CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    CONSTRAINT pipeline_runs_duration_check
        CHECK (duration_ms IS NULL OR duration_ms >= 0),
    CONSTRAINT pipeline_runs_service_project_fk
        FOREIGN KEY (project_id, service_id)
        REFERENCES services(project_id, id),
    UNIQUE (project_id, provider, external_id)
);

CREATE INDEX idx_pipeline_runs_project_started
    ON pipeline_runs(project_id, COALESCE(started_at, created_at) DESC);

CREATE INDEX idx_pipeline_runs_service_started
    ON pipeline_runs(service_id, COALESCE(started_at, created_at) DESC)
    WHERE service_id IS NOT NULL;
