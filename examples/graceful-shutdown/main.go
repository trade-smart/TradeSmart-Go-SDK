// Command graceful-shutdown is the skeleton of a service that runs all day (read-only): a stream of order
// updates and prices, a periodic account check, and a clean stop on Ctrl+C or SIGTERM through
// signal.NotifyContext. Every goroutine it starts has ended when main returns.
//
//	go run ./examples/graceful-shutdown
package main

import (
	"context"
	"errors"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	client, err := tradesmart.FromEnvWith(&tradesmart.FromEnvOptions{Logger: logger})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }() // last: after the stream and the workers have stopped

	stream, err := tradesmart.StreamFromClient(client, &tradesmart.StreamOptions{
		OnOrderUpdate: func(u *tradesmart.OrderUpdate) {
			if u.OrderID != nil && u.Status != nil {
				logger.Info("order update", "order_id", *u.OrderID, "status", string(*u.Status))
			}
		},
		OnReconnect: func() { logger.Warn("stream reconnected: re-read orders and positions") },
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeOrders(ctx); err != nil {
		log.Fatal(err)
	}

	// A worker of your own: it ends when ctx ends.
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			positions, err := client.Positions(ctx)
			if err != nil && !errors.Is(err, context.Canceled) {
				logger.Warn("positions", "error", err)
				continue
			}
			logger.Info("positions", "count", len(positions))
		}
	})

	runErr := stream.Run(ctx) // until a signal, or the stream ends on its own
	stop()                    // a stream that ended on its own stops the worker too

	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := stream.Stop(shutdown); err != nil {
		logger.Warn("stream stop", "error", err)
	}
	wg.Wait()
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		logger.Error("stream ended", "error", runErr)
		os.Exit(1)
	}
	logger.Info("stopped")
}
