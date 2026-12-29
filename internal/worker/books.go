package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/store"
	"github.com/Matota/payment-books-sync/internal/zoho"
)

var errTooEarly = errors.New("the refund's payment is not recorded yet")

// Books decides what each event means for the books.
type Books struct {
	Store    *store.Store
	Razorpay razorpay.Client
	Zoho     *zoho.Client
	Logger   *slog.Logger
}

// Handle records the event's payment or refund, or puts it in review. It returns
// an error only if trying again can help.
func (b Books) Handle(ctx context.Context, eventID string) error {
	event, err := b.Store.Event(ctx, eventID)
	if err != nil {
		return err
	}
	switch event.Type {
	case "payment.captured":
		payment, err := razorpay.ParsePayment(event.Payload)
		if err != nil {
			return err
		}
		return b.once(ctx, event, payment.ID, payment.ID, func(entry *store.Entry) error {
			return b.payment(ctx, event, payment, entry)
		})
	case "refund.processed":
		refund, payment, err := razorpay.ParseRefund(event.Payload)
		if err != nil {
			return err
		}
		if payment.ID != "" && !payment.Captured {
			// Razorpay returned money that was never collected, so the books never had it.
			b.Logger.Info("refund ignored: payment was not captured", "refund_id", refund.ID)
			return nil
		}
		return b.once(ctx, event, refund.ID, refund.PaymentID, func(entry *store.Entry) error {
			return b.refund(ctx, event, refund, entry)
		})
	default:
		return nil
	}
}

// once runs decide unless this payment or refund is already finished, and saves
// what decide did to the entry. Only one worker at a time gets past the lock.
func (b Books) once(ctx context.Context, event store.Event, id, paymentID string, decide func(*store.Entry) error) error {
	unlock, err := b.Store.LockPayment(ctx, paymentID)
	if err != nil {
		return err
	}
	defer unlock()

	entry, found, err := b.Store.Entry(ctx, id)
	if err != nil {
		return err
	}
	// Do not repeat a finished write, even though Zoho would accept it. Finance
	// may have edited the entry since, and a repeat would undo that.
	if found && entry.Status != store.Waiting {
		return nil
	}
	entry.RazorpayID, entry.EventID, entry.Status, entry.Reason = id, event.ID, store.Waiting, ""

	failure := decide(&entry)
	if failure != nil {
		entry.Reason = failure.Error()
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := b.Store.SaveEntry(saveCtx, entry); err != nil {
		return errors.Join(failure, err)
	}
	switch entry.Status {
	case store.Recorded:
		b.Logger.Info("recorded in Zoho Books", "id", id, "event_id", event.ID)
	case store.Review:
		b.Logger.Warn("needs review", "id", id, "event_id", event.ID, "reason", entry.Reason)
	}
	return failure
}

func (b Books) payment(ctx context.Context, event store.Event, payment razorpay.Payment, entry *store.Entry) error {
	// After an earlier attempt the invoice may already be paid by this very
	// payment, so do not match again: send the same request.
	if entry.InvoiceID == "" {
		invoice, reason, err := b.match(ctx, payment)
		if err != nil {
			return err
		}
		if reason != "" {
			review(entry, reason)
			return nil
		}
		entry.InvoiceID, entry.CustomerID = invoice.ID, invoice.CustomerID
		if err := b.Store.SaveEntry(ctx, *entry); err != nil {
			return err
		}
	}

	id, err := b.Zoho.RecordPayment(ctx, zoho.Payment{
		RazorpayID: payment.ID, InvoiceID: entry.InvoiceID, CustomerID: entry.CustomerID,
		Amount: zoho.Paise(payment.Amount), Date: event.OccurredAt,
	})
	var rejected *zoho.RejectedError
	if errors.As(err, &rejected) {
		entry.InvoiceID, entry.CustomerID = "", "" // match again when it is replayed
		review(entry, rejected.Error())
		return nil
	}
	if err != nil {
		return err
	}
	entry.Status, entry.BooksID = store.Recorded, id
	return nil
}

// match finds the invoice a payment is for, or the reason a person must look.
func (b Books) match(ctx context.Context, payment razorpay.Payment) (zoho.Invoice, string, error) {
	none := zoho.Invoice{}
	if payment.Currency != "INR" {
		return none, "The payment is in " + payment.Currency + ". Only INR is supported.", nil
	}
	if payment.OrderID == "" {
		return none, "The payment has no Razorpay order, so there is no invoice number.", nil
	}
	receipt, err := b.Razorpay.OrderReceipt(ctx, payment.OrderID)
	if errors.Is(err, razorpay.ErrNoOrder) {
		return none, err.Error() + ".", nil
	}
	if err != nil {
		return none, "", err
	}
	if receipt == "" {
		return none, "The Razorpay order has no receipt, so there is no invoice number.", nil
	}
	invoices, err := b.Zoho.Invoices(ctx, receipt)
	var rejected *zoho.RejectedError
	if errors.As(err, &rejected) {
		return none, rejected.Error(), nil
	}
	if err != nil {
		return none, "", err
	}
	if len(invoices) != 1 {
		return none, fmt.Sprintf("Zoho Books has %d invoices with number %s.", len(invoices), receipt), nil
	}
	invoice, paid := invoices[0], zoho.Paise(payment.Amount)
	if invoice.Currency != payment.Currency || invoice.Balance != paid {
		return none, fmt.Sprintf("Invoice %s has %s %s left to pay, but the payment is INR %s.",
			receipt, invoice.Currency, invoice.Balance, paid), nil
	}
	return invoice, "", nil
}

func (b Books) refund(ctx context.Context, event store.Event, refund razorpay.Refund, entry *store.Entry) error {
	payment, found, err := b.Store.Entry(ctx, refund.PaymentID)
	if err != nil {
		return err
	}
	switch {
	case found && payment.Status == store.Review:
		review(entry, "Its payment "+refund.PaymentID+" is in review. Finish that first, then try this again.")
		return nil
	case found && payment.Status == store.ByHand:
		review(entry, "Its payment "+refund.PaymentID+" was finished by hand. Record this refund by hand too.")
		return nil
	case !found || payment.Status != store.Recorded:
		return errTooEarly
	}

	err = b.recordRefund(ctx, event, refund, payment.BooksID, entry)
	var rejected *zoho.RejectedError
	if errors.As(err, &rejected) {
		review(entry, rejected.Error())
		return nil
	}
	return err
}

func (b Books) recordRefund(ctx context.Context, event store.Event, refund razorpay.Refund, paymentID string, entry *store.Entry) error {
	// An earlier attempt may have saved it without us hearing back.
	id, err := b.Zoho.FindRefund(ctx, paymentID, refund.ID)
	if err != nil {
		return err
	}
	if id != "" {
		entry.Status, entry.BooksID = store.Recorded, id
		return nil
	}
	amount := zoho.Paise(refund.Amount)
	unapplied, err := b.Zoho.Unapplied(ctx, paymentID)
	if err != nil {
		return err
	}
	if unapplied < amount {
		// Whether to reopen the invoice or issue a credit note affects tax, so
		// it is not ours to decide.
		review(entry, fmt.Sprintf("Refund of INR %s, but only %s of the payment is not applied to an invoice. "+
			"Clear the applied amount in Zoho Books and try this again, or issue a credit note by hand.", amount, unapplied))
		return nil
	}
	if err := b.Zoho.RecordRefund(ctx, zoho.Refund{
		RazorpayID: refund.ID, PaymentID: paymentID, Amount: amount, Date: event.OccurredAt,
	}); err != nil {
		return err
	}
	entry.Status = store.Recorded
	return nil
}

func review(entry *store.Entry, reason string) {
	entry.Status, entry.Reason = store.Review, reason
}
