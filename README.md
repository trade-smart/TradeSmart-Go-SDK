# TradeSmart SDK for Go

[![Go Reference](https://pkg.go.dev/badge/github.com/trade-smart/TradeSmart-Go-SDK/v2.svg)](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2)

TradeSmart's official SDK for the [TradeSmart API V2](https://apidocs.tradesmartonline.in/v2/), for
Go 1.26 or newer on Linux, macOS and Windows. Log in once a day, read your account, find instruments,
place and manage orders, stream live prices and order updates, estimate option Greeks, analyse option
chains, and test your strategy against an offline broker.

> **Version 2.2.0. TradeSmart SDK behaviour 2.0 — full.** Everything the shared
> behaviour contract describes is implemented and passes the shared conformance vectors: REST calls,
> orders with GTT and OCO, sliced orders, the script master, the live stream and live option chains,
> option Greeks and analytics, the `tradesmart` login command and an offline broker for tests.
> Trading involves real money: read the
> [Orders guide](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/orders.md)
> before sending anything that changes state.

## What you get

- **One client, one stream:** `*tradesmart.TradeSmart` and `*tradesmart.TradeSmartStream`. Every
  method takes a `context.Context` first and returns `(T, error)`; cancelling the context ends the
  call. Both types are safe for concurrent use from many goroutines.
- **Orders:** place, modify, cancel and exit; large orders sent in slices; GTT (good-till-triggered)
  and OCO (target and stop-loss) orders. Orders are never retried automatically, and an unclear
  outcome is reported (`*OrderStatusUnknownError`), not guessed.
- **Market data:** instrument search, the script master, quotes, candles and option chains.
- **Live streaming:** prices and order updates over a WebSocket that reconnects and resubscribes by
  itself, as handler functions or a `range` loop over `stream.Messages(ctx)`; and live option chains
  kept current by touchline ticks, with no REST requests.
- **Option Greeks and analytics:** implied volatility and Greeks of an option from its quotes
  (`OptionGreeks`) or from your own numbers (package `greeks`, Black-76 and Black-Scholes-Merton, with
  expiry-day safety); put-call ratio, max pain and open-interest buildup (package `analytics`).
- **A login command:** `tradesmart login` saves the day's token for `FromEnv`, shared with every other
  TradeSmart SDK.
- **An offline broker for tests:** package `tradesmarttest` runs a local TradeSmart that the real client
  talks to, with order fills, failure drills and a stream, so a strategy's tests need no account or
  network.
- **Exact numbers:** prices and money are `decimal.Decimal`, never `float64`; a price read from a reply
  goes back on the wire with the same digits. Absent values are `nil` pointers.
- **Several accounts in one process:** each client keeps its own token, rate limits, connections and
  logger, so one account's orders never wait for another's.
- **Small:** two modules besides the standard library, `github.com/shopspring/decimal` and
  `github.com/coder/websocket`; logging through your own `*slog.Logger` (silent by default).

## Install

```bash
go get github.com/trade-smart/TradeSmart-Go-SDK/v2
```

You also need a TradeSmart API app (free, self-service on the TradeSmart web platform's API
Dashboard): its **App Key** (shown as "App ID"), **Secret Key**, your **Client ID**, the Redirect URL
`http://127.0.0.1:8080/callback` and your static IP. Step by step:
[Get API access](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md#1-get-api-access).

No TradeSmart account yet? [Open one online](https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic&utm_campaign=SDK_Open_Demat&utm_content=registry&channel=Organic&platform=web).

## Quick start

Log in once a day (the token is valid until 06:00 IST) with the login command:

```bash
go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest
tradesmart login
```

or, without installing, `go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.2.0 login`.
It opens the login page in your browser and saves the token where `FromEnv` finds it
([The login command](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/login.md)).
Every other TradeSmart SDK's login command saves the same login, and setting `TRADESMART_CLIENT_ID` and
`TRADESMART_ACCESS_TOKEN` in the environment works too
([Getting started](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md#3-log-in-once-a-day)).
Then:

```go
package main

import (
	"context"
	"fmt"
	"log"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx := context.Background()
	client, err := tradesmart.FromEnv(nil) // the saved login or the TRADESMART_* variables
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	profile, err := client.Profile(ctx)
	if err != nil {
		log.Fatal(err)
	}
	limits, err := client.Margins(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if profile.UserID != nil {
		fmt.Println("user", *profile.UserID)
	}
	if limits.Cash != nil {
		fmt.Println("cash", limits.Cash.String()) // a decimal.Decimal; nil when TradeSmart sent none
	}
}
```

An order, on a **test account** with a limit price far from the market:

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"log"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx := context.Background()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   "SBIN-EQ",
		Quantity:        1,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductCNC,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceText("250.05"), // far below the market: a test account only
		Tag:             "quickstart-0001",
	})
	var unknown *tradesmart.OrderStatusUnknownError
	switch {
	case errors.As(err, &unknown):
		// It may exist: look up the Tag in client.Orders(ctx); never send it again blindly.
		log.Fatal("outcome unknown: check the order book")
	case err != nil:
		log.Fatal(err)
	}
	fmt.Println("accepted:", orderID) // accepted is not filled
}
```

Live prices, with a handler and with a `range` loop:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	stream, err := tradesmart.StreamFromEnv(&tradesmart.StreamOptions{
		OnOrderUpdate: func(u *tradesmart.OrderUpdate) {
			if u.OrderID != nil && u.Status != nil {
				fmt.Println("order", *u.OrderID, *u.Status)
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer stream.Close()
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeOrders(ctx); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeTouchline(ctx, tradesmart.ScripKey{Exchange: "NSE", Token: "22"}); err != nil {
		log.Fatal(err)
	}
	for msg, err := range stream.Messages(ctx) { // ends on Ctrl+C or when the stream ends
		if err != nil {
			log.Println(err)
			break
		}
		if tick, ok := msg.(*tradesmart.TouchlineFeed); ok && tick.Token != nil && tick.LastPrice != nil {
			fmt.Println(*tick.Token, tick.LastPrice.String())
		}
	}
}
```

Option Greeks, from TradeSmart's quotes or offline from your own numbers:

```go
package main

import (
	"context"
	"fmt"
	"log"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

func main() {
	// Offline: Black-Scholes-Merton on spot 24000, strike 24100, a week to expiry, 14 % volatility.
	g, err := greeks.BlackScholes(24000, 24100, 7.0/365, greeks.DefaultRate, 0.14, "CE", 0)
	if err != nil {
		log.Fatal(err)
	}
	if g.Price != nil && g.Delta != nil {
		fmt.Printf("price %.2f delta %.3f\n", *g.Price, *g.Delta) // nil, never NaN, when not finite
	}

	// From TradeSmart: the option and its underlying future are quoted, then the volatility is solved.
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()
	og, err := client.OptionGreeks(context.Background(), tradesmart.ExchangeNFO, "NIFTY30DEC25C24000", nil)
	if err != nil {
		log.Fatal(err)
	}
	if og.IV != nil {
		fmt.Printf("%s: iv %.4f (%s)\n", og.OptionTradingsymbol, *og.IV, og.Status)
	}
}
```

Test a strategy offline: the offline broker is a local TradeSmart that the real client talks to, and
your test plays the exchange:

```go
package strategy

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

func TestTheStrategyBuys(t *testing.T) {
	broker := tradesmarttest.NewOfflineBrokerForTest(t, "") // closed when the test ends
	if err := broker.AddInstrument(tradesmarttest.Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		t.Fatal(err)
	}
	client, err := broker.Client(nil) // a real *tradesmart.TradeSmart, already logged in
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	id, err := client.PlaceOrder(context.Background(), tradesmart.PlaceOrderParams{ // your strategy's call
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 10,
		TransactionType: tradesmart.TransactionTypeBuy, Product: tradesmart.ProductMIS,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText("100.05"), Tag: "test-0001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Fill(id, decimal.RequireFromString("100.05"), 0); err != nil {
		t.Fatal(err)
	}
	if got := broker.Orders()[0].Status; got != "COMPLETE" {
		t.Errorf("status = %s", got)
	}
}
```

Failure drills (`broker.FailNext("PlaceOrder", tradesmarttest.DrillTimeoutAfterSend())`, a rejection, a
rate limit, a dropped stream) show how your code handles what a live server rarely does on cue
([Testing your code](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/testing.md)).

**Several accounts in one process:** create one client per account with `tradesmart.New` (each with
its own client id and token); they share nothing, so call them from as many goroutines as you like
([Contexts, goroutines and shutdown](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/contexts-goroutines-and-shutdown.md#several-accounts-in-one-process)).

**New here?** Follow
[Your first order in 10 minutes](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md):
API access, install, login, and a first order placed, checked, modified and cancelled.

## User guide

| Page | What is in it |
| --- | --- |
| [Getting started](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md) | API access, install, login, first call, first order |
| [Configuration](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/configuration.md) | `ClientConfig`, environment variables, the saved login, rate limits, retries, connections |
| [Orders](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/orders.md) | Every order call, prices, validation, order status, recovery after an unclear outcome, sliced orders, GTT, OCO |
| [Streaming](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/streaming.md) | Handlers, the `range` loop, reconnects, snapshots, live option chains |
| [Instruments and market data](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/instruments.md) | Search, script master, quotes, candles, option chains |
| [Option Greeks](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/greeks.md) | `OptionGreeks`, the `greeks` package, statuses and expiry-day rules |
| [Analytics](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/analytics.md) | Option-chain snapshots, put-call ratio, max pain, buildup |
| [Errors](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/errors.md) | The error types, `errors.As` and `errors.Is`, troubleshooting |
| [Logging](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/logging.md) | `log/slog`, the logger names, what is logged and what never is |
| [Contexts, goroutines and shutdown](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/contexts-goroutines-and-shutdown.md) | Cancellation, deadlines, the SDK's goroutines, graceful shutdown, several accounts |
| [The login command](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/login.md) | `tradesmart login`, `token-path`, `logout`, the saved token and keys |
| [Testing your code](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/testing.md) | The offline broker, a local test server, your own interface, the SDK's own tests |
| [Reference](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/reference.md) | Every method, type and error in one page |
| [Versioning and support](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/versioning.md) | Version numbers, supported Go versions, what the compatibility promise covers, deprecation |
| [Deviations](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/deviations.md) | Where the Go SDK differs from the Python reference, and why |
| [Architecture](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/architecture.md) | How the SDK is built |

Runnable programs are in
[`examples/`](https://github.com/trade-smart/TradeSmart-Go-SDK/tree/main/examples). The ones that
place orders are marked for a test account, use a limit price far from the market and are a dry run
unless you pass `-place`. Run one without cloning, for example
`go run github.com/trade-smart/TradeSmart-Go-SDK/v2/examples/account@latest`. The package documentation on
[pkg.go.dev](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2) has runnable examples too.

## Links

- No TradeSmart account yet? [Open an account](https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic&utm_campaign=SDK_Open_Demat&utm_content=registry_sidebar&channel=Organic&platform=web).
- TradeSmart API V2 documentation: <https://apidocs.tradesmartonline.in/v2/>.
- Bugs and questions: [GitHub issues](https://github.com/trade-smart/TradeSmart-Go-SDK/issues).
- Account and API access: <mailto:support@tradesmartonline.in>.
- Changes: [changelog](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CHANGELOG.md).
- Contributing: [CONTRIBUTING.md](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CONTRIBUTING.md).

## Licence

Apache License 2.0, see [LICENSE](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/LICENSE)
and [NOTICE](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/NOTICE).
Copyright (c) 2026 TradeSmart Fintech Securities Limited.
