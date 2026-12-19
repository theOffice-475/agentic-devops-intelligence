package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pipelineRunRequest struct {
	ServiceID  string          `json:"service_id,omitempty"`
	Provider   string          `json:"provider"`
	ExternalID string          `json:"external_id"`
	Name       string          `json:"name"`
	CommitSHA  string          `json:"commit_sha,omitempty"`
	Ref        string          `json:"ref,omitempty"`
	Status     string          `json:"status"`
	StartedAt  *time.Time      `json:"started_at,omitempty"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	Metadata   json.RawMessage `json:"metadata,omitempty"`
}

type pipelineRunRecord struct {
	ID         string          `json:"id"`
	ProjectID  string          `json:"project_id"`
	ServiceID  string          `json:"service_id,omitempty"`
	Provider   string          `json:"provider"`
	ExternalID string          `json:"external_id"`
	Name       string          `json:"name"`
	CommitSHA  string          `json:"commit_sha,omitempty"`
	Ref        string          `json:"ref,omitempty"`
	Status     string          `json:"status"`
	StartedAt  *time.Time      `json:"started_at,omitempty"`
	FinishedAt *time.Time      `json:"finished_at,omitempty"`
	DurationMS *int            `json:"duration_ms,omitempty"`
	Metadata   json.RawMessage `json:"metadata"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

type cicdSummary struct {
	ProjectID         string     `json:"project_id"`
	WindowHours       int        `json:"window_hours"`
	TotalRuns         int        `json:"total_runs"`
	SucceededRuns     int        `json:"succeeded_runs"`
	FailedRuns        int        `json:"failed_runs"`
	SuccessRate       float64    `json:"success_rate"`
	AverageDurationMS *int64     `json:"average_duration_ms,omitempty"`
	LastFailureAt     *time.Time `json:"last_failure_at,omitempty"`
}

func registerCICDRoutes(mux *http.ServeMux, adminToken string, db *pgxpool.Pool) {
	mux.Handle("POST /v1/projects/{id}/pipeline-runs", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upsertPipelineRun(w, r, db)
	})))
	mux.Handle("GET /v1/projects/{id}/pipeline-runs", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listPipelineRuns(w, r, db)
	})))
	mux.Handle("GET /v1/projects/{id}/cicd-summary", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getCICDSummary(w, r, db)
	})))
}

func validPipelineStatus(status string) bool {
	switch status {
	case "queued", "running", "succeeded", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func upsertPipelineRun(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request pipelineRunRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	if len(request.Provider) < 1 || len(request.Provider) > 100 {
		writeError(w, http.StatusBadRequest, "validation_error", "provider must contain between 1 and 100 characters")
		return
	}
	if len(request.ExternalID) < 1 || len(request.ExternalID) > 200 {
		writeError(w, http.StatusBadRequest, "validation_error", "external_id must contain between 1 and 200 characters")
		return
	}
	if len(request.Name) < 1 || len(request.Name) > 200 {
		writeError(w, http.StatusBadRequest, "validation_error", "name must contain between 1 and 200 characters")
		return
	}
	if !validPipelineStatus(request.Status) {
		writeError(w, http.StatusBadRequest, "validation_error", "status must be queued, running, succeeded, failed, or cancelled")
		return
	}
	if len(request.CommitSHA) > 128 || len(request.Ref) > 300 {
		writeError(w, http.StatusBadRequest, "validation_error", "commit_sha or ref is too long")
		return
	}
	if len(request.Metadata) == 0 {
		request.Metadata = json.RawMessage(`{}`)
	}
	if len(request.Metadata) > 64<<10 || !json.Valid(request.Metadata) {
		writeError(w, http.StatusBadRequest, "validation_error", "metadata must be valid JSON no larger than 64 KiB")
		return
	}
	if request.StartedAt != nil && request.FinishedAt != nil && request.FinishedAt.Before(*request.StartedAt) {
		writeError(w, http.StatusBadRequest, "validation_error", "finished_at cannot be before started_at")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record pipeline run")
		return
	}
	defer tx.Rollback(r.Context())
	projectID := r.PathValue("id")
	if request.ServiceID != "" {
		var exists bool
		err := tx.QueryRow(r.Context(), `
			SELECT EXISTS (
				SELECT 1 FROM services
				WHERE project_id=$1::uuid AND id=$2::uuid
			)`, projectID, request.ServiceID).Scan(&exists)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not verify service")
			return
		}
		if !exists {
			writeError(w, http.StatusBadRequest, "service_invalid", "Service does not belong to project")
			return
		}
	}

	var durationMS *int
	if request.StartedAt != nil && request.FinishedAt != nil {
		value := int(request.FinishedAt.Sub(*request.StartedAt).Milliseconds())
		durationMS = &value
	}
	item, err := scanPipelineRun(tx.QueryRow(r.Context(), `
		INSERT INTO pipeline_runs (
			project_id, service_id, provider, external_id, pipeline_name,
			commit_sha, ref, status, started_at, finished_at, duration_ms, metadata
		)
		VALUES (
			$1::uuid, NULLIF($2,'')::uuid, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12::jsonb
		)
		ON CONFLICT (project_id, provider, external_id) DO UPDATE SET
			service_id=EXCLUDED.service_id,
			pipeline_name=EXCLUDED.pipeline_name,
			commit_sha=EXCLUDED.commit_sha,
			ref=EXCLUDED.ref,
			status=EXCLUDED.status,
			started_at=EXCLUDED.started_at,
			finished_at=EXCLUDED.finished_at,
			duration_ms=EXCLUDED.duration_ms,
			metadata=EXCLUDED.metadata,
			updated_at=NOW()
		RETURNING id::text, project_id::text, COALESCE(service_id::text,''), provider,
		          external_id, pipeline_name, commit_sha, ref, status, started_at, finished_at,
		          duration_ms, metadata, created_at, updated_at`,
		projectID, request.ServiceID, request.Provider, request.ExternalID, request.Name,
		request.CommitSHA, request.Ref, request.Status, request.StartedAt, request.FinishedAt,
		durationMS, string(request.Metadata)))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "project_invalid", "Could not record pipeline run; verify project")
			return
		}
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record pipeline run")
		return
	}
	eventData, err := json.Marshal(map[string]string{
		"pipeline_run_id": item.ID,
		"provider":        item.Provider,
		"status":          item.Status,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_error", "Could not encode pipeline event")
		return
	}
	if _, err := tx.Exec(r.Context(), `
		INSERT INTO event_outbox (event_type, subject, payload)
		VALUES ('pipeline.run.updated', 'platform.pipeline.run_updated', $1::jsonb)`,
		string(eventData)); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue pipeline event")
		return
	}
	if err := insertProjectAudit(r.Context(), tx, projectID, "upsert", "pipeline_run", item.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record pipeline audit")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record pipeline run")
		return
	}
	writeJSON(w, http.StatusAccepted, item)
}

func listPipelineRuns(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectID := r.PathValue("id")
	rows, err := db.Query(r.Context(), `
		SELECT id::text, project_id::text, COALESCE(service_id::text,''), provider,
		       external_id, pipeline_name, commit_sha, ref, status, started_at, finished_at,
		       duration_ms, metadata, created_at, updated_at
		FROM pipeline_runs
		WHERE project_id=$1::uuid
		ORDER BY COALESCE(started_at, created_at) DESC
		LIMIT 100`, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list pipeline runs")
		return
	}
	defer rows.Close()
	items := make([]pipelineRunRecord, 0)
	for rows.Next() {
		item, err := scanPipelineRun(rows)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read pipeline runs")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list pipeline runs")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func getCICDSummary(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectID := r.PathValue("id")
	var summary cicdSummary
	var averageDuration pgtype.Float8
	var lastFailure pgtype.Timestamptz
	err := db.QueryRow(r.Context(), `
		SELECT
			COUNT(*)::int,
			COUNT(*) FILTER (WHERE status='succeeded')::int,
			COUNT(*) FILTER (WHERE status='failed')::int,
			AVG(duration_ms) FILTER (WHERE duration_ms IS NOT NULL)::double precision,
			MAX(finished_at) FILTER (WHERE status='failed')
		FROM pipeline_runs
		WHERE project_id=$1::uuid
		  AND COALESCE(started_at, created_at) >= NOW() - INTERVAL '24 hours'`,
		projectID).Scan(&summary.TotalRuns, &summary.SucceededRuns, &summary.FailedRuns, &averageDuration, &lastFailure)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not summarize CI/CD runs")
		return
	}
	if averageDuration.Valid {
		value := int64(averageDuration.Float64)
		summary.AverageDurationMS = &value
	}
	if lastFailure.Valid {
		summary.LastFailureAt = &lastFailure.Time
	}
	summary.ProjectID = projectID
	summary.WindowHours = 24
	if summary.TotalRuns > 0 {
		summary.SuccessRate = float64(summary.SucceededRuns) / float64(summary.TotalRuns)
	}
	writeJSON(w, http.StatusOK, summary)
}

func scanPipelineRun(row interface{ Scan(dest ...any) error }) (pipelineRunRecord, error) {
	var item pipelineRunRecord
	var startedAt, finishedAt pgtype.Timestamptz
	err := row.Scan(
		&item.ID, &item.ProjectID, &item.ServiceID, &item.Provider,
		&item.ExternalID, &item.Name, &item.CommitSHA, &item.Ref, &item.Status,
		&startedAt, &finishedAt, &item.DurationMS, &item.Metadata,
		&item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return pipelineRunRecord{}, err
	}
	if startedAt.Valid {
		item.StartedAt = &startedAt.Time
	}
	if finishedAt.Valid {
		item.FinishedAt = &finishedAt.Time
	}
	return item, nil
}
