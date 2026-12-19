package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type telemetryDetectionRequest struct {
	ServiceID     string          `json:"service_id"`
	Fingerprint   string          `json:"fingerprint"`
	RuleName      string          `json:"rule_name"`
	Title         string          `json:"title"`
	Severity      string          `json:"severity"`
	ObservedValue float64         `json:"observed_value"`
	Threshold     float64         `json:"threshold"`
	WindowMinutes int             `json:"window_minutes"`
	Details       json.RawMessage `json:"details,omitempty"`
}

func registerTelemetryRoutes(mux *http.ServeMux, adminToken string, db *pgxpool.Pool) {
	mux.Handle("POST /v1/projects/{id}/telemetry-detections", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recordTelemetryDetection(w, r, db)
	})))
}

func recordTelemetryDetection(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request telemetryDetectionRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.ServiceID = strings.TrimSpace(request.ServiceID)
	request.Fingerprint = strings.TrimSpace(request.Fingerprint)
	request.RuleName = strings.TrimSpace(request.RuleName)
	request.Title = strings.TrimSpace(request.Title)
	if request.ServiceID == "" || request.Fingerprint == "" || request.RuleName == "" || request.Title == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "service_id, fingerprint, rule_name, and title are required")
		return
	}
	if len(request.Fingerprint) > 256 || len(request.RuleName) > 100 || len(request.Title) > 300 {
		writeError(w, http.StatusBadRequest, "validation_error", "A telemetry detection field exceeds its maximum length")
		return
	}
	if request.Severity != "critical" && request.Severity != "high" && request.Severity != "medium" && request.Severity != "low" {
		writeError(w, http.StatusBadRequest, "validation_error", "severity must be critical, high, medium, or low")
		return
	}
	if request.WindowMinutes < 1 || request.WindowMinutes > 60 {
		writeError(w, http.StatusBadRequest, "validation_error", "window_minutes must be between 1 and 60")
		return
	}
	if request.ObservedValue <= request.Threshold {
		writeError(w, http.StatusBadRequest, "validation_error", "observed_value must exceed threshold")
		return
	}
	if len(request.Details) == 0 {
		request.Details = json.RawMessage(`{}`)
	}
	if len(request.Details) > 32<<10 || !json.Valid(request.Details) {
		writeError(w, http.StatusBadRequest, "validation_error", "details must be valid JSON no larger than 32 KiB")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not record telemetry detection")
		return
	}
	defer tx.Rollback(r.Context())

	projectID := r.PathValue("id")
	var serviceName string
	err = tx.QueryRow(r.Context(), `
		SELECT name FROM services
		WHERE project_id=$1::uuid AND id=$2::uuid`, projectID, request.ServiceID,
	).Scan(&serviceName)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusBadRequest, "service_invalid", "Service does not belong to project")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not verify service")
		return
	}

	var detectionID, incidentID, agentRunID string
	var created bool
	lockKey := projectID + ":" + request.Fingerprint
	if _, err := tx.Exec(r.Context(), `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not persist telemetry detection")
		return
	}
	err = tx.QueryRow(r.Context(), `
		SELECT id::text, incident_id::text
		FROM telemetry_detections
		WHERE project_id=$1::uuid AND fingerprint=$2
		FOR UPDATE`, projectID, request.Fingerprint).Scan(&detectionID, &incidentID)
	if errors.Is(err, pgx.ErrNoRows) {
		created = true
		summary := fmt.Sprintf(
			"Deterministic telemetry rule %q observed %.3f, above threshold %.3f over %d minute(s).",
			request.RuleName, request.ObservedValue, request.Threshold, request.WindowMinutes,
		)
		err = tx.QueryRow(r.Context(), `
			INSERT INTO incidents (project_id, service_id, title, summary, severity, detected_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, $5, NOW())
			RETURNING id::text`, projectID, request.ServiceID, request.Title, summary, request.Severity,
		).Scan(&incidentID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not create telemetry incident")
			return
		}
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO telemetry_detections (
				project_id, service_id, incident_id, fingerprint, rule_name,
				observed_value, threshold, window_minutes, details
			)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9::jsonb)
			RETURNING id::text`,
			projectID, request.ServiceID, incidentID, request.Fingerprint, request.RuleName,
			request.ObservedValue, request.Threshold, request.WindowMinutes, string(request.Details),
		).Scan(&detectionID); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not persist telemetry detection")
			return
		}
		eventData := map[string]any{
			"source":         "telemetry_rule",
			"rule_name":      request.RuleName,
			"service_id":     request.ServiceID,
			"observed_value": request.ObservedValue,
			"threshold":      request.Threshold,
			"window_minutes": request.WindowMinutes,
		}
		if err := insertIncidentEvent(r.Context(), tx, incidentID, "telemetry_incident_detected", summary, eventData); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident timeline")
			return
		}
		allowedTools, err := json.Marshal(registeredAgentTools)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encoding_error", "Could not initialize incident investigation")
			return
		}
		err = tx.QueryRow(r.Context(), `
			INSERT INTO agent_runs (incident_id, max_steps, timeout_seconds, allowed_tools)
			VALUES ($1::uuid, $2, $3, $4::jsonb)
			RETURNING id::text`, incidentID, defaultAgentMaxSteps, defaultAgentTimeout, string(allowedTools)).Scan(&agentRunID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue incident investigation")
			return
		}
		if err := insertIncidentEvent(r.Context(), tx, incidentID, "agent_run_requested", "Telemetry incident investigation queued", map[string]string{
			"agent_run_id": agentRunID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not record agent timeline")
			return
		}
		if err := enqueueIncidentEvent(r.Context(), tx, "agent.run_requested", "platform.agent.run_requested", map[string]string{
			"agent_run_id": agentRunID,
			"incident_id":  incidentID,
			"project_id":   projectID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue agent event")
			return
		}
		evidence, err := json.Marshal(map[string]any{
			"rule_name":      request.RuleName,
			"observed_value": request.ObservedValue,
			"threshold":      request.Threshold,
			"window_minutes": request.WindowMinutes,
			"details":        json.RawMessage(request.Details),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "encoding_error", "Could not encode telemetry evidence")
			return
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO incident_evidence (
				incident_id, evidence_type, title, content, source_uri, metadata, actor_type, actor_id
			)
			VALUES ($1::uuid, 'metric', $2, $3, 'prometheus://telemetry-rule', $4::jsonb, 'detector', $5)`,
			incidentID, request.Title, summary, string(evidence), detectionID); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not attach telemetry evidence")
			return
		}
		if err := enqueueIncidentEvent(r.Context(), tx, "incident.telemetry_detected", "platform.incident.telemetry_detected", map[string]string{
			"incident_id":  incidentID,
			"detection_id": detectionID,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue incident event")
			return
		}
		if err := insertIncidentAudit(r.Context(), tx, projectID, incidentID, "detect_telemetry_incident"); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not record incident audit")
			return
		}
	} else if err == nil {
		err = tx.QueryRow(r.Context(), `
			UPDATE telemetry_detections
			SET observed_value=$3, threshold=$4, details=$5::jsonb,
			    occurrence_count=occurrence_count+1, last_seen_at=NOW()
			WHERE project_id=$1::uuid AND fingerprint=$2
			RETURNING id::text, incident_id::text`,
			projectID, request.Fingerprint, request.ObservedValue, request.Threshold,
			string(request.Details)).Scan(&detectionID, &incidentID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not update telemetry detection")
			return
		}
		err = tx.QueryRow(r.Context(), `
			SELECT id::text FROM agent_runs
			WHERE incident_id=$1::uuid
			ORDER BY created_at DESC LIMIT 1`, incidentID).Scan(&agentRunID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read incident investigation")
			return
		}
	} else {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read telemetry detection")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not commit telemetry detection")
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{
		"detection_id":   detectionID,
		"incident_id":    incidentID,
		"agent_run_id":   agentRunID,
		"service_name":   serviceName,
		"created":        created,
		"rule_name":      request.RuleName,
		"observed_value": request.ObservedValue,
		"threshold":      request.Threshold,
	})
}
