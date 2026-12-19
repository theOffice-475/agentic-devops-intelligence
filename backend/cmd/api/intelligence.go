package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	incidentdomain "github.com/project-one/platform/backend/internal/incidents"
)

const maxKnowledgeContentBytes = 512 * 1024

type serviceRequest struct {
	Name          string `json:"name"`
	Slug          string `json:"slug"`
	Description   string `json:"description,omitempty"`
	RepositoryURL string `json:"repository_url,omitempty"`
	Owner         string `json:"owner,omitempty"`
}

type serviceRecord struct {
	ID            string    `json:"id"`
	ProjectID     string    `json:"project_id"`
	Name          string    `json:"name"`
	Slug          string    `json:"slug"`
	Description   string    `json:"description"`
	RepositoryURL string    `json:"repository_url"`
	Owner         string    `json:"owner"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type deploymentRequest struct {
	ServiceID   string          `json:"service_id"`
	Version     string          `json:"version"`
	Environment string          `json:"environment"`
	CommitSHA   string          `json:"commit_sha,omitempty"`
	Status      string          `json:"status"`
	DeployedAt  *time.Time      `json:"deployed_at,omitempty"`
	Metadata    json.RawMessage `json:"metadata,omitempty"`
}

type deploymentRecord struct {
	ID          string          `json:"id"`
	ProjectID   string          `json:"project_id"`
	ServiceID   string          `json:"service_id"`
	ServiceName string          `json:"service_name,omitempty"`
	Version     string          `json:"version"`
	Environment string          `json:"environment"`
	CommitSHA   string          `json:"commit_sha,omitempty"`
	Status      string          `json:"status"`
	DeployedAt  time.Time       `json:"deployed_at"`
	Metadata    json.RawMessage `json:"metadata"`
}

type knowledgeDocumentRequest struct {
	ServiceID  string          `json:"service_id,omitempty"`
	SourceType string          `json:"source_type"`
	Title      string          `json:"title"`
	Content    string          `json:"content"`
	SourceURI  string          `json:"source_uri,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

type knowledgeDocument struct {
	ID         string          `json:"id"`
	ProjectID  string          `json:"project_id"`
	ServiceID  string          `json:"service_id,omitempty"`
	SourceType string          `json:"source_type"`
	Title      string          `json:"title"`
	Content    string          `json:"content"`
	SourceURI  string          `json:"source_uri,omitempty"`
	Metadata   json.RawMessage `json:"metadata"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type evidenceRequest struct {
	EvidenceType string          `json:"evidence_type"`
	Title        string          `json:"title"`
	Content      string          `json:"content,omitempty"`
	SourceURI    string          `json:"source_uri,omitempty"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
}

type incidentEvidence struct {
	ID           string          `json:"id"`
	IncidentID   string          `json:"incident_id"`
	EvidenceType string          `json:"evidence_type"`
	Title        string          `json:"title"`
	Content      string          `json:"content,omitempty"`
	SourceURI    string          `json:"source_uri,omitempty"`
	Metadata     json.RawMessage `json:"metadata"`
	CreatedAt    time.Time       `json:"created_at"`
}

type similarityResult struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Severity   string    `json:"severity"`
	DetectedAt time.Time `json:"detected_at"`
	Score      float64   `json:"relevance_score"`
}

type knowledgeRecommendation struct {
	ID         string  `json:"id"`
	Title      string  `json:"title"`
	SourceType string  `json:"source_type"`
	SourceURI  string  `json:"source_uri,omitempty"`
	Score      float64 `json:"relevance_score"`
}

type evidenceSummary struct {
	ID           string          `json:"id"`
	EvidenceType string          `json:"evidence_type"`
	Title        string          `json:"title"`
	Snippet      string          `json:"snippet,omitempty"`
	SourceURI    string          `json:"source_uri,omitempty"`
	Metadata     json.RawMessage `json:"metadata,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
}

type rootCauseCandidate struct {
	Type           string   `json:"type"`
	SignalStrength string   `json:"signal_strength"`
	Summary        string   `json:"summary"`
	IncidentIDs    []string `json:"incident_ids,omitempty"`
	DeploymentIDs  []string `json:"deployment_ids,omitempty"`
}

type incidentIntelligence struct {
	Incident               incidentdomain.Incident   `json:"incident"`
	Method                 string                    `json:"method"`
	Disclaimer             string                    `json:"disclaimer"`
	RecentDeployments      []deploymentRecord        `json:"recent_deployments"`
	SimilarIncidents       []similarityResult        `json:"similar_incidents"`
	RunbookRecommendations []knowledgeRecommendation `json:"runbook_recommendations"`
	RelatedDocuments       []knowledgeRecommendation `json:"related_documents"`
	Evidence               []evidenceSummary         `json:"evidence"`
	RootCauseCandidates    []rootCauseCandidate      `json:"root_cause_candidates"`
}

func registerIntelligenceRoutes(mux *http.ServeMux, adminToken string, db *pgxpool.Pool) {
	mux.Handle("GET /v1/projects/{id}/services", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listServices(w, r, db)
	})))
	mux.Handle("POST /v1/projects/{id}/services", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createService(w, r, db)
	})))
	mux.Handle("GET /v1/projects/{id}/deployments", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listDeployments(w, r, db)
	})))
	mux.Handle("POST /v1/projects/{id}/deployments", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createDeployment(w, r, db)
	})))
	mux.Handle("GET /v1/projects/{id}/knowledge-documents", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listKnowledgeDocuments(w, r, db)
	})))
	mux.Handle("POST /v1/projects/{id}/knowledge-documents", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createKnowledgeDocument(w, r, db)
	})))
	mux.Handle("GET /v1/incidents/{id}/evidence", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listIncidentEvidence(w, r, db)
	})))
	mux.Handle("POST /v1/incidents/{id}/evidence", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createIncidentEvidence(w, r, db)
	})))
	mux.Handle("GET /v1/incidents/{id}/intelligence", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getIncidentIntelligence(w, r, db)
	})))
}

func listServices(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectID := r.PathValue("id")
	exists, err := projectExistsForRequest(r.Context(), db, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify project")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "project_not_found", "Project was not found")
		return
	}
	rows, err := db.Query(r.Context(), `
		SELECT id::text, project_id::text, name, slug, description, repository_url, owner, created_at, updated_at
		FROM services
		WHERE project_id = $1::uuid
		ORDER BY name, id`, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list services")
		return
	}
	defer rows.Close()

	items := make([]serviceRecord, 0)
	for rows.Next() {
		var item serviceRecord
		if err := rows.Scan(
			&item.ID, &item.ProjectID, &item.Name, &item.Slug, &item.Description,
			&item.RepositoryURL, &item.Owner, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read services")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list services")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createService(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request serviceRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	request.Slug = strings.TrimSpace(strings.ToLower(request.Slug))
	request.Description = strings.TrimSpace(request.Description)
	request.RepositoryURL = strings.TrimSpace(request.RepositoryURL)
	request.Owner = strings.TrimSpace(request.Owner)
	if request.Name == "" || !validIdentifier(request.Slug) {
		writeError(w, http.StatusBadRequest, "validation_error", "Name and a valid slug are required")
		return
	}

	projectID := r.PathValue("id")
	var item serviceRecord
	err := db.QueryRow(r.Context(), `
		INSERT INTO services (project_id, name, slug, description, repository_url, owner)
		VALUES ($1::uuid, $2, $3, $4, $5, $6)
		RETURNING id::text, project_id::text, name, slug, description, repository_url, owner, created_at, updated_at`,
		projectID, request.Name, request.Slug, request.Description, request.RepositoryURL, request.Owner,
	).Scan(
		&item.ID, &item.ProjectID, &item.Name, &item.Slug, &item.Description,
		&item.RepositoryURL, &item.Owner, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusConflict, "service_conflict", "Could not create service; verify the project and unique slug")
		return
	}
	writeAuditEvent(r, db, nil, &projectID, "create", "service", item.ID, "success")
	writeJSON(w, http.StatusCreated, item)
}

func listDeployments(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectID := r.PathValue("id")
	exists, err := projectExistsForRequest(r.Context(), db, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify project")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "project_not_found", "Project was not found")
		return
	}
	limit, err := requestLimit(r, 100, 50)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	serviceID := strings.TrimSpace(r.URL.Query().Get("service_id"))
	if serviceID != "" {
		var serviceExists bool
		if err := db.QueryRow(r.Context(), `
			SELECT EXISTS (SELECT 1 FROM services WHERE id = $1::uuid AND project_id = $2::uuid)`,
			serviceID, projectID,
		).Scan(&serviceExists); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_service_id", "Service ID is invalid or not in this project")
			return
		}
		if !serviceExists {
			writeError(w, http.StatusNotFound, "service_not_found", "Service was not found in this project")
			return
		}
	}
	rows, err := db.Query(r.Context(), `
		SELECT d.id::text, d.project_id::text, d.service_id::text, s.name,
		       d.version, d.environment, d.commit_sha, d.status, d.deployed_at, d.metadata
		FROM deployments d
		JOIN services s ON s.id = d.service_id
		WHERE d.project_id = $1::uuid AND ($2 = '' OR d.service_id = $2::uuid)
		ORDER BY d.deployed_at DESC, d.id DESC
		LIMIT $3`, projectID, serviceID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list deployments")
		return
	}
	defer rows.Close()

	items := make([]deploymentRecord, 0)
	for rows.Next() {
		var item deploymentRecord
		if err := rows.Scan(
			&item.ID, &item.ProjectID, &item.ServiceID, &item.ServiceName,
			&item.Version, &item.Environment, &item.CommitSHA, &item.Status, &item.DeployedAt, &item.Metadata,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read deployments")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list deployments")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createDeployment(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var request deploymentRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON under 1 MiB")
		return
	}
	request.ServiceID = strings.TrimSpace(request.ServiceID)
	request.Version = strings.TrimSpace(request.Version)
	request.Environment = strings.TrimSpace(request.Environment)
	request.CommitSHA = strings.TrimSpace(request.CommitSHA)
	request.Status = strings.ToLower(strings.TrimSpace(request.Status))
	if request.ServiceID == "" || request.Version == "" || request.Environment == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "service_id, version, and environment are required")
		return
	}
	if !validDeploymentStatus(request.Status) {
		writeError(w, http.StatusBadRequest, "validation_error", "Status must be in_progress, succeeded, failed, or rolled_back")
		return
	}
	metadata, err := normalizeJSONObject(request.Metadata)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", "Metadata must be a JSON object")
		return
	}
	deployedAt := time.Now().UTC()
	if request.DeployedAt != nil {
		deployedAt = request.DeployedAt.UTC()
	}
	projectID := r.PathValue("id")

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record deployment")
		return
	}
	defer tx.Rollback(r.Context())

	var item deploymentRecord
	err = tx.QueryRow(r.Context(), `
		INSERT INTO deployments (
			project_id, service_id, version, environment, commit_sha, status, deployed_at, metadata
		)
		VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8::jsonb)
		RETURNING id::text, project_id::text, service_id::text, version,
		          environment, commit_sha, status, deployed_at, metadata`,
		projectID, request.ServiceID, request.Version, request.Environment, request.CommitSHA,
		request.Status, deployedAt, metadata,
	).Scan(
		&item.ID, &item.ProjectID, &item.ServiceID, &item.Version, &item.Environment,
		&item.CommitSHA, &item.Status, &item.DeployedAt, &item.Metadata,
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, "deployment_invalid", "Could not record deployment; verify its project and service")
		return
	}
	item.ServiceName = ""

	if err := enqueueIncidentEvent(r.Context(), tx, "deployment.recorded", "platform.deployment.recorded", map[string]any{
		"deployment_id": item.ID,
		"project_id":    projectID,
		"service_id":    item.ServiceID,
		"version":       item.Version,
		"environment":   item.Environment,
		"status":        item.Status,
		"deployed_at":   item.DeployedAt,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue deployment event")
		return
	}
	if err := insertProjectAudit(r.Context(), tx, projectID, "create", "deployment", item.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record deployment audit event")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue deployment event")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func listKnowledgeDocuments(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectID := r.PathValue("id")
	exists, err := projectExistsForRequest(r.Context(), db, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify project")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "project_not_found", "Project was not found")
		return
	}
	limit, err := requestLimit(r, 100, 20)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if len(query) > 1024 {
		writeError(w, http.StatusBadRequest, "validation_error", "Search query must be at most 1024 characters")
		return
	}
	rows, err := db.Query(r.Context(), `
		SELECT id::text, project_id::text, COALESCE(service_id::text, ''),
		       source_type, title, content, source_uri, metadata, created_at, updated_at
		FROM knowledge_documents
		WHERE project_id = $1::uuid
		  AND ($2 = '' OR search_vector @@ websearch_to_tsquery('english', regexp_replace($2, '[[:space:]]+', ' OR ', 'g')))
		ORDER BY CASE
		           WHEN $2 = '' THEN 0
		           ELSE ts_rank(search_vector, websearch_to_tsquery('english', regexp_replace($2, '[[:space:]]+', ' OR ', 'g')))
		         END DESC,
		         updated_at DESC
		LIMIT $3`, projectID, query, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not search knowledge documents")
		return
	}
	defer rows.Close()

	items := make([]knowledgeDocument, 0)
	for rows.Next() {
		var item knowledgeDocument
		if err := rows.Scan(
			&item.ID, &item.ProjectID, &item.ServiceID, &item.SourceType, &item.Title,
			&item.Content, &item.SourceURI, &item.Metadata, &item.CreatedAt, &item.UpdatedAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read knowledge documents")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not search knowledge documents")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createKnowledgeDocument(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var request knowledgeDocumentRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON under 1 MiB")
		return
	}
	request.ServiceID = strings.TrimSpace(request.ServiceID)
	request.SourceType = strings.ToLower(strings.TrimSpace(request.SourceType))
	request.Title = strings.TrimSpace(request.Title)
	request.Content = strings.TrimSpace(request.Content)
	request.SourceURI = strings.TrimSpace(request.SourceURI)
	if !validKnowledgeSource(request.SourceType) || request.Title == "" || request.Content == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Valid source_type, title, and content are required")
		return
	}
	if len(request.Content) > maxKnowledgeContentBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "content_too_large", "Knowledge content must not exceed 512 KiB")
		return
	}
	metadata, err := normalizeJSONObject(request.Metadata)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", "Metadata must be a JSON object")
		return
	}
	projectID := r.PathValue("id")
	if request.ServiceID != "" {
		var serviceExists bool
		if err := db.QueryRow(r.Context(), `
			SELECT EXISTS (SELECT 1 FROM services WHERE id = $1::uuid AND project_id = $2::uuid)`,
			request.ServiceID, projectID,
		).Scan(&serviceExists); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_service_id", "Service ID is invalid or not in this project")
			return
		}
		if !serviceExists {
			writeError(w, http.StatusNotFound, "service_not_found", "Service was not found in this project")
			return
		}
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not ingest knowledge document")
		return
	}
	defer tx.Rollback(r.Context())

	var item knowledgeDocument
	err = tx.QueryRow(r.Context(), `
		INSERT INTO knowledge_documents (project_id, service_id, source_type, title, content, source_uri, metadata)
		VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, $4, $5, $6, $7::jsonb)
		RETURNING id::text, project_id::text, COALESCE(service_id::text, ''),
		          source_type, title, content, source_uri, metadata, created_at, updated_at`,
		projectID, request.ServiceID, request.SourceType, request.Title, request.Content, request.SourceURI, metadata,
	).Scan(
		&item.ID, &item.ProjectID, &item.ServiceID, &item.SourceType, &item.Title,
		&item.Content, &item.SourceURI, &item.Metadata, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not ingest knowledge document")
		return
	}
	if err := enqueueIncidentEvent(r.Context(), tx, "knowledge.document_ingested", "platform.knowledge.document_ingested", map[string]string{
		"document_id": item.ID,
		"project_id":  projectID,
		"source_type": item.SourceType,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue knowledge event")
		return
	}
	if err := insertProjectAudit(r.Context(), tx, projectID, "create", "knowledge_document", item.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record knowledge document audit event")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue knowledge event")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func createIncidentEvidence(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var request evidenceRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON under 1 MiB")
		return
	}
	request.EvidenceType = strings.ToLower(strings.TrimSpace(request.EvidenceType))
	request.Title = strings.TrimSpace(request.Title)
	request.Content = strings.TrimSpace(request.Content)
	request.SourceURI = strings.TrimSpace(request.SourceURI)
	if !validEvidenceType(request.EvidenceType) || request.Title == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Valid evidence_type and title are required")
		return
	}
	if len(request.Content) > maxKnowledgeContentBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "content_too_large", "Evidence content must not exceed 512 KiB")
		return
	}
	metadata, err := normalizeJSONObject(request.Metadata)
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", "Metadata must be a JSON object")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create evidence")
		return
	}
	defer tx.Rollback(r.Context())
	incidentID := r.PathValue("id")
	var projectID string
	err = tx.QueryRow(r.Context(), `
		SELECT project_id::text FROM incidents WHERE id = $1::uuid FOR UPDATE`, incidentID,
	).Scan(&projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident")
		return
	}

	var item incidentEvidence
	err = tx.QueryRow(r.Context(), `
		INSERT INTO incident_evidence (incident_id, evidence_type, title, content, source_uri, metadata)
		VALUES ($1::uuid, $2, $3, $4, $5, $6::jsonb)
		RETURNING id::text, incident_id::text, evidence_type, title, content, source_uri, metadata, created_at`,
		incidentID, request.EvidenceType, request.Title, request.Content, request.SourceURI, metadata,
	).Scan(
		&item.ID, &item.IncidentID, &item.EvidenceType, &item.Title, &item.Content,
		&item.SourceURI, &item.Metadata, &item.CreatedAt,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not store incident evidence")
		return
	}
	if err := insertIncidentEvent(r.Context(), tx, incidentID, "evidence_added", "Evidence added: "+item.Title, map[string]string{
		"evidence_id":   item.ID,
		"evidence_type": item.EvidenceType,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record evidence timeline")
		return
	}
	if err := enqueueIncidentEvent(r.Context(), tx, "incident.evidence_added", "platform.incident.evidence_added", map[string]string{
		"incident_id":   incidentID,
		"project_id":    projectID,
		"evidence_id":   item.ID,
		"evidence_type": item.EvidenceType,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue evidence event")
		return
	}
	if err := insertIncidentAudit(r.Context(), tx, projectID, incidentID, "add_evidence"); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record evidence audit event")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create incident evidence")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func listIncidentEvidence(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	incidentID := r.PathValue("id")
	rows, err := db.Query(r.Context(), `
		SELECT id::text, incident_id::text, evidence_type, title, content, source_uri, metadata, created_at
		FROM incident_evidence
		WHERE incident_id = $1::uuid
		ORDER BY created_at DESC, id DESC
		LIMIT 100`, incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list incident evidence")
		return
	}
	defer rows.Close()
	items := make([]incidentEvidence, 0)
	for rows.Next() {
		var item incidentEvidence
		if err := rows.Scan(
			&item.ID, &item.IncidentID, &item.EvidenceType, &item.Title, &item.Content,
			&item.SourceURI, &item.Metadata, &item.CreatedAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident evidence")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list incident evidence")
		return
	}
	if len(items) == 0 {
		var exists bool
		if err := db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM incidents WHERE id = $1::uuid)`, incidentID).Scan(&exists); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not verify incident")
			return
		}
		if !exists {
			writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
			return
		}
	}
	writeJSON(w, http.StatusOK, items)
}

func getIncidentIntelligence(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	incidentID := r.PathValue("id")
	incident, err := loadIncident(r.Context(), db, incidentID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident")
		return
	}
	query := truncateRunes(strings.TrimSpace(incident.Title+" "+incident.Summary), 4096)

	result := incidentIntelligence{
		Incident:               incident,
		Method:                 "postgresql_full_text_and_deployment_timeline",
		Disclaimer:             "These are evidence-ranked investigation leads, not proof of root cause. Text matching is lexical, not semantic, and no LLM is used.",
		RecentDeployments:      make([]deploymentRecord, 0),
		SimilarIncidents:       make([]similarityResult, 0),
		RunbookRecommendations: make([]knowledgeRecommendation, 0),
		RelatedDocuments:       make([]knowledgeRecommendation, 0),
		Evidence:               make([]evidenceSummary, 0),
		RootCauseCandidates:    make([]rootCauseCandidate, 0),
	}
	result.RecentDeployments, err = findRecentDeployments(r.Context(), db, incident)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not correlate deployments")
		return
	}
	result.SimilarIncidents, err = findSimilarIncidents(r.Context(), db, incident, query)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not find similar incidents")
		return
	}
	result.RelatedDocuments, err = findRelevantDocuments(r.Context(), db, incident, query, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not search knowledge documents")
		return
	}
	result.RunbookRecommendations, err = findRelevantDocuments(r.Context(), db, incident, query, "runbook")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not recommend runbooks")
		return
	}
	result.Evidence, err = findEvidenceSummaries(r.Context(), db, incident.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident evidence")
		return
	}
	result.RootCauseCandidates = buildRootCauseCandidates(result.RecentDeployments, result.SimilarIncidents)
	writeJSON(w, http.StatusOK, result)
}

func findRecentDeployments(ctx context.Context, db *pgxpool.Pool, incident incidentdomain.Incident) ([]deploymentRecord, error) {
	rows, err := db.Query(ctx, `
		SELECT d.id::text, d.project_id::text, d.service_id::text, s.name,
		       d.version, d.environment, d.commit_sha, d.status, d.deployed_at, d.metadata
		FROM deployments d
		JOIN services s ON s.id = d.service_id
		WHERE d.project_id = $1::uuid
		  AND ($2 = '' OR d.service_id = $2::uuid)
		  AND d.deployed_at >= $3::timestamptz - INTERVAL '24 hours'
		  AND d.deployed_at <= $3::timestamptz
		ORDER BY d.deployed_at DESC
		LIMIT 20`, incident.ProjectID, incident.ServiceID, incident.DetectedAt)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]deploymentRecord, 0)
	for rows.Next() {
		var item deploymentRecord
		if err := rows.Scan(
			&item.ID, &item.ProjectID, &item.ServiceID, &item.ServiceName,
			&item.Version, &item.Environment, &item.CommitSHA, &item.Status, &item.DeployedAt, &item.Metadata,
		); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func findSimilarIncidents(
	ctx context.Context,
	db *pgxpool.Pool,
	incident incidentdomain.Incident,
	query string,
) ([]similarityResult, error) {
	rows, err := db.Query(ctx, `
		WITH search_query AS (
			SELECT websearch_to_tsquery('english', regexp_replace($1, '[[:space:]]+', ' OR ', 'g')) AS query
		)
		SELECT i.id::text, i.title, i.status, i.severity, i.detected_at,
		       ts_rank_cd(i.search_vector, search_query.query)::double precision
		FROM incidents i
		CROSS JOIN search_query
		WHERE i.project_id = $2::uuid
		  AND i.id <> $3::uuid
		  AND i.search_vector @@ search_query.query
		ORDER BY 6 DESC, i.detected_at DESC
		LIMIT 5`, query, incident.ProjectID, incident.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]similarityResult, 0)
	for rows.Next() {
		var item similarityResult
		if err := rows.Scan(&item.ID, &item.Title, &item.Status, &item.Severity, &item.DetectedAt, &item.Score); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func findRelevantDocuments(
	ctx context.Context,
	db *pgxpool.Pool,
	incident incidentdomain.Incident,
	query string,
	sourceType string,
) ([]knowledgeRecommendation, error) {
	rows, err := db.Query(ctx, `
		WITH search_query AS (
			SELECT websearch_to_tsquery('english', regexp_replace($1, '[[:space:]]+', ' OR ', 'g')) AS query
		)
		SELECT d.id::text, d.title, d.source_type, d.source_uri,
		       ts_rank_cd(d.search_vector, search_query.query)::double precision
		FROM knowledge_documents d
		CROSS JOIN search_query
		WHERE d.project_id = $2::uuid
		  AND (d.service_id IS NULL OR $3 = '' OR d.service_id = $3::uuid)
		  AND ($4 = '' OR d.source_type = $4)
		  AND d.search_vector @@ search_query.query
		ORDER BY 5 DESC, d.updated_at DESC
		LIMIT 8`, query, incident.ProjectID, incident.ServiceID, sourceType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]knowledgeRecommendation, 0)
	for rows.Next() {
		var item knowledgeRecommendation
		if err := rows.Scan(&item.ID, &item.Title, &item.SourceType, &item.SourceURI, &item.Score); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func findEvidenceSummaries(ctx context.Context, db *pgxpool.Pool, incidentID string) ([]evidenceSummary, error) {
	rows, err := db.Query(ctx, `
		SELECT id::text, evidence_type, title, content, source_uri, metadata, created_at
		FROM incident_evidence
		WHERE incident_id = $1::uuid
		ORDER BY created_at DESC
		LIMIT 20`, incidentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]evidenceSummary, 0)
	for rows.Next() {
		var item evidenceSummary
		var content string
		if err := rows.Scan(
			&item.ID, &item.EvidenceType, &item.Title, &content,
			&item.SourceURI, &item.Metadata, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.Snippet = truncateRunes(strings.TrimSpace(content), 400)
		items = append(items, item)
	}
	return items, rows.Err()
}

func buildRootCauseCandidates(deployments []deploymentRecord, similar []similarityResult) []rootCauseCandidate {
	candidates := make([]rootCauseCandidate, 0, 2)
	deploymentIDs := make([]string, 0)
	for _, deployment := range deployments {
		if deployment.Status == "succeeded" {
			deploymentIDs = append(deploymentIDs, deployment.ID)
		}
	}
	if len(deploymentIDs) > 0 {
		candidates = append(candidates, rootCauseCandidate{
			Type:           "recent_successful_deployment",
			SignalStrength: "medium",
			Summary: fmt.Sprintf(
				"%d successful deployment(s) occurred in the 24 hours before incident detection. Review their changes and rollout health; timing alone does not establish causality.",
				len(deploymentIDs),
			),
			DeploymentIDs: deploymentIDs,
		})
	}
	if len(similar) > 0 {
		incidentIDs := make([]string, 0, len(similar))
		for _, match := range similar {
			incidentIDs = append(incidentIDs, match.ID)
		}
		candidates = append(candidates, rootCauseCandidate{
			Type:           "similar_historical_incidents",
			SignalStrength: "low",
			Summary: fmt.Sprintf(
				"Found %d textually similar incident(s) in this project. Compare their evidence and timelines before reusing prior conclusions.",
				len(incidentIDs),
			),
			IncidentIDs: incidentIDs,
		})
	}
	return candidates
}

func requestLimit(r *http.Request, maximum, fallback int) (int, error) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return fallback, nil
	}
	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > maximum {
		return 0, fmt.Errorf("limit must be between 1 and %d", maximum)
	}
	return limit, nil
}

func normalizeJSONObject(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return "{}", nil
	}
	if !json.Valid(raw) || raw[0] != '{' {
		return "", errors.New("value must be a JSON object")
	}
	return string(raw), nil
}

func validDeploymentStatus(status string) bool {
	switch status {
	case "in_progress", "succeeded", "failed", "rolled_back":
		return true
	default:
		return false
	}
}

func insertProjectAudit(ctx context.Context, tx pgx.Tx, projectID, action, resourceType, resourceID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events (
			organization_id, project_id, actor_type, actor_id,
			action, resource_type, resource_id, request_id, outcome, data
		)
		SELECT p.organization_id, p.id, 'api_token', 'bootstrap_admin',
		       $2, $3, $4, NULL, 'success', '{}'::jsonb
		FROM projects p
		WHERE p.id = $1::uuid`, projectID, action, resourceType, resourceID)
	return err
}

func validKnowledgeSource(source string) bool {
	return source == "runbook" || source == "postmortem" || source == "document"
}

func validEvidenceType(evidenceType string) bool {
	switch evidenceType {
	case "log", "metric", "trace", "deployment", "note", "link":
		return true
	default:
		return false
	}
}

func truncateRunes(value string, maxRunes int) string {
	if !utf8.ValidString(value) {
		value = strings.ToValidUTF8(value, "")
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes])
}
