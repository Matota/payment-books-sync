package main

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/jackc/pgx/v5"

	"github.com/Matota/payment-books-sync/internal/config"
	"github.com/Matota/payment-books-sync/internal/razorpay"
	"github.com/Matota/payment-books-sync/internal/store"
)

// These tests run the real server against the database and queue in compose.yaml.
const (
	databaseURL = "postgres://app:local@127.0.0.1:5433/%s"
	queueAPI    = "http://127.0.0.1:9324"
	secret      = "test-secret"
)

type system struct {
	settings config.Config
	db       *pgx.Conn
	sqs      *sqs.Client
}

// newSystem gives each test its own empty database and queue.
func newSystem(t *testing.T) *system {
	t.Helper()
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, fmt.Sprintf(databaseURL, "app"))
	if err != nil {
		if os.Getenv("REQUIRE_SERVICES") == "" {
			t.Skip("needs the local database and queue; run make test")
		}
		t.Fatal(err)
	}
	defer admin.Close(ctx)

	name := "test_" + strings.ToLower(cryptorand.Text())
	must(t, exec(ctx, admin, "CREATE DATABASE "+name))
	url := fmt.Sprintf(databaseURL, name)
	db, err := pgx.Connect(ctx, url)
	must(t, err)

	t.Setenv("AWS_ENDPOINT_URL_SQS", queueAPI)
	t.Setenv("AWS_REGION", "ap-south-1")
	t.Setenv("AWS_ACCESS_KEY_ID", "local")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "local")
	awsSettings, err := awsconfig.LoadDefaultConfig(ctx)
	must(t, err)
	client := sqs.NewFromConfig(awsSettings)
	created, err := client.CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: &name})
	must(t, err)

	t.Cleanup(func() {
		ctx := context.Background()
		db.Close(ctx)
		_, _ = client.DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: created.QueueUrl})
		if admin, err := pgx.Connect(ctx, fmt.Sprintf(databaseURL, "app")); err == nil {
			_ = exec(ctx, admin, "DROP DATABASE "+name+" WITH (FORCE)")
			admin.Close(ctx)
		}
	})
	return &system{
		// No workers, so that tests can look at the queue. See worker_test.go.
		settings: config.Config{DatabaseURL: url, QueueURL: *created.QueueUrl, WebhookSecrets: []string{secret}, ZohoCallsPerMinute: 28},
		db:       db, sqs: client,
	}
}

// start runs the server and returns its address and a function that stops it.
func start(t *testing.T, settings config.Config) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, slog.New(slog.DiscardHandler), listener, settings) }()

	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("server did not stop cleanly: %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Error("server did not stop")
			}
		})
	}
	t.Cleanup(stop)
	return "http://" + listener.Addr().String(), stop
}

type delivery struct{ id, eventType, body string }

func post(address string, event delivery, signingSecret string) (int, error) {
	request, err := http.NewRequest(http.MethodPost, address+"/webhooks/razorpay", bytes.NewBufferString(event.body))
	if err != nil {
		return 0, err
	}
	request.Header.Set(razorpay.EventIDHeader, event.id)
	request.Header.Set(razorpay.SignatureHeader, razorpay.Sign([]byte(event.body), signingSecret))
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	return response.StatusCode, nil
}

func newEvent(eventType string, number int) delivery {
	return delivery{
		id:        fmt.Sprintf("evt_%s_%d", eventType, number),
		eventType: eventType,
		body: fmt.Sprintf(`{"event":%q,"payload":{"payment":{"entity":{"id":"pay_%d"}}},"created_at":%d}`,
			eventType, number, 1767000000+number),
	}
}

// receive reads the queue until it has the wanted number of different events.
func (s *system) receive(t *testing.T, want int) map[string]int {
	t.Helper()
	seen := map[string]int{}
	deadline := time.Now().Add(15 * time.Second)
	for len(seen) < want && time.Now().Before(deadline) {
		output, err := s.sqs.ReceiveMessage(t.Context(), &sqs.ReceiveMessageInput{
			QueueUrl: &s.settings.QueueURL, MaxNumberOfMessages: 10, WaitTimeSeconds: 1,
		})
		must(t, err)
		for _, message := range output.Messages {
			seen[aws.ToString(message.Body)]++
		}
	}
	return seen
}

func (s *system) count(t *testing.T, where string) int {
	t.Helper()
	var count int
	must(t, s.db.QueryRow(t.Context(), "SELECT count(*) FROM webhook_events WHERE "+where).Scan(&count))
	return count
}

func TestRepeatedAndReorderedEventsAreStoredAndQueuedOnce(t *testing.T) {
	system := newSystem(t)
	address, _ := start(t, system.settings)

	var events, deliveries []delivery
	for number := range 40 {
		for _, eventType := range []string{"payment.authorized", "payment.captured", "refund.processed"} {
			events = append(events, newEvent(eventType, number))
		}
	}
	for range 3 {
		deliveries = append(deliveries, events...)
	}
	rand.Shuffle(len(deliveries), func(i, j int) { deliveries[i], deliveries[j] = deliveries[j], deliveries[i] })

	work := make(chan delivery)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for event := range work {
				if status, err := post(address, event, secret); err != nil || status != http.StatusOK {
					t.Errorf("%s: status %d, error %v", event.id, status, err)
				}
			}
		})
	}
	for _, event := range deliveries {
		work <- event
	}
	close(work)
	workers.Wait()

	if stored := system.count(t, "true"); stored != len(events) {
		t.Errorf("stored %d events, want %d", stored, len(events))
	}
	queued := system.receive(t, len(events))
	for _, event := range events {
		if queued[event.id] != 1 {
			t.Errorf("%s was queued %d times, want 1", event.id, queued[event.id])
		}
	}
}

func TestEventsSentAsTheServiceStopsAreMarkedAsQueued(t *testing.T) {
	system := newSystem(t)
	events, err := store.Open(t.Context(), system.settings.DatabaseURL)
	must(t, err)
	defer events.Close()
	_, err = events.SaveEvent(t.Context(), store.Event{ID: "evt_1", Type: "payment.captured", OccurredAt: time.Now(), Payload: []byte("{}")})
	must(t, err)

	ctx, stop := context.WithCancel(t.Context())
	queued, err := events.QueueEvents(ctx, 10, func(_ context.Context, ids []string) ([]string, error) {
		stop()
		return ids, nil
	})
	if queued != 1 || err != nil {
		t.Errorf("queued %d, error %v; want 1 and no error", queued, err)
	}
	if waiting := system.count(t, "queued_at IS NULL"); waiting != 0 {
		t.Errorf("%d events would be sent again, want 0", waiting)
	}
}

func TestForgedEventIsRefusedAndNotStored(t *testing.T) {
	system := newSystem(t)
	address, _ := start(t, system.settings)

	status, err := post(address, newEvent("payment.captured", 1), "a-guess")
	must(t, err)
	if status != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", status)
	}
	if stored := system.count(t, "true"); stored != 0 {
		t.Errorf("stored %d events, want 0", stored)
	}
}

func TestEventsStoredWhileTheQueueIsDownAreSentAfterARestart(t *testing.T) {
	system := newSystem(t)
	broken := system.settings
	broken.QueueURL += "-missing"
	address, stop := start(t, broken)

	const total = 25 // more than one batch
	for number := range total {
		status, err := post(address, newEvent("payment.captured", number), secret)
		must(t, err)
		if status != http.StatusOK {
			t.Fatalf("status = %d, want 200 even though the queue is down", status)
		}
	}
	if waiting := system.count(t, "queued_at IS NULL"); waiting != total {
		t.Fatalf("%d events waiting, want %d", waiting, total)
	}
	stop()

	start(t, system.settings)
	if queued := system.receive(t, total); len(queued) != total {
		t.Errorf("queued %d events after the restart, want %d", len(queued), total)
	}
}

func TestServerIsHealthyThenStopsWhenAsked(t *testing.T) {
	address, stop := start(t, newSystem(t).settings)
	var err error
	for range 50 { // the database is set up before the server answers
		if err = checkHealth(address + "/healthz"); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	must(t, err)

	stop()
	if err := checkHealth(address + "/healthz"); err == nil {
		t.Error("health check passed against a stopped server")
	}
}

func exec(ctx context.Context, db *pgx.Conn, sql string) error {
	_, err := db.Exec(ctx, sql)
	return err
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
