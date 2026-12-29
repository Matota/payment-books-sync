// Package razorpay checks and reads Razorpay webhooks.
package razorpay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	SignatureHeader = "X-Razorpay-Signature"
	EventIDHeader   = "X-Razorpay-Event-Id"
)

// Sign returns the signature Razorpay sends for a body.
func Sign(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignedByAny reports whether the signature matches the body for one of the
// secrets. After a secret is changed, Razorpay still signs its retries of
// earlier events with the old one, so both must work for a day.
func SignedByAny(body []byte, signature string, secrets []string) bool {
	valid := false
	for _, secret := range secrets {
		if hmac.Equal([]byte(Sign(body, secret)), []byte(signature)) {
			valid = true
		}
	}
	return valid
}

// Event is the part of a webhook that every event type has.
type Event struct {
	Type       string
	OccurredAt time.Time
}

// ParseEvent reads the common fields of a webhook body.
func ParseEvent(body []byte) (Event, error) {
	var envelope struct {
		Event     string `json:"event"`
		CreatedAt int64  `json:"created_at"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return Event{}, fmt.Errorf("read webhook: %w", err)
	}
	if envelope.Event == "" || envelope.CreatedAt <= 0 {
		return Event{}, errors.New("webhook has no event type or time")
	}
	return Event{Type: envelope.Event, OccurredAt: time.Unix(envelope.CreatedAt, 0).UTC()}, nil
}
