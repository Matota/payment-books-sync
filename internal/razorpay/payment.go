package razorpay

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Payment and Refund amounts are in paise.
type Payment struct {
	ID       string `json:"id"`
	OrderID  string `json:"order_id"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Captured bool   `json:"captured"`
}

type Refund struct {
	ID        string `json:"id"`
	PaymentID string `json:"payment_id"`
	Amount    int64  `json:"amount"`
	Currency  string `json:"currency"`
}

type payload struct {
	Payload struct {
		Payment struct {
			Entity Payment `json:"entity"`
		} `json:"payment"`
		Refund struct {
			Entity Refund `json:"entity"`
		} `json:"refund"`
	} `json:"payload"`
}

// ParsePayment reads the payment in a payment event.
func ParsePayment(body []byte) (Payment, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return Payment{}, fmt.Errorf("read payment: %w", err)
	}
	payment := p.Payload.Payment.Entity
	if payment.ID == "" || payment.Amount <= 0 || payment.Currency == "" {
		return Payment{}, errors.New("read payment: ID, amount or currency is missing")
	}
	return payment, nil
}

// ParseRefund reads the refund in a refund event, and the payment it belongs to.
func ParseRefund(body []byte) (Refund, Payment, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return Refund{}, Payment{}, fmt.Errorf("read refund: %w", err)
	}
	refund := p.Payload.Refund.Entity
	if refund.ID == "" || refund.PaymentID == "" || refund.Amount <= 0 || refund.Currency == "" {
		return Refund{}, Payment{}, errors.New("read refund: ID, payment, amount or currency is missing")
	}
	return refund, p.Payload.Payment.Entity, nil
}
