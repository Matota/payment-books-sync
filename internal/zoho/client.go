// Package zoho writes payments and refunds to Zoho Books.
package zoho

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Matota/payment-books-sync/internal/store"
)

type Settings struct {
	APIURL       string // https://www.zohoapis.in for accounts in India
	AccountsURL  string // https://accounts.zoho.in for accounts in India
	ClientID     string
	ClientSecret string
	RefreshToken string
	Organization string
	AccountID    string // the Zoho Books account that Razorpay money goes in and out of
	// PaymentIDField is the API name of a payment custom field that refuses duplicates.
	PaymentIDField string
}

// Limiter controls when calls may be made.
type Limiter interface {
	Wait(ctx context.Context) error
	Pause(ctx context.Context) error
}

type Client struct {
	settings Settings
	limiter  Limiter
	http     *http.Client

	mu      sync.Mutex
	token   string
	expires time.Time
}

func New(settings Settings, limiter Limiter) *Client {
	return &Client{settings: settings, limiter: limiter, http: &http.Client{Timeout: 20 * time.Second}}
}

// RejectedError means Zoho understood the request and refused it, so sending it
// again will not help.
type RejectedError struct {
	Code    int
	Message string
}

func (e *RejectedError) Error() string {
	return fmt.Sprintf("Zoho Books refused: %s (code %d)", e.Message, e.Code)
}

type Invoice struct {
	ID         string `json:"invoice_id"`
	Number     string `json:"invoice_number"`
	CustomerID string `json:"customer_id"`
	Currency   string `json:"currency_code"`
	Balance    Paise  `json:"balance"` // still to be paid
}

// Invoices returns the invoices with exactly this number.
func (c *Client) Invoices(ctx context.Context, number string) ([]Invoice, error) {
	var body struct {
		Invoices []Invoice `json:"invoices"`
	}
	err := c.call(ctx, http.MethodGet, "/invoices", url.Values{"invoice_number": {number}}, nil, nil, &body)
	if err != nil {
		return nil, fmt.Errorf("find invoice: %w", err)
	}
	var exact []Invoice
	for _, invoice := range body.Invoices {
		if invoice.Number == number {
			exact = append(exact, invoice)
		}
	}
	return exact, nil
}

type Payment struct {
	RazorpayID string
	InvoiceID  string
	CustomerID string
	Amount     Paise
	Date       time.Time
}

// RecordPayment writes a payment and returns its Zoho ID. Zoho finds an earlier
// copy by the Razorpay ID and updates it, so this is safe to repeat.
func (c *Client) RecordPayment(ctx context.Context, payment Payment) (string, error) {
	headers := map[string]string{
		"X-Unique-Identifier-Key":   c.settings.PaymentIDField,
		"X-Unique-Identifier-Value": payment.RazorpayID,
		"X-Upsert":                  "true",
	}
	request := map[string]any{
		"customer_id":      payment.CustomerID,
		"payment_mode":     "Razorpay",
		"amount":           payment.Amount,
		"date":             date(payment.Date),
		"reference_number": payment.RazorpayID,
		"account_id":       c.settings.AccountID,
		"invoices":         []any{map[string]any{"invoice_id": payment.InvoiceID, "amount_applied": payment.Amount}},
		"custom_fields":    []any{map[string]any{"api_name": c.settings.PaymentIDField, "value": payment.RazorpayID}},
	}
	var body struct {
		Payment struct {
			ID string `json:"payment_id"`
		} `json:"payment"`
	}
	if err := c.call(ctx, http.MethodPut, "/customerpayments", nil, headers, request, &body); err != nil {
		return "", fmt.Errorf("record payment: %w", err)
	}
	if body.Payment.ID == "" {
		return "", errors.New("record payment: Zoho Books sent no payment ID")
	}
	return body.Payment.ID, nil
}

// Unapplied returns the part of a payment that is not applied to an invoice and
// not refunded. Zoho only allows refunds from this part.
func (c *Client) Unapplied(ctx context.Context, paymentID string) (Paise, error) {
	var body struct {
		Payment struct {
			Amount   Paise `json:"amount"`
			Refunded Paise `json:"amount_refunded"`
			Invoices []struct {
				Applied Paise `json:"amount_applied"`
			} `json:"invoices"`
		} `json:"payment"`
	}
	if err := c.call(ctx, http.MethodGet, "/customerpayments/"+url.PathEscape(paymentID), nil, nil, nil, &body); err != nil {
		return 0, fmt.Errorf("read payment: %w", err)
	}
	left := body.Payment.Amount - body.Payment.Refunded
	for _, invoice := range body.Payment.Invoices {
		left -= invoice.Applied
	}
	return left, nil
}

// FindRefund returns the Zoho ID of the refund with this Razorpay ID, or "".
func (c *Client) FindRefund(ctx context.Context, paymentID, razorpayRefundID string) (string, error) {
	var body struct {
		Refunds []struct {
			ID        string `json:"payment_refund_id"`
			Reference string `json:"reference_number"`
		} `json:"payment_refunds"`
	}
	if err := c.call(ctx, http.MethodGet, "/customerpayments/"+url.PathEscape(paymentID)+"/refunds", nil, nil, nil, &body); err != nil {
		return "", fmt.Errorf("list refunds: %w", err)
	}
	for _, refund := range body.Refunds {
		if refund.Reference == razorpayRefundID {
			return refund.ID, nil
		}
	}
	return "", nil
}

type Refund struct {
	RazorpayID string
	PaymentID  string // Zoho's ID
	Amount     Paise
	Date       time.Time
}

// RecordRefund writes a refund. Zoho has no unique key here, so call FindRefund
// first, while holding the payment's lock.
func (c *Client) RecordRefund(ctx context.Context, refund Refund) error {
	request := map[string]any{
		"date":             date(refund.Date),
		"refund_mode":      "Razorpay",
		"reference_number": refund.RazorpayID,
		"amount":           refund.Amount,
		"from_account_id":  c.settings.AccountID,
	}
	if err := c.call(ctx, http.MethodPost, "/customerpayments/"+url.PathEscape(refund.PaymentID)+"/refunds", nil, nil, request, nil); err != nil {
		return fmt.Errorf("record refund: %w", err)
	}
	return nil
}

// The books are kept in Indian time.
var india = time.FixedZone("IST", 5*3600+1800)

func date(t time.Time) string { return t.In(india).Format(time.DateOnly) }

func (c *Client) call(ctx context.Context, method, path string, query url.Values, headers map[string]string, input, output any) error {
	var sent []byte
	if input != nil {
		var err error
		if sent, err = json.Marshal(input); err != nil {
			return err
		}
	}
	if query == nil {
		query = url.Values{}
	}
	query.Set("organization_id", c.settings.Organization)
	address := c.settings.APIURL + "/books/v3" + path + "?" + query.Encode()

	for attempt := 1; ; attempt++ {
		token, err := c.accessToken(ctx)
		if err != nil {
			return err
		}
		if err := c.limiter.Wait(ctx); err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, method, address, bytes.NewReader(sent))
		if err != nil {
			return err
		}
		request.Header.Set("Authorization", "Zoho-oauthtoken "+token)
		request.Header.Set("Content-Type", "application/json")
		for name, value := range headers {
			request.Header.Set(name, value)
		}
		status, received, err := c.send(request)
		if err != nil {
			return err
		}

		if status == http.StatusUnauthorized && attempt == 1 {
			c.forget(token) // it may have been revoked early, so try once with a new one
			continue
		}
		if status == http.StatusTooManyRequests {
			if err := c.limiter.Pause(ctx); err != nil {
				return err
			}
			return store.ErrPaused
		}
		var result struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(received, &result); err != nil {
			return fmt.Errorf("Zoho Books: status %d without JSON", status)
		}
		switch {
		case status < 300 && result.Code == 0:
			if output == nil {
				return nil
			}
			return json.Unmarshal(received, output)
		case status >= 500 || status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusRequestTimeout:
			return fmt.Errorf("Zoho Books: status %d: %s (code %d)", status, result.Message, result.Code)
		default:
			return &RejectedError{Code: result.Code, Message: result.Message}
		}
	}
}

func (c *Client) send(request *http.Request) (int, []byte, error) {
	response, err := c.http.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 5<<20))
	return response.StatusCode, body, err
}

// accessToken returns the current token, or gets a new one just before it expires.
func (c *Client) accessToken(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Now().Before(c.expires) {
		return c.token, nil
	}
	// In the body, because addresses end up in logs and error messages.
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {c.settings.ClientID},
		"client_secret": {c.settings.ClientSecret},
		"refresh_token": {c.settings.RefreshToken},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.settings.AccountsURL+"/oauth/v2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", fmt.Errorf("sign in to Zoho: %w", err)
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	status, received, err := c.send(request)
	if err != nil {
		return "", fmt.Errorf("sign in to Zoho: %w", err)
	}
	var body struct {
		Token     string `json:"access_token"`
		ExpiresIn int    `json:"expires_in"`
		Error     string `json:"error"`
	}
	// Do not trust the status alone: check that a token came back.
	if err := json.Unmarshal(received, &body); err != nil || body.Token == "" {
		return "", fmt.Errorf("sign in to Zoho: status %d: %s", status, body.Error)
	}
	c.token = body.Token
	c.expires = time.Now().Add(time.Duration(body.ExpiresIn)*time.Second - time.Minute)
	return c.token, nil
}

func (c *Client) forget(token string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token == token {
		c.token = ""
	}
}
