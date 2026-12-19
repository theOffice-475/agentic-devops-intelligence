package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	alertdomain "github.com/project-one/platform/backend/internal/alerts"
	dbmigrations "github.com/project-one/platform/backend/internal/database/migrations"
)

type healthResponse struct {
	Status string `json:"status"`
}

type errorResponse struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type organizationRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type organization struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt string `json:"created_at"`
}

type membershipRequest struct {
	UserEmail   string `json:"user_email"`
	DisplayName string `json:"display_name,omitempty"`
	Role        string `json:"role"`
}

type membership struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

type projectRequest struct {
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type project struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt string `json:"created_at"`
}

type integrationRequest struct {
	Provider string          `json:"provider"`
	Name     string          `json:"name"`
	Config   json.RawMessage `json:"config,omitempty"`
}

type integrationResponse struct {
	ID           string          `json:"id"`
	ProjectID    string          `json:"project_id"`
	Provider     string          `json:"provider"`
	Name         string          `json:"name"`
	Config       json.RawMessage `json:"config"`
	WebhookURL   string          `json:"webhook_url,omitempty"`
	WebhookToken string          `json:"webhook_token,omitempty"`
	CreatedAt    string          `json:"created_at"`
}

type webhookIdentity struct {
	IntegrationID  string
	ProjectID      string
	OrganizationID string
	Provider       string
}

type alertAccepted struct {
	ID        string `json:"id"`
	Duplicate bool   `json:"duplicate"`
}

type apiTokenRequest struct {
	Name      string     `json:"name"`
	Role      string     `json:"role"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type apiTokenResponse struct {
	ID          string     `json:"id"`
	Name        string     `json:"name"`
	Role        string     `json:"role"`
	Token       string     `json:"token,omitempty"`
	TokenPrefix string     `json:"token_prefix"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

var rolePermissions = map[string]map[string]bool{
	"owner":    {"create": true, "read": true, "update": true, "delete": true, "manage_members": true},
	"admin":    {"create": true, "read": true, "update": true, "delete": true, "manage_members": true},
	"operator": {"create": true, "read": true, "update": true, "delete": false, "manage_members": false},
	"viewer":   {"create": false, "read": true, "update": false, "delete": false, "manage_members": false},
}

type authContextKey string

const authenticatedOrganizationKey authContextKey = "authenticated_organization_id"

func canRole(role, action string) bool {
	permissions, ok := rolePermissions[role]
	return ok && permissions[action]
}

func main() {
	addr := env("API_ADDR", ":8080")
	databaseURL := env("DATABASE_URL", "postgres://project:project@localhost:5432/project_one?sslmode=disable")

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		log.Fatalf("create database pool: %v", err)
	}
	defer db.Close()
	if err := dbmigrations.Apply(ctx, db); err != nil {
		log.Fatalf("apply database migrations: %v", err)
	}

	adminToken := os.Getenv("ADMIN_API_TOKEN")
	if adminToken == "" {
		log.Printf("warning: ADMIN_API_TOKEN is not configured; protected APIs will be unavailable")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, healthResponse{Status: "ok"})
	})
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, r *http.Request) {
		checkCtx, checkCancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer checkCancel()
		if err := db.Ping(checkCtx); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, healthResponse{Status: "unavailable"})
			return
		}
		writeJSON(w, http.StatusOK, healthResponse{Status: "ready"})
	})
	mux.Handle("GET /v1/organizations", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listOrganizations(w, r, db)
	})))
	mux.Handle("POST /v1/organizations", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createOrganization(w, r, db)
	})))
	mux.Handle("GET /v1/organizations/{id}", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		getOrganization(w, r, db)
	})))
	mux.Handle("DELETE /v1/organizations/{id}", requireAuth(db, adminToken, "delete", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deleteOrganization(w, r, db)
	})))
	mux.Handle("GET /v1/organizations/{id}/memberships", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listMemberships(w, r, db)
	})))
	mux.Handle("POST /v1/organizations/{id}/memberships", requireAuth(db, adminToken, "manage_members", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createMembership(w, r, db)
	})))
	mux.Handle("GET /v1/organizations/{id}/projects", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listProjects(w, r, db)
	})))
	mux.Handle("POST /v1/organizations/{id}/projects", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createProject(w, r, db)
	})))
	mux.Handle("GET /v1/projects/{id}/integrations", requireAuth(db, adminToken, "read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listIntegrations(w, r, db)
	})))
	mux.Handle("POST /v1/projects/{id}/integrations", requireAuth(db, adminToken, "create", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createIntegration(w, r, db)
	})))
	mux.Handle("GET /v1/organizations/{id}/api-tokens", requireAuth(db, adminToken, "manage_members", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		listAPITokens(w, r, db)
	})))
	mux.Handle("POST /v1/organizations/{id}/api-tokens", requireAuth(db, adminToken, "manage_members", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		createAPIToken(w, r, db)
	})))
	mux.Handle("DELETE /v1/organizations/{id}/api-tokens/{tokenID}", requireAuth(db, adminToken, "manage_members", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		revokeAPIToken(w, r, db)
	})))
	mux.HandleFunc("POST /v1/webhooks/alerts/{integrationID}", func(w http.ResponseWriter, r *http.Request) {
		ingestAlert(w, r, db)
	})
	registerIncidentRoutes(mux, adminToken, db)
	registerIntelligenceRoutes(mux, adminToken, db)
	registerAgentRunRoutes(mux, adminToken, db)
	registerRemediationRoutes(mux, adminToken, db)
	registerCICDRoutes(mux, adminToken, db)
	registerTelemetryRoutes(mux, adminToken, db)

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shutdownCancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("API shutdown: %v", err)
		}
	}()

	log.Printf("API listening on %s", addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("serve API: %v", err)
	}
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		log.Printf("encode response: %v", err)
	}
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Error: errorDetail{Code: code, Message: message}})
}

func requireAuth(db *pgxpool.Pool, configuredToken, action string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization := r.Header.Get("Authorization")
		token, found := strings.CutPrefix(authorization, "Bearer ")
		if configuredToken != "" && found && subtle.ConstantTimeCompare([]byte(token), []byte(configuredToken)) == 1 {
			if !canRole("owner", action) {
				writeError(w, http.StatusForbidden, "forbidden", "The authenticated role cannot perform this action")
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if !found || token == "" {
			writeError(w, http.StatusUnauthorized, "unauthorized", "A valid bearer token is required")
			return
		}
		tokenHash := sha256.Sum256([]byte(token))
		var organizationID, role string
		err := db.QueryRow(r.Context(), `
			SELECT organization_id::text, role
			FROM api_tokens
			WHERE token_hash=$1
			  AND revoked_at IS NULL
			  AND (expires_at IS NULL OR expires_at > NOW())`,
			hex.EncodeToString(tokenHash[:]),
		).Scan(&organizationID, &role)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusUnauthorized, "unauthorized", "A valid bearer token is required")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not authenticate API token")
			return
		}
		if !canRole(role, action) {
			writeError(w, http.StatusForbidden, "forbidden", "The authenticated role cannot perform this action")
			return
		}
		if r.URL.Path != "/v1/organizations" {
			resourceOrganizationID, ok, err := resolveResourceOrganization(r.Context(), db, r)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "database_error", "Could not verify resource scope")
				return
			}
			if ok && resourceOrganizationID != organizationID {
				writeError(w, http.StatusForbidden, "forbidden", "The API token cannot access this resource")
				return
			}
		}
		_, _ = db.Exec(r.Context(), `UPDATE api_tokens SET last_used_at=NOW() WHERE token_hash=$1`, hex.EncodeToString(tokenHash[:]))
		r = r.WithContext(context.WithValue(r.Context(), authenticatedOrganizationKey, organizationID))
		next.ServeHTTP(w, r)
	})
}

func resolveResourceOrganization(ctx context.Context, db *pgxpool.Pool, r *http.Request) (string, bool, error) {
	path := r.URL.Path
	var organizationID string
	switch {
	case strings.Contains(path, "/v1/organizations/"):
		id := r.PathValue("id")
		if id == "" {
			return "", false, nil
		}
		err := db.QueryRow(ctx, `SELECT id::text FROM organizations WHERE id=$1::uuid`, id).Scan(&organizationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return organizationID, true, err
	case strings.Contains(path, "/v1/projects/"):
		id := r.PathValue("id")
		err := db.QueryRow(ctx, `SELECT organization_id::text FROM projects WHERE id=$1::uuid`, id).Scan(&organizationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return organizationID, true, err
	case strings.Contains(path, "/v1/incidents/"):
		id := r.PathValue("id")
		err := db.QueryRow(ctx, `
			SELECT p.organization_id::text
			FROM incidents i JOIN projects p ON p.id=i.project_id
			WHERE i.id=$1::uuid`, id).Scan(&organizationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return organizationID, true, err
	case strings.Contains(path, "/v1/agent-runs/"):
		id := r.PathValue("id")
		err := db.QueryRow(ctx, `
			SELECT p.organization_id::text
			FROM agent_runs ar
			JOIN incidents i ON i.id=ar.incident_id
			JOIN projects p ON p.id=i.project_id
			WHERE ar.id=$1::uuid`, id).Scan(&organizationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return organizationID, true, err
	case strings.Contains(path, "/v1/remediation-plans/"):
		id := r.PathValue("id")
		err := db.QueryRow(ctx, `
			SELECT p.organization_id::text
			FROM remediation_plans rp
			JOIN incidents i ON i.id=rp.incident_id
			JOIN projects p ON p.id=i.project_id
			WHERE rp.id=$1::uuid`, id).Scan(&organizationID)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return organizationID, true, err
	default:
		return "", false, nil
	}
}

func createAPIToken(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request apiTokenRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" || len(request.Name) > 200 {
		writeError(w, http.StatusBadRequest, "validation_error", "Name must contain between 1 and 200 characters")
		return
	}
	if !canRole(request.Role, "read") {
		writeError(w, http.StatusBadRequest, "validation_error", "Role must be owner, admin, operator, or viewer")
		return
	}
	randomBytes := make([]byte, 32)
	if _, err := rand.Read(randomBytes); err != nil {
		writeError(w, http.StatusInternalServerError, "token_error", "Could not generate API token")
		return
	}
	token := "p1_" + base64.RawURLEncoding.EncodeToString(randomBytes)
	tokenHash := sha256.Sum256([]byte(token))
	prefix := token[:12]
	organizationID := r.PathValue("id")
	var id string
	var expiresAt pgtype.Timestamptz
	if request.ExpiresAt != nil {
		expiresAt.Time = *request.ExpiresAt
		expiresAt.Valid = true
	}
	err := db.QueryRow(r.Context(), `
		INSERT INTO api_tokens (organization_id, name, token_hash, role, expires_at, token_prefix)
		VALUES ($1::uuid, $2, $3, $4, $5, $6)
		RETURNING id::text`, organizationID, request.Name, hex.EncodeToString(tokenHash[:]),
		request.Role, expiresAt, prefix).Scan(&id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create API token")
		return
	}
	writeJSON(w, http.StatusCreated, apiTokenResponse{
		ID: id, Name: request.Name, Role: request.Role, Token: token,
		TokenPrefix: prefix, ExpiresAt: request.ExpiresAt, CreatedAt: time.Now().UTC(),
	})
}

func listAPITokens(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	rows, err := db.Query(r.Context(), `
		SELECT id::text, name, role, token_prefix, expires_at, created_at
		FROM api_tokens
		WHERE organization_id=$1::uuid
		ORDER BY created_at DESC`, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list API tokens")
		return
	}
	defer rows.Close()
	items := make([]apiTokenResponse, 0)
	for rows.Next() {
		var item apiTokenResponse
		var expiresAt pgtype.Timestamptz
		if err := rows.Scan(&item.ID, &item.Name, &item.Role, &item.TokenPrefix, &expiresAt, &item.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read API tokens")
			return
		}
		if expiresAt.Valid {
			item.ExpiresAt = &expiresAt.Time
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, items)
}

func revokeAPIToken(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	tag, err := db.Exec(r.Context(), `
		UPDATE api_tokens
		SET revoked_at=NOW()
		WHERE organization_id=$1::uuid AND id=$2::uuid AND revoked_at IS NULL`,
		r.PathValue("id"), r.PathValue("tokenID"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not revoke API token")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "api_token_not_found", "API token was not found or already revoked")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

func listOrganizations(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	organizationID, scoped := r.Context().Value(authenticatedOrganizationKey).(string)
	query := `
		SELECT id::text, name, slug, created_at
		FROM organizations
		ORDER BY created_at, name`
	var rows pgx.Rows
	var err error
	if scoped {
		query = `
			SELECT id::text, name, slug, created_at
			FROM organizations
			WHERE id=$1::uuid
			ORDER BY created_at, name`
		rows, err = db.Query(r.Context(), query, organizationID)
	} else {
		rows, err = db.Query(r.Context(), query)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list organizations")
		return
	}
	defer rows.Close()

	items := make([]organization, 0)
	for rows.Next() {
		var item organization
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.Name, &item.Slug, &createdAt); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read organizations")
			return
		}
		item.CreatedAt = createdAt.Format(time.RFC3339)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list organizations")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createOrganization(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request organizationRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	request.Slug = strings.TrimSpace(strings.ToLower(request.Slug))
	if request.Name == "" || request.Slug == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Name and slug are required")
		return
	}

	var item organization
	var createdAt time.Time
	err := db.QueryRow(r.Context(), `
		INSERT INTO organizations (name, slug)
		VALUES ($1, $2)
		RETURNING id::text, name, slug, created_at`,
		request.Name, request.Slug,
	).Scan(&item.ID, &item.Name, &item.Slug, &createdAt)
	if err != nil {
		writeError(w, http.StatusConflict, "organization_exists", "Could not create the organization")
		return
	}
	item.CreatedAt = createdAt.Format(time.RFC3339)
	writeAuditEvent(r, db, &item.ID, nil, "create", "organization", item.ID, "success")
	writeJSON(w, http.StatusCreated, item)
}

func getOrganization(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	id := r.PathValue("id")
	var item organization
	var createdAt time.Time
	err := db.QueryRow(r.Context(), `
		SELECT id::text, name, slug, created_at
		FROM organizations
		WHERE id = $1::uuid`, id,
	).Scan(&item.ID, &item.Name, &item.Slug, &createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "organization_not_found", "Organization was not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not read the organization")
		return
	}
	item.CreatedAt = createdAt.Format(time.RFC3339)
	writeJSON(w, http.StatusOK, item)
}

func deleteOrganization(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	id := r.PathValue("id")
	tag, err := db.Exec(r.Context(), `DELETE FROM organizations WHERE id = $1::uuid`, id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not delete the organization")
		return
	}
	if tag.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "organization_not_found", "Organization was not found")
		return
	}
	writeAuditEvent(r, db, &id, nil, "delete", "organization", id, "success")
	w.WriteHeader(http.StatusNoContent)
}

func listMemberships(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	organizationID := r.PathValue("id")
	rows, err := db.Query(r.Context(), `
		SELECT memberships.id::text, users.email, memberships.role
		FROM memberships
		JOIN users ON users.id = memberships.user_id
		WHERE memberships.organization_id = $1::uuid
		ORDER BY users.email`, organizationID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list memberships")
		return
	}
	defer rows.Close()

	items := make([]membership, 0)
	for rows.Next() {
		var item membership
		if err := rows.Scan(&item.ID, &item.Email, &item.Role); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read memberships")
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list memberships")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createMembership(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	organizationID := r.PathValue("id")
	var request membershipRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.UserEmail = strings.TrimSpace(strings.ToLower(request.UserEmail))
	request.DisplayName = strings.TrimSpace(request.DisplayName)
	request.Role = strings.TrimSpace(strings.ToLower(request.Role))
	if request.UserEmail == "" || request.DisplayName == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "User email and display name are required")
		return
	}
	if !canRole(request.Role, "read") {
		writeError(w, http.StatusBadRequest, "validation_error", "Role must be owner, admin, operator, or viewer")
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create membership")
		return
	}
	defer tx.Rollback(r.Context())

	var userID string
	err = tx.QueryRow(r.Context(), `
		INSERT INTO users (email, display_name)
		VALUES ($1, $2)
		ON CONFLICT (email)
		DO UPDATE SET display_name = EXCLUDED.display_name, updated_at = NOW()
		RETURNING id::text`, request.UserEmail, request.DisplayName,
	).Scan(&userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create user")
		return
	}

	var item membership
	err = tx.QueryRow(r.Context(), `
		INSERT INTO memberships (organization_id, user_id, role)
		VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (organization_id, user_id)
		DO UPDATE SET role = EXCLUDED.role
		RETURNING id::text, $4::text, role`, organizationID, userID, request.Role, request.UserEmail,
	).Scan(&item.ID, &item.Email, &item.Role)
	if err != nil {
		writeError(w, http.StatusConflict, "membership_invalid", "Could not create the membership")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create membership")
		return
	}
	writeAuditEvent(r, db, &organizationID, nil, "upsert", "membership", item.ID, "success")
	writeJSON(w, http.StatusCreated, item)
}

func listProjects(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	rows, err := db.Query(r.Context(), `
		SELECT id::text, name, slug, created_at
		FROM projects
		WHERE organization_id = $1::uuid
		ORDER BY created_at, name`, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list projects")
		return
	}
	defer rows.Close()

	items := make([]project, 0)
	for rows.Next() {
		var item project
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.Name, &item.Slug, &createdAt); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read projects")
			return
		}
		item.CreatedAt = createdAt.Format(time.RFC3339)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list projects")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createProject(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request projectRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	request.Slug = strings.TrimSpace(strings.ToLower(request.Slug))
	if request.Name == "" || !validIdentifier(request.Slug) {
		writeError(w, http.StatusBadRequest, "validation_error", "Name and a valid slug are required")
		return
	}

	var item project
	var createdAt time.Time
	err := db.QueryRow(r.Context(), `
		INSERT INTO projects (organization_id, name, slug)
		VALUES ($1::uuid, $2, $3)
		RETURNING id::text, name, slug, created_at`,
		r.PathValue("id"), request.Name, request.Slug,
	).Scan(&item.ID, &item.Name, &item.Slug, &createdAt)
	if err != nil {
		writeError(w, http.StatusConflict, "project_conflict", "Could not create the project")
		return
	}
	item.CreatedAt = createdAt.Format(time.RFC3339)
	organizationID := r.PathValue("id")
	writeAuditEvent(r, db, &organizationID, &item.ID, "create", "project", item.ID, "success")
	writeJSON(w, http.StatusCreated, item)
}

func listIntegrations(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	rows, err := db.Query(r.Context(), `
		SELECT id::text, project_id::text, provider, name, config, created_at
		FROM integrations
		WHERE project_id = $1::uuid
		ORDER BY created_at, name`, r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list integrations")
		return
	}
	defer rows.Close()

	items := make([]integrationResponse, 0)
	for rows.Next() {
		var item integrationResponse
		var createdAt time.Time
		if err := rows.Scan(&item.ID, &item.ProjectID, &item.Provider, &item.Name, &item.Config, &createdAt); err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not read integrations")
			return
		}
		item.CreatedAt = createdAt.Format(time.RFC3339)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not list integrations")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func createIntegration(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	var request integrationRequest
	if err := decodeJSON(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be valid JSON")
		return
	}
	request.Provider = strings.TrimSpace(strings.ToLower(request.Provider))
	request.Name = strings.TrimSpace(request.Name)
	if !validIdentifier(request.Provider) || request.Name == "" {
		writeError(w, http.StatusBadRequest, "validation_error", "Provider and name are required")
		return
	}
	config := request.Config
	if len(config) == 0 {
		config = json.RawMessage("{}")
	}
	config = bytes.TrimSpace(config)
	if !json.Valid(config) || len(config) == 0 || config[0] != '{' {
		writeError(w, http.StatusBadRequest, "validation_error", "Config must be a JSON object")
		return
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		log.Printf("generate integration token: %v", err)
		writeError(w, http.StatusInternalServerError, "token_generation_failed", "Could not create integration")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(tokenBytes)
	tokenHash := sha256.Sum256([]byte(token))
	projectID := r.PathValue("id")

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create integration")
		return
	}
	defer tx.Rollback(r.Context())

	var item integrationResponse
	var createdAt time.Time
	err = tx.QueryRow(r.Context(), `
		INSERT INTO integrations (project_id, provider, name, config)
		VALUES ($1::uuid, $2, $3, $4::jsonb)
		RETURNING id::text, project_id::text, provider, name, config, created_at`,
		projectID, request.Provider, request.Name, string(config),
	).Scan(&item.ID, &item.ProjectID, &item.Provider, &item.Name, &item.Config, &createdAt)
	if err != nil {
		writeError(w, http.StatusConflict, "integration_conflict", "Could not create integration")
		return
	}
	_, err = tx.Exec(r.Context(), `
		INSERT INTO integration_webhook_tokens (integration_id, token_hash)
		VALUES ($1::uuid, $2)`, item.ID, hex.EncodeToString(tokenHash[:]))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create integration token")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not create integration")
		return
	}

	item.CreatedAt = createdAt.Format(time.RFC3339)
	item.WebhookURL = fmt.Sprintf("/v1/webhooks/alerts/%s", item.ID)
	item.WebhookToken = token
	writeAuditEvent(r, db, nil, &projectID, "create", "integration", item.ID, "success")
	writeJSON(w, http.StatusCreated, item)
}

func ingestAlert(w http.ResponseWriter, r *http.Request, db *pgxpool.Pool) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found || token == "" {
		writeError(w, http.StatusUnauthorized, "unauthorized", "A valid integration bearer token is required")
		return
	}
	tokenHash := sha256.Sum256([]byte(token))

	var identity webhookIdentity
	err := db.QueryRow(r.Context(), `
		SELECT i.id::text, i.project_id::text, p.organization_id::text, i.provider
		FROM integration_webhook_tokens t
		JOIN integrations i ON i.id = t.integration_id
		JOIN projects p ON p.id = i.project_id
		WHERE t.token_hash = $1
		  AND t.revoked_at IS NULL
		  AND i.enabled
		  AND i.id = $2::uuid`,
		hex.EncodeToString(tokenHash[:]), r.PathValue("integrationID"),
	).Scan(&identity.IntegrationID, &identity.ProjectID, &identity.OrganizationID, &identity.Provider)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusUnauthorized, "unauthorized", "The integration token is invalid or revoked")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not authenticate integration")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var input alertdomain.Incoming
	if err := decodeJSON(r, &input); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "Alert payload must not exceed 1 MiB")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "The request body must be a valid alert JSON object")
		return
	}
	normalized, err := alertdomain.Normalize(identity.Provider, input, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "validation_error", err.Error())
		return
	}

	tx, err := db.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not ingest alert")
		return
	}
	defer tx.Rollback(r.Context())

	var alertID string
	err = tx.QueryRow(r.Context(), `
		INSERT INTO alerts (
			project_id, source, external_id, fingerprint, severity, title, payload, observed_at
		)
		VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::jsonb, $8)
		ON CONFLICT DO NOTHING
		RETURNING id::text`,
		identity.ProjectID, identity.Provider, normalized.ExternalID, normalized.Fingerprint,
		normalized.Severity, normalized.Title, string(normalized.Payload), normalized.ObservedAt,
	).Scan(&alertID)

	duplicate := errors.Is(err, pgx.ErrNoRows)
	if duplicate {
		if normalized.ExternalID != nil {
			err = tx.QueryRow(r.Context(), `
				SELECT id::text FROM alerts
				WHERE project_id = $1::uuid AND source = $2 AND external_id = $3`,
				identity.ProjectID, identity.Provider, *normalized.ExternalID,
			).Scan(&alertID)
		} else {
			err = tx.QueryRow(r.Context(), `
				SELECT id::text FROM alerts
				WHERE project_id = $1::uuid AND source = $2 AND fingerprint = $3`,
				identity.ProjectID, identity.Provider, *normalized.Fingerprint,
			).Scan(&alertID)
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not store alert")
		return
	}

	if !duplicate {
		eventPayload, err := json.Marshal(map[string]any{
			"alert_id":       alertID,
			"project_id":     identity.ProjectID,
			"integration_id": identity.IntegrationID,
			"source":         identity.Provider,
			"severity":       normalized.Severity,
			"title":          normalized.Title,
			"observed_at":    normalized.ObservedAt,
			"payload":        json.RawMessage(normalized.Payload),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "event_encoding_failed", "Could not queue alert event")
			return
		}
		_, err = tx.Exec(r.Context(), `
			INSERT INTO event_outbox (event_type, subject, payload)
			VALUES ('alert.received', 'platform.alert.received', $1::jsonb)`,
			string(eventPayload))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not queue alert event")
			return
		}
		_, err = tx.Exec(r.Context(), `
			INSERT INTO audit_events (
				organization_id, project_id, actor_type, actor_id,
				action, resource_type, resource_id, request_id, outcome, data
			)
			VALUES ($1::uuid, $2::uuid, 'integration', $3, 'ingest', 'alert', $4, NULLIF($5, ''), 'success', '{}'::jsonb)`,
			identity.OrganizationID, identity.ProjectID, identity.IntegrationID, alertID, r.Header.Get("X-Request-ID"))
		if err != nil {
			writeError(w, http.StatusInternalServerError, "database_error", "Could not record alert audit event")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "database_error", "Could not ingest alert")
		return
	}
	if duplicate {
		writeJSON(w, http.StatusOK, alertAccepted{ID: alertID, Duplicate: true})
		return
	}
	writeJSON(w, http.StatusAccepted, alertAccepted{ID: alertID})
}

func validIdentifier(value string) bool {
	if value == "" || len(value) > 64 {
		return false
	}
	for i, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || (i > 0 && (char == '-' || char == '_' || char == '.')) {
			continue
		}
		return false
	}
	return true
}

func decodeJSON(r *http.Request, value any) error {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain a single JSON value")
		}
		return err
	}
	return nil
}

func writeAuditEvent(
	r *http.Request,
	db *pgxpool.Pool,
	organizationID *string,
	projectID *string,
	action string,
	resourceType string,
	resourceID string,
	outcome string,
) {
	requestID := r.Header.Get("X-Request-ID")
	_, err := db.Exec(r.Context(), `
		INSERT INTO audit_events (
			organization_id, project_id, actor_type, actor_id,
			action, resource_type, resource_id, request_id, outcome, data
		)
		VALUES (
			NULLIF($1, '')::uuid, NULLIF($2, '')::uuid,
			'api_token', 'bootstrap_admin',
			$3, $4, $5, NULLIF($6, ''), $7, '{}'::jsonb
		)`,
		valueOrEmpty(organizationID),
		valueOrEmpty(projectID),
		action,
		resourceType,
		resourceID,
		requestID,
		outcome,
	)
	if err != nil {
		log.Printf("write audit event: %v", err)
	}
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
