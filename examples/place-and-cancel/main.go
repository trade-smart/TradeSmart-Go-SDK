// Command place-and-cancel places one LIMIT buy order, reads its status, and cancels it.
//
// TEST ACCOUNT ONLY. This sends a real order. Run it only on a test account: the limit price is far
// from the market (half the last price, on the tick grid), so the order should rest unfilled until it
// is cancelled. Without -place it only prints what it would send.
//
//	go run ./examples/place-and-cancel -symbol SBIN-EQ -token 3045           # a dry run
//	go run ./examples/place-and-cancel -symbol SBIN-EQ -token 3045 -place    # sends the order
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
	place := flag.Bool("place", false, "send the order (a test account only)")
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

	// A limit price far from the market: half the last price, on the instrument's tick grid.
	quote, err := client.Quote(ctx, tradesmart.ExchangeNSE, *token)
	if err != nil {
		log.Fatal(err)
	}
	if quote.LastPrice == nil || quote.TickSize == nil {
		log.Fatal("the quote has no last price or tick size")
	}
	price, err := tradesmart.RoundToTick(quote.LastPrice.Div(decimal.NewFromInt(2)), *quote.TickSize)
	if err != nil {
		log.Fatal(err)
	}

	tag := fmt.Sprintf("example-%d", time.Now().Unix()%1_000_000)
	params := tradesmart.PlaceOrderParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   *symbol,
		Quantity:        1,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductCNC,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceOf(price),
		Validity:        tradesmart.ValidityDay,
		Tag:             tag,
	}
	fmt.Printf("BUY 1 %s LIMIT %s (last %s), tag %s\n", *symbol, price, quote.LastPrice, tag)
	if !*place {
		fmt.Println("dry run: pass -place to send it (a test account only)")
		return
	}

	orderID, err := client.PlaceOrder(ctx, params)
	var rejected *tradesmart.OrderRejectedError
	var unknown *tradesmart.OrderStatusUnknownError
	switch {
	case errors.As(err, &rejected):
		log.Fatal("rejected: ", rejected.Emsg)
	case errors.As(err, &unknown):
		log.Fatal("outcome unknown: look for tag ", tag, " in the order book before doing anything else")
	case err != nil:
		log.Fatal(err)
	}
	fmt.Println("accepted: order", orderID)

	if status := statusOf(ctx, client, orderID); status != "" {
		fmt.Println("status:", status)
	}
	if _, err := client.CancelOrder(ctx, orderID); err != nil {
		if errors.As(err, &unknown) {
			log.Fatal("cancel outcome unknown: order ", orderID, " may still be live; check Orders and cancel it by hand")
		}
		log.Fatal("cancel failed: order ", orderID, " may still be live; check Orders and cancel it by hand: ", err)
	}
	time.Sleep(time.Second)
	fmt.Println("after cancel:", statusOf(ctx, client, orderID))
}

// statusOf returns the status of orderID in today's order book, or "".
func statusOf(ctx context.Context, client *tradesmart.TradeSmart, orderID string) string {
	orders, err := client.Orders(ctx)
	if err != nil {
		log.Println("orders:", err)
		return ""
	}
	for _, o := range orders {
		if o.OrderID != nil && *o.OrderID == orderID && o.Status != nil {
			return string(*o.Status)
		}
	}
	return ""
}
