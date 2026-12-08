# Option-chain analytics

The package `github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics` computes the put-call ratio (PCR),
max pain and the open-interest buildup. Its values are `decimal.Decimal`, exact like every price of the
SDK. It works on an `*analytics.OptionChainSnapshot`, which comes from a REST call, from a live option
chain or from your own data.

## Where a snapshot comes from

**REST, once:** `OptionChainSnapshot` reads the chain (`OptionChain`), then quotes every contract, one
after another:

```go
snap, err := client.OptionChainSnapshot(ctx, tradesmart.ExchangeNFO, "NIFTY30DEC25C24000",
	tradesmart.PriceText("24000"), 5) // 5 strikes each side: 4 * 5 contracts, 21 requests
if err != nil {
	return err
}
fmt.Println(len(snap.Rows), "rows at", snap.FetchedAt.Format(time.TimeOnly), "missing:", snap.Missing)
```

It sends one `GetOptionChain` and one `GetQuotes` per contract (101 requests at `count` 25; a `count`
of 0 means 25), within the client's rate limits. A contract whose quote is refused for that contract
alone is named in `Missing` instead of failing the call; any other error ends the call. Rows
are sorted by strike, calls before puts.

**Live, with no requests:** a live option chain on the stream keeps the same rows current from ticks;
`Snapshot()` gives its values at that moment ([Streaming](streaming.md)). Use it to watch a chain:
polling `OptionChainSnapshot` costs a hundred requests a time.

**Your own data:** build the snapshot yourself, as `examples/analytics` does.

## Put-call ratio

```go
snap, err := client.OptionChainSnapshot(ctx, tradesmart.ExchangeNFO, "NIFTY30DEC25C24000",
	tradesmart.PriceText("24000"), 10)
if err != nil {
	return err
}
byOI, err := snap.PCR("oi") // or analytics.PCR(snap, "oi"); "" means "oi"
if err != nil {
	return err
}
byVolume, err := snap.PCR("volume")
if err != nil {
	return err
}
if byOI != nil && byVolume != nil {
	fmt.Println("PCR", byOI.StringFixed(2), "by volume", byVolume.StringFixed(2))
}
```

PCR is the sum over the puts (`PE`) divided by the sum over the calls (`CE`) of the open interest or the
volume. A missing value counts as zero, and only the option types `CE` and `PE`, exactly, count. The
quotient is rounded to 28 decimal places. It is `nil` when the calls sum to zero (or the snapshot is
`nil`). Any other `by` is an error wrapping `analytics.ErrInvalidInput`.

## Max pain

```go
snap, err := client.OptionChainSnapshot(ctx, tradesmart.ExchangeNFO, "NIFTY30DEC25C24000",
	tradesmart.PriceText("24000"), 10)
if err != nil {
	return err
}
if pain := snap.MaxPain(); pain != nil { // or analytics.MaxPainOf(snap)
	fmt.Println("max pain at", pain.Strike.String())
	for _, p := range pain.Payouts {
		fmt.Println(p.Strike.String(), p.Amount.String())
	}
}
```

Max pain is the strike at which option buyers would be paid the least if the underlying settled there:
for each distinct strike `s` of the rows, the sum over the calls of `oi * max(0, s - K)` plus the sum over
the puts of `oi * max(0, K - s)`. Ties go to the lowest strike. `Payouts` lists every candidate in
ascending strike order. The result is `nil` when no row has an open interest.

## Buildup

A price move read together with an open-interest move:

| Price | Open interest | State |
| --- | --- | --- |
| up | up | `long_buildup` |
| up | down | `short_covering` |
| down | up | `short_buildup` |
| down | down | `long_unwinding` |
| no change, or unknown | either | `neutral` |

Three ways to get one:

```go
// From REST: the price change since the previous close and the open-interest change since 00:00 IST
// (one Quote and one HistoricalData call), basis "since_open".
reading, err := client.Buildup(ctx, tradesmart.ExchangeNFO, "43210")
if err != nil {
	return err
}
fmt.Println(reading.State, reading.Basis)

// From a stream snapshot (the full day: last price against the previous close, open interest against
// the previous day's), basis "previous_close_and_previous_oi".
values, err := stream.Snapshot("NFO|43210") // nil before the first tick of a subscribed instrument
if err != nil {
	return err
}
fmt.Println(analytics.BuildupFromSnapshot(values).State)

// From your own changes.
up, down := decimal.RequireFromString("2.5"), decimal.RequireFromString("-1500")
fmt.Println(analytics.ClassifyBuildup(&up, &down)) // short_covering

// From float changes (your own maths, or Greeks): NaN, an infinity or nil is neutral, never a panic.
priceMove, oiMove := 2.5, math.NaN()
fmt.Println(analytics.ClassifyBuildupFloat(&priceMove, &oiMove)) // neutral
```

Classify float changes with `ClassifyBuildupFloat`; do not convert them with `decimal.NewFromFloat`,
which panics on NaN and an infinity.

A change with a missing side is `nil` in the reading, and the state is then `neutral`.
