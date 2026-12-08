// Command greeks prices an option and finds its implied volatility and Greeks with the greeks package. It
// runs offline: no account, keys or network (the prices below are made up). On a live account,
// client.OptionGreeks does the same from the option's and the underlying's quotes.
//
//	go run ./examples/greeks
package main

import (
	"fmt"
	"log"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

func main() {
	const (
		spot   = 24000.0
		strike = 24100.0
		years  = 7.0 / 365 // a week to expiry
		vol    = 0.14      // 14 % a year
	)

	// A model price from a volatility (Black-Scholes-Merton on spot, no dividend yield).
	model, err := greeks.BlackScholes(spot, strike, years, greeks.DefaultRate, vol, "CE", 0)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("model price:", show(model.Price), "delta:", show(model.Delta), "status:", model.Status)

	// The volatility a traded price implies, and the Greeks at it (Black-76 on the future's price).
	future, traded := 24060.0, 150.0
	iv, err := greeks.ImpliedVolatility(traded, future, strike, years, greeks.DefaultRate, "CE", nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("implied volatility:", show(iv))

	g, err := greeks.GreeksFromPrice(&traded, &future, strike, years, greeks.DefaultRate, "CE",
		&greeks.FromPriceOptions{TickSize: 0.05})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("status:", g.Status, "iv:", show(g.IV), "delta:", show(g.Delta), "gamma:", show(g.Gamma),
		"theta/day:", show(g.Theta), "vega/point:", show(g.Vega))

	// Invalid input is an error wrapping greeks.ErrInvalidInput, never a panic.
	if _, err := greeks.Black76(future, strike, years, greeks.DefaultRate, vol, "XX"); err != nil {
		fmt.Println("refused:", err)
	}
}

// show prints a value that may be nil (a non-finite result is nil).
func show(v *float64) string {
	if v == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.4f", *v)
}
