// Package worker takes events from the queue and records them in Zoho Books.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Matota/payment-books-sync/internal/queue"
	"github.com/Matota/payment-books-sync/internal/store"
)

// handleTimeout must be shorter than the queue holds a message.
const handleTimeout = 90 * time.Second

// maxAttempts matches maxReceiveCount in infra/queue.tf and dev/elasticmq.conf.
const maxAttempts = 5

type Worker struct {
	Queue      *queue.Queue
	Limiter    *store.Limiter
	Books      Books
	Logger     *slog.Logger
	RetryDelay time.Duration
}

// Run handles events, count at a time, until ctx is cancelled.
func (w *Worker) Run(ctx context.Context, count int) {
	var workers sync.WaitGroup
	for range count {
		workers.Go(func() {
			for ctx.Err() == nil {
				if err := w.next(ctx); err != nil && ctx.Err() == nil {
					w.Logger.Error("worker cannot continue, will retry", "error", err)
					sleep(ctx, 5*time.Second)
				}
			}
		})
	}
	workers.Wait()
}

func (w *Worker) next(ctx context.Context) error {
	// Taking a message counts as an attempt, so take none during a pause.
	if left, err := w.Limiter.Paused(ctx); err != nil {
		return err
	} else if left > 0 {
		sleep(ctx, min(left, time.Second))
		return nil
	}
	message, ok, err := w.receive(ctx)
	if err != nil || !ok {
		return err
	}

	handleCtx, cancel := context.WithTimeout(ctx, handleTimeout)
	defer cancel()
	failure := w.Books.Handle(handleCtx, message.EventID)

	// The queue must hear the result even if the service is stopping.
	replyCtx, cancelReply := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelReply()
	if failure == nil {
		return w.Queue.Done(replyCtx, message)
	}
	if ctx.Err() != nil {
		return w.Queue.Retry(replyCtx, message, 0)
	}
	if errors.Is(failure, store.ErrPaused) {
		// A daily limit can last for hours, which would use up every attempt.
		// The limit is not this event's fault, so give it a new message.
		w.Logger.Warn("event waits: Zoho is limiting calls", "event_id", message.EventID)
		if err := w.Books.Store.QueueAgain(replyCtx, message.EventID); err != nil {
			return err
		}
		return w.Queue.Done(replyCtx, message)
	}
	delay := Backoff(w.RetryDelay, message.Attempt)
	level := slog.LevelError
	if errors.Is(failure, errTooEarly) {
		level = slog.LevelWarn // expected, and usually solved by the next attempt
	}
	next := "retry in " + delay.String()
	if message.Attempt >= maxAttempts {
		level, next = slog.LevelError, "dead-letter queue"
	}
	w.Logger.Log(ctx, level, "event not handled",
		"event_id", message.EventID, "attempt", message.Attempt, "next", next, "error", failure)
	return w.Queue.Retry(replyCtx, message, delay)
}

// receive lets a request that is under way finish when the service stops.
// Cutting it off could lose a message that SQS is just handing over, and SQS
// would then hide it for two minutes.
func (w *Worker) receive(ctx context.Context) (queue.Message, bool, error) {
	receiveCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() {
		sleep(receiveCtx, time.Second)
		cancel()
	})
	defer stop()
	return w.Queue.Receive(receiveCtx)
}

// Backoff returns how long to wait after a failed attempt: with 30 seconds, it
// is 30 seconds, then 2, 8 and 32 minutes. The queue gives up after the fifth
// attempt, so there is nothing to wait for.
func Backoff(first time.Duration, attempt int) time.Duration {
	if attempt >= maxAttempts {
		return 0
	}
	for range attempt - 1 {
		first *= 4
	}
	return first
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
