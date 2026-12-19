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

const (
	defaultAgentMaxSteps = 6
	maximumAgentMaxSteps = 6
	defaultAgentTimeout  = 20
	minimumAgentTimeout  = 5
	maximumAgentTimeout  = 30
)

var registeredAgentTools = []string{
	"extract_incident_facts",
	"correlate_deployments",
	"find_similar_incidents",
	"retrieve_runbooks",
	"summarize_evidence",
	"compose_report",
}

type createAgentRunRequest struct {
	MaxSteps       int `json:"max_steps,omitempty"`
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

type agentRunRecord struct {
	ID             string          `json:"id"`
	IncidentID     string          `json:"incident_id"`
	Status         string          `json:"status"`
	MaxSteps       int             `json:"max_steps"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	AllowedTools   json.RawMessage `json:"allowed_tools"`
	Result         json.RawMessage `json:"result,omitempty"`
	Error          string          `json:"error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	StartedAt      *time.Time      `json:"started_at,omitempty"`
	CompletedAt    *time.Time      `json:"completed_at,omitempty"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type agentStepRecord struct {
	ID          string          `json:"id"`
	StepNumber  int             `json:"step_number"`
	ToolName    string          `json:"tool_name"`
	Status      string          `json:"status"`
	Input       json.RawMessage `json:"input"`
	Output      json.RawMessage `json:"output"`
	Error       string          `json:"error,omitempty"`
	DurationMS  int             `json:"duration_ms"`
	StartedAt   time.Time       `json:"started_at"`
	CompletedAt time.Time       `json:"completed_at"`
}

type agentRunDetail struct {
	Run   agentRunRecord    `json:"run"`
	Steps []agentStepRecord `json:"steps"`
}

func registerAgentRunRoutes(mux *http.ServeMux, adminToken string, db *pgxpool.Pool) {
	mux.Handle("POST /v1/incidents/{id}/agent-runs", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createAgentRun(w, r, db)
	})))
	mux.Handle("GET /v1/incidents/{id}/agent-runs", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listAgentRuns(w, r, db)
	})))
	mux.Handle("GET /v1/agent-runs/{id}", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getAgentRun(w, r, db)
	})))
}

func createAgentRun(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request createAgentRunRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	if request.MaxSteps == 0 {
		request.MaxSteps = defaultAgentMaxSteps
	}
	if request.TimeoutSeconds == 0 {
		request.TimeoutSeconds = defaultAgentTimeout
	}
	if request.MaxSteps < 1 || request.MaxSteps > maximumAgentMaxSteps {
		writeError(w, http.StatusBadRequest, "validation_error", "max_steps must be between 1 and 6")
		return
	}
	if request.TimeoutSeconds < minimumAgentTimeout || request.TimeoutSeconds > maximumAgentTimeout {
		writeError(w, http.StatusBadRequest, "validation_error", "timeout_seconds must be between 5 and 30")
		return
	}
	allowedTools, err := json.Marshal(registeredAgentTools)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_error", "Could not initialize agent run")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create agent run")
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

	item, err := scanAgentRun(tx.QueryRow(r.Context(), `
		INSERT INTO agent_runs (incident_id, max_steps, timeout_seconds, allowed_tools)
		VALUES ($1::uuid, $2, $3, $4::jsonb)
		RETURNING id::text, incident_id::text, status, max_steps, timeout_seconds,
		          allowed_tools, result, COALESCE(error, ''), created_at, started_at, completed_at, updated_at`,
		incidentID, request.MaxSteps, request.TimeoutSeconds, string(allowedTools),
	))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create agent run")
		return
	}
	if err := insertIncidentEvent(r.Context(), tx, incidentID, "agent_run_requested", "Agent investigation requested", map[string]any{
		"agent_run_id":    item.ID,
		"max_steps":       item.MaxSteps,
		"timeout_seconds": item.TimeoutSeconds,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record agent timeline")
		return
	}
	if err := enqueueIncidentEvent(r.Context(), tx, "agent.run_requested", "platform.agent.run_requested", map[string]string{
		"agent_run_id": item.ID,
		"incident_id":  incidentID,
		"project_id":   projectID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue agent run")
		return
	}
	if err := insertIncidentAudit(r.Context(), tx, projectID, item.ID, "request_agent_run"); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record agent audit event")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create agent run")
		return
	}
	writeJSON(w, http.StatusAccepted, item)
}

func listAgentRuns(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	incidentID := r.PathValue("id")
	rows, err := db.Query(r.Context(), `
		SELECT id::text, incident_id::text, status, max_steps, timeout_seconds,
		       allowed_tools, result, COALESCE(error, ''), created_at, started_at, completed_at, updated_at
		FROM agent_runs
		WHERE incident_id = $1::uuid
		ORDER BY created_at DESC
		LIMIT 50`, incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list agent runs")
		return
	}
	defer rows.Close()
	items := make([]agentRunRecord, 0)
	for rows.Next() {
		item, err := scanAgentRun(rows)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read agent runs")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list agent runs")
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

func getAgentRun(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	runID := r.PathValue("id")
	row := db.QueryRow(r.Context(), `
		SELECT id::text, incident_id::text, status, max_steps, timeout_seconds,
		       allowed_tools, result, COALESCE(error, ''), created_at, started_at, completed_at, updated_at
		FROM agent_runs
		WHERE id = $1::uuid`, runID)
	item, err := scanAgentRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "agent_run_not_found", "Agent run was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read agent run")
		return
	}
	rows, err := db.Query(r.Context(), `
		SELECT id::text, step_number, tool_name, status, input, output,
		       COALESCE(error, ''), duration_ms, started_at, completed_at
		FROM agent_steps
		WHERE run_id = $1::uuid
		ORDER BY step_number`, runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read agent steps")
		return
	}
	defer rows.Close()
	detail := agentRunDetail{Run: item, Steps: make([]agentStepRecord, 0)}
	for rows.Next() {
		var step agentStepRecord
		if err := rows.Scan(
			&step.ID, &step.StepNumber, &step.ToolName, &step.Status,
			&step.Input, &step.Output, &step.Error, &step.DurationMS,
			&step.StartedAt, &step.CompletedAt,
		); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read agent steps")
			return
		}
		detail.Steps = append(detail.Steps, step)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read agent steps")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func scanAgentRun(row interface{ Scan(dest ...any) error }) (agentRunRecord, error) {
	var item agentRunRecord
	var startedAt, completedAt pgtype.Timestamptz
	err := row.Scan(
		&item.ID, &item.IncidentID, &item.Status, &item.MaxSteps, &item.TimeoutSeconds,
		&item.AllowedTools, &item.Result, &item.Error, &item.CreatedAt,
		&startedAt, &completedAt, &item.UpdatedAt,
	)
	if err != nil {
		return agentRunRecord{}, err
	}
	if startedAt.Valid {
		item.StartedAt = &startedAt.Time
	}
	if completedAt.Valid {
		item.CompletedAt = &completedAt.Time
	}
	return item, nil
}
