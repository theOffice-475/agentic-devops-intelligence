CREATE TABLE services (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    slug TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    repository_url TEXT NOT NULL DEFAULT '',
    owner TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (project_id, slug),
    UNIQUE (project_id, id)
);

CREATE TABLE deployments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL,
    service_id UUID NOT NULL,
    version TEXT NOT NULL,
    environment TEXT NOT NULL,
    commit_sha TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL,
    deployed_at TIMESTAMPTZ NOT NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT deployments_service_project_fk
        FOREIGN KEY (project_id, service_id)
        REFERENCES services(project_id, id) ON DELETE CASCADE,
    CONSTRAINT deployments_status_check
        CHECK (status IN ('in_progress', 'succeeded', 'failed', 'rolled_back'))
);

CREATE INDEX idx_deployments_project_time
    ON deployments(project_id, deployed_at DESC);

CREATE INDEX idx_deployments_service_time
    ON deployments(service_id, deployed_at DESC);

ALTER TABLE incidents
    ADD COLUMN service_id UUID,
    ADD CONSTRAINT incidents_service_project_fk
        FOREIGN KEY (project_id, service_id)
        REFERENCES services(project_id, id);

ALTER TABLE incidents
    ADD COLUMN search_vector TSVECTOR
    GENERATED ALWAYS AS (
        setweight(to_tsvector('english', COALESCE(title, '')), 'A') ||
        setweight(to_tsvector('english', COALESCE(summary, '')), 'B')
    ) STORED;

CREATE INDEX idx_incidents_search_vector ON incidents USING GIN(search_vector);

CREATE TABLE knowledge_documents (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    service_id UUID,
    source_type TEXT NOT NULL,
    title TEXT NOT NULL,
    content TEXT NOT NULL,
    source_uri TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::JSONB,
    search_vector TSVECTOR
    GENERATED ALWAYS AS (
        setweight(to_tsvector('english', COALESCE(title, '')), 'A') ||
        setweight(to_tsvector('english', COALESCE(content, '')), 'B')
    ) STORED,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT knowledge_documents_source_type_check
        CHECK (source_type IN ('runbook', 'postmortem', 'document')),
    CONSTRAINT knowledge_documents_service_project_fk
        FOREIGN KEY (project_id, service_id)
        REFERENCES services(project_id, id)
);

CREATE INDEX idx_knowledge_documents_search
    ON knowledge_documents USING GIN(search_vector);

CREATE INDEX idx_knowledge_documents_project_type
    ON knowledge_documents(project_id, source_type, created_at DESC);

CREATE TABLE incident_evidence (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    incident_id UUID NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    evidence_type TEXT NOT NULL,
    title TEXT NOT NULL,
    content TEXT NOT NULL DEFAULT '',
    source_uri TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::JSONB,
    actor_type TEXT NOT NULL DEFAULT 'api_token',
    actor_id TEXT NOT NULL DEFAULT 'bootstrap_admin',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT incident_evidence_type_check
        CHECK (evidence_type IN ('log', 'metric', 'trace', 'deployment', 'note', 'link'))
);

CREATE INDEX idx_incident_evidence_timeline
    ON incident_evidence(incident_id, created_at DESC);
