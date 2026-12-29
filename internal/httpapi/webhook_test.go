package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/store"
)

const (
	testSecret = "test-secret"
	validBody  = `{"event":"payment.captured","created_at":1767000000}`
)

type fakeStore struct {
	err   error
	saved []store.Event
}

func (f *fakeStore) SaveEvent(_ context.Context, event store.Event) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.saved = append(f.saved, event)
	return true, nil
}

func TestWebhookReplies(t *testing.T) {
	tests := []struct {
		name, body, eventID, secret string
		storeErr                    error
		status, saved               int
	}{
		{"valid", validBody, "evt_1", testSecret, nil, http.StatusOK, 1},
		{"forged", validBody, "evt_1", "guess", nil, http.StatusUnauthorized, 0},
		{"no event ID", validBody, "", testSecret, nil, http.StatusBadRequest, 0},
		{"not an event", `{}`, "evt_1", testSecret, nil, http.StatusBadRequest, 0},
		{"too large", strings.Repeat(" ", maxWebhookBytes+1), "evt_1", testSecret, nil, http.StatusRequestEntityTooLarge, 0},
		{"database down, so Razorpay must retry", validBody, "evt_1", testSecret, errors.New("down"), http.StatusInternalServerError, 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			events := &fakeStore{err: test.storeErr}
			woken := 0
			handler := New(slog.New(slog.DiscardHandler), "test", Webhook{
				Secrets: []string{testSecret}, Store: events, Stored: func() { woken++ },
			})
			request := httptest.NewRequest(http.MethodPost, "/webhooks/razorpay", strings.NewReader(test.body))
			request.Header.Set(razorpay.SignatureHeader, razorpay.Sign([]byte(test.body), test.secret))
			request.Header.Set(razorpay.EventIDHeader, test.eventID)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)

			if response.Code != test.status {
				t.Errorf("status = %d, want %d", response.Code, test.status)
			}
			if len(events.saved) != test.saved || woken != test.saved {
				t.Errorf("saved %d and woke %d times, want %d", len(events.saved), woken, test.saved)
			}
		})
	}
}
