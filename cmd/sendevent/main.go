// Command sendevent posts a signed, made-up Razorpay event to a local server.
package main

import (
	"bytes"
	"crypto/rand"
	"flag"
	"fmt"
	mathrand "math/rand/v2"
	"net/http"
	"os"
	"time"

	"github.com/Matota/payment-books-sync/internal/razorpay"
)

func main() {
	url := flag.String("url", "http://localhost:8080/webhooks/razorpay", "where to send the event")
	secret := flag.String("secret", "local-secret", "webhook secret to sign with")
	id := flag.String("id", "evt_"+rand.Text()[:14], "event ID")
	repeat := flag.Int("repeat", 1, "how many times to send the same event")
	payment := flag.String("payment", "pay_"+rand.Text()[:14], "payment ID")
	invoice := flag.Int("invoice", 1+mathrand.IntN(1000), "which made-up invoice is paid, 1 to 1000")
	rupees := flag.Int("rupees", 500, "amount; each made-up invoice is for 500")
	refund := flag.Bool("refund", false, "send a refund of -payment instead of a payment")
	flag.Parse()

	eventType := "payment.captured"
	entities := fmt.Sprintf(`"payment":{"entity":{"id":%q,"order_id":"order_%d","amount":%d,"currency":"INR","status":"captured","captured":true}}`,
		*payment, *invoice, *rupees*100)
	if *refund {
		eventType = "refund.processed"
		entities += fmt.Sprintf(`,"refund":{"entity":{"id":"rfnd_%s","payment_id":%q,"amount":%d,"currency":"INR","status":"processed"}}`,
			rand.Text()[:14], *payment, *rupees*100)
	}
	body := fmt.Appendf(nil, `{"entity":"event","event":%q,"payload":{%s},"created_at":%d}`, eventType, entities, time.Now().Unix())

	fmt.Println(eventType, *payment, fmt.Sprintf("INV-%d", *invoice))
	if err := send(*url, *secret, *id, body, *repeat); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func send(url, secret, id string, body []byte, repeat int) error {
	client := http.Client{Timeout: 5 * time.Second}
	for range repeat {
		request, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set(razorpay.SignatureHeader, razorpay.Sign(body, secret))
		request.Header.Set(razorpay.EventIDHeader, id)
		response, err := client.Do(request)
		if err != nil {
			return err
		}
		response.Body.Close()
		fmt.Println(id, response.Status)
	}
	return nil
}
