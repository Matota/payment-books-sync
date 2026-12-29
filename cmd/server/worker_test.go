package main

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"

	"github.com/Matota/payment-books-sync/internal/fakeapis"
	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/store"
	"github.com/Matota/payment-books-sync/internal/zoho"
)

// newBooks gives a test its own fake Zoho Books and Razorpay, and turns workers on.
func newBooks(t *testing.T) (*system, *fakeapis.Server) {
	t.Helper()
	system := newSystem(t)
	fake := fakeapis.New()
	server := httptest.NewServer(fake.Handler())
	t.Cleanup(server.Close)
	system.settings.Workers = 3
	system.settings.QueueWait = time.Second
	system.settings.ZohoCallsPerMinute = 60_000 // the real limit would take half an hour
	system.settings.Razorpay = razorpay.Client{URL: server.URL, KeyID: fakeapis.KeyID, KeySecret: fakeapis.KeySecret}
	system.settings.Zoho = zoho.Settings{
		APIURL: server.URL, AccountsURL: server.URL, ClientID: "local", ClientSecret: "local",
		RefreshToken: fakeapis.RefreshToken, Organization: fakeapis.Organization,
		AccountID: fakeapis.AccountID, PaymentIDField: fakeapis.Field,
	}
	return system, fake
}

func paymentEvent(number int, rupees int) delivery {
	return delivery{
		id: fmt.Sprintf("evt_pay_%d", number),
		body: fmt.Sprintf(`{"event":"payment.captured","created_at":1767205800,"payload":{"payment":{"entity":`+
			`{"id":"pay_%d","order_id":"order_%d","amount":%d,"currency":"INR","captured":true}}}}`, number, number, rupees*100),
	}
}

func refundEvent(number int, rupees int) delivery {
	return delivery{
		id: fmt.Sprintf("evt_rfnd_%d", number),
		body: fmt.Sprintf(`{"event":"refund.processed","created_at":1767205800,"payload":{`+
			`"payment":{"entity":{"id":"pay_%d","amount":100,"currency":"INR","captured":true}},`+
			`"refund":{"entity":{"id":"rfnd_%d","payment_id":"pay_%d","amount":%d,"currency":"INR"}}}}`, number, number, number, rupees*100),
	}
}

func deliver(t *testing.T, address string, event delivery) {
	t.Helper()
	if status, err := post(address, event, secret); err != nil || status != http.StatusOK {
		t.Fatalf("%s: status %d, error %v", event.id, status, err)
	}
}

// waitFor waits until count rows of books_entries match where.
func (s *system) waitFor(t *testing.T, count int, where string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		var got int
		must(t, s.db.QueryRow(t.Context(), "SELECT count(*) FROM books_entries WHERE "+where).Scan(&got))
		if got == count {
			return
		}
		if time.Now().After(deadline) {
			var all string
			must(t, s.db.QueryRow(t.Context(), "SELECT coalesce(string_agg(DISTINCT status || ': ' || reason, E'\n'), '') FROM books_entries").Scan(&all))
			t.Fatalf("%d entries where %s, want %d. Entries:\n%s", got, where, count, all)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *system) reason(t *testing.T, id string) string {
	t.Helper()
	var reason string
	must(t, s.db.QueryRow(t.Context(), "SELECT reason FROM books_entries WHERE razorpay_id = $1", id).Scan(&reason))
	return reason
}

// 400 payments and 100 events that repeat one of them, half under the same event
// ID and half as a copy under a new one, while Zoho fails in every way it can.
func TestFiveHundredEventsWithRepeatsAndFailuresMakeNoDoubleEntries(t *testing.T) {
	system, fake := newBooks(t)
	var calls, lost atomic.Int64
	fake.Fault = func(r *http.Request) fakeapis.Fault {
		number := calls.Add(1)
		switch {
		case r.Method == http.MethodPut && number%5 == 0:
			lost.Add(1)
			return fakeapis.LoseReply
		case number%11 == 0:
			return fakeapis.Down
		}
		return fakeapis.None
	}

	const payments, repeats = 400, 100
	var events []delivery
	for number := range payments {
		fake.AddInvoice(fmt.Sprintf("INV-%d", number), fmt.Sprintf("order_%d", number), 500_00)
		events = append(events, paymentEvent(number, 500))
	}
	for number := range repeats {
		repeat := paymentEvent(number, 500)
		if number%2 == 0 {
			repeat.id += "_copy"
		}
		events = append(events, repeat)
	}
	rand.Shuffle(len(events), func(i, j int) { events[i], events[j] = events[j], events[i] })

	address, stop := start(t, system.settings)
	var senders sync.WaitGroup
	for part := range slices.Chunk(events, len(events)/8+1) {
		senders.Go(func() {
			for _, event := range part {
				if status, err := post(address, event, secret); err != nil || status != http.StatusOK {
					t.Errorf("%s: status %d, error %v", event.id, status, err)
				}
			}
		})
	}
	senders.Wait()

	// Stop in the middle of the work, as a release does.
	stop()
	start(t, system.settings)
	system.waitFor(t, payments, "status = 'recorded'")
	system.waitUntilQueueIsEmpty(t)

	written := map[string]int{}
	for _, payment := range fake.Payments() {
		written[payment.Reference]++
		if payment.Amount != 500_00 || len(payment.Invoices) != 1 || payment.Invoices[0].Amount != 500_00 {
			t.Errorf("%s is wrong: %+v", payment.Reference, payment)
		}
	}
	for number := range payments {
		if id := fmt.Sprintf("pay_%d", number); written[id] != 1 {
			t.Errorf("%s was written %d times, want 1", id, written[id])
		}
	}
	if len(written) != payments {
		t.Errorf("%d payments in the books, want %d", len(written), payments)
	}
	t.Logf("%d calls, %d lost replies after a write", calls.Load(), lost.Load())
}

func (s *system) waitUntilQueueIsEmpty(t *testing.T) {
	t.Helper()
	for range 600 {
		output, err := s.sqs.GetQueueAttributes(t.Context(), &sqs.GetQueueAttributesInput{
			QueueUrl: &s.settings.QueueURL, AttributeNames: []types.QueueAttributeName{types.QueueAttributeNameAll},
		})
		must(t, err)
		if output.Attributes["ApproximateNumberOfMessages"] == "0" && output.Attributes["ApproximateNumberOfMessagesNotVisible"] == "0" &&
			s.count(t, "queued_at IS NULL") == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the queue did not empty")
}

func TestPaymentsThatDoNotMatchGoToReviewAndCanBeReplayed(t *testing.T) {
	system, fake := newBooks(t)
	fake.AddInvoice("INV-1", "order_1", 500_00)
	address, _ := start(t, system.settings)

	deliver(t, address, paymentEvent(1, 450)) // wrong amount
	deliver(t, address, paymentEvent(2, 500)) // no such order
	system.waitFor(t, 2, "status = 'review'")
	if want := "Invoice INV-1 has INR 500.00 left to pay, but the payment is INR 450.00."; system.reason(t, "pay_1") != want {
		t.Errorf("reason = %q, want %q", system.reason(t, "pay_1"), want)
	}
	if len(fake.Payments()) != 0 {
		t.Error("a payment in review was written")
	}

	fake.AddInvoice("INV-2", "order_2", 500_00)
	must(t, manage(t.Context(), &bytes.Buffer{}, system.settings.DatabaseURL, "pay_2"))
	system.waitFor(t, 1, "status = 'recorded' AND razorpay_id = 'pay_2'")

	if err := manage(t.Context(), &bytes.Buffer{}, system.settings.DatabaseURL, "pay_2"); err == nil {
		t.Error("a recorded payment was replayed")
	}
	var list bytes.Buffer
	must(t, manage(t.Context(), &list, system.settings.DatabaseURL, ""))
	if !strings.HasPrefix(list.String(), "review\tpay_1\t") || strings.Contains(list.String(), "pay_2") {
		t.Errorf("review list = %q", list.String())
	}
}

func TestRefunds(t *testing.T) {
	system, fake := newBooks(t)
	fake.AddInvoice("INV-1", "order_1", 500_00)
	system.settings.RetryDelay = time.Second
	address, _ := start(t, system.settings)

	// The refund arrives first and waits for its payment.
	deliver(t, address, refundEvent(1, 200))
	system.waitFor(t, 1, "status = 'waiting' AND razorpay_id = 'rfnd_1'")
	deliver(t, address, paymentEvent(1, 500))

	// The payment is applied in full, so finance must decide.
	system.waitFor(t, 1, "status = 'review' AND razorpay_id = 'rfnd_1'")
	fake.ClearApplied("pay_1")

	// A copy of the payment event must not undo what finance did.
	again := paymentEvent(1, 500)
	again.id = "evt_copy"
	deliver(t, address, again)
	system.waitUntilQueueIsEmpty(t)

	// The reply to the first write is lost. The retry must find the refund.
	var once sync.Once
	fake.Fault = func(r *http.Request) (fault fakeapis.Fault) {
		if r.Method == http.MethodPost {
			once.Do(func() { fault = fakeapis.LoseReply })
		}
		return fault
	}
	must(t, manage(t.Context(), &bytes.Buffer{}, system.settings.DatabaseURL, "rfnd_1"))
	system.waitFor(t, 1, "status = 'recorded' AND razorpay_id = 'rfnd_1'")
	payment := fake.Payments()[0]
	if len(payment.Refunds) != 1 || payment.Refunds[0].Amount != 200_00 || len(payment.Invoices) != 0 {
		t.Errorf("payment = %+v, want one refund of 200.00 and nothing applied", payment)
	}
}

func TestEventThatKeepsFailingEndsInTheDeadLetterQueue(t *testing.T) {
	system, fake := newBooks(t)
	fake.AddInvoice("INV-1", "order_1", 500_00)
	fake.AddInvoice("INV-2", "order_2", 500_00)
	fake.Fault = func(r *http.Request) fakeapis.Fault {
		if r.URL.Query().Get("invoice_number") == "INV-1" {
			return fakeapis.Down
		}
		return fakeapis.None
	}

	name := system.settings.QueueURL[strings.LastIndex(system.settings.QueueURL, "/")+1:]
	dead, err := system.sqs.CreateQueue(t.Context(), &sqs.CreateQueueInput{QueueName: aws.String(name + "_dead")})
	must(t, err)
	jobs, err := system.sqs.CreateQueue(t.Context(), &sqs.CreateQueueInput{
		QueueName: aws.String(name + "_jobs"),
		Attributes: map[string]string{
			"RedrivePolicy": fmt.Sprintf(`{"deadLetterTargetArn":"arn:aws:sqs:elasticmq:000000000000:%s_dead","maxReceiveCount":5}`, name),
		},
	})
	must(t, err)
	system.settings.QueueURL = *jobs.QueueUrl
	t.Cleanup(func() {
		for _, url := range []*string{jobs.QueueUrl, dead.QueueUrl} {
			_, _ = system.sqs.DeleteQueue(context.Background(), &sqs.DeleteQueueInput{QueueUrl: url})
		}
	})

	address, _ := start(t, system.settings)
	deliver(t, address, paymentEvent(1, 500))
	deliver(t, address, paymentEvent(2, 500)) // must not be held up
	system.waitFor(t, 1, "status = 'recorded' AND razorpay_id = 'pay_2'")

	// Short polls, because the local queue does not wake a long one for a moved message.
	var body string
	for deadline := time.Now().Add(40 * time.Second); body == "" && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		received, err := system.sqs.ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{QueueUrl: dead.QueueUrl})
		must(t, err)
		if len(received.Messages) == 1 {
			body = *received.Messages[0].Body
		}
	}
	if body != "evt_pay_1" {
		t.Fatalf("dead-letter queue has %q, want evt_pay_1", body)
	}
	if !strings.Contains(system.reason(t, "pay_1"), "status 503") {
		t.Errorf("reason = %q, want the last error", system.reason(t, "pay_1"))
	}
}

func TestZohoLimitPausesAllCallsAndUsesNoAttempts(t *testing.T) {
	system, fake := newBooks(t)
	fake.AddInvoice("INV-1", "order_1", 500_00)
	fake.AddInvoice("INV-2", "order_2", 500_00)
	var calls atomic.Int64
	var limited atomic.Bool
	limited.Store(true)
	fake.Fault = func(*http.Request) fakeapis.Fault {
		calls.Add(1)
		if limited.Load() {
			return fakeapis.Limited
		}
		return fakeapis.None
	}
	system.settings.Workers = 1
	address, _ := start(t, system.settings)
	deliver(t, address, paymentEvent(1, 500))
	system.waitFor(t, 1, "status = 'waiting' AND reason LIKE '%limiting%'")
	deliver(t, address, paymentEvent(2, 500))
	time.Sleep(500 * time.Millisecond)
	if calls.Load() != 1 {
		t.Errorf("%d calls during the pause, want 1", calls.Load())
	}

	var left time.Duration
	must(t, system.db.QueryRow(t.Context(), "SELECT paused_until - now() FROM api_limits").Scan(&left))
	if left < 50*time.Second || left > time.Minute {
		t.Errorf("paused for another %s, want about a minute", left)
	}

	// Let the pause end twice. The event must still have all its attempts.
	for refused := int64(2); refused <= 3; refused++ {
		must(t, exec(t.Context(), system.db, "UPDATE api_limits SET paused_until = now() - interval '1 hour'"))
		for deadline := time.Now().Add(20 * time.Second); calls.Load() < refused && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
	}
	system.waitUntilWaitingMessagesAreNew(t)
}

// waitUntilWaitingMessagesAreNew checks that no queued message has used an attempt.
func (s *system) waitUntilWaitingMessagesAreNew(t *testing.T) {
	t.Helper()
	for deadline, seen := time.Now().Add(10*time.Second), 0; seen < 2; {
		if time.Now().After(deadline) {
			t.Fatalf("found %d waiting messages, want 2", seen)
		}
		output, err := s.sqs.ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{
			QueueUrl: &s.settings.QueueURL, MaxNumberOfMessages: 10,
			MessageSystemAttributeNames: []types.MessageSystemAttributeName{types.MessageSystemAttributeNameApproximateReceiveCount},
		})
		must(t, err)
		for _, message := range output.Messages {
			seen++
			if count := message.Attributes["ApproximateReceiveCount"]; count != "1" {
				t.Errorf("%s has used attempts: received %s times", *message.Body, count)
			}
		}
	}
}

func TestExpiredTokenIsReplaced(t *testing.T) {
	system, fake := newBooks(t)
	fake.AddInvoice("INV-1", "order_1", 500_00)
	fake.AddInvoice("INV-2", "order_2", 500_00)
	address, _ := start(t, system.settings)
	deliver(t, address, paymentEvent(1, 500))
	system.waitFor(t, 1, "status = 'recorded'")
	fake.EndToken()
	deliver(t, address, paymentEvent(2, 500))
	system.waitFor(t, 2, "status = 'recorded'")
}

func TestTwoCopiesOfTheServiceShareOneLimit(t *testing.T) {
	system := newSystem(t)
	var granted []time.Time
	var mu sync.Mutex
	var callers sync.WaitGroup
	for range 2 {
		copy, err := store.Open(t.Context(), system.settings.DatabaseURL)
		must(t, err)
		defer copy.Close()
		limiter := copy.Limiter(600) // one call every 100 ms
		for range 10 {
			callers.Go(func() {
				if err := limiter.Wait(t.Context()); err != nil {
					t.Error(err)
				}
				mu.Lock()
				defer mu.Unlock()
				granted = append(granted, time.Now())
			})
		}
	}
	callers.Wait()
	slices.SortFunc(granted, time.Time.Compare)
	if took := granted[len(granted)-1].Sub(granted[0]); took < 1800*time.Millisecond || took > 3*time.Second {
		t.Errorf("20 calls took %s, want about 1.9s", took)
	}
}

// SQS hides a message for two minutes once it hands it over, so a stop must not
// drop one on the way.
func TestStoppingLeavesNoMessageHidden(t *testing.T) {
	system, fake := newBooks(t)
	for number := range 300 {
		fake.AddInvoice(fmt.Sprintf("INV-%d", number), fmt.Sprintf("order_%d", number), 500_00)
	}
	for round := range 15 {
		address, stop := start(t, system.settings)
		for number := range 20 {
			deliver(t, address, paymentEvent(round*20+number, 500))
		}
		stop()
		if hidden := system.hidden(t); hidden != "0" {
			t.Fatalf("round %d: %s messages are hidden after the stop", round, hidden)
		}
	}
}

// A request that was left behind at SQS can still take a message, which is then
// hidden for two minutes. The rollback drill found this.
func TestPaymentRightAfterARestartIsNotDelayed(t *testing.T) {
	system, fake := newBooks(t)
	fake.AddInvoice("INV-1", "order_1", 500_00)
	system.settings.QueueWait = 3 * time.Second
	_, stop := start(t, system.settings)
	time.Sleep(300 * time.Millisecond) // the workers now wait for messages
	stop()

	system.settings.Workers = 0 // a message cannot reach the right place by luck
	address, _ := start(t, system.settings)
	deliver(t, address, paymentEvent(1, 500))
	time.Sleep(time.Second)
	if hidden := system.hidden(t); hidden != "0" {
		t.Errorf("%s messages were taken by the stopped service", hidden)
	}
}

func (s *system) hidden(t *testing.T) string {
	t.Helper()
	output, err := s.sqs.GetQueueAttributes(t.Context(), &sqs.GetQueueAttributesInput{
		QueueUrl: &s.settings.QueueURL, AttributeNames: []types.QueueAttributeName{types.QueueAttributeNameAll},
	})
	must(t, err)
	return output.Attributes["ApproximateNumberOfMessagesNotVisible"]
}
