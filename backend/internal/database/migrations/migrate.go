package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"sort"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed *.sql
var files embed.FS

func Apply(ctx context.Context, db *pgxpool.Pool) error {
	if _, err := db.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`); err != nil {
		return fmt.Errorf("create migration table: %w", err)
	}

	if err := baselineLegacySchema(ctx, db); err != nil {
		return err
	}
	migrationFiles, err := fs.Glob(files, "*.sql")
	if err != nil {
		return fmt.Errorf("list embedded migrations: %w", err)
	}
	sort.Strings(migrationFiles)

	for _, name := range migrationFiles {
		var applied bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, name).Scan(&applied); err != nil {
			return fmt.Errorf("check migration %s: %w", name, err)
		}
		if applied {
			continue
		}

		script, err := files.ReadFile(name)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", name, err)
		}
		tx, err := db.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, string(script), pgx.QueryExecModeSimpleProtocol); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("execute migration %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record migration %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit migration %s: %w", name, err)
		}
		log.Printf("applied database migration %s", name)
	}
	return nil
}

func baselineLegacySchema(ctx context.Context, db *pgxpool.Pool) error {
	var migrationCount int
	if err := db.QueryRow(ctx, `SELECT COUNT(*) FROM schema_migrations`).Scan(&migrationCount); err != nil {
		return fmt.Errorf("read migration history: %w", err)
	}
	if migrationCount != 0 {
		return nil
	}

	var organizationsExist bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('public.organizations') IS NOT NULL`).Scan(&organizationsExist); err != nil {
		return fmt.Errorf("detect existing schema: %w", err)
	}
	if !organizationsExist {
		return nil
	}

	if _, err := db.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ('001_initial.sql') ON CONFLICT DO NOTHING`); err != nil {
		return fmt.Errorf("baseline initial schema: %w", err)
	}

	var apiTokensExist bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('public.api_tokens') IS NOT NULL`).Scan(&apiTokensExist); err != nil {
		return fmt.Errorf("detect existing API token schema: %w", err)
	}
	if apiTokensExist {
		if _, err := db.Exec(ctx, `INSERT INTO schema_migrations(version) VALUES ('002_api_tokens.sql') ON CONFLICT DO NOTHING`); err != nil {
			return fmt.Errorf("baseline API token schema: %w", err)
		}
	}
	log.Printf("recorded existing database schema as migration baseline")
	return nil
}
