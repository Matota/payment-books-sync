// Package compare finds payments and refunds that Razorpay has and we never
// heard about, and puts them through the normal path.
package compare

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/store"
)

const (
	startHour = 2                  // in India
	lookBack  = 7 * 24 * time.Hour // refunds can take days to be processed
	settle    = time.Hour          // newer events may still be on their way
)

var india = time.FixedZone("IST", 5*3600+1800)

type Comparison struct {
	Store    *store.Store
	Razorpay razorpay.Client
	Logger   *slog.Logger
	// Found is called after missing events were stored.
	Found func()
}

// Run compares once a night until ctx is cancelled. If the service was off at
// night, it compares when it starts.
func (c Comparison) Run(ctx context.Context) {
	timer := time.NewTicker(10 * time.Minute)
	defer timer.Stop()
	for {
		if _, err := c.IfDue(ctx, time.Now()); err != nil && ctx.Err() == nil {
			c.Logger.Error("nightly comparison failed, will retry", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// IfDue compares if it is after two at night and nobody has done it today.
func (c Comparison) IfDue(ctx context.Context, now time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	today := now.In(india)
	if today.Hour() < startHour {
		return false, nil
	}
	return c.Store.Nightly(ctx, today, func(installed time.Time) error {
		from := now.Add(-lookBack)
		if installed.After(from) {
			from = installed
		}
		return c.compare(ctx, from, now.Add(-settle))
	})
}

func (c Comparison) compare(ctx context.Context, from, to time.Time) error {
	if !from.Before(to) {
		return nil
	}
	payments, err := c.Razorpay.Payments(ctx, from, to)
	if err != nil {
		return err
	}
	captured, uncaptured := map[string]razorpay.Record{}, map[string]bool{}
	for _, payment := range payments {
		if payment.Captured {
			captured[payment.ID] = payment
		} else {
			uncaptured[payment.ID] = true
		}
	}
	refunds, err := c.Razorpay.Refunds(ctx, from, to)
	if err != nil {
		return err
	}
	processed := map[string]razorpay.Record{}
	for _, refund := range refunds {
		// Money that was never captured was never in the books either.
		if refund.Status == "processed" && !uncaptured[refund.PaymentID] {
			processed[refund.ID] = refund
		}
	}

	missing := 0
	// Report what was stored even if a later step fails, because the next try
	// already knows these.
	defer func() {
		if missing == 0 {
			return
		}
		c.Found()
		// An error on purpose: it raises the alarm. The items are safe, but
		// something is wrong with the webhooks.
		c.Logger.Error("webhooks were missing, added by the nightly comparison", "count", missing)
	}()
	for _, group := range []struct {
		eventType, kind string
		records         map[string]razorpay.Record
	}{
		{"payment.captured", "payment", captured},
		{"refund.processed", "refund", processed},
	} {
		added, err := c.add(ctx, group.eventType, group.kind, group.records)
		missing += added
		if err != nil {
			return err
		}
	}
	c.Logger.Info("nightly comparison done", "payments", len(captured), "refunds", len(processed), "missing", missing)
	return nil
}

// add stores an event for each record we do not know, as if Razorpay had sent
// it, and returns how many it stored.
func (c Comparison) add(ctx context.Context, eventType, kind string, records map[string]razorpay.Record) (int, error) {
	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	unknown, err := c.Store.Unknown(ctx, eventType, ids)
	if err != nil {
		return 0, err
	}
	for stored, id := range unknown {
		record := records[id]
		body, err := json.Marshal(map[string]any{
			"event":      eventType,
			"created_at": record.CreatedAt.Unix(),
			"payload":    map[string]any{kind: map[string]any{"entity": record.Raw}},
		})
		if err != nil {
			return stored, fmt.Errorf("build event: %w", err)
		}
		// The ID makes a second run harmless.
		if _, err := c.Store.SaveEvent(ctx, store.Event{
			ID: "nightly_" + id, Type: eventType, OccurredAt: record.CreatedAt, Payload: body,
		}); err != nil {
			return stored, err
		}
		c.Logger.Warn("webhook never arrived", "id", id)
	}
	return len(unknown), nil
}
