// Command analytics computes the put-call ratio, max pain and the open-interest buildup with the analytics
// package. It runs offline on a small made-up chain; on a live account the snapshot comes from
// client.OptionChainSnapshot or a live option chain's Snapshot, and client.Buildup reads the buildup.
//
//	go run ./examples/analytics
package main

import (
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

func main() {
	snapshot := &analytics.OptionChainSnapshot{
		Exchange:      "NFO",
		Tradingsymbol: "TESTIDX",
		FetchedAt:     time.Now(),
		Rows: []analytics.ChainRow{
			row("23900", "CE", "1200"), row("23900", "PE", "3100"),
			row("24000", "CE", "2500"), row("24000", "PE", "2800"),
			row("24100", "CE", "4100"), row("24100", "PE", "900"),
		},
	}

	pcr, err := snapshot.PCR("oi") // "volume" sums the volumes instead
	if err != nil {
		log.Fatal(err)
	}
	if pcr != nil { // nil when there is no call open interest
		fmt.Println("PCR (open interest):", pcr.StringFixed(4))
	}

	if pain := snapshot.MaxPain(); pain != nil { // nil when no row has open interest
		fmt.Println("max pain strike:", pain.Strike.String())
		for _, p := range pain.Payouts {
			fmt.Println("  payout at", p.Strike.String()+":", p.Amount.String())
		}
	}

	// A buildup from a price change and an open-interest change ...
	up, more := decimal.RequireFromString("12.5"), decimal.RequireFromString("3000")
	fmt.Println("price up, OI up:", analytics.ClassifyBuildup(&up, &more))

	// ... or from a stream snapshot (wire keys: lp last price, c previous close, oi and poi).
	reading := analytics.BuildupFromSnapshot(map[string]string{"lp": "98.5", "c": "101", "oi": "5000", "poi": "4200"})
	fmt.Println("from a stream snapshot:", reading.State, "price change", reading.PriceChange.String(),
		"OI change", reading.OIChange.String())
}

// row is one option row with its strike, type and open interest.
func row(strike, optionType, openInterest string) analytics.ChainRow {
	oi := decimal.RequireFromString(openInterest)
	return analytics.ChainRow{
		Tradingsymbol: "TESTIDX" + strike + optionType,
		Strike:        decimal.RequireFromString(strike),
		OptionType:    optionType,
		OpenInterest:  &oi,
	}
}
