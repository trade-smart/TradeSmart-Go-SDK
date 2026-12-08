// Command sliced-order sends a large NFO order as several orders, each at most the exchange's freeze
// quantity (or -max-slice), all with the same tag.
//
// TEST ACCOUNT ONLY. This sends real orders. Run it only on a test account: the limit price is far from
// the market (the instrument's lowest tick, 0.05 by default), so the orders should rest unfilled; cancel
// them afterwards. Without -place it only prints what it would send.
//
//	go run ./examples/sliced-order -symbol YOUR_NFO_OPTION_SYMBOL -quantity 1800            # a dry run
//	go run ./examples/sliced-order -symbol YOUR_NFO_OPTION_SYMBOL -quantity 1800 -place     # sends the orders
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	symbol := flag.String("symbol", "", "NFO trading symbol (required)")
	quantity := flag.Int64("quantity", 0, "the whole order in units, a whole number of lots")
	price := flag.String("price", "0.05", "limit price, far from the market")
	maxSlice := flag.Int64("max-slice", 0, "cap each slice at this quantity (0: the freeze quantity)")
	place := flag.Bool("place", false, "send the orders (a test account only)")
	flag.Parse()
	if *symbol == "" || *quantity <= 0 {
		log.Fatal("-symbol and -quantity are required")
	}

	params := tradesmart.PlaceSlicedOrderParams{
		Exchange:        tradesmart.ExchangeNFO,
		Tradingsymbol:   *symbol,
		Quantity:        *quantity,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductNRML,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceText(*price),
		Tag:             fmt.Sprintf("slices-%d", time.Now().Unix()%1_000_000),
	}
	if *maxSlice > 0 {
		params.MaxSliceQuantity = maxSlice
	}
	fmt.Printf("BUY %d %s LIMIT %s in slices, tag %s\n", *quantity, *symbol, *price, params.Tag)
	if !*place {
		fmt.Println("dry run: pass -place to send it (a test account only)")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	res, err := client.PlaceSlicedOrder(ctx, params)
	var unknown *tradesmart.OrderStatusUnknownError
	if errors.As(err, &unknown) {
		if unknown.SlicedResult != nil {
			fmt.Println("placed before the unknown slice:", unknown.SlicedResult.OrderIDs)
			fmt.Println("reminder: they rest in the order book until filled or cancelled")
		}
		log.Fatal("a slice's outcome is unknown: look for tag ", params.Tag, " in the order book")
	}
	if err != nil && res == nil {
		log.Fatal(err)
	}
	fmt.Println("slices:", res.SliceQuantities)
	fmt.Println("placed:", res.OrderIDs, "quantity", res.PlacedQuantity, "unsent", res.UnsentQuantity)
	if len(res.OrderIDs) > 0 {
		fmt.Println("reminder: the placed slices (tag", params.Tag+") rest in the order book until filled or cancelled")
	}
	if res.Error != nil {
		fmt.Println("stopped:", res.Error)
	}
	if err != nil {
		log.Fatal(err)
	}
}
