// Command sandbox is a read-only check of the TradeSmart sandbox: your profile, funds, one quote and up to
// three live ticks. Run it once after your first sandbox login to see that the switch, the login and the
// stream all work. It places no order.
//
//	go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login --sandbox
//	go run ./examples/sandbox
//
// Set-up: see docs/guide/sandbox.md (sandbox access comes from TradeSmart). The program asks for the
// sandbox itself (ClientConfig.Environment), so it reads only the TRADESMART_SANDBOX_* variables or the
// saved sandbox login, never your production login.
//
// Exit codes: 0 once the sandbox answered the reads and the stream connected (a quiet sandbox that sends
// fewer than three ticks in 30 seconds is not a failure: the program says how many arrived); 1 on any SDK
// error, including no usable sandbox login; and 1 when NSE RELIANCE-EQ is not found, on purpose: the
// sandbox shares production's script master, so a missing symbol means a broken setup.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

const (
	ticksWanted  = 3
	tickWaitTime = 30 * time.Second
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	cfg := tradesmart.DefaultConfig()
	cfg.Environment = tradesmart.EnvironmentSandbox
	client, err := tradesmart.FromEnv(&cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	fmt.Println("Environment:", client.Environment())

	profile, err := client.Profile(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("Profile:    ", text(profile.Uname))

	limits, err := client.Margins(ctx)
	if err != nil {
		log.Fatal(err)
	}
	cash := "-"
	if limits.Cash != nil {
		cash = limits.Cash.String()
	}
	fmt.Println("Cash:       ", cash)

	matches, err := client.SearchInstruments(ctx, "RELIANCE-EQ")
	if err != nil {
		log.Fatal(err)
	}
	token := ""
	for _, m := range matches {
		if text(m.Exchange) == "NSE" && text(m.Tradingsymbol) == "RELIANCE-EQ" && m.Token != nil {
			token = *m.Token
			break
		}
	}
	if token == "" {
		log.Fatal("NSE RELIANCE-EQ was not found in the sandbox")
	}
	quote, err := client.Quote(ctx, tradesmart.ExchangeNSE, token)
	if err != nil {
		log.Fatal(err)
	}
	last := "-"
	if quote.LastPrice != nil {
		last = quote.LastPrice.String()
	}
	fmt.Println("RELIANCE-EQ: last price", last)

	// The sandbox client's own stream: it connects to the sandbox WebSocket.
	stream, err := tradesmart.StreamFromClient(client, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	key, err := tradesmart.ParseScripKey("NSE|" + token)
	if err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeTouchline(ctx, key); err != nil {
		log.Fatal(err)
	}
	waitCtx, stopWaiting := context.WithTimeout(ctx, tickWaitTime) // the 30 s start now
	defer stopWaiting()

	ticks := 0
	for msg, err := range stream.Messages(waitCtx) {
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				break // the wait is over: a quiet sandbox is not a failure
			}
			log.Fatal("stream error: ", err)
		}
		switch m := msg.(type) {
		case *tradesmart.TouchlineAck:
			// The subscription's acknowledgement (the snapshot), not a tick.
			fmt.Println("Snapshot:   ", text(m.Exchange)+"|"+text(m.Token))
		case *tradesmart.TouchlineFeed:
			ticks++
			price := "-"
			if m.LastPrice != nil {
				price = m.LastPrice.String()
			}
			fmt.Println("Tick", ticks, ":    ", text(m.Exchange)+"|"+text(m.Token), price)
		}
		if ticks == ticksWanted {
			break
		}
	}
	if err := stream.Stop(ctx); err != nil {
		log.Fatal("stream error: ", err)
	}
	if ticks < ticksWanted {
		fmt.Printf("%d of %d ticks arrived in %d s (the sandbox may be quiet; that is not a failure).\n",
			ticks, ticksWanted, int(tickWaitTime.Seconds()))
	}
	fmt.Println("Sandbox check passed.")
}

// text returns *s, or "-" for nil.
func text(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}
