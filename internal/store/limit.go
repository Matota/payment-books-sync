package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrPaused means Zoho asked us to slow down, just now or earlier.
var ErrPaused = errors.New("Zoho Books is limiting our calls")

// Limiter spaces out calls to Zoho. The state is in Postgres, so all running
// copies of the service share one limit.
type Limiter struct {
	store *Store
	gap   time.Duration
}

func (s *Store) Limiter(callsPerMinute int) *Limiter {
	return &Limiter{store: s, gap: time.Minute / time.Duration(callsPerMinute)}
}

// Wait reserves the next free slot and sleeps until it starts.
func (l *Limiter) Wait(ctx context.Context) error {
	var wait time.Duration
	err := l.store.pool.QueryRow(ctx, `
		UPDATE api_limits SET next_call_at = greatest(next_call_at, now()) + $1::interval
		WHERE name = 'zoho' AND paused_until <= now()
		RETURNING next_call_at - $1::interval - now()`, l.gap).Scan(&wait)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrPaused
	}
	if err != nil {
		return fmt.Errorf("reserve a call: %w", err)
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// Pause stops all calls for a minute, and for twice as long each time Zoho still
// refuses, up to an hour. That covers both its minute limit and its daily limit.
func (l *Limiter) Pause(ctx context.Context) error {
	_, err := l.store.pool.Exec(ctx, `
		UPDATE api_limits SET
			pause = p.length,
			paused_until = now() + p.length
		FROM (
			SELECT CASE WHEN paused_until > now() - interval '10 minutes'
				THEN least(pause * 2, interval '1 hour') ELSE interval '1 minute' END AS length
			FROM api_limits WHERE name = 'zoho'
		) p
		WHERE name = 'zoho' AND paused_until <= now()`)
	if err != nil {
		return fmt.Errorf("pause calls: %w", err)
	}
	return nil
}

// Paused returns how long the current pause still lasts, or zero.
func (l *Limiter) Paused(ctx context.Context) (time.Duration, error) {
	var left time.Duration
	err := l.store.pool.QueryRow(ctx,
		`SELECT greatest(paused_until - now(), interval '0') FROM api_limits WHERE name = 'zoho'`).Scan(&left)
	if err != nil {
		return 0, fmt.Errorf("read pause: %w", err)
	}
	return left, nil
}
