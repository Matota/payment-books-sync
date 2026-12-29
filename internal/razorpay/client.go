package razorpay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrNoOrder means the order cannot be read, now or later.
var ErrNoOrder = errors.New("Razorpay has no such order, or it is older than 180 days")

type Client struct {
	URL       string
	KeyID     string
	KeySecret string
}

var httpClient = &http.Client{Timeout: 15 * time.Second}

// OrderReceipt returns the merchant's own reference for an order.
func (c Client) OrderReceipt(ctx context.Context, orderID string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL+"/v1/orders/"+url.PathEscape(orderID), nil)
	if err != nil {
		return "", fmt.Errorf("read order: %w", err)
	}
	request.SetBasicAuth(c.KeyID, c.KeySecret)
	response, err := httpClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("read order: %w", err)
	}
	defer response.Body.Close()

	var body struct {
		Receipt string `json:"receipt"`
		Error   struct {
			Description string `json:"description"`
		} `json:"error"`
	}
	decodeErr := json.NewDecoder(response.Body).Decode(&body)
	if response.StatusCode == http.StatusOK && decodeErr == nil {
		return body.Receipt, nil
	}
	// Razorpay also answers 400 for a wrong key, which is ours to fix, so the
	// description decides.
	for _, final := range []string{"does not exist", "not a valid id", "older than 180 days"} {
		if response.StatusCode == http.StatusBadRequest && strings.Contains(body.Error.Description, final) {
			return "", ErrNoOrder
		}
	}
	return "", fmt.Errorf("read order: status %d: %s", response.StatusCode, body.Error.Description)
}
