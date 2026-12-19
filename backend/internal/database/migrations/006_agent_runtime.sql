CREATE TABLE agent_runs (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    incident_id UUID NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    status TEXT NOT NULL DEFAULT 'queued',
    max_steps SMALLINT NOT NULL DEFAULT 6,
    timeout_seconds SMALLINT NOT NULL DEFAULT 20,
    attempts SMALLINT NOT NULL DEFAULT 0,
    allowed_tools JSONB NOT NULL DEFAULT '[]'::JSONB,
    result JSONB,
    error TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    started_at TIMESTAMPTZ,
    completed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT agent_runs_status_check
        CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    CONSTRAINT agent_runs_max_steps_check
        CHECK (max_steps BETWEEN 1 AND 6),
    CONSTRAINT agent_runs_timeout_check
        CHECK (timeout_seconds BETWEEN 5 AND 30),
    CONSTRAINT agent_runs_attempts_check
        CHECK (attempts BETWEEN 0 AND 3)
);

CREATE INDEX idx_agent_runs_queue
    ON agent_runs(created_at)
    WHERE status = 'queued';

CREATE INDEX idx_agent_runs_incident_created
    ON agent_runs(incident_id, created_at DESC);

CREATE TABLE agent_steps (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    run_id UUID NOT NULL REFERENCES agent_runs(id) ON DELETE CASCADE,
    step_number SMALLINT NOT NULL,
    tool_name TEXT NOT NULL,
    status TEXT NOT NULL,
    input JSONB NOT NULL DEFAULT '{}'::JSONB,
    output JSONB NOT NULL DEFAULT '{}'::JSONB,
    error TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    started_at TIMESTAMPTZ NOT NULL,
    completed_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT agent_steps_status_check
        CHECK (status IN ('succeeded', 'failed')),
    CONSTRAINT agent_steps_duration_check
        CHECK (duration_ms >= 0),
    UNIQUE (run_id, step_number)
);

CREATE INDEX idx_agent_steps_run_order
    ON agent_steps(run_id, step_number);
