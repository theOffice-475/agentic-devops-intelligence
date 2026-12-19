package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	incidentdomain "github.com/project-one/platform/backend/internal/incidents"
)

type createIncidentRequest struct {
	Title         string `json:"title"`
	Summary       string `json:"summary,omitempty"`
	Severity      string `json:"severity"`
	AssigneeEmail string `json:"assignee_email,omitempty"`
	ServiceID     string `json:"service_id,omitempty"`
}

type updateIncidentRequest struct {
	ExpectedVersion int64   `json:"expected_version"`
	Title           *string `json:"title,omitempty"`
	Summary         *string `json:"summary,omitempty"`
	Severity        *string `json:"severity,omitempty"`
	Status          *string `json:"status,omitempty"`
	AssigneeEmail   *string `json:"assignee_email,omitempty"`
	ServiceID       *string `json:"service_id,omitempty"`
}

type linkAlertRequest struct {
	AlertID string `json:"alert_id"`
}

type linkedAlertResponse struct {
	IncidentID string `json:"incident_id"`
	AlertID    string `json:"alert_id"`
	Duplicate  bool   `json:"duplicate"`
}

type incidentTimelineEntry struct {
	ID        string          `json:"id"`
	ActorType string          `json:"actor_type"`
	ActorID   string          `json:"actor_id,omitempty"`
	EventType string          `json:"event_type"`
	Message   string          `json:"message,omitempty"`
	Data      json.RawMessage `json:"data"`
	CreatedAt time.Time       `json:"created_at"`
}

type projectDashboard struct {
	ProjectID             string                    `json:"project_id"`
	OpenIncidents         int64                     `json:"open_incidents"`
	AcknowledgedIncidents int64                     `json:"acknowledged_incidents"`
	ResolvedInLast24Hours int64                     `json:"resolved_in_last_24_hours"`
	OpenAlerts            int64                     `json:"open_alerts"`
	IncidentsBySeverity   map[string]int64          `json:"incidents_by_severity"`
	RecentIncidents       []incidentdomain.Incident `json:"recent_incidents"`
}

type incidentRowScanner interface {
	Scan(dest ...any) error
}

const incidentSelect = `
	SELECT i.id::text,
	       i.project_id::text,
	       COALESCE(i.service_id::text, ''),
	       i.title,
	       COALESCE(i.summary, ''),
	       i.severity,
	       i.status,
	       COALESCE(u.email, ''),
	       (SELECT COUNT(*) FROM incident_alerts ia WHERE ia.incident_id = i.id),
	       i.detected_at,
	       i.acknowledged_at,
	       i.resolved_at,
	       i.updated_at,
	       i.version
	FROM incidents i
	LEFT JOIN users u ON u.id = i.assigned_to`

func registerIncidentRoutes(mux *http.ServeMux, adminToken string, db *pgxpool.Pool) {
	mux.Handle("GET /v1/projects/{id}/incidents", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listProjectIncidents(w, r, db)
	})))
	mux.Handle("POST /v1/projects/{id}/incidents", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createIncident(w, r, db)
	})))
	mux.Handle("GET /v1/projects/{id}/dashboard", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getProjectDashboard(w, r, db)
	})))
	mux.Handle("GET /v1/incidents/{id}", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getIncident(w, r, db)
	})))
	mux.Handle("PATCH /v1/incidents/{id}", requireAuth(db, adminToken, "update", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		updateIncident(w, r, db)
	})))
	mux.Handle("GET /v1/incidents/{id}/timeline", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getIncidentTimeline(w, r, db)
	})))
	mux.Handle("POST /v1/incidents/{id}/alerts", requireAuth(db, adminToken, "update", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		linkAlertToIncident(w, r, db)
	})))
}

func scanIncident(row incidentRowScanner) (incidentdomain.Incident, error) {
	var item incidentdomain.Incident
	var acknowledgedAt, resolvedAt pgtype.Timestamptz
	err := row.Scan(
		&item.ID,
		&item.ProjectID,
		&item.ServiceID,
		&item.Title,
		&item.Summary,
		&item.Severity,
		&item.Status,
		&item.AssigneeEmail,
		&item.AlertCount,
		&item.DetectedAt,
		&acknowledgedAt,
		&resolvedAt,
		&item.UpdatedAt,
		&item.Version,
	)
	if err != nil {
		return incidentdomain.Incident{}, err
	}
	if acknowledgedAt.Valid {
		item.AcknowledgedAt = &acknowledgedAt.Time
	}
	if resolvedAt.Valid {
		item.ResolvedAt = &resolvedAt.Time
	}
	return item, nil
}

func listProjectIncidents(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectExists, err := projectExistsForRequest(r.Context(), db, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify project")
		return
	}
	if !projectExists {
		writeError(w, http.StatusNotFound, "project_not_found", "Project was not found")
		return
	}

	limit := 50
	if rawLimit := r.URL.Query().Get("limit"); rawLimit != "" {
		parsed, err := strconv.Atoi(rawLimit)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "validation_error", "Limit must be between 1 and 100")
			return
		}
		limit = parsed
	}
	status := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("status")))
	if status != "" && !incidentdomain.ValidStatus(status) {
		writeError(w, http.StatusBadRequest, "validation_error", "Status must be open, acknowledged, or resolved")
		return
	}
	severity := strings.TrimSpace(strings.ToLower(r.URL.Query().Get("severity")))
	if severity != "" && !incidentdomain.ValidSeverity(severity) {
		writeError(w, http.StatusBadRequest, "validation_error", "Severity must be critical, high, medium, low, or info")
		return
	}

	items, err := queryProjectIncidents(r.Context(), db, r.PathValue("id"), status, severity, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list incidents")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func queryProjectIncidents(
	ctx context.Context,
	db *pgxpool.Pool,
	projectID string,
	status string,
	severity string,
	limit int,
) ([]incidentdomain.Incident, error) {
	rows, err := db.Query(ctx, incidentSelect+`
		WHERE i.project_id = $1::uuid
		  AND ($2 = '' OR i.status = $2)
		  AND ($3 = '' OR i.severity = $3)
		ORDER BY i.detected_at DESC, i.id DESC
		LIMIT $4`, projectID, status, severity, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]incidentdomain.Incident, 0)
	for rows.Next() {
		item, err := scanIncident(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func createIncident(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request createIncidentRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.Title = strings.TrimSpace(request.Title)
	request.Summary = strings.TrimSpace(request.Summary)
	request.Severity = strings.ToLower(strings.TrimSpace(request.Severity))
	request.AssigneeEmail = strings.ToLower(strings.TrimSpace(request.AssigneeEmail))
	if request.Title == "" || !incidentdomain.ValidSeverity(request.Severity) {
		writeError(w, http.StatusBadRequest, "validation_error", "Title and a valid severity are required")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create incident")
		return
	}
	defer tx.Rollback(r.Context())

	projectID := r.PathValue("id")
	var projectExists bool
	if err := tx.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`, projectID).Scan(&projectExists); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify project")
		return
	}
	if !projectExists {
		writeError(w, http.StatusNotFound, "project_not_found", "Project was not found")
		return
	}
	request.ServiceID = strings.TrimSpace(request.ServiceID)
	if request.ServiceID != "" {
		var serviceExists bool
		if err := tx.QueryRow(r.Context(), `
			SELECT EXISTS (SELECT 1 FROM services WHERE id = $1::uuid AND project_id = $2::uuid)`,
			request.ServiceID, projectID,
		).Scan(&serviceExists); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not validate incident service")
			return
		}
		if !serviceExists {
			writeError(w, http.StatusBadRequest, "service_not_in_project", "Service must belong to the incident's project")
			return
		}
	}
	var assigneeID *string
	if request.AssigneeEmail != "" {
		id, err := findProjectMember(r.Context(), tx, projectID, request.AssigneeEmail)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "assignee_not_member", "Assignee must be a member of the project's organization")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not validate incident assignee")
			return
		}
		assigneeID = &id
	}

	var incidentID string
	err = tx.QueryRow(r.Context(), `
		INSERT INTO incidents (project_id, service_id, title, summary, severity, assigned_to)
		VALUES ($1::uuid, NULLIF($2, '')::uuid, $3, NULLIF($4, ''), $5, $6::uuid)
		RETURNING id::text`, projectID, request.ServiceID, request.Title, request.Summary, request.Severity, assigneeID,
	).Scan(&incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create incident")
		return
	}

	change := map[string]any{"status": incidentdomain.StatusOpen, "severity": request.Severity}
	if request.ServiceID != "" {
		change["service_id"] = request.ServiceID
	}
	if err := insertIncidentEvent(r.Context(), tx, incidentID, "created", "Incident created", change); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident timeline")
		return
	}
	event := map[string]any{
		"incident_id": incidentID,
		"project_id":  projectID,
		"status":      incidentdomain.StatusOpen,
		"severity":    request.Severity,
	}
	if err := enqueueIncidentEvent(r.Context(), tx, "incident.created", "platform.incident.created", event); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue incident event")
		return
	}
	if err := insertIncidentAudit(r.Context(), tx, projectID, incidentID, "create"); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident audit event")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create incident")
		return
	}

	item, err := loadIncident(r.Context(), db, incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Incident was created but could not be loaded")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func getIncident(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	item, err := loadIncident(r.Context(), db, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func loadIncident(ctx context.Context, db *pgxpool.Pool, incidentID string) (incidentdomain.Incident, error) {
	return scanIncident(db.QueryRow(ctx, incidentSelect+` WHERE i.id = $1::uuid`, incidentID))
}

func updateIncident(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request updateIncidentRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	if request.ExpectedVersion < 1 {
		writeError(w, http.StatusBadRequest, "validation_error", "expected_version is required and must be positive")
		return
	}
	if request.Title == nil && request.Summary == nil && request.Severity == nil && request.Status == nil && request.AssigneeEmail == nil && request.ServiceID == nil {
		writeError(w, http.StatusBadRequest, "validation_error", "At least one incident field must be provided")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not update incident")
		return
	}
	defer tx.Rollback(r.Context())

	incidentID := r.PathValue("id")
	current, err := scanIncident(tx.QueryRow(r.Context(), incidentSelect+`
		WHERE i.id = $1::uuid
		FOR UPDATE OF i`, incidentID))
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident")
		return
	}
	if current.Version != request.ExpectedVersion {
		writeError(w, http.StatusConflict, "version_conflict", "Incident changed; reload it and retry with the current version")
		return
	}

	title := current.Title
	if request.Title != nil {
		title = strings.TrimSpace(*request.Title)
		if title == "" {
			writeError(w, http.StatusBadRequest, "validation_error", "Title cannot be empty")
			return
		}
	}
	summary := current.Summary
	if request.Summary != nil {
		summary = strings.TrimSpace(*request.Summary)
	}
	severity := current.Severity
	if request.Severity != nil {
		severity = strings.ToLower(strings.TrimSpace(*request.Severity))
		if !incidentdomain.ValidSeverity(severity) {
			writeError(w, http.StatusBadRequest, "validation_error", "Severity must be critical, high, medium, low, or info")
			return
		}
	}
	status := current.Status
	if request.Status != nil {
		status = strings.ToLower(strings.TrimSpace(*request.Status))
		if !incidentdomain.ValidStatus(status) {
			writeError(w, http.StatusBadRequest, "validation_error", "Status must be open, acknowledged, or resolved")
			return
		}
		if status != current.Status && !incidentdomain.CanTransition(current.Status, status) {
			writeError(w, http.StatusConflict, "invalid_transition", "Incident status transition is not allowed")
			return
		}
	}

	serviceChanged := request.ServiceID != nil
	serviceID := current.ServiceID
	if serviceChanged {
		serviceID = strings.TrimSpace(*request.ServiceID)
		if serviceID != "" {
			var serviceExists bool
			if err := tx.QueryRow(r.Context(), `
				SELECT EXISTS (SELECT 1 FROM services WHERE id = $1::uuid AND project_id = $2::uuid)`,
				serviceID, current.ProjectID,
			).Scan(&serviceExists); err != nil {
				writeError(w, http.StatusInternalServerError, "database_error", "Could not validate incident service")
				return
			}
			if !serviceExists {
				writeError(w, http.StatusBadRequest, "service_not_in_project", "Service must belong to the incident's project")
				return
			}
		}
	}

	assigneeChanged := request.AssigneeEmail != nil
	var assigneeID *string
	if assigneeChanged && strings.TrimSpace(*request.AssigneeEmail) != "" {
		email := strings.ToLower(strings.TrimSpace(*request.AssigneeEmail))
		id, err := findProjectMember(r.Context(), tx, current.ProjectID, email)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusBadRequest, "assignee_not_member", "Assignee must be a member of the project's organization")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not validate incident assignee")
			return
		}
		assigneeID = &id
	}

	_, err = tx.Exec(r.Context(), `
		UPDATE incidents
		SET title = $2,
		    summary = NULLIF($3, ''),
		    severity = $4,
		    status = $5,
		    assigned_to = CASE WHEN $7 THEN $6::uuid ELSE assigned_to END,
		    service_id = CASE WHEN $9 THEN NULLIF($10, '')::uuid ELSE service_id END,
		    acknowledged_at = CASE WHEN $5 = 'acknowledged' THEN COALESCE(acknowledged_at, NOW()) ELSE acknowledged_at END,
		    resolved_at = CASE
		        WHEN $5 = 'resolved' THEN COALESCE(resolved_at, NOW())
		        WHEN $5 = 'open' THEN NULL
		        ELSE resolved_at
		    END,
		    updated_at = NOW(),
		    version = version + 1
		WHERE id = $1::uuid AND version = $8`,
		incidentID, title, summary, severity, status, assigneeID, assigneeChanged, request.ExpectedVersion, serviceChanged, serviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not update incident")
		return
	}

	changes := map[string]any{"version": map[string]int64{"from": current.Version, "to": current.Version + 1}}
	if current.Title != title {
		changes["title"] = map[string]string{"from": current.Title, "to": title}
	}
	if current.Summary != summary {
		changes["summary"] = map[string]string{"from": current.Summary, "to": summary}
	}
	if current.Severity != severity {
		changes["severity"] = map[string]string{"from": current.Severity, "to": severity}
	}
	if current.Status != status {
		changes["status"] = map[string]string{"from": current.Status, "to": status}
	}
	if request.AssigneeEmail != nil {
		changes["assignee_email"] = map[string]string{"from": current.AssigneeEmail, "to": strings.TrimSpace(*request.AssigneeEmail)}
	}
	if serviceChanged && current.ServiceID != serviceID {
		changes["service_id"] = map[string]string{"from": current.ServiceID, "to": serviceID}
	}
	if err := insertIncidentEvent(r.Context(), tx, incidentID, "updated", "Incident updated", changes); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident timeline")
		return
	}
	if err := enqueueIncidentEvent(r.Context(), tx, "incident.updated", "platform.incident.updated", map[string]any{
		"incident_id": incidentID,
		"project_id":  current.ProjectID,
		"changes":     changes,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not queue incident event")
		return
	}
	if err := insertIncidentAudit(r.Context(), tx, current.ProjectID, incidentID, "update"); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident audit event")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not update incident")
		return
	}

	item, err := loadIncident(r.Context(), db, incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Incident was updated but could not be loaded")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func findProjectMember(ctx context.Context, tx pgx.Tx, projectID, email string) (string, error) {
	var userID string
	err := tx.QueryRow(ctx, `
		SELECT u.id::text
		FROM users u
		JOIN memberships m ON m.user_id = u.id
		JOIN projects p ON p.organization_id = m.organization_id
		WHERE p.id = $1::uuid AND lower(u.email) = $2
		LIMIT 1`, projectID, email).Scan(&userID)
	return userID, err
}

func linkAlertToIncident(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request linkAlertRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.AlertID = strings.TrimSpace(request.AlertID)
	if request.AlertID == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "alert_id is required")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not link alert")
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

	var alertExists bool
	if err := tx.QueryRow(r.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM alerts WHERE id = $1::uuid AND project_id = $2::uuid
		)`, request.AlertID, projectID).Scan(&alertExists); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not validate alert")
		return
	}
	if !alertExists {
		writeError(w, http.StatusNotFound, "alert_not_found", "Alert was not found in this project")
		return
	}

	var linkedAt time.Time
	err = tx.QueryRow(r.Context(), `
		INSERT INTO incident_alerts (incident_id, alert_id)
		VALUES ($1::uuid, $2::uuid)
		ON CONFLICT DO NOTHING
		RETURNING linked_at`, incidentID, request.AlertID,
	).Scan(&linkedAt)
	duplicate := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !duplicate {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not link alert")
		return
	}
	if !duplicate {
		if _, err := tx.Exec(r.Context(), `
			UPDATE incidents SET updated_at = NOW(), version = version + 1
			WHERE id = $1::uuid`, incidentID); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not update incident")
			return
		}
		if err := insertIncidentEvent(r.Context(), tx, incidentID, "alert_linked", "Alert linked to incident", map[string]string{
			"alert_id": request.AlertID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident timeline")
			return
		}
		if err := enqueueIncidentEvent(r.Context(), tx, "incident.alert_linked", "platform.incident.alert_linked", map[string]string{
			"incident_id": incidentID,
			"project_id":  projectID,
			"alert_id":    request.AlertID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue incident event")
			return
		}
		if err := insertIncidentAudit(r.Context(), tx, projectID, incidentID, "link_alert"); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident audit event")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not link alert")
		return
	}
	statusCode := http.StatusCreated
	if duplicate {
		statusCode = http.StatusOK
	}
	writeJSON(w, statusCode, linkedAlertResponse{
		IncidentID: incidentID,
		AlertID:    request.AlertID,
		Duplicate:  duplicate,
	})
}

func getIncidentTimeline(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	incidentID := r.PathValue("id")
	var exists bool
	if err := db.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM incidents WHERE id = $1::uuid)`, incidentID).Scan(&exists); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify incident")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "incident_not_found", "Incident was not found")
		return
	}

	rows, err := db.Query(r.Context(), `
		SELECT id::text, actor_type, COALESCE(actor_id, ''), event_type,
		       COALESCE(message, ''), data, created_at
		FROM incident_events
		WHERE incident_id = $1::uuid
		ORDER BY created_at, id`, incidentID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident timeline")
		return
	}
	defer rows.Close()

	items := make([]incidentTimelineEntry, 0)
	for rows.Next() {
		var item incidentTimelineEntry
		if err := rows.Scan(&item.ID, &item.ActorType, &item.ActorID, &item.EventType, &item.Message, &item.Data, &item.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident timeline")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident timeline")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func getProjectDashboard(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	projectID := r.PathValue("id")
	projectExists, err := projectExistsForRequest(r.Context(), db, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify project")
		return
	}
	if !projectExists {
		writeError(w, http.StatusNotFound, "project_not_found", "Project was not found")
		return
	}
	dashboard := projectDashboard{
		ProjectID:           projectID,
		IncidentsBySeverity: make(map[string]int64),
	}
	err = db.QueryRow(r.Context(), `
		SELECT COUNT(*) FILTER (WHERE status = 'open'),
		       COUNT(*) FILTER (WHERE status = 'acknowledged'),
		       COUNT(*) FILTER (WHERE status = 'resolved' AND resolved_at >= NOW() - INTERVAL '24 hours')
		FROM incidents
		WHERE project_id = $1::uuid`, projectID,
	).Scan(&dashboard.OpenIncidents, &dashboard.AcknowledgedIncidents, &dashboard.ResolvedInLast24Hours)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not load incident summary")
		return
	}
	if err := db.QueryRow(r.Context(), `
		SELECT COUNT(*) FROM alerts WHERE project_id = $1::uuid AND status = 'open'`, projectID,
	).Scan(&dashboard.OpenAlerts); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not load alert summary")
		return
	}
	rows, err := db.Query(r.Context(), `
		SELECT severity, COUNT(*)
		FROM incidents
		WHERE project_id = $1::uuid
		GROUP BY severity`, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not load incident severity summary")
		return
	}
	for rows.Next() {
		var severity string
		var count int64
		if err := rows.Scan(&severity, &count); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident severity summary")
			return
		}
		dashboard.IncidentsBySeverity[severity] = count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		writeError(w, http.StatusInternalServerError, "database_error", "Could not load incident severity summary")
		return
	}
	rows.Close()

	dashboard.RecentIncidents, err = queryProjectIncidents(r.Context(), db, projectID, "", "", 10)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not load recent incidents")
		return
	}
	writeJSON(w, http.StatusOK, dashboard)
}

func projectExistsForRequest(ctx context.Context, db *pgxpool.Pool, projectID string) (bool, error) {
	var exists bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM projects WHERE id = $1::uuid)`, projectID).Scan(&exists)
	return exists, err
}

func insertIncidentEvent(
	ctx context.Context,
	tx pgx.Tx,
	incidentID string,
	eventType string,
	message string,
	data any,
) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO incident_events (incident_id, actor_type, actor_id, event_type, message, data)
		VALUES ($1::uuid, 'api_token', 'bootstrap_admin', $2, $3, $4::jsonb)`,
		incidentID, eventType, message, string(encoded))
	return err
}

func enqueueIncidentEvent(ctx context.Context, tx pgx.Tx, eventType, subject string, data any) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO event_outbox (event_type, subject, payload)
		VALUES ($1, $2, $3::jsonb)`, eventType, subject, string(encoded))
	return err
}

func insertIncidentAudit(ctx context.Context, tx pgx.Tx, projectID, incidentID, action string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO audit_events (
			organization_id, project_id, actor_type, actor_id,
			action, resource_type, resource_id, request_id, outcome, data
		)
		SELECT p.organization_id, p.id, 'api_token', 'bootstrap_admin',
		       $2, 'incident', $3, NULL, 'success', '{}'::jsonb
		FROM projects p
		WHERE p.id = $1::uuid`, projectID, action, incidentID)
	return err
}
