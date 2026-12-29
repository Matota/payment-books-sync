package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Nightly runs compare once for each day, whichever copy of the service gets
// there first. If compare fails, the day stays open and the next call tries
// again. It returns false if there was nothing to do.
func (s *Store) Nightly(ctx context.Context, day time.Time, compare func(installed time.Time) error) (bool, error) {
	ran := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Another copy that is comparing holds this row until it finishes.
		result, err := tx.Exec(ctx, `
			INSERT INTO nightly_comparisons (day) VALUES ($1::date) ON CONFLICT DO NOTHING`, day.Format(time.DateOnly))
		if err != nil || result.RowsAffected() == 0 {
			return err
		}
		var installed time.Time
		if err := tx.QueryRow(ctx, `SELECT min(finished_at) FROM nightly_comparisons`).Scan(&installed); err != nil {
			return err
		}
		ran = true
		return compare(installed)
	})
	if err != nil {
		return false, fmt.Errorf("nightly comparison: %w", err)
	}
	return ran, nil
}

// Unknown returns which of these payments or refunds we never had an event for.
func (s *Store) Unknown(ctx context.Context, eventType string, ids []string) ([]string, error) {
	kind := map[string]string{"payment.captured": "payment", "refund.processed": "refund"}[eventType]
	if kind == "" {
		return nil, errors.New("find unknown: unexpected event type " + eventType)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM unnest($1::text[]) AS id
		WHERE id NOT IN (
			SELECT payload #>> ARRAY['payload', $2, 'entity', 'id'] FROM webhook_events
			WHERE event_type = $3 AND payload #>> ARRAY['payload', $2, 'entity', 'id'] IS NOT NULL
		)`, ids, kind, eventType)
	if err != nil {
		return nil, fmt.Errorf("find unknown: %w", err)
	}
	unknown, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("find unknown: %w", err)
	}
	return unknown, nil
}
