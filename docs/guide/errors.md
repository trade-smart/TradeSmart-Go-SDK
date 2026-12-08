# Errors

Every SDK error is a pointer to one of the types below. Each type embeds its parent, and its `As`
method lets `errors.As` find every ancestor: an `*OrderRejectedError` also matches `*APIError` and
`*TradeSmartError`, so you can handle a family at once. A `*PriceBandError` is an `*OrderRejectedError`
as well, so a handler of a rejection still catches it. A runtime failure is always an error, never a
panic.

```text
*TradeSmartError                 every SDK error (Message)
├── *ConfigurationError          bad settings, missing keys, no login, a closed client; nothing sent
├── *RequestValidationError      a parameter failed the SDK's checks (Errors []FieldError); nothing sent
├── *SubscriptionLimitError      more than 1000 stream subscriptions; nothing sent
├── *ResponseParseError          a reply that is not the expected JSON (Body, redacted)
├── *OrderStatusUnknownError     a state-changing call may or may not have executed (Endpoint, Body, SlicedResult)
├── *TransportError              network-level failures
│   ├── *NetworkError            could not connect, or the connection was lost
│   └── *RequestTimeoutError     a timeout
└── *APIError                    an error answer (Endpoint, Emsg, HTTPStatus, Raw, RequestTime)
    ├── *AuthenticationError     a missing, invalid or expired token or key
    ├── *OrderRejectedError      TradeSmart refused a state-changing call: nothing was placed
    │   └── *PriceBandError      the price is outside the LPP band or circuit limits (an order call)
    ├── *RateLimitError          HTTP 429 or the client's own limiter (RetryAfter)
    ├── *NotFoundError           HTTP 404
    └── *ServerError             HTTP 5xx on a read
```

## Matching errors

```go
_, err := client.Orders(ctx)
var auth *tradesmart.AuthenticationError
var limited *tradesmart.RateLimitError
var apiErr *tradesmart.APIError
var transport *tradesmart.TransportError
switch {
case err == nil:
case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
	return err // your context ended
case errors.As(err, &auth):
	fmt.Println("log in again")
case errors.As(err, &limited):
	if limited.RetryAfter != nil {
		fmt.Println("retry after", *limited.RetryAfter)
	}
case errors.As(err, &apiErr):
	fmt.Println(apiErr.Endpoint, apiErr.Emsg)
case errors.As(err, &transport):
	fmt.Println("network:", transport.Message)
default:
	return err
}
```

Match the most specific type first: `errors.As(err, &apiErr)` is true for every API error kind.

## Price-band refusals

A `Not_Ok` answer to `PlaceOrder`, `PlaceMultiOrder` (through `Request`), `ModifyOrder` or `ExitOrder` whose
reason holds an observed price-band text (an LPP range or a circuit limit) is a `*PriceBandError`. It is an
`*OrderRejectedError` with every field kept, so a handler of a rejection still catches it; match it first to
treat the price specially. The order was not placed, and re-pricing it is the fix. A price-band text on a
GTT, OCO or iceberg call or on `CancelOrder` stays a plain `*OrderRejectedError`.

Catch every rejection with `errors.As` into `*OrderRejectedError`; a direct type assertion
(`err.(*tradesmart.OrderRejectedError)`) misses a `*PriceBandError`.

```go
_, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{})
var band *tradesmart.PriceBandError
var rejected *tradesmart.OrderRejectedError
switch {
case errors.As(err, &band):
	fmt.Println("price outside the band, re-price:", band.Emsg)
case errors.As(err, &rejected):
	fmt.Println("rejected:", rejected.Emsg)
}
```

`tradesmart.RejectionKind(text)` gives the same verdict for any refusal text, for example an order-book row's
`RejectReason` (`"price_band"`, or the empty string for any other text). Letter case is ignored for ASCII
letters only.

```go
orders, err := client.Orders(ctx)
if err != nil {
	return err
}
for _, o := range orders {
	if o.RejectReason != nil && tradesmart.RejectionKind(*o.RejectReason) == "price_band" {
		fmt.Println("price-band refusal:", *o.RejectReason)
	}
}
```

## What "unknown" means

`*OrderStatusUnknownError` is returned only by state-changing calls (orders, GTT, OCO, `GenAcsTok`
through `Request`), when the request may have reached TradeSmart but no definite answer came back. The
order may exist: look it up by its tag before doing anything
([Orders](orders.md#recovery-tag-every-order-never-resend-blindly)). It is the one SDK error that can
wrap another: when your context ended after the request was sent, `errors.Is(err, context.Canceled)`
(or `context.DeadlineExceeded`) holds as well. `PlaceSlicedOrder` adds the partial result in
`SlicedResult`.

On an order call, `*NetworkError` and `*RequestTimeoutError` mean the request was provably **not**
sent (a connect failure, a connect or pool timeout): trying again is safe.

## Context errors

A call whose context ends before the request is handed over returns `ctx.Err()` itself (not an SDK
type), so `errors.Is(err, context.Canceled)` works the way it does everywhere in Go. See
[Contexts, goroutines and shutdown](contexts-goroutines-and-shutdown.md).

## What errors never contain

Messages, `Emsg`, `Body` and `Raw` are redacted when the error is built: no token, secret key,
checksum, auth code or payload value, and no price or symbol of your order. Printing an error with any
`fmt` verb (`%v`, `%+v`, `%#v`) is safe to log.

## Troubleshooting

| Symptom | Likely cause and fix |
| --- | --- |
| `*ConfigurationError`: log in with a TradeSmart SDK's login command | No token found: log in (any SDK's login command) or set `TRADESMART_CLIENT_ID` and `TRADESMART_ACCESS_TOKEN` |
| `*AuthenticationError` on every call | The token expired at 06:00 IST, or the server no longer accepts it: log in again |
| `*AuthenticationError` from `GenerateSession` | The code was already used or is stale, or the app or secret key is wrong: start the login again |
| `*APIError` with an `Emsg` about the IP | The request came from an IP that is not registered for your app |
| `*RequestValidationError` | Read `Errors`: each names the wire key (`prc`, `qty`, `exch`) and what is wrong |
| `*OrderRejectedError` | TradeSmart refused the order (`Emsg`): margin, market hours, product |
| `*PriceBandError` | The price is outside the exchange's LPP band or circuit limits: re-price before sending again (also an `*OrderRejectedError`) |
| `*RateLimitError` without an HTTP status | The client's own limiter: lower your order rate or use `RateLimitWait` |
| `*ResponseParseError` on a read | The server sent something that is not the documented JSON (often an HTML error page) |
| `*NetworkError` | No connection to TradeSmart: check the network, a proxy (`HTTPS_PROXY`) or a firewall |
