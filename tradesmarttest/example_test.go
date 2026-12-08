package tradesmarttest_test

import (
	"context"
	"fmt"
	"log"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

// A strategy's order against the offline broker: the test places it with a real client, fills it as the
// exchange would, and reads the order book and the position back. In a test, NewOfflineBrokerForTest
// closes the broker when the test ends.
func ExampleOfflineBroker() {
	ctx := context.Background()
	broker, err := tradesmarttest.NewOfflineBroker("")
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = broker.Close() }()
	if err := broker.AddInstrument(tradesmarttest.Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		log.Fatal(err)
	}

	client, err := broker.Client(nil) // a real *tradesmart.TradeSmart, already logged in
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   "TESTCO-EQ",
		Quantity:        10,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductMIS,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceText("100.05"),
		Tag:             "example-0001",
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := broker.Fill(orderID, decimal.RequireFromString("100.05"), 0); err != nil { // 0: all of it
		log.Fatal(err)
	}

	order := broker.Orders()[0]
	fmt.Println(order.Status, order.FilledQuantity, order.AveragePrice.String())
	positions, err := client.Positions(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(*positions[0].Tradingsymbol, *positions[0].NetQuantity)
	// Output:
	// COMPLETE 10 100.05
	// TESTCO-EQ 10
}
