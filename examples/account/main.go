// Command account reads your account (read-only): profile, funds, positions, holdings and today's
// orders. It uses the saved login or the TRADESMART_* variables.
//
//	go run ./examples/account
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	profile, err := client.Profile(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("user:", text(profile.Uname), "exchanges:", profile.Exarr)

	limits, err := client.Margins(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("cash:", amount(limits.Cash), "margin used:", amount(limits.Marginused))

	positions, err := client.Positions(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, p := range positions {
		net := int64(0)
		if p.NetQuantity != nil {
			net = *p.NetQuantity
		}
		fmt.Println("position:", text(p.Tradingsymbol), net, "realised", amount(p.RealizedPnl))
	}

	holdings, err := client.Holdings(ctx, nil)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(holdings), "holdings")

	orders, err := client.Orders(ctx)
	if err != nil {
		log.Fatal(err)
	}
	for _, o := range orders {
		status := "?"
		if o.Status != nil {
			status = string(*o.Status)
		}
		fmt.Println("order:", text(o.OrderID), text(o.Tradingsymbol), status, text(o.Tag))
	}
}

// text returns *s, or "-" for nil.
func text(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}

// amount returns d as text, or "-" for nil.
func amount(d *decimal.Decimal) string {
	if d == nil {
		return "-"
	}
	return d.String()
}
