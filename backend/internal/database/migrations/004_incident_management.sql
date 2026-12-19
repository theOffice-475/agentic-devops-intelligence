ALTER TABLE incidents
    ADD COLUMN assigned_to UUID REFERENCES users(id) ON DELETE SET NULL,
    ADD COLUMN version BIGINT NOT NULL DEFAULT 1,
    ADD CONSTRAINT incidents_status_check
        CHECK (status IN ('open', 'acknowledged', 'resolved')),
    ADD CONSTRAINT incidents_severity_check
        CHECK (severity IN ('critical', 'high', 'medium', 'low', 'info')),
    ADD CONSTRAINT incidents_version_check
        CHECK (version > 0);

CREATE INDEX idx_incidents_project_status_detected
    ON incidents(project_id, status, detected_at DESC);

CREATE INDEX idx_incidents_assigned_to
    ON incidents(assigned_to)
    WHERE assigned_to IS NOT NULL;

CREATE INDEX idx_incident_events_timeline
    ON incident_events(incident_id, created_at DESC, id DESC);
