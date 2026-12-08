// Command stream-handlers prints live prices and your order updates with handler functions until Ctrl+C
// (read-only). The handlers run one at a time on the stream's own goroutine; a panic in one is recovered
// and passed to OnError.
//
//	go run ./examples/stream-handlers -keys 'NSE|22,NSE|3045'
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	keysFlag := flag.String("keys", "NSE|22", "comma-separated EXCH|TOKEN instruments")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	stream, err := tradesmart.StreamFromEnv(&tradesmart.StreamOptions{
		OnTouchline: func(m tradesmart.StreamMessage) {
			if tick, ok := m.(*tradesmart.TouchlineFeed); ok && tick.Token != nil && tick.LastPrice != nil {
				fmt.Println(*tick.Token, "last", tick.LastPrice.String())
			}
		},
		OnOrderUpdate: func(u *tradesmart.OrderUpdate) {
			if u.OrderID != nil && u.Status != nil {
				fmt.Println("order", *u.OrderID, *u.Status)
			}
		},
		OnStateChange: func(s tradesmart.StreamState) { fmt.Println("state:", s) },
		OnReconnect:   func() { fmt.Println("reconnected: updates sent meanwhile are not replayed") },
		OnError:       func(err error) { fmt.Println("stream error:", err) },
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = stream.Close() }()

	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	var keys []tradesmart.ScripKey
	for _, text := range strings.Split(*keysFlag, ",") {
		key, err := tradesmart.ParseScripKey(text)
		if err != nil {
			log.Fatal(err)
		}
		keys = append(keys, key)
	}
	if err := stream.SubscribeTouchline(ctx, keys...); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeOrders(ctx); err != nil {
		log.Fatal(err)
	}

	// Run blocks until Ctrl+C (it then stops the stream) or until the stream ends on its own.
	if err := stream.Run(ctx); err != nil && ctx.Err() == nil {
		log.Fatal(err)
	}
}
