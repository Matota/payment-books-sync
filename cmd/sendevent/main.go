// Command sendevent posts a signed, made-up Razorpay event to a local server.
package main

import (
	"bytes"
	"crypto/rand"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Matota/payment-books-sync/internal/razorpay"
)

func main() {
	url := flag.String("url", "http://localhost:8080/webhooks/razorpay", "where to send the event")
	secret := flag.String("secret", "local-secret", "webhook secret to sign with")
	eventType := flag.String("event", "payment.captured", "event type")
	id := flag.String("id", "evt_"+rand.Text()[:14], "event ID")
	repeat := flag.Int("repeat", 1, "how many times to send the same event")
	flag.Parse()

	if err := send(*url, *secret, *eventType, *id, *repeat); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func send(url, secret, eventType, id string, repeat int) error {
	body := fmt.Appendf(nil, `{"entity":"event","event":%q,"contains":["payment"],`+
		`"payload":{"payment":{"entity":{"id":"pay_%s","amount":50000,"currency":"INR","status":"captured"}}},"created_at":%d}`,
		eventType, rand.Text()[:14], time.Now().Unix())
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
