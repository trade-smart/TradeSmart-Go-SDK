// Command gtt places a GTT (good-till-triggered) alert, lists the pending ones and cancels it.
//
// TEST ACCOUNT ONLY. This places a real alert that sends a real order when it triggers. Run it only on a
// test account: the trigger value and the limit price are far from the market (half the last price), so
// it should not trigger before it is cancelled. Without -place it only prints what it would send.
//
//	go run ./examples/gtt -symbol SBIN-EQ -token 3045           # a dry run
//	go run ./examples/gtt -symbol SBIN-EQ -token 3045 -place    # places, lists and cancels it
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
	place := flag.Bool("place", false, "place the GTT (a test account only)")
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
	// Far from the market: half the last price, on the tick grid.
	far, err := tradesmart.RoundToTick(quote.LastPrice.Div(decimal.NewFromInt(2)), *quote.TickSize)
	if err != nil {
		log.Fatal(err)
	}

	tag := fmt.Sprintf("gtt-%d", time.Now().Unix()%1_000_000)
	params := tradesmart.PlaceGttParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   *symbol,
		AlertType:       tradesmart.GttAlertTypeLTPBelow,
		TriggerValue:    tradesmart.PriceOf(far),
		Quantity:        1,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductCNC,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceOf(far),
		Tag:             tag,
	}
	fmt.Printf("GTT: when LTP < %s, BUY 1 %s LIMIT %s, tag %s\n", far, *symbol, far, tag)
	if !*place {
		fmt.Println("dry run: pass -place to place it (a test account only)")
		return
	}

	alertID, err := client.PlaceGtt(ctx, params)
	var unknown *tradesmart.OrderStatusUnknownError
	if errors.As(err, &unknown) {
		log.Fatal("outcome unknown: look for tag ", tag, " in the pending GTTs before doing anything else")
	}
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("placed alert", alertID)

	pending, err := client.PendingGtts(ctx)
	if err != nil {
		log.Println("pending GTTs:", err) // still cancel below
	}
	for _, g := range pending {
		if g.AlertID != nil && *g.AlertID == alertID {
			fmt.Println("pending:", alertID)
		}
	}
	if _, err := client.CancelGtt(ctx, alertID); err != nil {
		if errors.As(err, &unknown) {
			log.Fatal("cancel outcome unknown: alert ", alertID, " may still be pending; check PendingGtts and cancel it by hand")
		}
		log.Fatal("cancel failed: alert ", alertID, " may still be pending; check PendingGtts and cancel it by hand: ", err)
	}
	fmt.Println("cancelled alert", alertID)
}
