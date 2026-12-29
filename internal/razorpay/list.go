package razorpay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const pageSize = 100 // the most Razorpay returns at once

// Record is a payment or refund as Razorpay lists it.
type Record struct {
	ID        string
	PaymentID string // set for refunds
	Status    string
	Captured  bool // set for payments
	CreatedAt time.Time
	Raw       json.RawMessage
}

// Payments returns every payment created in this period, and Refunds every refund.
func (c Client) Payments(ctx context.Context, from, to time.Time) ([]Record, error) {
	return c.list(ctx, "payments", from, to)
}

func (c Client) Refunds(ctx context.Context, from, to time.Time) ([]Record, error) {
	return c.list(ctx, "refunds", from, to)
}

func (c Client) list(ctx context.Context, kind string, from, to time.Time) ([]Record, error) {
	var records []Record
	for skip := 0; ; skip += pageSize {
		query := url.Values{
			"from": {strconv.FormatInt(from.Unix(), 10)}, "to": {strconv.FormatInt(to.Unix(), 10)},
			"count": {strconv.Itoa(pageSize)}, "skip": {strconv.Itoa(skip)},
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/v1/"+kind+"?"+query.Encode(), nil)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", kind, err)
		}
		page, err := c.page(request)
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", kind, err)
		}
		for _, raw := range page {
			var item struct {
				ID        string `json:"id"`
				PaymentID string `json:"payment_id"`
				Status    string `json:"status"`
				Captured  bool   `json:"captured"`
				CreatedAt int64  `json:"created_at"`
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				return nil, fmt.Errorf("list %s: %w", kind, err)
			}
			records = append(records, Record{
				ID: item.ID, PaymentID: item.PaymentID, Status: item.Status, Captured: item.Captured,
				CreatedAt: time.Unix(item.CreatedAt, 0).UTC(), Raw: raw,
			})
		}
		if len(page) < pageSize {
			return records, nil
		}
	}
}

func (c Client) page(request *http.Request) ([]json.RawMessage, error) {
	request.SetBasicAuth(c.KeyID, c.KeySecret)
	response, err := httpClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	var body struct {
		Items []json.RawMessage `json:"items"`
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status %d", response.StatusCode)
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		return nil, err
	}
	return body.Items, nil
}
