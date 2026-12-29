package worker

import (
	"testing"
	"time"
)

func TestBackoffGrowsAndTheLastAttemptDoesNotWait(t *testing.T) {
	want := []time.Duration{30 * time.Second, 2 * time.Minute, 8 * time.Minute, 32 * time.Minute, 0}
	for i, delay := range want {
		if got := Backoff(30*time.Second, i+1); got != delay {
			t.Errorf("attempt %d waits %s, want %s", i+1, got, delay)
		}
	}
}
