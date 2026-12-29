// Command fakeapis runs the stand-in for Zoho Books and Razorpay, with 1,000
// unpaid invoices of 500 rupees: INV-1 for order_1, and so on.
package main

import (
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/Matota/payment-books-sync/internal/fakeapis"
)

func main() {
	fake := fakeapis.New()
	fake.PerMinute = 30 // as in Zoho Books
	for number := 1; number <= 1000; number++ {
		fake.AddInvoice(fmt.Sprintf("INV-%d", number), fmt.Sprintf("order_%d", number), 500_00)
	}
	server := &http.Server{Addr: ":9000", Handler: fake.Handler(), ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
