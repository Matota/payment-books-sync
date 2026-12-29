// Command server runs the payment-books-sync HTTP service.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/Matota/payment-books-sync/internal/compare"
	"github.com/Matota/payment-books-sync/internal/config"
	"github.com/Matota/payment-books-sync/internal/httpapi"
	"github.com/Matota/payment-books-sync/internal/outbox"
	"github.com/Matota/payment-books-sync/internal/queue"
	"github.com/Matota/payment-books-sync/internal/reviewpage"
	"github.com/Matota/payment-books-sync/internal/signin"
	"github.com/Matota/payment-books-sync/internal/store"
	"github.com/Matota/payment-books-sync/internal/worker"
	"github.com/Matota/payment-books-sync/internal/zoho"
)

// version is the git commit, set at build time with -ldflags.
var version = "dev"

const (
	shutdownTimeout = 20 * time.Second
	sweepInterval   = 5 * time.Second
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "check a running server and exit; used by the container health check")
	list := flag.Bool("review", false, "list payments and refunds that are not in Zoho Books yet, and exit")
	replay := flag.String("replay", "", "try this payment or refund ID again, and exit")
	flag.Parse()

	if *healthcheck {
		if err := checkHealth("http://127.0.0.1:" + config.Port() + "/healthz"); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if *list || *replay != "" {
		if err := manage(context.Background(), os.Stdout, os.Getenv("DATABASE_URL"), *replay); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("version", version)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	settings, err := config.Load()
	if err != nil {
		logger.Error("settings are incomplete", "error", err)
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", ":"+settings.Port)
	if err != nil {
		logger.Error("cannot listen", "error", err)
		os.Exit(1)
	}
	if err := run(ctx, logger, listener, settings); err != nil {
		logger.Error("server failed", "error", err)
		os.Exit(1)
	}
}

// run serves until ctx is cancelled, then lets requests in progress finish.
func run(ctx context.Context, logger *slog.Logger, listener net.Listener, settings config.Config) error {
	events, err := store.Open(ctx, settings.DatabaseURL)
	if err != nil {
		return err
	}
	defer events.Close()
	jobs, err := queue.New(ctx, settings.QueueURL)
	if err != nil {
		return err
	}

	dispatcher := outbox.New(events, jobs, logger, queue.MaxBatch, sweepInterval)
	limiter := events.Limiter(settings.ZohoCallsPerMinute)
	books := &worker.Worker{
		Queue: jobs, Limiter: limiter, Logger: logger, RetryDelay: settings.RetryDelay, QueueWait: settings.QueueWait,
		Books: worker.Books{Store: events, Razorpay: settings.Razorpay, Zoho: zoho.New(settings.Zoho, limiter), Logger: logger},
	}
	backgroundCtx, stopBackground := context.WithCancel(context.Background())
	var background sync.WaitGroup
	background.Go(func() { dispatcher.Run(backgroundCtx) })
	background.Go(func() { books.Run(backgroundCtx, settings.Workers) })
	// Runs before events.Close, so neither uses a closed database.
	defer background.Wait()
	defer stopBackground()

	comparison := compare.Comparison{Store: events, Razorpay: settings.Razorpay, Logger: logger, Found: dispatcher.Wake}
	background.Go(func() { comparison.Run(backgroundCtx) })

	webhook := httpapi.Webhook{Secrets: settings.WebhookSecrets, Store: events, Stored: dispatcher.Wake}
	review := reviewpage.Page{Store: events, SignIn: signin.New(settings.SignIn, logger), PublicURL: settings.SignIn.PublicURL, Logger: logger, Replayed: dispatcher.Wake}
	server := &http.Server{
		Handler:           httpapi.New(logger, version, webhook, review.Routes),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	logger.Info("server started", "address", listener.Addr().String())

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	logger.Info("server stopping")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shut down: %w", err)
	}
	if err := <-failed; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// manage replays one payment or refund if an ID is given, and otherwise lists
// everything unfinished.
func manage(ctx context.Context, out io.Writer, databaseURL, replayID string) error {
	events, err := store.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer events.Close()
	if replayID != "" {
		if err := events.Replay(ctx, replayID, "command line"); err != nil {
			return err
		}
		fmt.Fprintln(out, replayID, "is queued. The running service will try it again.")
		return nil
	}
	items, err := events.Items(ctx, 1000, store.Waiting, store.Review)
	if err != nil {
		return err
	}
	for _, item := range items {
		fmt.Fprintf(out, "%s\t%s\t%s\n", item.Status, item.RazorpayID, item.Reason)
	}
	return nil
}

func checkHealth(url string) error {
	client := http.Client{Timeout: 2 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: status %d", response.StatusCode)
	}
	return nil
}
