# Orders

Every call that changes your account: place, modify, cancel and exit orders, sliced orders, GTT and
OCO orders. **Trading involves real money.** Every block on this page that sends an order is for a
test account, with a limit price far from the market.

## The order calls

| Method | Endpoint | Returns |
| --- | --- | --- |
| `PlaceOrder(ctx, PlaceOrderParams)` | `PlaceOrder` | the order id |
| `ModifyOrder(ctx, orderID, ModifyOrderParams)` | `ModifyOrder` | the order id |
| `CancelOrder(ctx, orderID)` | `CancelOrder` | `orderID` |
| `ExitOrder(ctx, orderID, product)` | `ExitSNOOrder` | `orderID` (cover and bracket orders) |
| `PlaceSlicedOrder(ctx, PlaceSlicedOrderParams)` | `PlaceOrder`, once per slice | `*SlicedOrderResult` |
| `PlaceGtt` / `ModifyGtt` / `CancelGtt` | `PlaceGTTOrder` / `ModifyGTTOrder` / `CancelGTTOrder` | the alert id |
| `PlaceOco` / `ModifyOco` / `CancelOco` | `PlaceOCOOrder` / `ModifyOCOOrder` / `CancelOCOOrder` | the alert id |
| `OrderMargin(ctx, OrderMarginParams)` | `GetOrderMargin` | `*OrderMargin` (a read) |
| `Orders`, `OrderHistory`, `Trades`, `PendingGtts`, `TriggeredGtts` | the order book and GTT lists | reads |

Parameters are a struct passed by value. Enum fields take the SDK's constants
(`tradesmart.ExchangeNSE`, `tradesmart.ProductCNC`, `tradesmart.OrderTypeLimit`, ...); the enums are
open string types, so a wire code (`"C"`) or a word (`"CNC"`, `"cnc"`) works too. The zero value of an
optional field means "not given": a zero `Price`, a `nil` pointer, an empty string.

### Place

```go
orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	Quantity:        1,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductCNC,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceText("250.05"), // a test account only: far below the market
	Validity:        tradesmart.ValidityDay,
	Tag:             "mystrat-0001",
})
if err != nil {
	return err
}
fmt.Println("order", orderID)
```

A stop-loss limit order adds `TriggerPrice`; `OrderTypeSL` needs both prices, and the trigger must be
reached before the limit order is sent. TradeSmart does not accept MARKET orders from the API.

### Modify

A modify sends the order's fields as they should be after the change; `Validity` is required (an
empty one is a `*RequestValidationError`, so a modify never changes it silently).

```go
_, err := client.ModifyOrder(ctx, "THE_ORDER_ID", tradesmart.ModifyOrderParams{
	Exchange:      tradesmart.ExchangeNSE,
	Tradingsymbol: "SBIN-EQ",
	Quantity:      2,
	OrderType:     tradesmart.OrderTypeLimit,
	Price:         tradesmart.PriceText("249.90"),
	Validity:      tradesmart.ValidityDay,
})
return err
```

### Cancel and exit

`CancelOrder` returns once TradeSmart accepted the request, which is not the same as the order being
cancelled: read `Orders` or `OrderHistory` (or watch the stream) for the `CANCELED` status.
`ExitOrder(ctx, orderID, tradesmart.ProductCO)` exits a cover or bracket order.

### Cover and bracket orders

`ProductCO` needs `BookLossPrice`; `ProductBO` needs `BookLossPrice` and `BookProfitPrice`;
`TrailPrice` sets a trailing stop on either.

### After-market orders (AMO)

Set `Amo: true` to place an order outside market hours; it is always sent as `"Yes"` or `"No"`.

### Margin before you order

`OrderMargin` is a read (retried like one, no outcome log line):

```go
m, err := client.OrderMargin(ctx, tradesmart.OrderMarginParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	Quantity:        1,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductCNC,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceText("250.05"),
})
if err != nil {
	return err
}
fmt.Println(m.Raw)
```

## Prices and quantities

A price is a `tradesmart.Price`, built by one of four functions. Its wire text is always plain decimal
text, never an exponent:

| Build it with | Sent as |
| --- | --- |
| `tradesmart.PriceOf(d)` (a `decimal.Decimal`) | its digits with its scale: a price read as `"101.10"` goes back as `101.10` |
| `tradesmart.PriceText("250.05")` | its own digits; `"1e2"` is `100`, `"+007.50"` is `7.50` |
| `tradesmart.PriceInt(2000)` | `2000` |
| `tradesmart.PriceFloat(101.1)` | the shortest text that reads back as the same float: `101.1` |

A `float64` is binary: `PriceFloat(0.1 + 0.2)` is sent as `0.30000000000000004`. Prefer `PriceOf` and
`PriceText`, and put a computed price on the tick grid first:

```go
ltp := decimal.RequireFromString("812.37")
tick := decimal.RequireFromString("0.05")
limit, err := tradesmart.RoundToTick(ltp.Mul(decimal.RequireFromString("0.9")), tick)
if err != nil {
	return err
}
fmt.Println(limit.String()) // 731.15
```

A price read from the server (`order.Price`, `quote.LastPrice`) is a `*decimal.Decimal`; send it back
with `tradesmart.PriceOf(*order.Price)` and the wire text keeps the server's digits.

`Quantity` is in the exchange's trade units. On NFO and MCX that is a whole multiple of the lot size
(two lots of 75 are 150).

## Validation before sending

Every order call checks its parameters before anything is sent: required fields, positive
quantities, the prices each order type needs and refuses, known enums, text without control
characters. A failure is a `*tradesmart.RequestValidationError` whose `Errors` name each field by its
wire key (`prc`, `trgprc`, `qty`), never its value; nothing is sent and no outcome line is logged.

```go
_, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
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
		fmt.Println(fe.Loc, fe.Msg)
	}
}
```

## Price-band refusals

When the price is outside the exchange's LPP band or circuit limits, TradeSmart answers `Not_Ok` and the
call returns a `*tradesmart.PriceBandError`: an `*OrderRejectedError` (so `errors.As` into either type
works and every field is kept) for `PlaceOrder`, `PlaceMultiOrder`, `ModifyOrder` and `ExitOrder`. Re-price
before sending again; the SDK never resends. `tradesmart.RejectionKind(*o.RejectReason)` classifies the
reason of a `REJECTED` order-book row the same way. See [Errors](errors.md#price-band-refusals).

## Order status lifecycle

Every order row has a `Status` (`*tradesmart.OrderStatus`):

| Status | Meaning | Final? |
| --- | --- | --- |
| `PENDING` | Order accepted; awaiting further exchange events | no |
| `OPEN` | Open and working at the exchange | no |
| `TRIGGER_PENDING` | Waiting for its trigger (stop-loss orders) | no |
| `COMPLETE` | Fully executed | **yes** |
| `CANCELED` | Cancelled | **yes** |
| `REJECTED` | Rejected by risk checks or the exchange (`RejectReason` says why) | **yes** |

Treat only `COMPLETE`, `CANCELED` and `REJECTED` as final, and do not rely on a particular sequence of
states. A partly executed order is not final: read `FilledQuantity` and `AveragePrice`. `OrderStatus`
is an **open enum** (a string type): a status word TradeSmart adds later is kept as it came, and
`IsKnown()` reports `false` for it. Compare with the constants (`*o.Status ==
tradesmart.OrderStatusOpen`).

`OrderHistory(ctx, orderID)` returns one entry per state change. For the **current** status read the
order's row in `Orders`, which has exactly one row per order:

```go
final := map[tradesmart.OrderStatus]bool{
	tradesmart.OrderStatusComplete: true,
	tradesmart.OrderStatusCanceled: true,
	tradesmart.OrderStatusRejected: true,
}
orderID := "THE_ORDER_ID"
for range 30 {
	orders, err := client.Orders(ctx)
	if err != nil {
		return err
	}
	for _, o := range orders {
		if o.OrderID != nil && *o.OrderID == orderID && o.Status != nil && final[*o.Status] {
			fmt.Println("final:", *o.Status)
			return nil
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
	}
}
```

For a running strategy prefer live order updates (`SubscribeOrders` on the [stream](streaming.md)) to
polling.

## Recovery: tag every order, never resend blindly

The SDK **never retries** a `PlaceOrder`, `PlaceMultiOrder`, `ModifyOrder`, `CancelOrder`,
`ExitSNOOrder`, GTT write (`PlaceGTTOrder`, `ModifyGTTOrder`, `CancelGTTOrder`), OCO write
(`PlaceOCOOrder`, `ModifyOCOOrder`, `CancelOCOOrder`) or iceberg write request. Each reaches the server
at most once: the request body is never re-read, a redirect is never followed, and nothing retries it.
When a request may have reached TradeSmart but no definitive answer came back (a read timeout, a
connection dropped after sending, a gateway error page, an unreadable answer) the call returns an
**`*tradesmart.OrderStatusUnknownError`**. The order may exist.

**Your context cancelled after the request was sent** gives the same error, and it also unwraps to
the context's error: both `errors.As(err, &unknown)` and `errors.Is(err, context.Canceled)` hold. A
context cancelled **before** sending (while the call waited for the rate limiter or a connection)
returns the context's error alone: nothing was sent
([Contexts, goroutines and shutdown](contexts-goroutines-and-shutdown.md)).

A failure that provably happened _before_ sending (cannot connect, connect timeout, no free
connection) is a `*NetworkError` or `*RequestTimeoutError` instead: nothing was sent, so trying again
is safe.

**Tag every order.** Pass a short `Tag` that is unique per order. It is sent as TradeSmart's `remarks`
field and comes back as `Order.Tag`, `OrderHistoryEntry.Tag` and `OrderUpdate.Tag`.

```go
tag := fmt.Sprintf("mystrat-%d", time.Now().UnixNano()%1_000_000)
orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	Quantity:        1,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductCNC,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceText("250.05"), // a test account only
	Tag:             tag,
})
var rejected *tradesmart.OrderRejectedError
var unknown *tradesmart.OrderStatusUnknownError
switch {
case errors.As(err, &rejected):
	fmt.Println("rejected:", rejected.Emsg) // definite: nothing to reconcile
case errors.As(err, &unknown):
	// A fresh context: the call's own may be the one that was cancelled.
	check, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for i := 0; i < 5 && orderID == ""; i++ { // the order book can lag a little
		orders, readErr := client.Orders(check)
		if readErr != nil {
			return readErr
		}
		for _, o := range orders {
			if o.Tag != nil && *o.Tag == tag && o.OrderID != nil {
				orderID = *o.OrderID
			}
		}
		if orderID == "" {
			time.Sleep(2 * time.Second)
		}
	}
	// Found: it exists, follow it and do NOT place it again. Not found: alert a human.
	fmt.Println("outcome unknown; found:", orderID)
case err != nil:
	return err
}
```

Rules that keep you out of duplicate orders:

1. Never wrap an order call in your own retry loop (and no retry library around it).
2. After an `*OrderStatusUnknownError`, look for the tag **before** deciding anything. Found: the order
   exists, follow it. Not found: look again a little later; place a new order only when you are sure
   the first one does not exist (and give it a **new** tag).
3. The same applies to modify and cancel: read `OrderHistory` to see whether the change happened.
4. After a stream reconnect, call `Orders` and `Positions`: updates sent while the stream was down are
   not replayed.

## Rate limits

TradeSmart documents orders at 30 per second and 600 per minute, but most client accounts are held to
10 per second. TradeSmart also enforces **600 order calls per user per minute, and it counts
modifications and cancellations too**. Each client paces its order calls with two sliding windows,
`OrderRateLimitPerSecond` (default 10) and `OrderRateLimitPerMinute` (default 600); above 10 per
second needs an exchange-approved algo ID. `PlaceOrder`, `ModifyOrder`, `CancelOrder` and `ExitOrder`
(and every slice of `PlaceSlicedOrder`, and `PlaceMultiOrder` through `Request`) share the one count, in
both windows; GTT, OCO and iceberg calls are not counted. In the default `RateLimitWait` mode an order
call waits for a free slot, at most `OrderRateLimitMaxWait` (1 s); a longer wait fails with a
`*RateLimitError` whose `RetryAfter` says how long, and nothing is sent. `RateLimitRaise` fails at
once. The message names the window that refused, for example
`client-side rate limit for orders (600 per minute)` or `(10 per second)`; when both windows refuse it
names the one with the longer wait, the per-second window on a tie. If your account is still on a lower
limit (the server refuses with "... exceeds Limit 200 for user"), lower `OrderRateLimitPerMinute`.
Quotes have their own windows (100 per second, 1000 per minute), and so do candles (100 per second, 500
per minute) and `GetOptionChain` (5 per second, 60 per minute). Each client has its own
windows: two clients for two accounts never slow each other down.

**A cancel can wait or be refused.** Because cancels share the count, a `CancelOrder` (or `ModifyOrder`,
`ExitOrder`) in a heavy burst can wait up to `OrderRateLimitMaxWait` or fail with a `*RateLimitError`
without being sent. Code that cancels in a hurry, such as a risk exit, should catch the `*RateLimitError`
on a cancel and send it again after its `RetryAfter`: nothing was sent, so sending it again is safe.

### Algo ID

An exchange-approved algo ID goes in `ClientConfig.AlgoID` (sent on every `PlaceOrder` and
`ModifyOrder`) or per call in `PlaceOrderParams.AlgoID` (a `*string`; `nil` uses the configuration's).

## Sliced orders

`PlaceSlicedOrder` sends a large order as several `PlaceOrder` calls, each at most the exchange's
freeze quantity (from the script master and `SecurityInfo`) or your `MaxSliceQuantity`, in whole lots.
Every slice carries the same `Tag`, so `Orders` finds them all.

```go
lots := int64(40)
res, err := client.PlaceSlicedOrder(ctx, tradesmart.PlaceSlicedOrderParams{
	Exchange:        tradesmart.ExchangeNFO,
	Tradingsymbol:   "YOUR_NFO_SYMBOL",
	Quantity:        lots * 75,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductNRML,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceText("0.05"), // a test account only: far from the market
	Tag:             "slices-0001",
})
var unknown *tradesmart.OrderStatusUnknownError
switch {
case errors.As(err, &unknown):
	// A slice may have been placed: the partial result is in unknown.SlicedResult.
	if unknown.SlicedResult != nil {
		fmt.Println("placed before the unknown slice:", unknown.SlicedResult.OrderIDs)
	}
	return err
case err != nil && res == nil:
	return err // refused before anything was sent
}
fmt.Println(res.Complete, res.OrderIDs, res.PlacedQuantity, res.UnsentQuantity)
if res.Error != nil {
	fmt.Println("stopped at a definite failure:", res.Error)
}
```

Sending stops at the first failure. A definite one (a rejection, a rate-limit refusal) comes back in
the result: `Complete` false, `Error` set, and a `nil` error. An ambiguous one is an
`*OrderStatusUnknownError` with the partial result in `SlicedResult`. A context cancelled between
slices returns the partial result **and** the context's error. `MaxSlices` (default 25) caps the
number of slices; a plan that needs more is refused before anything is sent.

## GTT orders

A GTT (good-till-triggered) is an alert held on TradeSmart's server: when the value its alert type
watches crosses `TriggerValue`, the server sends the order. A GTT whose condition is already true
fires at once. `Tag` is required on a GTT: it is how you find it in `PendingGtts` after an unclear
outcome.

```go
alertID, err := client.PlaceGtt(ctx, tradesmart.PlaceGttParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	AlertType:       tradesmart.GttAlertTypeLTPBelow,
	TriggerValue:    tradesmart.PriceText("200"), // far below the market: a test account only
	Quantity:        1,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductCNC,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceText("200"),
	Tag:             "gtt-0001",
})
if err != nil {
	return err
}
pending, err := client.PendingGtts(ctx)
if err != nil {
	return err
}
fmt.Println(alertID, len(pending), "pending")
_, err = client.CancelGtt(ctx, alertID)
return err
```

`ModifyGtt` sends every field again (also the unchanged ones), and `Validity` and `AlertValidity` are
required there. Success is the server's `Oi created` / `Oi replaced` / `OI deleted` with an alert id;
`Invalid Oi` on a modify or cancel is an `*OrderRejectedError` (the alert is gone or never existed);
anything else is an `*OrderStatusUnknownError` (check `PendingGtts`).

## OCO orders

An OCO (one-cancels-other) is a multi-day exit held on TradeSmart's server: a stop-loss and a target
order wait behind their own trigger values; when the last price reaches one, that order is sent and
the other is cancelled. `TransactionTypeSell` closes a long position (stop-loss trigger below the
target trigger), `TransactionTypeBuy` a short one.

```go
alertID, err := client.PlaceOco(ctx, tradesmart.PlaceOcoParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	TransactionType: tradesmart.TransactionTypeSell,
	Quantity:        1,
	Product:         tradesmart.ProductCNC,
	StopLoss: tradesmart.OcoLeg{ // far below the market: a test account only
		TriggerValue: tradesmart.PriceText("200"),
		Price:        tradesmart.PriceText("199.5"),
	},
	Target: tradesmart.OcoLeg{ // far above the market
		TriggerValue: tradesmart.PriceText("2000"),
		Price:        tradesmart.PriceText("2000"),
	},
	Tag: "oco-0001",
})
if err != nil {
	return err
}
fmt.Println("oco", alertID)
```

Read an OCO back from `PendingGtts` (or `TriggeredGtts`): `IsOco()` tells it from a plain GTT, and
`StopLoss()` and `Target()` return the side (`*tradesmart.OcoSide`: the leg row and its trigger value),
chosen by the trigger values, never by slot:

```go
rows, err := client.PendingGtts(ctx)
if err != nil {
	return err
}
for i := range rows {
	g := &rows[i]
	if !g.IsOco() {
		continue
	}
	if sl, tg := g.StopLoss(), g.Target(); sl != nil && tg != nil {
		fmt.Println("stop-loss at", sl.TriggerValue.String(), "target at", tg.TriggerValue.String())
	}
}
```

`ModifyOco` sends the whole OCO again (`Validity` and `AlertValidity` required); `CancelOco` cancels
it. The success words are `OI created`, `OI replaced` and `OI deleted`, with the GTT rules otherwise.

## Order logging

Every order write logs one line on the logger `tradesmart.orders`: `accepted`, `rejected`, `not_sent`
or `unknown` (with a WARNING `<Endpoint>: order status unknown; check orders() before acting`, or
`<Endpoint>: outcome unknown - check orders()` when your context ended after sending; a GTT or OCO write
says `pending_gtts()` instead), the id and the time taken. Never a token, a price or a symbol. The
client logs only when you give it a logger ([Logging](logging.md)).

## Multi-leg and basket orders

The SDK has no basket call. `PlaceMultiOrder` is reachable through `client.Request` (marked
state-changing by name: sent at most once, never retried); place legs one by one with their own tags
when you need to reconcile them.
