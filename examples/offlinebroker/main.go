// Command offlinebroker runs a small strategy against the offline broker (package tradesmarttest): a local
// TradeSmart server on 127.0.0.1 that the SDK's real client talks to. It runs offline: no account, keys,
// network or market hours, and no order ever reaches TradeSmart. The same code works in a test with
// tradesmarttest.NewOfflineBrokerForTest(t, "").
//
//	go run ./examples/offlinebroker
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	broker, err := tradesmarttest.NewOfflineBroker("")
	if err != nil {
		return err
	}
	defer func() { _ = broker.Close() }()
	if err := broker.AddInstrument(tradesmarttest.Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		return err
	}
	if err := broker.SetQuote("NSE", "22", map[string]any{"last_price": "100.10"}); err != nil {
		return err
	}

	client, err := broker.Client(nil) // a real *tradesmart.TradeSmart, already logged in
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()

	// The strategy: buy 10 a little below the last price.
	quote, err := client.Quote(ctx, tradesmart.ExchangeNSE, "22")
	if err != nil {
		return err
	}
	if quote.LastPrice == nil {
		return errors.New("no last price")
	}
	limit := quote.LastPrice.Sub(decimal.RequireFromString("0.05"))
	orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   "TESTCO-EQ",
		Quantity:        10,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductMIS,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceOf(limit),
		Tag:             "offline-0001",
	})
	if err != nil {
		return err
	}
	fmt.Println("placed:", orderID, "at", limit.String())

	// The test plays the exchange: fill 4 now, the rest later.
	if err := broker.Fill(orderID, limit, 4); err != nil {
		return err
	}
	if err := broker.Fill(orderID, limit, 0); err != nil { // 0: what is still open
		return err
	}

	for _, o := range broker.Orders() {
		fmt.Println("order book:", o.Symbol, o.Side, o.Status, "filled", o.FilledQuantity)
	}
	positions, err := client.Positions(ctx)
	if err != nil {
		return err
	}
	for _, p := range positions {
		if p.Tradingsymbol != nil && p.NetQuantity != nil {
			fmt.Println("position:", *p.Tradingsymbol, *p.NetQuantity)
		}
	}

	// A failure drill: the next PlaceOrder is rejected, as TradeSmart's risk checks would.
	if err := broker.FailNext("PlaceOrder", tradesmarttest.DrillReject("RMS: margin exceeds")); err != nil {
		return err
	}
	_, err = client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 10,
		TransactionType: tradesmart.TransactionTypeBuy, Product: tradesmart.ProductMIS,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceOf(limit), Tag: "offline-0002",
	})
	var rejected *tradesmart.OrderRejectedError
	if !errors.As(err, &rejected) {
		return fmt.Errorf("the drilled order: got %v, want a rejection", err)
	}
	fmt.Println("rejected:", rejected.Emsg)
	return nil
}
