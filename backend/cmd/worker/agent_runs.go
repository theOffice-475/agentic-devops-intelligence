package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	maxAgentContextBytes = 1 << 20
	maxAgentResultBytes  = 1 << 20
)

type agentWorkerConfig struct {
	apiURL       string
	aiRuntimeURL string
	adminToken   string
	runtimeToken string
}

type agentRunClaim struct {
	ID             string
	IncidentID     string
	MaxSteps       int
	TimeoutSeconds int
	Attempts       int
	AllowedTools   []string
}

type runtimeAgentRequest struct {
	RunID          string          `json:"run_id"`
	IncidentID     string          `json:"incident_id"`
	MaxSteps       int             `json:"max_steps"`
	TimeoutSeconds int             `json:"timeout_seconds"`
	AllowedTools   []string        `json:"allowed_tools"`
	Context        json.RawMessage `json:"context"`
}

type runtimeAgentStep struct {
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

type runtimeAgentResponse struct {
	RunID      string             `json:"run_id"`
	IncidentID string             `json:"incident_id"`
	Status     string             `json:"status"`
	Result     json.RawMessage    `json:"result"`
	Steps      []runtimeAgentStep `json:"steps"`
}

func processOneAgentRun(ctx context.Context, db *pgxpool.Pool, config agentWorkerConfig) (bool, error) {
	run, found, err := claimAgentRun(ctx, db)
	if err != nil || !found {
		return found, err
	}
	if run.Attempts >= 3 {
		return true, finalizeAgentRun(ctx, db, run, runtimeAgentResponse{
			RunID:      run.ID,
			IncidentID: run.IncidentID,
			Status:     "failed",
			Result:     json.RawMessage(`{"summary":"Agent execution stopped after repeated worker interruptions."}`),
		}, "Agent execution stopped after repeated worker interruptions.")
	}
	if config.adminToken == "" || config.runtimeToken == "" {
		err := errors.New("agent service credentials are not configured")
		if saveErr := failAgentRun(ctx, db, run, "Agent runtime is not configured."); saveErr != nil {
			return true, fmt.Errorf("%w; persist failure: %v", err, saveErr)
		}
		return true, err
	}

	runCtx, cancel := context.WithTimeout(ctx, time.Duration(run.TimeoutSeconds+8)*time.Second)
	defer cancel()
	contextData, err := fetchIncidentContext(runCtx, config, run.IncidentID)
	if err != nil {
		if saveErr := failAgentRun(ctx, db, run, "Could not load incident investigation context."); saveErr != nil {
			return true, fmt.Errorf("load agent context: %w; persist failure: %v", err, saveErr)
		}
		return true, fmt.Errorf("load agent context: %w", err)
	}

	payload, err := json.Marshal(runtimeAgentRequest{
		RunID:          run.ID,
		IncidentID:     run.IncidentID,
		MaxSteps:       run.MaxSteps,
		TimeoutSeconds: run.TimeoutSeconds,
		AllowedTools:   run.AllowedTools,
		Context:        contextData,
	})
	if err != nil {
		if saveErr := failAgentRun(ctx, db, run, "Could not encode the agent request."); saveErr != nil {
			return true, fmt.Errorf("encode agent request: %w; persist failure: %v", err, saveErr)
		}
		return true, fmt.Errorf("encode agent request: %w", err)
	}
	response, err := postAgentRequest(runCtx, config, payload)
	if err != nil {
		if saveErr := failAgentRun(ctx, db, run, "Agent runtime request failed."); saveErr != nil {
			return true, fmt.Errorf("call agent runtime: %w; persist failure: %v", err, saveErr)
		}
		return true, fmt.Errorf("call agent runtime: %w", err)
	}
	if response.RunID != run.ID || response.IncidentID != run.IncidentID {
		err := errors.New("agent runtime returned mismatched run identifiers")
		if saveErr := failAgentRun(ctx, db, run, "Agent runtime response did not match the requested run."); saveErr != nil {
			return true, fmt.Errorf("%w; persist failure: %v", err, saveErr)
		}
		return true, err
	}
	if err := finalizeAgentRun(ctx, db, run, response, ""); err != nil {
		return true, fmt.Errorf("persist agent run %s: %w", run.ID, err)
	}
	if response.Status != "completed" {
		return true, fmt.Errorf("agent run %s ended with status %q", run.ID, response.Status)
	}
	log.Printf("agent run %s completed with %d steps", run.ID, len(response.Steps))
	return true, nil
}

func claimAgentRun(ctx context.Context, db *pgxpool.Pool) (agentRunClaim, bool, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return agentRunClaim{}, false, err
	}
	defer tx.Rollback(ctx)

	var run agentRunClaim
	var allowedTools []byte
	err = tx.QueryRow(ctx, `
		SELECT id::text, incident_id::text, max_steps, timeout_seconds, attempts, allowed_tools
		FROM agent_runs
		WHERE status = 'queued'
		   OR (status = 'running' AND updated_at < NOW() - INTERVAL '90 seconds')
		ORDER BY created_at
		LIMIT 1
		FOR UPDATE SKIP LOCKED`,
	).Scan(&run.ID, &run.IncidentID, &run.MaxSteps, &run.TimeoutSeconds, &run.Attempts, &allowedTools)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.Commit(ctx); err != nil {
			return agentRunClaim{}, false, err
		}
		return agentRunClaim{}, false, nil
	}
	if err != nil {
		return agentRunClaim{}, false, err
	}
	if err := json.Unmarshal(allowedTools, &run.AllowedTools); err != nil {
		return agentRunClaim{}, false, fmt.Errorf("decode allowed tools for run %s: %w", run.ID, err)
	}
	if run.Attempts < 3 {
		run.Attempts++
	}
	_, err = tx.Exec(ctx, `
		UPDATE agent_runs
		SET status = 'running',
		    attempts = $2,
		    started_at = COALESCE(started_at, NOW()),
		    updated_at = NOW()
		WHERE id = $1::uuid`, run.ID, run.Attempts)
	if err != nil {
		return agentRunClaim{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return agentRunClaim{}, false, err
	}
	return run, true, nil
}

func fetchIncidentContext(ctx context.Context, config agentWorkerConfig, incidentID string) (json.RawMessage, error) {
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodGet,
		strings.TrimRight(config.apiURL, "/")+"/v1/incidents/"+incidentID+"/intelligence",
		nil,
	)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+config.adminToken)
	client := &http.Client{Timeout: 5 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("incident context API returned HTTP %d", response.StatusCode)
	}
	data, err := readLimited(response.Body, maxAgentContextBytes)
	if err != nil {
		return nil, err
	}
	if !json.Valid(data) {
		return nil, errors.New("incident context API returned invalid JSON")
	}
	return data, nil
}

func postAgentRequest(ctx context.Context, config agentWorkerConfig, payload []byte) (runtimeAgentResponse, error) {
	request, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		strings.TrimRight(config.aiRuntimeURL, "/")+"/internal/agent-runs",
		bytes.NewReader(payload),
	)
	if err != nil {
		return runtimeAgentResponse{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Agent-Internal-Token", config.runtimeToken)
	client := &http.Client{Timeout: time.Duration(40) * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return runtimeAgentResponse{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return runtimeAgentResponse{}, fmt.Errorf("agent runtime returned HTTP %d", response.StatusCode)
	}
	data, err := readLimited(response.Body, maxAgentResultBytes)
	if err != nil {
		return runtimeAgentResponse{}, err
	}
	var result runtimeAgentResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return runtimeAgentResponse{}, fmt.Errorf("decode agent runtime response: %w", err)
	}
	return result, nil
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return data, nil
}

func failAgentRun(ctx context.Context, db *pgxpool.Pool, run agentRunClaim, message string) error {
	return finalizeAgentRun(ctx, db, run, runtimeAgentResponse{
		RunID:      run.ID,
		IncidentID: run.IncidentID,
		Status:     "failed",
		Result:     json.RawMessage(`{"summary":"Agent execution failed."}`),
	}, message)
}

func finalizeAgentRun(
	ctx context.Context,
	db *pgxpool.Pool,
	run agentRunClaim,
	result runtimeAgentResponse,
	failureMessage string,
) error {
	if len(result.Steps) > run.MaxSteps {
		return fmt.Errorf("runtime returned %d steps; maximum is %d", len(result.Steps), run.MaxSteps)
	}
	if len(result.Result) == 0 || !json.Valid(result.Result) {
		return errors.New("runtime returned invalid result JSON")
	}
	if result.Status != "completed" && result.Status != "failed" && result.Status != "timed_out" {
		return fmt.Errorf("runtime returned invalid status %q", result.Status)
	}
	status := "completed"
	errorMessage := ""
	if result.Status != "completed" || failureMessage != "" {
		status = "failed"
		errorMessage = failureMessage
		if errorMessage == "" {
			errorMessage = "Agent execution did not complete within its configured limits."
		}
	}
	allowed := make(map[string]bool, len(run.AllowedTools))
	for _, name := range run.AllowedTools {
		allowed[name] = true
	}

	tx, err := db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for index, step := range result.Steps {
		if step.StepNumber != index+1 || !allowed[step.ToolName] {
			return fmt.Errorf("runtime returned invalid tool step %d", step.StepNumber)
		}
		if step.Status != "succeeded" && step.Status != "failed" {
			return fmt.Errorf("runtime returned invalid status for tool step %d", step.StepNumber)
		}
		if step.DurationMS < 0 || step.DurationMS > int(run.TimeoutSeconds)*1000 {
			return fmt.Errorf("runtime returned invalid duration for tool step %d", step.StepNumber)
		}
		if step.StartedAt.IsZero() || step.CompletedAt.IsZero() || step.CompletedAt.Before(step.StartedAt) {
			return fmt.Errorf("runtime returned invalid timestamps for tool step %d", step.StepNumber)
		}
		if len(step.Input) == 0 {
			step.Input = json.RawMessage("{}")
		}
		if len(step.Output) == 0 {
			step.Output = json.RawMessage("{}")
		}
		if len(step.Input) > 64<<10 || len(step.Output) > 64<<10 || !json.Valid(step.Input) || !json.Valid(step.Output) {
			return fmt.Errorf("runtime returned invalid or oversized JSON for tool step %d", step.StepNumber)
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO agent_steps (
				run_id, step_number, tool_name, status, input, output, error,
				duration_ms, started_at, completed_at
			)
			VALUES ($1::uuid, $2, $3, $4, $5::jsonb, $6::jsonb, NULLIF($7, ''), $8, $9, $10)`,
			run.ID, step.StepNumber, step.ToolName, step.Status,
			string(step.Input), string(step.Output), truncateString(step.Error, 1000),
			step.DurationMS, step.StartedAt, step.CompletedAt)
		if err != nil {
			return fmt.Errorf("store tool step %d: %w", step.StepNumber, err)
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE agent_runs
		SET status = $2, result = $3::jsonb, error = NULLIF($4, ''),
		    completed_at = NOW(), updated_at = NOW()
		WHERE id = $1::uuid AND status = 'running'`,
		run.ID, status, string(result.Result), errorMessage)
	if err != nil {
		return err
	}
	eventType := "agent_run_completed"
	subject := "platform.agent.run_completed"
	if status == "failed" {
		eventType = "agent_run_failed"
		subject = "platform.agent.run_failed"
	}
	eventData, err := json.Marshal(map[string]string{
		"agent_run_id": run.ID,
		"status":       status,
	})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO incident_events (incident_id, actor_type, actor_id, event_type, message, data)
		VALUES ($1::uuid, 'agent', $2, $3, $4, $5::jsonb)`,
		run.IncidentID, run.ID, eventType, "Agent investigation "+status, string(eventData))
	if err != nil {
		return err
	}
	outboxPayload, err := json.Marshal(map[string]string{
		"agent_run_id": run.ID,
		"incident_id":  run.IncidentID,
		"status":       status,
	})
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO event_outbox (event_type, subject, payload)
		VALUES ($1, $2, $3::jsonb)`, eventType, subject, string(outboxPayload))
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO audit_events (
			organization_id, project_id, actor_type, actor_id,
			action, resource_type, resource_id, outcome, data
		)
		SELECT p.organization_id, p.id, 'agent', $2, $3, 'agent_run', $2, $4, $5::jsonb
		FROM incidents i
		JOIN projects p ON p.id = i.project_id
		WHERE i.id = $1::uuid`,
		run.IncidentID, run.ID, eventType, status, string(eventData))
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func truncateString(value string, maxLength int) string {
	if len(value) <= maxLength {
		return value
	}
	return value[:maxLength]
}

func init() {
	_ = json.Valid
	_ = log.Printf
}
