# Instruments and market data

Everything on this page is read-only. Reads are retried on a dropped connection, a timeout, an HTTP
429 or a 5xx (`MaxRetries`, default 2, with backoff), and a list read returns an empty, non-nil slice
when TradeSmart has no data.

## Find an instrument

`SearchInstruments` searches by text. Orders use the exchange and the **trading symbol**; quotes,
candles and the stream use the **token**.

```go
matches, err := client.SearchInstruments(ctx, "NIFTY")
if err != nil {
	return err
}
for _, m := range matches {
	if m.Exchange != nil && m.Tradingsymbol != nil && m.Token != nil && m.LotSize != nil {
		fmt.Println(*m.Exchange, *m.Tradingsymbol, *m.Token, "lot", *m.LotSize)
	}
}
```

`SecurityInfo(ctx, exchange, token)` returns an instrument's properties: lot size, tick size, freeze
quantity (`Frzqty`), price bands and margins.

## The script master

The script master is TradeSmart's daily list of every instrument of an exchange.
`DownloadInstruments` saves it as a file and returns its path; `Instruments` returns its rows, each a
`map[string]string` of column name to text:

```go
rows, err := client.Instruments(ctx, tradesmart.ExchangeNSE, nil)
if err != nil {
	return err
}
fmt.Println(len(rows), "NSE instruments")
path, err := client.DownloadInstruments(ctx, tradesmart.ExchangeNFO, &tradesmart.DownloadInstrumentsOptions{
	DestDir: "instruments",
})
if err != nil {
	return err
}
fmt.Println("saved", path)
```

The file is kept in the user cache folder (`%LOCALAPPDATA%\tradesmart\Cache` on Windows,
`$XDG_CACHE_HOME/tradesmart` or `~/.cache/tradesmart` elsewhere), or in `ClientConfig.InstrumentsDir`
or `DestDir`. It is downloaded again only when needed: a file saved after the last daily refresh
(`ScriptMasterRefreshTime`, 07:00 IST) is used as it is; an older one is checked with the server at
most every `ScriptMasterRecheckMinutes` (15) with a conditional request. `Force: true` downloads it
anyway. When the check fails (a network error, a timeout or a 5xx) the saved file is used and one
WARNING is logged.

Several clients and programs can share the folder. A new download is written to a temporary file and
renamed over the old one, so a reader never sees half a file, and a client still reading the old copy
keeps it (on Windows the SDK opens its files with delete sharing, so the replace is not blocked). A
program of your own that holds the file open on Windows without delete sharing does block it: the
download then fails with an error that says the saved copy is unchanged.

## Quotes

```go
q, err := client.Quote(ctx, tradesmart.ExchangeNSE, "22")
if err != nil {
	return err
}
if q.LastPrice != nil && q.Bp1 != nil && q.Sp1 != nil {
	fmt.Println("last", q.LastPrice.String(), "bid", q.Bp1.String(), "ask", q.Sp1.String())
}
```

A `*Quote` has five levels of depth (`Bp1`..`Bp5`, `Bq1`..`Bq5`, `Sp1`..`Sp5`, `Sq1`..`Sq5`), the day's
`Open`, `High`, `Low`, `Close`, `Volume`, the circuit limits (`Lc`, `Uc`) and more. Quotes are paced
client-side at 100 per second and 1000 per minute.

## Candles

`HistoricalData` returns intraday candles, newest first. Times are `tradesmart.TimeInput` values:
`tradesmart.At(t)`, `tradesmart.Epoch(sec)`, `tradesmart.Date(y, m, d)` (00:00 IST that day) or
`tradesmart.TimeText("2026-11-30T09:15:00+05:30")`. The interval is in minutes, as text: 1, 3, 5, 10,
15, 30, 60, 120 or 240.

```go
now := time.Now()
candles, err := client.HistoricalData(ctx, tradesmart.ExchangeNSE, "22", &tradesmart.HistoricalDataOptions{
	From:     tradesmart.At(now.Add(-2 * time.Hour)),
	To:       tradesmart.At(now),
	Interval: "5",
})
if err != nil {
	return err
}
for _, c := range candles {
	if c.Time != nil && c.Intc != nil {
		fmt.Println(c.Time.In(tradesmart.IST).Format(time.TimeOnly), "close", c.Intc.String())
	}
}
```

`DailyHistory(ctx, exchange, tradingSymbol, from, to)` returns daily candles by trading symbol:

```go
days, err := client.DailyHistory(ctx, tradesmart.ExchangeNSE, "SBIN-EQ",
	tradesmart.Date(2026, time.November, 2), tradesmart.Date(2026, time.November, 27))
if err != nil {
	return err
}
fmt.Println(len(days), "days")
```

A date-time without an offset is refused (its instant would depend on a guessed time zone); a date
that does not exist, such as 30 February, is refused too. Every date-time the server sends is read in
IST (`tradesmart.IST`, a fixed UTC+05:30).

## Option chains

`OptionChain(ctx, exchange, tradingSymbol, strikePrice, count)` lists `count` (1 to 50) strikes on
either side of a strike, calls and puts, from one REST request (paced at 5 per second and 60 per
minute). For a chain that keeps itself current, use the stream's
[live option chain](streaming.md#live-option-chains).

```go
contracts, err := client.OptionChain(ctx, tradesmart.ExchangeNFO, "YOUR_NFO_OPTION_SYMBOL",
	tradesmart.PriceInt(24000), 5)
if err != nil {
	return err
}
for _, oc := range contracts {
	if oc.Tradingsymbol != nil && oc.Token != nil {
		fmt.Println(*oc.Tradingsymbol, *oc.Token)
	}
}
```

## Your account

| Method | Returns |
| --- | --- |
| `Profile(ctx)` | `*UserDetails`: name, client id, exchanges and products enabled |
| `Margins(ctx)` | `*Limits`: cash, collateral, margin used, payin and payout |
| `Positions(ctx)` | `[]Position`: net quantity, average prices, realised and unrealised P&L |
| `Holdings(ctx, opts)` | `[]Holding`: by product (`HoldingsOptions.Product`, default CNC) |
| `Orders(ctx)`, `Trades(ctx)` | today's order book and trade book |
| `GttAlertTypes(ctx)` | the GTT alert families enabled for the account |

## Any endpoint, raw

`client.Request(ctx, endpoint, payload, opts)` calls any endpoint by name, for example one TradeSmart
adds later, and returns the parsed JSON as it came: a `*tradesmart.RawObject` (keys in order, numbers as their exact
text) or a `[]any`. A `tradesmart.Payload` keeps its keys in order; a `map[string]any` sends them
sorted. `uid` is added when the payload has none. A value may be text, a decimal, a `Price`, an
integer, a bool (sent as `Yes` or `No`), an SDK enum, a nested `Payload` or map, or a `[]any` of these; a
`float64`, a `nil`, a repeated key or nesting deeper than 100 levels is a `*RequestValidationError`
before anything is sent.

```go
reply, err := client.Request(ctx, "GetQuotes", map[string]any{"exch": "NSE", "token": "22"}, nil)
if err != nil {
	return err
}
if obj, ok := reply.(*tradesmart.RawObject); ok {
	fmt.Println(obj.Keys())
}
```

The order, GTT, OCO and iceberg endpoints are recognised by name (any letter case) and keep every
safety rule: sent at most once, never retried, an unclear outcome an `*OrderStatusUnknownError`. Mark
any other state-changing endpoint with `&tradesmart.RequestOptions{StateChanging: true}`.
