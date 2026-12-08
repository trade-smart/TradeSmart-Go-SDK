# Option Greeks

The SDK estimates an option's implied volatility and Greeks in two ways: the client method
`OptionGreeks`, which reads the prices it needs from TradeSmart, and the package
`github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks`, which works on numbers you give it and needs no
account or network.

The values are **model estimates** (European models, binary floating-point maths). They may differ from
other platforms' figures and must not be the sole basis of a risk decision.

## The models

- **Black-76** on the underlying future's price: the default. Use it for index and stock options, whose
  futures already price in dividends and carry.
- **Black-Scholes-Merton** (`"bsm"`) on the spot price with a continuous annual dividend yield.

Units: time to expiry in years of 365 days; rate and dividend yield annual and continuously compounded
(`0.065` is 6.5 %, `greeks.DefaultRate`); theta per calendar day, vega per volatility point (0.01), rho
per 1 % of rate. Black-76 rho holds the future's price fixed.

## From TradeSmart: `OptionGreeks`

Give the option's exchange and trading symbol. The client finds the option in the script master,
selects its underlying future (the one of the option's expiry, else the nearest later, else the nearest
earlier), quotes the future and the option (at most two `GetQuotes`), and solves for the implied
volatility:

```go
g, err := client.OptionGreeks(ctx, tradesmart.ExchangeNFO, "NIFTY30DEC25C24000", nil)
if err != nil {
	return err
}
fmt.Println(g.Status, g.Model, g.YearsToExpiry)
if g.IV != nil && g.Delta != nil {
	fmt.Printf("iv %.4f delta %.4f\n", *g.IV, *g.Delta)
}
if g.UnderlyingTradingsymbol != nil {
	fmt.Println("priced on", *g.UnderlyingTradingsymbol)
}
```

The result, a `*greeks.OptionGreeks`, carries every input it used (prices, the future, the model, the
rate, the expiry instant), so a figure can always be explained.

`*tradesmart.OptionGreeksOptions` changes the inputs:

```go
rate := 0.07
g, err := client.OptionGreeks(ctx, tradesmart.ExchangeNFO, "NIFTY30DEC25C24000", &tradesmart.OptionGreeksOptions{
	Rate:        &rate,                           // nil: greeks.DefaultRate (6.5 %)
	OptionPrice: tradesmart.PriceText("152.40"),  // the zero Price quotes the option
	SpotPrice:   tradesmart.PriceText("24010.5"), // given: Black-Scholes-Merton, no future quoted
	ExpiryTime:  "15:30",                         // "HH:MM" or "HH:MM:SS" IST; "" is the exchange's close
})
if err != nil {
	return err
}
_ = g
```

Give `UnderlyingPrice` instead of `SpotPrice` to price on a future's price you already have (Black-76,
nothing quoted for the underlying). Setting both is refused. `DividendYield` is the index's yield, or for
a currency option the foreign interest rate: it carries a future of another expiry to the option's
expiry (not on MCX, whose options are written on the future).

### Status

Every result has a `Status`; a missing price is a status, not an error:

| Status | Meaning |
| --- | --- |
| `ok` | Greeks at the solved volatility |
| `near_expiry` | As `ok`, with under 30 minutes to expiry (time is floored at one minute in the formulas) |
| `expired` | Past the expiry instant: the option is not quoted; `Price` is the intrinsic value |
| `price_at_or_below_intrinsic` | The option's price is at or below its discounted intrinsic value (plus half a tick), or no volatility up to 500 % reproduces it: `IV` is nil, the Greeks are the at-expiry ones |
| `no_price` | No usable option or underlying price (a quote without a last price, for example) |

A value that is not a finite number is `nil`: a result never holds NaN or an infinity.

### Errors

Invalid input is an error that wraps `greeks.ErrInvalidInput`, returned before anything is read or sent:
a NaN or infinite `Rate` or `DividendYield`, a `PriceText` outside the decimal grammar, a malformed
`ExpiryTime`, both `SpotPrice` and `UnderlyingPrice`. After the script master is read, an option that is
not in it, or no usable future, wraps it too. An unknown exchange is a `*tradesmart.RequestValidationError`,
and the download and the quotes fail as those calls fail ([Errors](errors.md)).

```go
_, err := client.OptionGreeks(ctx, tradesmart.ExchangeNFO, "NIFTY30DEC25C24000",
	&tradesmart.OptionGreeksOptions{ExpiryTime: "3:30 pm"})
if errors.Is(err, greeks.ErrInvalidInput) {
	fmt.Println("check the inputs:", err)
}
```

## Offline: the `greeks` package

The same maths on your own numbers, with no client:

```go
// A model price and Greeks from a volatility.
bs, err := greeks.BlackScholes(24000, 24100, 7.0/365, greeks.DefaultRate, 0.14, "CE", 0)
if err != nil {
	return err
}
b76, err := greeks.Black76(24060, 24100, 7.0/365, greeks.DefaultRate, 0.14, "PE")
if err != nil {
	return err
}

// The volatility a traded price implies (nil when none in 0.01 % to 500 % reproduces it).
iv, err := greeks.ImpliedVolatility(150, 24060, 24100, 7.0/365, greeks.DefaultRate, "CE", nil)
if err != nil {
	return err
}

// The implied volatility and Greeks of a traded price, with the expiry-day rules and the statuses above.
traded, future := 150.0, 24060.0
g, err := greeks.GreeksFromPrice(&traded, &future, 24100, 7.0/365, greeks.DefaultRate, "CE",
	&greeks.FromPriceOptions{TickSize: 0.05})
if err != nil {
	return err
}
fmt.Println(bs.Status, b76.Status, iv != nil, g.Status)
```

The option type is `"CE"`/`"CALL"` or `"PE"`/`"PUT"`; the model `"black76"` (the default) or `"bsm"`,
in any case. `examples/greeks` is a runnable version.

## Expiry-day safety

On expiry day prices are thin and time is short. The package floors time to expiry at one minute
(`YearsToExpiry` still reports the real value), clamps the internal `d1`/`d2` to ±40, and reports
`near_expiry` under 30 minutes. A stale last price above what any volatility up to 500 % gives has no
implied volatility either: it is reported as `price_at_or_below_intrinsic` with `IV` nil, never as a
wild number.
