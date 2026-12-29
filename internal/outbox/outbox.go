// Package outbox moves stored events to the queue.
package outbox

import (
	"context"
	"log/slog"
	"time"
)

type Store interface {
	QueueEvents(ctx context.Context, limit int, send func(context.Context, []string) ([]string, error)) (int, error)
}

type Sender interface {
	Send(ctx context.Context, eventIDs []string) ([]string, error)
}

// Dispatcher sends stored events to the queue. It wakes as soon as an event is
// stored, and sweeps on a timer for events that an outage or a crash left behind.
type Dispatcher struct {
	store     Store
	sender    Sender
	logger    *slog.Logger
	batch     int
	sweep     time.Duration
	newEvents chan struct{}
}

func New(store Store, sender Sender, logger *slog.Logger, batch int, sweep time.Duration) *Dispatcher {
	return &Dispatcher{
		store: store, sender: sender, logger: logger, batch: batch, sweep: sweep,
		newEvents: make(chan struct{}, 1),
	}
}

// Wake asks for a run now. It never blocks.
func (d *Dispatcher) Wake() {
	select {
	case d.newEvents <- struct{}{}:
	default: // a run is already due
	}
}

// Run works until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	timer := time.NewTicker(d.sweep)
	defer timer.Stop()
	for {
		d.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-d.newEvents:
		}
	}
}

func (d *Dispatcher) drain(ctx context.Context) {
	for ctx.Err() == nil {
		runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		queued, err := d.store.QueueEvents(runCtx, d.batch, d.sender.Send)
		cancel()
		if queued > 0 {
			d.logger.Info("events queued", "count", queued)
		}
		if err != nil {
			if ctx.Err() == nil {
				d.logger.Error("events not queued, will retry", "error", err)
			}
			return
		}
		if queued < d.batch {
			return
		}
	}
}
