// Command stream-range prints live prices and market depth with a range loop over stream.Messages until
// Ctrl+C (read-only).
//
//	go run ./examples/stream-range -key 'NSE|22'
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	keyFlag := flag.String("key", "NSE|22", "the EXCH|TOKEN instrument")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	key, err := tradesmart.ParseScripKey(*keyFlag)
	if err != nil {
		log.Fatal(err)
	}
	stream, err := tradesmart.StreamFromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeTouchline(ctx, key); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeDepth(ctx, key); err != nil {
		log.Fatal(err)
	}

	for msg, err := range stream.Messages(ctx) {
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				log.Println("stream ended:", err)
			}
			break
		}
		switch m := msg.(type) {
		case *tradesmart.TouchlineFeed:
			if m.LastPrice != nil {
				fmt.Println("last", m.LastPrice.String())
			}
		case *tradesmart.DepthFeed:
			if m.Bp1 != nil && m.Sp1 != nil {
				fmt.Println("bid", m.Bp1.String(), "ask", m.Sp1.String())
			}
		}
	}
	snapshot, err := stream.Snapshot(key.String())
	if err == nil && snapshot != nil {
		fmt.Println("last fields seen:", len(snapshot))
	}
}
