// Package store keeps webhook events in Postgres.
package store

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Any fixed number works; it stops two starting tasks from migrating at once.
const migrationLock = 7_201_944

// markTimeout limits how long marking sent events can delay a shutdown.
const markTimeout = 5 * time.Second

type Store struct {
	pool *pgxpool.Pool
}

type Event struct {
	ID         string
	Type       string
	OccurredAt time.Time
	Payload    []byte
}

// Open connects to the database and applies new migrations.
func Open(ctx context.Context, url string) (*Store, error) {
	settings, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	// Each worker holds one connection as a lock and uses a second one. The
	// default can be four, which would leave workers waiting for each other.
	settings.MaxConns = 12
	pool, err := pgxpool.NewWithConfig(ctx, settings)
	if err != nil {
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	store := &Store{pool: pool}
	if err := store.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return store, nil
}

func (s *Store) Close() { s.pool.Close() }

func (s *Store) migrate(ctx context.Context) error {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, migrationLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY)`); err != nil {
			return err
		}
		for _, file := range files {
			result, err := tx.Exec(ctx, `INSERT INTO schema_migrations (name) VALUES ($1) ON CONFLICT DO NOTHING`, file.Name())
			if err != nil {
				return err
			}
			if result.RowsAffected() == 0 {
				continue
			}
			sql, err := migrations.ReadFile("migrations/" + file.Name())
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, string(sql)); err != nil {
				return fmt.Errorf("%s: %w", file.Name(), err)
			}
		}
		return nil
	})
}

// SaveEvent stores an event once. It returns false if the ID was already stored.
func (s *Store) SaveEvent(ctx context.Context, event Event) (bool, error) {
	result, err := s.pool.Exec(ctx, `
		INSERT INTO webhook_events (event_id, event_type, occurred_at, payload)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (event_id) DO NOTHING`,
		event.ID, event.Type, event.OccurredAt, string(event.Payload))
	if err != nil {
		return false, fmt.Errorf("save event: %w", err)
	}
	return result.RowsAffected() == 1, nil
}

// QueueEvents passes up to limit events that were never queued to send, and
// marks the ones it returns as queued. It returns how many were marked.
//
// If the service stops after send and before the commit, those events are sent
// again later. Consumers must therefore accept repeats.
func (s *Store) QueueEvents(ctx context.Context, limit int, send func(context.Context, []string) ([]string, error)) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("queue events: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // does nothing after a commit

	// SKIP LOCKED lets several tasks work without sending the same events.
	rows, err := tx.Query(ctx, `
		SELECT event_id FROM webhook_events
		WHERE queued_at IS NULL
		ORDER BY received_at
		LIMIT $1
		FOR UPDATE SKIP LOCKED`, limit)
	if err != nil {
		return 0, fmt.Errorf("queue events: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return 0, fmt.Errorf("queue events: %w", err)
	}
	if len(ids) == 0 {
		return 0, nil
	}

	sent, sendErr := send(ctx, ids) // an error may come with some events sent
	if len(sent) == 0 {
		return 0, sendErr
	}
	// Events that were sent must be marked, even if ctx ended during the send.
	markCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), markTimeout)
	defer cancel()
	_, err = tx.Exec(markCtx, `UPDATE webhook_events SET queued_at = now() WHERE event_id = ANY($1)`, sent)
	if err == nil {
		err = tx.Commit(markCtx)
	}
	if err != nil {
		return 0, fmt.Errorf("queue events: %w", errors.Join(err, sendErr))
	}
	return len(sent), sendErr
}
