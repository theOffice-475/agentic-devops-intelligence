package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var allowedRemediationActions = map[string]bool{
	"restart_service":           true,
	"scale_service":             true,
	"rollback_deployment":       true,
	"create_remediation_ticket": true,
}

type remediationAction struct {
	ActionType string          `json:"action_type"`
	Target     string          `json:"target"`
	Parameters json.RawMessage `json:"parameters,omitempty"`
}

type createRemediationPlanRequest struct {
	Title   string              `json:"title"`
	Summary string              `json:"summary,omitempty"`
	Actions []remediationAction `json:"actions"`
}

type remediationDecisionRequest struct {
	Note string `json:"note,omitempty"`
}

type remediationPlan struct {
	ID           string          `json:"id"`
	IncidentID   string          `json:"incident_id"`
	Title        string          `json:"title"`
	Summary      string          `json:"summary"`
	Status       string          `json:"status"`
	Actions      json.RawMessage `json:"actions"`
	Result       json.RawMessage `json:"result,omitempty"`
	ApprovalNote string          `json:"approval_note,omitempty"`
	ApprovedAt   *time.Time      `json:"approved_at,omitempty"`
	RejectedAt   *time.Time      `json:"rejected_at,omitempty"`
	CompletedAt  *time.Time      `json:"completed_at,omitempty"`
	CancelledAt  *time.Time      `json:"cancelled_at,omitempty"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
}

func registerRemediationRoutes(mux *http.ServeMux, adminToken string, db *pgxpool.Pool) {
	mux.Handle("POST /v1/incidents/{id}/remediation-plans", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createRemediationPlan(w, r, db)
	})))
	mux.Handle("GET /v1/incidents/{id}/remediation-plans", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listRemediationPlans(w, r, db)
	})))
	mux.Handle("GET /v1/remediation-plans/{id}", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getRemediationPlan(w, r, db)
	})))
	mux.Handle("POST /v1/remediation-plans/{id}/approve", requireAuth(db, adminToken, "update", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		approveRemediationPlan(w, r, db)
	})))
	mux.Handle("POST /v1/remediation-plans/{id}/reject", requireAuth(db, adminToken, "update", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rejectRemediationPlan(w, r, db)
	})))
	mux.Handle("POST /v1/remediation-plans/{id}/dry-run", requireAuth(db, adminToken, "update", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dryRunRemediationPlan(w, r, db)
	})))
	mux.Handle("POST /v1/remediation-plans/{id}/cancel", requireAuth(db, adminToken, "update", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancelRemediationPlan(w, r, db)
	})))
}

func validateRemediationActions(actions []remediationAction) error {
	if len(actions) < 1 || len(actions) > 10 {
		return errors.New("actions must contain between 1 and 10 entries")
	}
	for _, action := range actions {
		if !allowedRemediationActions[action.ActionType] {
			return errors.New("action_type is not registered")
		}
		if len(action.Target) < 1 || len(action.Target) > 200 {
			return errors.New("target must contain between 1 and 200 characters")
		}
		if len(action.Parameters) == 0 {
			action.Parameters = json.RawMessage(`{}`)
		}
		if len(action.Parameters) > 32<<10 || !json.Valid(action.Parameters) {
			return errors.New("parameters must be valid JSON no larger than 32 KiB")
		}
	}
	return nil
}

func createRemediationPlan(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request createRemediationPlanRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	if len(request.Title) < 1 || len(request.Title) > 200 {
		writeError(w, http.StatusBadRequest, "validation_error", "title must contain between 1 and 200 characters")
		return
	}
	if len(request.Summary) > 5000 {
		writeError(w, http.StatusBadRequest, "validation_error", "summary must not exceed 5000 characters")
		return
	}
	for index := range request.Actions {
		if len(request.Actions[index].Parameters) == 0 {
			request.Actions[index].Parameters = json.RawMessage(`{}`)
		}
	}
	if err := validateRemediationActions(request.Actions); err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}
	actions, err := json.Marshal(request.Actions)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_error", "Could not encode remediation actions")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create remediation plan")
		return
	}
	defer tx.Rollback(r.Context())
	incidentID := r.PathValue("id")
	var projectID string
	err = tx.QueryRow(r.Context(), `SELECT project_id::text FROM incidents WHERE id = $1::uuid`, incidentID).Scan(&projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident")
		return
	}
	item, err := scanRemediationPlan(tx.QueryRow(r.Context(), `
		INSERT INTO remediation_plans (incident_id, title, summary, actions)
		VALUES ($1::uuid, $2, $3, $4::jsonb)
		RETURNING id::text, incident_id::text, title, summary, status, actions,
		          result, COALESCE(approval_note, ''), approved_at, rejected_at,
		          completed_at, cancelled_at, created_at, updated_at`,
		incidentID, request.Title, request.Summary, string(actions)))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create remediation plan")
		return
	}
	if err := recordRemediationChange(r.Context(), tx, incidentID, projectID, item.ID, "remediation_plan_created", "Remediation plan created"); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record remediation plan")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create remediation plan")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func listRemediationPlans(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	incidentID := r.PathValue("id")
	rows, err := db.Query(r.Context(), `
		SELECT id::text, incident_id::text, title, summary, status, actions,
		       result, COALESCE(approval_note, ''), approved_at, rejected_at,
		       completed_at, cancelled_at, created_at, updated_at
		FROM remediation_plans
		WHERE incident_id = $1::uuid
		ORDER BY created_at DESC LIMIT 50`, incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list remediation plans")
		return
	}
	defer rows.Close()
	items := make([]remediationPlan, 0)
	for rows.Next() {
		item, err := scanRemediationPlan(rows)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read remediation plans")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list remediation plans")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func getRemediationPlan(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	item, err := scanRemediationPlan(db.QueryRow(r.Context(), `
		SELECT id::text, incident_id::text, title, summary, status, actions,
		       result, COALESCE(approval_note, ''), approved_at, rejected_at,
		       completed_at, cancelled_at, created_at, updated_at
		FROM remediation_plans WHERE id = $1::uuid`, r.PathValue("id")))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "remediation_plan_not_found", "Remediation plan was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read remediation plan")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func approveRemediationPlan(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request remediationDecisionRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	if len(request.Note) > 2000 {
		writeError(w, http.StatusBadRequest, "validation_error", "note must not exceed 2000 characters")
		return
	}
	transitionRemediationPlan(w, r, db, map[string]bool{"draft": true}, "approved", "approved_at", request.Note, "remediation_plan_approved", "Remediation plan approved")
}

func rejectRemediationPlan(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request remediationDecisionRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	if len(request.Note) > 2000 {
		writeError(w, http.StatusBadRequest, "validation_error", "note must not exceed 2000 characters")
		return
	}
	transitionRemediationPlan(w, r, db, map[string]bool{"draft": true, "approved": true}, "rejected", "rejected_at", request.Note, "remediation_plan_rejected", "Remediation plan rejected")
}

func cancelRemediationPlan(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request remediationDecisionRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	transitionRemediationPlan(w, r, db, map[string]bool{"draft": true, "approved": true, "dry_run": true}, "cancelled", "cancelled_at", request.Note, "remediation_plan_cancelled", "Remediation plan cancelled")
}

func transitionRemediationPlan(
	w http.ResponseWriter,
	r *http.Request,
	db *pgxpool.Pool,
	fromStatuses map[string]bool,
	toStatus string,
	timestampColumn string,
	note string,
	eventType string,
	message string,
) {
	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not update remediation plan")
		return
	}
	defer tx.Rollback(r.Context())

	planID := r.PathValue("id")
	var incidentID, projectID, currentStatus string
	err = tx.QueryRow(r.Context(), `
		SELECT rp.incident_id::text, i.project_id::text, rp.status
		FROM remediation_plans rp
		JOIN incidents i ON i.id = rp.incident_id
		WHERE rp.id = $1::uuid
		FOR UPDATE OF rp`, planID).Scan(&incidentID, &projectID, &currentStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "remediation_plan_not_found", "Remediation plan was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read remediation plan")
		return
	}
	if !fromStatuses[currentStatus] {
		writeError(w, http.StatusConflict, "invalid_transition", "Remediation plan is not in the required state")
		return
	}

	var update string
	switch timestampColumn {
	case "approved_at":
		update = `UPDATE remediation_plans SET status=$2, approval_note=NULLIF($3,''), approved_at=NOW(), updated_at=NOW() WHERE id=$1::uuid`
	case "rejected_at":
		update = `UPDATE remediation_plans SET status=$2, approval_note=NULLIF($3,''), rejected_at=NOW(), updated_at=NOW() WHERE id=$1::uuid`
	case "cancelled_at":
		update = `UPDATE remediation_plans SET status=$2, approval_note=NULLIF($3,''), cancelled_at=NOW(), updated_at=NOW() WHERE id=$1::uuid`
	default:
		writeError(w, http.StatusInternalServerError, "state_error", "Unsupported remediation transition")
		return
	}
	if _, err := tx.Exec(r.Context(), update, planID, toStatus, note); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not update remediation plan")
		return
	}
	if err := recordRemediationChange(r.Context(), tx, incidentID, projectID, planID, eventType, message); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record remediation transition")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not update remediation plan")
		return
	}
	item, err := scanRemediationPlan(db.QueryRow(r.Context(), `
		SELECT id::text, incident_id::text, title, summary, status, actions,
		       result, COALESCE(approval_note, ''), approved_at, rejected_at,
		       completed_at, cancelled_at, created_at, updated_at
		FROM remediation_plans WHERE id=$1::uuid`, planID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read remediation plan")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func dryRunRemediationPlan(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not dry-run remediation plan")
		return
	}
	defer tx.Rollback(r.Context())

	planID := r.PathValue("id")
	var incidentID, projectID, status string
	var actionsRaw json.RawMessage
	err = tx.QueryRow(r.Context(), `
		SELECT rp.incident_id::text, i.project_id::text, rp.status, rp.actions
		FROM remediation_plans rp
		JOIN incidents i ON i.id = rp.incident_id
		WHERE rp.id = $1::uuid
		FOR UPDATE OF rp`, planID).Scan(&incidentID, &projectID, &status, &actionsRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "remediation_plan_not_found", "Remediation plan was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read remediation plan")
		return
	}
	if status != "approved" {
		writeError(w, http.StatusConflict, "approval_required", "Remediation plan must be approved before dry-run")
		return
	}
	var actions []remediationAction
	if err := json.Unmarshal(actionsRaw, &actions); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not decode remediation actions")
		return
	}
	results := make([]map[string]any, 0, len(actions))
	for _, action := range actions {
		results = append(results, map[string]any{
			"action_type": action.ActionType,
			"target":      action.Target,
			"status":      "valid",
			"side_effect": "none",
			"message":     "Dry-run only; no infrastructure action was executed.",
		})
	}
	result, err := json.Marshal(map[string]any{
		"dry_run":    true,
		"actions":    results,
		"disclaimer": "Controlled remediation is currently a persisted approval and dry-run workflow; no infrastructure mutation was performed.",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "encoding_error", "Could not encode dry-run result")
		return
	}
	if _, err := tx.Exec(r.Context(), `
		UPDATE remediation_plans
		SET status='dry_run', result=$2::jsonb, completed_at=NOW(), updated_at=NOW()
		WHERE id=$1::uuid`, planID, string(result)); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record dry-run")
		return
	}
	if err := recordRemediationChange(r.Context(), tx, incidentID, projectID, planID, "remediation_plan_dry_run", "Remediation plan dry-run completed"); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record dry-run")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record dry-run")
		return
	}
	item, err := scanRemediationPlan(db.QueryRow(r.Context(), `
		SELECT id::text, incident_id::text, title, summary, status, actions,
		       result, COALESCE(approval_note, ''), approved_at, rejected_at,
		       completed_at, cancelled_at, created_at, updated_at
		FROM remediation_plans WHERE id=$1::uuid`, planID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read remediation plan")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func recordRemediationChange(ctx context.Context, tx pgx.Tx, incidentID, projectID, planID, eventType, message string) error {
	data, err := json.Marshal(map[string]string{
		"remediation_plan_id": planID,
		"status":              eventType,
	})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO incident_events (incident_id, actor_type, actor_id, event_type, message, data)
		VALUES ($1::uuid, 'api_token', 'bootstrap_admin', $2, $3, $4::jsonb)`,
		incidentID, eventType, message, string(data)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO event_outbox (event_type, subject, payload)
		VALUES ($1, $2, $3::jsonb)`,
		eventType, "platform.remediation."+eventType, string(data)); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_events (
			organization_id, project_id, actor_type, actor_id,
			action, resource_type, resource_id, outcome, data
		)
		SELECT p.organization_id, p.id, 'api_token', 'bootstrap_admin',
		       $2, 'remediation_plan', $3, 'success', $4::jsonb
		FROM projects p
		WHERE p.id = $1::uuid`,
		projectID, eventType, planID, string(data))
	return err
}

func scanRemediationPlan(row interface{ Scan(dest ...any) error }) (remediationPlan, error) {
	var item remediationPlan
	var approvedAt, rejectedAt, completedAt, cancelledAt pgtype.Timestamptz
	err := row.Scan(
		&item.ID, &item.IncidentID, &item.Title, &item.Summary, &item.Status,
		&item.Actions, &item.Result, &item.ApprovalNote,
		&approvedAt, &rejectedAt, &completedAt, &cancelledAt,
		&item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return remediationPlan{}, err
	}
	if approvedAt.Valid {
		item.ApprovedAt = &approvedAt.Time
	}
	if rejectedAt.Valid {
		item.RejectedAt = &rejectedAt.Time
	}
	if completedAt.Valid {
		item.CompletedAt = &completedAt.Time
	}
	if cancelledAt.Valid {
		item.CancelledAt = &cancelledAt.Time
	}
	return item, nil
}
