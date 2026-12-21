package tradesmart_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// The client from the saved login (any TradeSmart SDK's login command) or the TRADESMART_* variables,
// reading the profile and the funds.
func Example() {
	ctx := context.Background()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	profile, err := client.Profile(ctx)
	if err != nil {
		log.Fatal(err)
	}
	limits, err := client.Margins(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if profile.UserID != nil && limits.Cash != nil {
		fmt.Println(*profile.UserID, "cash", limits.Cash.String())
	}
}

// FromEnv gives a silent client; FromEnvWith gives one that logs, the order outcome log included.
func ExampleFromEnv() {
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		// A *ConfigurationError naming the login commands when no login is found.
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	fmt.Println(client)
}

// A client built from what you pass; printing it shows only the client id, never the token.
func ExampleNew() {
	client, err := tradesmart.New("AB1234", &tradesmart.Options{AccessToken: tradesmart.NewSecret("test-access-token")})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	fmt.Println(client)
	fmt.Printf("%v\n", client)
	// Output:
	// TradeSmart(client_id=AB1234, environment=production)
	// TradeSmart(client_id=AB1234, environment=production)
}

// A LIMIT order on a test account, with a price far from the market and a tag to find it again.
func ExampleTradeSmart_PlaceOrder() {
	ctx := context.Background()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   "SBIN-EQ",
		Quantity:        1,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductCNC,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceText("250.05"), // a test account only: far below the market
		Tag:             "example-0001",
	})
	var rejected *tradesmart.OrderRejectedError
	var unknown *tradesmart.OrderStatusUnknownError
	switch {
	case errors.As(err, &rejected):
		fmt.Println("rejected:", rejected.Emsg)
	case errors.As(err, &unknown):
		fmt.Println("outcome unknown: look up example-0001 in Orders; never resend blindly")
	case err != nil:
		log.Fatal(err)
	default:
		fmt.Println("accepted:", orderID)
	}
}

// A large order in slices of at most the freeze quantity, on a test account.
func ExampleTradeSmart_PlaceSlicedOrder() {
	ctx := context.Background()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	res, err := client.PlaceSlicedOrder(ctx, tradesmart.PlaceSlicedOrderParams{
		Exchange:        tradesmart.ExchangeNFO,
		Tradingsymbol:   "YOUR_NFO_OPTION_SYMBOL",
		Quantity:        1800,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductNRML,
		OrderType:       tradesmart.OrderTypeLimit,
		Price:           tradesmart.PriceText("0.05"), // a test account only: far from the market
		Tag:             "slices-0001",
	})
	if err != nil && res == nil {
		log.Fatal(err)
	}
	fmt.Println(res.OrderIDs, res.Complete, res.UnsentQuantity)
}

// The unknown outcome of an order: it may exist. After a cancellation that came after sending, it also
// unwraps to the context's error.
func ExampleOrderStatusUnknownError() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	_, err = client.CancelOrder(ctx, "THE_ORDER_ID")
	var unknown *tradesmart.OrderStatusUnknownError
	if errors.As(err, &unknown) {
		fmt.Println(unknown.Endpoint, "may have executed; deadline:", errors.Is(err, context.DeadlineExceeded))
	}
}

// Every SDK error matches its ancestors with errors.As: a rejection is also an *APIError and a
// *TradeSmartError.
func ExampleAPIError() {
	var err error = &tradesmart.OrderRejectedError{APIError: tradesmart.APIError{
		TradeSmartError: tradesmart.TradeSmartError{Message: "PlaceOrder: order rejected"},
		Endpoint:        "PlaceOrder",
		Emsg:            "RMS: margin exceeds",
	}}
	var apiErr *tradesmart.APIError
	var base *tradesmart.TradeSmartError
	fmt.Println(errors.As(err, &apiErr), apiErr.Endpoint, apiErr.Emsg)
	fmt.Println(errors.As(err, &base))
	// Output:
	// true PlaceOrder RMS: margin exceeds
	// true
}

// Parameters are checked before anything is sent; the error names the wire key, never the value.
func ExampleRequestValidationError() {
	// An unroutable loopback address: should the check ever let the order through, it goes nowhere.
	cfg := tradesmart.DefaultConfig()
	cfg.BaseURL = "http://127.0.0.1:1"
	client, err := tradesmart.New("AB1234", &tradesmart.Options{AccessToken: tradesmart.NewSecret("test-access-token"), Config: &cfg})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	_, err = client.PlaceOrder(context.Background(), tradesmart.PlaceOrderParams{
		Exchange:        tradesmart.ExchangeNSE,
		Tradingsymbol:   "SBIN-EQ",
		Quantity:        1,
		TransactionType: tradesmart.TransactionTypeBuy,
		Product:         tradesmart.ProductCNC,
		OrderType:       tradesmart.OrderTypeLimit, // a LIMIT order without a price
	})
	var invalid *tradesmart.RequestValidationError
	if errors.As(err, &invalid) {
		for _, fe := range invalid.Errors {
			fmt.Println(strings.Join(fe.Loc, "."), "-", fe.Msg)
		}
	}
	// Output:
	// prc - a price is required
}

// A computed price put on the instrument's tick grid before it is sent.
func ExampleRoundToTick() {
	ltp := decimal.RequireFromString("812.37")
	limit, err := tradesmart.RoundToTick(ltp.Mul(decimal.RequireFromString("0.9")), decimal.RequireFromString("0.05"))
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(limit)
	// Output:
	// 731.15
}

// A stream instrument from its text form; the exchange may be in any letter case.
func ExampleParseScripKey() {
	key, err := tradesmart.ParseScripKey("nse|22")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(key, key.Exchange, key.Token)

	_, err = tradesmart.ParseScripKey("XYZ|22")
	fmt.Println(err)
	// Output:
	// NSE|22 NSE 22
	// Invalid request parameters: instruments.0 (unknown exchange)
}

// The enums are open string types: a word or a wire code in any letter case, and unknown words kept.
func ExampleParseProduct() {
	fmt.Println(tradesmart.ParseProduct("cnc") == tradesmart.ProductCNC, tradesmart.ProductCNC)
	future := tradesmart.ParseOrderStatus("SOME_NEW_STATUS")
	fmt.Println(future, future.IsKnown())
	// Output:
	// true C
	// SOME_NEW_STATUS false
}

// Settings from a JSON file: decode with UseNumber so integers stay integers.
func ExampleConfigFromMap() {
	dec := json.NewDecoder(strings.NewReader(`{"read_timeout": 20, "max_retries": 3, "rate_limit_mode": "raise"}`))
	dec.UseNumber()
	var values map[string]any
	if err := dec.Decode(&values); err != nil {
		log.Fatal(err)
	}
	cfg, err := tradesmart.ConfigFromMap(values)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(cfg.ReadTimeout, cfg.MaxRetries, cfg.RateLimitMode)

	_, err = tradesmart.ConfigFromMap(map[string]any{"max_retries": 2.0})
	fmt.Println(err)
	// Output:
	// 20s 3 raise
	// max_retries must be an integer >= 0
}

// The defaults of every setting; change a copy and pass it to New.
func ExampleDefaultConfig() {
	cfg := tradesmart.DefaultConfig()
	fmt.Println(cfg.ReadTimeout, cfg.MaxRetries, cfg.OrderRateLimitPerSecond, cfg.OrderRateLimitPerMinute)
	fmt.Println(cfg.UserAgent)
	// Output:
	// 10s 2 10 600
	// tradesmart-go/2.3.0
}

// A secret never shows in fmt or slog output; Reveal returns it.
func ExampleSecret() {
	secret := tradesmart.NewSecret("not-a-real-secret")
	fmt.Println(secret)
	fmt.Printf("%v %+v %#v\n", secret, secret, secret)
	fmt.Println(len(secret.Reveal()))
	// Output:
	// ***
	// *** *** ***
	// 17
}

// A range loop over the stream's messages, until ctx ends or the stream ends.
func ExampleTradeSmartStream_Messages() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stream, err := tradesmart.StreamFromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeTouchline(ctx, tradesmart.ScripKey{Exchange: "NSE", Token: "22"}); err != nil {
		log.Fatal(err)
	}
	for msg, err := range stream.Messages(ctx) {
		if err != nil {
			fmt.Println("loop ended:", err)
			break
		}
		if tick, ok := msg.(*tradesmart.TouchlineFeed); ok && tick.LastPrice != nil {
			fmt.Println("last", tick.LastPrice.String())
		}
	}
}

// A live option chain centred on the underlying's price, with an update handler.
func ExampleTradeSmartStream_OptionChain() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stream, err := tradesmart.StreamFromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	chain, err := stream.OptionChain(ctx, tradesmart.ExchangeNFO, "NIFTY", &tradesmart.OptionChainOptions{
		Underlying: "NSE|26000",
		Count:      5,
		OnUpdate: func(_ *tradesmart.LiveOptionChain, row *analytics.ChainRow) {
			if row.LastPrice != nil {
				fmt.Println(row.Strike, row.OptionType, row.LastPrice)
			}
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer func() { _ = chain.Close() }()
	<-ctx.Done()
}
