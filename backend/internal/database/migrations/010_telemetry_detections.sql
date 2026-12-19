CREATE TABLE telemetry_detections (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    service_id UUID NOT NULL,
    incident_id UUID NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    rule_name TEXT NOT NULL,
    observed_value DOUBLE PRECISION NOT NULL,
    threshold DOUBLE PRECISION NOT NULL,
    window_minutes SMALLINT NOT NULL,
    occurrence_count INTEGER NOT NULL DEFAULT 1,
    first_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    details JSONB NOT NULL DEFAULT '{}'::JSONB,
    CONSTRAINT telemetry_detections_occurrence_check CHECK (occurrence_count > 0),
    CONSTRAINT telemetry_detections_window_check CHECK (window_minutes BETWEEN 1 AND 60),
    CONSTRAINT telemetry_detections_service_project_fk
        FOREIGN KEY (project_id, service_id)
        REFERENCES services(project_id, id) ON DELETE CASCADE,
    UNIQUE (project_id, fingerprint)
);

CREATE INDEX idx_telemetry_detections_incident
    ON telemetry_detections(incident_id, last_seen_at DESC);
