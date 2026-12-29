package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

type Status string

const (
	Waiting  Status = "waiting"  // not finished, will be tried again
	Recorded Status = "recorded" // in Zoho Books
	Review   Status = "review"   // a person must decide
)

// Entry is what we know about one payment or refund.
type Entry struct {
	RazorpayID string
	EventID    string
	Status     Status
	Reason     string
	InvoiceID  string
	CustomerID string
	BooksID    string
}

// Event returns a stored event.
func (s *Store) Event(ctx context.Context, id string) (Event, error) {
	event := Event{ID: id}
	err := s.pool.QueryRow(ctx, `SELECT event_type, occurred_at, payload::text FROM webhook_events WHERE event_id = $1`, id).
		Scan(&event.Type, &event.OccurredAt, &event.Payload)
	if err != nil {
		return Event{}, fmt.Errorf("load event: %w", err)
	}
	return event, nil
}

// LockPayment waits until no other worker handles this payment or its refunds.
// The caller must call the returned function when done.
func (s *Store) LockPayment(ctx context.Context, paymentID string) (func(), error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("lock payment: %w", err)
	}
	// Closing the connection releases the lock, whatever state it is in.
	unlock := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, paymentID); err != nil {
			_ = conn.Conn().Close(ctx)
		}
		conn.Release()
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtextextended($1, 0))`, paymentID); err != nil {
		_ = conn.Conn().Close(ctx)
		conn.Release()
		return nil, fmt.Errorf("lock payment: %w", err)
	}
	return unlock, nil
}

// Entry returns the entry for a payment or refund, and whether there is one.
func (s *Store) Entry(ctx context.Context, razorpayID string) (Entry, bool, error) {
	entry := Entry{RazorpayID: razorpayID}
	err := s.pool.QueryRow(ctx, `
		SELECT event_id, status, reason, invoice_id, customer_id, books_id
		FROM books_entries WHERE razorpay_id = $1`, razorpayID).
		Scan(&entry.EventID, &entry.Status, &entry.Reason, &entry.InvoiceID, &entry.CustomerID, &entry.BooksID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Entry{}, false, nil
	}
	if err != nil {
		return Entry{}, false, fmt.Errorf("load entry: %w", err)
	}
	return entry, true, nil
}

func (s *Store) SaveEntry(ctx context.Context, entry Entry) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO books_entries (razorpay_id, event_id, status, reason, invoice_id, customer_id, books_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (razorpay_id) DO UPDATE SET
			event_id = excluded.event_id, status = excluded.status, reason = excluded.reason,
			invoice_id = excluded.invoice_id, customer_id = excluded.customer_id,
			books_id = excluded.books_id, updated_at = now()`,
		entry.RazorpayID, entry.EventID, entry.Status, entry.Reason, entry.InvoiceID, entry.CustomerID, entry.BooksID)
	if err != nil {
		return fmt.Errorf("save entry: %w", err)
	}
	return nil
}

// QueueAgain makes the dispatcher send a new message for an event.
func (s *Store) QueueAgain(ctx context.Context, eventID string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE webhook_events SET queued_at = NULL WHERE event_id = $1`, eventID); err != nil {
		return fmt.Errorf("queue again: %w", err)
	}
	return nil
}

// Unfinished returns what is in review or still waiting, oldest first.
func (s *Store) Unfinished(ctx context.Context) ([]Entry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT razorpay_id, event_id, status, reason, invoice_id, customer_id, books_id
		FROM books_entries WHERE status <> 'recorded' ORDER BY updated_at`)
	if err != nil {
		return nil, fmt.Errorf("list entries: %w", err)
	}
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
	if err != nil {
		return nil, fmt.Errorf("list entries: %w", err)
	}
	return entries, nil
}

// Replay queues an unfinished payment or refund again. It refuses one that is
// already recorded, because writing it again could undo edits made in Zoho Books.
func (s *Store) Replay(ctx context.Context, razorpayID string) error {
	result, err := s.pool.Exec(ctx, `
		WITH entry AS (
			UPDATE books_entries SET status = 'waiting', updated_at = now()
			WHERE razorpay_id = $1 AND status <> 'recorded'
			RETURNING event_id
		)
		UPDATE webhook_events SET queued_at = NULL WHERE event_id IN (SELECT event_id FROM entry)`, razorpayID)
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	if result.RowsAffected() == 0 {
		return fmt.Errorf("replay: %s is unknown or already recorded", razorpayID)
	}
	return nil
}
