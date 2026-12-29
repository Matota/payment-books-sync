package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/store"
)

const (
	maxWebhookBytes = 1 << 20
	// Razorpay gives up after 5 seconds, so fail while it is still listening.
	saveTimeout = 3 * time.Second
)

type EventStore interface {
	SaveEvent(ctx context.Context, event store.Event) (bool, error)
}

// Webhook configures the Razorpay route.
type Webhook struct {
	Secrets []string
	Store   EventStore
	// Stored is called after a new event is saved.
	Stored func()
}

// serve stores a signed event and replies. A reply other than 2xx makes
// Razorpay send the event again, so 200 is only sent once the event is safe.
func (h Webhook) serve(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The signature covers the exact bytes, so check it before parsing.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBytes))
		if err != nil {
			status := http.StatusBadRequest
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				status = http.StatusRequestEntityTooLarge
			}
			writeError(w, status, "could not read the body")
			return
		}
		if !razorpay.SignedByAny(body, r.Header.Get(razorpay.SignatureHeader), h.Secrets) {
			logger.Warn("webhook refused: bad signature")
			writeError(w, http.StatusUnauthorized, "bad signature")
			return
		}

		eventID := r.Header.Get(razorpay.EventIDHeader)
		event, err := razorpay.ParseEvent(body)
		if eventID == "" || err != nil {
			logger.Error("webhook refused: signed but incomplete", "event_id", eventID, "error", err)
			writeError(w, http.StatusBadRequest, "event ID, type or time is missing")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), saveTimeout)
		defer cancel()
		isNew, err := h.Store.SaveEvent(ctx, store.Event{
			ID: eventID, Type: event.Type, OccurredAt: event.OccurredAt, Payload: body,
		})
		if err != nil {
			logger.Error("webhook not stored", "event_id", eventID, "error", err)
			writeError(w, http.StatusInternalServerError, "try again later")
			return
		}

		logger.Info("webhook stored", "event_id", eventID, "event_type", event.Type, "repeat", !isNew)
		if isNew {
			h.Stored()
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
