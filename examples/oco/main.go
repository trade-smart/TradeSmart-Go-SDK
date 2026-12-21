// Command oco places an OCO (one-cancels-other) exit for a long position, reads it back from the pending
// GTTs (its stop-loss and target sides) and cancels it.
//
// TEST ACCOUNT ONLY. This places a real OCO that sends a real order when a trigger is reached. Run it
// only on a test account: the stop-loss is far from the market (half the last price) and the target far
// above it (twice the last price), so neither should trigger before it is cancelled. Without -place it
// only prints what it would send.
//
//	go run ./examples/oco -symbol SBIN-EQ -token 3045           # a dry run
//	go run ./examples/oco -symbol SBIN-EQ -token 3045 -place    # places, reads and cancels it
//
// Try it in the sandbox first (TradeSmart's test environment, not your live account): run
// `tradesmart login --sandbox` once, then run this with TRADESMART_ENVIRONMENT=sandbox set in the same
// shell (see docs/guide/sandbox.md). The first line it prints names the environment.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	symbol := flag.String("symbol", "SBIN-EQ", "NSE trading symbol")
	token := flag.String("token", "3045", "NSE token of the same instrument")
	place := flag.Bool("place", false, "place the OCO (a test account only)")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	// Before anything is sent: which account the orders go to.
	fmt.Printf("Environment: %s (REST %s)\n", client.Environment(), client.Config().BaseURL)

	quote, err := client.Quote(ctx, tradesmart.ExchangeNSE, *token)
	if err != nil {
		log.Fatal(err)
	}
	if quote.LastPrice == nil || quote.TickSize == nil {
		log.Fatal("the quote has no last price or tick size")
	}
	tick := *quote.TickSize
	stopLoss, err := tradesmart.RoundToTick(quote.LastPrice.Div(decimal.NewFromInt(2)), tick)
	if err != nil {
		log.Fatal(err)
	}
	target, err := tradesmart.RoundToTick(quote.LastPrice.Mul(decimal.NewFromInt(2)), tick)
	if err != nil {
		log.Fatal(err)
	}

	tag := fmt.Sprintf("oco-%d", time.Now().Unix()%1_000_000)
	params := tradesmart.PlaceOcoParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   *symbol,
		TransactionType: tradesmart.TransactionTypeSell, // closes a long position
		Quantity:        1,
		Product:         tradesmart.ProductCNC,
		StopLoss:        tradesmart.OcoLeg{TriggerValue: tradesmart.PriceOf(stopLoss), Price: tradesmart.PriceOf(stopLoss)},
		Target:          tradesmart.OcoLeg{TriggerValue: tradesmart.PriceOf(target), Price: tradesmart.PriceOf(target)},
		Tag:             tag,
	}
	fmt.Printf("OCO SELL 1 %s: stop-loss %s, target %s, tag %s\n", *symbol, stopLoss, target, tag)
	if !*place {
		fmt.Println("dry run: pass -place to place it (a test account only)")
		return
	}

	alertID, err := client.PlaceOco(ctx, params)
	var unknown *tradesmart.OrderStatusUnknownError
	if errors.As(err, &unknown) {
		log.Fatal("outcome unknown: look for tag ", tag, " in the pending GTTs before doing anything else")
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("placed OCO", alertID)

	pending, err := client.PendingGtts(ctx)
	if err != nil {
		log.Println("pending GTTs:", err) // still cancel below
	}
	for i := range pending {
		g := &pending[i]
		if g.AlertID == nil || *g.AlertID != alertID || !g.IsOco() {
			continue
		}
		if sl, tg := g.StopLoss(), g.Target(); sl != nil && tg != nil {
			fmt.Println("stop-loss trigger", sl.TriggerValue, "target trigger", tg.TriggerValue)
		}
	}
	if _, err := client.CancelOco(ctx, alertID); err != nil {
		if errors.As(err, &unknown) {
			log.Fatal("cancel outcome unknown: OCO ", alertID, " may still be pending; check PendingGtts and cancel it by hand")
		}
		log.Fatal("cancel failed: OCO ", alertID, " may still be pending; check PendingGtts and cancel it by hand: ", err)
	}
	fmt.Println("cancelled OCO", alertID)
}
