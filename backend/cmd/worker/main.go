package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
)

const (
	streamName = "PLATFORM_EVENTS"
	batchSize  = 25
)

type outboxEvent struct {
	ID      string
	Subject string
	Payload []byte
}

func main() {
	natsURL := env("NATS_URL", nats.DefaultURL)
	databaseURL := env("DATABASE_URL", "postgres://project:project@localhost:5432/project_one?sslmode=disable")
	agentConfig := agentWorkerConfig{
		apiURL:       env("API_URL", "http://localhost:8080"),
		aiRuntimeURL: env("AI_RUNTIME_URL", "http://localhost:8081"),
		adminToken:   os.Getenv("ADMIN_API_TOKEN"),
		runtimeToken: os.Getenv("AGENT_RUNTIME_TOKEN"),
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		log.Fatalf("create database pool: %v", err)
	}
	defer db.Close()

	connection, err := nats.Connect(
		natsURL,
		nats.RetryOnFailedConnect(true),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(2*time.Second),
	)
	if err != nil {
		log.Fatalf("connect to NATS: %v", err)
	}
	defer connection.Close()

	js, err := connection.JetStream()
	if err != nil {
		log.Fatalf("create JetStream context: %v", err)
	}
	if err := ensureStream(js); err != nil {
		log.Fatalf("ensure JetStream stream: %v", err)
	}

	log.Printf("outbox publisher running; NATS=%s", natsURL)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		if err := publishOutbox(ctx, db, js); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("publish outbox batch: %v", err)
		}
		if processed, err := processOneAgentRun(ctx, db, agentConfig); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("process agent run: %v", err)
		} else if processed {
			continue
		}
		select {
		case <-ctx.Done():
			log.Printf("worker stopped")
			return
		case <-ticker.C:
		}
	}
}

func ensureStream(js nats.JetStreamContext) error {
	if _, err := js.StreamInfo(streamName); err == nil {
		return nil
	}
	_, err := js.AddStream(&nats.StreamConfig{
		Name:      streamName,
		Subjects:  []string{"platform.>"},
		Storage:   nats.FileStorage,
		Retention: nats.LimitsPolicy,
	})
	return err
}

func publishOutbox(ctx context.Context, db *pgxpool.Pool, js nats.JetStreamContext) error {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx, `
		SELECT id::text, subject, payload
		FROM event_outbox
		WHERE published_at IS NULL AND available_at <= NOW()
		ORDER BY created_at
		LIMIT $1
		FOR UPDATE SKIP LOCKED`, batchSize)
	if err != nil {
		return err
	}
	events := make([]outboxEvent, 0, batchSize)
	for rows.Next() {
		var event outboxEvent
		if err := rows.Scan(&event.ID, &event.Subject, &event.Payload); err != nil {
			rows.Close()
			return err
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	for _, event := range events {
		message := &nats.Msg{
			Subject: event.Subject,
			Data:    event.Payload,
			Header:  nats.Header{},
		}
		message.Header.Set(nats.MsgIdHdr, event.ID)
		publishCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, publishErr := js.PublishMsg(message, nats.Context(publishCtx))
		cancel()

		if publishErr != nil {
			if _, err := tx.Exec(ctx, `
				UPDATE event_outbox
				SET attempts = attempts + 1,
				    last_error = $2,
				    available_at = NOW() + (LEAST(POWER(2, attempts), 300) * INTERVAL '1 second')
				WHERE id = $1::uuid`, event.ID, publishErr.Error()); err != nil {
				return err
			}
			continue
		}
		if _, err := tx.Exec(ctx, `
			UPDATE event_outbox
			SET published_at = NOW(), last_error = NULL
			WHERE id = $1::uuid`, event.ID); err != nil {
			return err
		}
	}

	return tx.Commit(ctx)
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
