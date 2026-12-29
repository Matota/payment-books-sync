// Package fakeapis imitates the parts of Zoho Books and Razorpay that the
// service uses, for local runs and tests. It follows their public documentation
// and has not been compared with a real account.
package fakeapis

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Matota/payment-books-sync/internal/zoho"
)

const (
	KeyID        = "rzp_test_local"
	KeySecret    = "local"
	Organization = "60000000001"
	AccountID    = "acc_razorpay"
	RefreshToken = "local-refresh-token"
	Field        = "cf_razorpay_payment_id"
)

// Fault is something that goes wrong with one call.
type Fault int

const (
	None      Fault = iota
	Down            // fails without doing anything
	LoseReply       // does the work, then fails
	Limited         // refuses because of too many calls
)

type invoice struct {
	ID       string     `json:"invoice_id"`
	Number   string     `json:"invoice_number"`
	Customer string     `json:"customer_id"`
	Currency string     `json:"currency_code"`
	Total    zoho.Paise `json:"total"`
	Balance  zoho.Paise `json:"balance"`
}

type applied struct {
	Invoice string     `json:"invoice_id"`
	Amount  zoho.Paise `json:"amount_applied"`
}

type Refund struct {
	ID        string     `json:"payment_refund_id"`
	Reference string     `json:"reference_number"`
	Amount    zoho.Paise `json:"amount"`
	Date      string     `json:"date"`
	Account   string     `json:"from_account_id"`
}

type Payment struct {
	ID        string     `json:"payment_id"`
	Customer  string     `json:"customer_id"`
	Reference string     `json:"reference_number"`
	Amount    zoho.Paise `json:"amount"`
	Date      string     `json:"date"`
	Mode      string     `json:"payment_mode"`
	Account   string     `json:"account_id"`
	Refunded  zoho.Paise `json:"amount_refunded"`
	Invoices  []applied  `json:"invoices"`
	Refunds   []Refund   `json:"-"`
	unique    string
}

type Server struct {
	// PerMinute is Zoho's limit. Zero means none.
	PerMinute int
	// Fault, if set, picks what goes wrong with a Zoho call.
	Fault func(r *http.Request) Fault

	mu       sync.Mutex
	invoices []*invoice
	orders   map[string]string
	payments []*Payment
	calls    []time.Time
	nextID   int
	tokens   int
	records  map[string][]map[string]any
}

func New() *Server {
	return &Server{orders: map[string]string{}, records: map[string][]map[string]any{}}
}

// AddRecord makes Razorpay list a payment or refund, without sending an event.
func (s *Server) AddRecord(kind string, record map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[kind] = append(s.records[kind], record)
}

func (s *Server) list(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if id, secret, _ := r.BasicAuth(); id != KeyID || secret != KeySecret {
			reply(w, 401, map[string]any{"error": map[string]string{"description": "The api key provided is invalid"}})
			return
		}
		number := func(name string) int64 {
			value, _ := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
			return value
		}
		found := []map[string]any{}
		for _, record := range s.records[kind] {
			if at := record["created_at"].(int64); at >= number("from") && at <= number("to") {
				found = append(found, record)
			}
		}
		first := min(int(number("skip")), len(found))
		last := min(first+int(min(number("count"), 100)), len(found))
		reply(w, 200, map[string]any{"entity": "collection", "count": last - first, "items": found[first:last]})
	}
}

// AddInvoice adds an unpaid invoice and the Razorpay order that names it.
func (s *Server) AddInvoice(number, orderID string, total zoho.Paise) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invoices = append(s.invoices, &invoice{
		ID: s.id(), Number: number, Customer: "customer_1", Currency: "INR", Total: total, Balance: total,
	})
	s.orders[orderID] = number
}

// Payments returns a copy of what was written.
func (s *Server) Payments() []Payment {
	s.mu.Lock()
	defer s.mu.Unlock()
	var payments []Payment
	for _, payment := range s.payments {
		payments = append(payments, *payment)
	}
	return payments
}

// ClearApplied does what finance does in Zoho Books before refunding a payment.
func (s *Server) ClearApplied(razorpayID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, payment := range s.payments {
		if payment.unique == razorpayID {
			s.unapply(payment)
		}
	}
}

// EndToken makes Zoho refuse the token that is in use.
func (s *Server) EndToken() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens++
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/orders/{id}", s.order)
	mux.HandleFunc("GET /v1/payments", s.list("payment"))
	mux.HandleFunc("GET /v1/refunds", s.list("refund"))
	mux.HandleFunc("POST /oauth/v2/token", s.signIn)
	mux.HandleFunc("GET /books/v3/invoices", s.zoho(s.findInvoices))
	mux.HandleFunc("PUT /books/v3/customerpayments", s.zoho(s.upsertPayment))
	mux.HandleFunc("GET /books/v3/customerpayments/{id}", s.zoho(s.readPayment))
	mux.HandleFunc("GET /books/v3/customerpayments/{id}/refunds", s.zoho(s.listRefunds))
	mux.HandleFunc("POST /books/v3/customerpayments/{id}/refunds", s.zoho(s.refund))
	// Not part of Zoho: shows what was written.
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		reply(w, 200, map[string]any{"payments": s.Payments()})
	})
	return mux
}

func (s *Server) order(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, secret, _ := r.BasicAuth(); id != KeyID || secret != KeySecret {
		reply(w, 401, map[string]any{"error": map[string]string{"code": "BAD_REQUEST_ERROR", "description": "The api key provided is invalid"}})
		return
	}
	receipt, ok := s.orders[r.PathValue("id")]
	if !ok {
		reply(w, 400, map[string]any{"error": map[string]string{"code": "BAD_REQUEST_ERROR", "description": "The id provided does not exist"}})
		return
	}
	reply(w, 200, map[string]any{"id": r.PathValue("id"), "entity": "order", "receipt": receipt})
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.PostFormValue("grant_type") != "refresh_token" || r.PostFormValue("refresh_token") != RefreshToken {
		reply(w, 200, map[string]string{"error": "invalid_code"})
		return
	}
	reply(w, 200, map[string]any{"access_token": s.token(), "token_type": "Bearer", "expires_in": 3600})
}

func (s *Server) token() string { return fmt.Sprintf("local-token-%d", s.tokens) }

type answer struct {
	status int
	body   map[string]any
}

func refuse(status, code int, message string) answer {
	return answer{status, map[string]any{"code": code, "message": message}}
}

func (s *Server) zoho(handle func(*http.Request) answer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		result := func() answer {
			now := time.Now()
			s.calls = slices.DeleteFunc(s.calls, func(call time.Time) bool { return now.Sub(call) >= time.Minute })
			fault := None
			if s.Fault != nil {
				fault = s.Fault(r)
			}
			if fault == Limited || s.PerMinute > 0 && len(s.calls) >= s.PerMinute {
				return refuse(429, 44, "You have exceeded the maximum number of requests per minute.")
			}
			s.calls = append(s.calls, now)
			if r.Header.Get("Authorization") != "Zoho-oauthtoken "+s.token() {
				return refuse(401, 57, "You are not authorized to perform this operation")
			}
			if r.URL.Query().Get("organization_id") != Organization {
				return refuse(400, 6041, "This user is not associated with the organization.")
			}
			if fault == Down {
				return refuse(503, 1, "Service unavailable")
			}
			result := handle(r)
			if fault == LoseReply {
				return refuse(502, 1, "Bad gateway")
			}
			return result
		}()
		if _, ok := result.body["code"]; !ok {
			result.body["code"] = 0
			result.body["message"] = "success"
		}
		reply(w, result.status, result.body)
	}
}

func (s *Server) findInvoices(r *http.Request) answer {
	found := []*invoice{}
	for _, invoice := range s.invoices {
		if strings.Contains(invoice.Number, r.URL.Query().Get("invoice_number")) {
			found = append(found, invoice)
		}
	}
	return answer{200, map[string]any{"invoices": found}}
}

func (s *Server) upsertPayment(r *http.Request) answer {
	key, unique := r.Header.Get("X-Unique-Identifier-Key"), r.Header.Get("X-Unique-Identifier-Value")
	if key != Field || unique == "" {
		return refuse(400, 2, "Invalid unique identifier")
	}
	var wanted Payment
	if err := json.NewDecoder(r.Body).Decode(&wanted); err != nil {
		return refuse(400, 2, "Invalid JSON")
	}
	if wanted.Account != AccountID {
		return refuse(400, 2, "Invalid account")
	}
	var payment *Payment
	for _, existing := range s.payments {
		if existing.unique == unique {
			payment = existing
		}
	}
	isNew := payment == nil
	if isNew {
		if r.Header.Get("X-Upsert") != "true" {
			return refuse(404, 1002, "Payment does not exist.")
		}
		payment = &Payment{ID: s.id(), unique: unique}
	}

	// An update replaces what the payment was applied to.
	before := payment.Invoices
	s.unapply(payment)
	for _, line := range wanted.Invoices {
		if invoice := s.invoice(line.Invoice); invoice == nil || invoice.Balance < line.Amount {
			s.apply(payment, before)
			return refuse(400, 24016, "The amount entered is more than the balance due for the selected invoices.")
		}
	}
	s.apply(payment, wanted.Invoices)
	payment.Customer, payment.Reference, payment.Amount = wanted.Customer, wanted.Reference, wanted.Amount
	payment.Date, payment.Mode, payment.Account = wanted.Date, wanted.Mode, wanted.Account
	if isNew {
		s.payments = append(s.payments, payment)
	}
	return answer{200, map[string]any{"payment": payment}}
}

func (s *Server) readPayment(r *http.Request) answer {
	payment := s.payment(r)
	if payment == nil {
		return refuse(404, 1002, "Payment does not exist.")
	}
	return answer{200, map[string]any{"payment": payment}}
}

func (s *Server) listRefunds(r *http.Request) answer {
	payment := s.payment(r)
	if payment == nil {
		return refuse(404, 1002, "Payment does not exist.")
	}
	return answer{200, map[string]any{"payment_refunds": payment.Refunds}}
}

func (s *Server) refund(r *http.Request) answer {
	payment := s.payment(r)
	if payment == nil {
		return refuse(404, 1002, "Payment does not exist.")
	}
	var refund Refund
	if err := json.NewDecoder(r.Body).Decode(&refund); err != nil || refund.Account != AccountID || refund.Date == "" {
		return refuse(400, 2, "Invalid refund")
	}
	excess := payment.Amount - payment.Refunded
	for _, line := range payment.Invoices {
		excess -= line.Amount
	}
	if refund.Amount > excess {
		return refuse(400, 24027, "The refund is more than the excess amount.")
	}
	refund.ID = s.id()
	payment.Refunds = append(payment.Refunds, refund)
	payment.Refunded += refund.Amount
	return answer{201, map[string]any{"payment_refund": refund}}
}

func (s *Server) apply(payment *Payment, lines []applied) {
	for _, line := range lines {
		s.invoice(line.Invoice).Balance -= line.Amount
	}
	payment.Invoices = lines
}

func (s *Server) unapply(payment *Payment) {
	for _, line := range payment.Invoices {
		s.invoice(line.Invoice).Balance += line.Amount
	}
	payment.Invoices = nil
}

func (s *Server) invoice(id string) *invoice {
	for _, invoice := range s.invoices {
		if invoice.ID == id {
			return invoice
		}
	}
	return nil
}

func (s *Server) payment(r *http.Request) *Payment {
	for _, payment := range s.payments {
		if payment.ID == r.PathValue("id") {
			return payment
		}
	}
	return nil
}

func (s *Server) id() string {
	s.nextID++
	return fmt.Sprintf("46000000%05d", s.nextID)
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
