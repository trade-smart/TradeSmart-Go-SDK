// Command live-option-chain watches an option series live (read-only): the CE and PE of a few strikes on
// each side of the underlying's price, kept current by the stream's touchline messages and recentred when
// the underlying moves. It prints the chain every 5 seconds until Ctrl+C.
//
//	go run ./examples/live-option-chain -symbol NIFTY -underlying 'NSE|26000'
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	symbol := flag.String("symbol", "NIFTY", "the NFO option symbol")
	underlying := flag.String("underlying", "NSE|26000", "the underlying's EXCH|TOKEN")
	count := flag.Int("count", 5, "strikes on each side of the centre (1 to 50)")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	stream, err := tradesmart.StreamFromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}

	chain, err := stream.OptionChain(ctx, tradesmart.ExchangeNFO, *symbol, &tradesmart.OptionChainOptions{
		Underlying:   *underlying,
		Count:        *count,
		AutoRecenter: true,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = chain.Close() }()
	fmt.Println("expiry", chain.Expiry().Format(time.DateOnly))

	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if centre := chain.Centre(); centre != nil {
			fmt.Println("centre", centre.String())
		}
		for _, row := range chain.Rows() {
			last := "-"
			if row.LastPrice != nil {
				last = row.LastPrice.String()
			}
			fmt.Printf("  %s %s %s\n", row.Strike, row.OptionType, last)
		}
	}
}
