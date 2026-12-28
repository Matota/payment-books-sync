package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func TestServerIsHealthyThenStopsWhenAsked(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + listener.Addr().String() + "/healthz"
	ctx, stop := context.WithCancel(context.Background())
	defer stop()

	done := make(chan error, 1)
	go func() { done <- run(ctx, slog.New(slog.NewJSONHandler(io.Discard, nil)), listener) }()

	if err := checkHealth(url); err != nil {
		t.Fatalf("running server is not healthy: %v", err)
	}

	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("server did not stop cleanly: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
	if err := checkHealth(url); err == nil {
		t.Fatal("health check passed against a stopped server")
	}
}
