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
| `*ConfigurationError`: log in with a TradeSmart SDK's login command | No token found: log in (any SDK's login command) or set `TRADESMART_CLIENT_ID` and `TRADESMART_ACCESS_TOKEN` (a sandbox client: `tradesmart login --sandbox`; see [Sandbox](#sandbox) below) |
| `*AuthenticationError` on every call | The token expired at 06:00 IST, or the server no longer accepts it: log in again |
| `*AuthenticationError` from `GenerateSession` | The code was already used or is stale, or the app or secret key is wrong: start the login again |
| `*APIError` with an `Emsg` about the IP | The request came from an IP that is not registered for your app (in the sandbox: on the sandbox App Key, created in the sandbox web terminal) |
| `*RequestValidationError` | Read `Errors`: each names the wire key (`prc`, `qty`, `exch`) and what is wrong |
| `*OrderRejectedError` | TradeSmart refused the order (`Emsg`): margin, market hours, product |
| `*PriceBandError` | The price is outside the exchange's LPP band or circuit limits: re-price before sending again (also an `*OrderRejectedError`) |
| `*RateLimitError` without an HTTP status | The client's own limiter: lower your order rate or use `RateLimitWait` |
| `*ResponseParseError` on a read | The server sent something that is not the documented JSON (often an HTML error page) |
| `*NetworkError` | No connection to TradeSmart: check the network, a proxy (`HTTPS_PROXY`) or a firewall |
| A stream ends with `reconnect attempts exhausted` | The connection kept failing: check the network and the static IP; raise `ReconnectMaxAttempts`. Also check that no other stream uses the same login |
| WARN `WebSocket connection closed by the server (code 1000) ...`, again and again | Another stream is probably using the same login, in this program or another one: TradeSmart keeps only the newest, so the two close each other. Keep one stream per login and share its data |

### Sandbox

See [The sandbox](sandbox.md) for the switch, the login and the files.

| Symptom | Cause and fix |
| --- | --- |
| `*ConfigurationError: TRADESMART_ENVIRONMENT must be 'production' or 'sandbox'` | The variable holds another value (`uat`, `prod`, a typo). Set it to `sandbox` or `production`, or unset it (unset means production) |
| `*ConfigurationError: TRADESMART_ENVIRONMENT=... conflicts with the config's environment '...'; remove one` | The config names one environment and the variable the other; nothing was sent. Usually a leftover `TRADESMART_ENVIRONMENT` in a profile, `.env` file or job: unset it, or remove the environment from the config |
| `*ConfigurationError: environment must be 'production' or 'sandbox'` | `ConfigFromMap` takes the key `environment` as exactly `production` or `sandbox` (lower case, no spaces); an empty text is refused. In code use `cfg.Environment = tradesmart.EnvironmentSandbox` |
| `*ConfigurationError: environment 'sandbox' cannot use the production host in base_url` (or `ws_url`, `authorize_url`; also "a non-ASCII host" or "an encoded host") | A sandbox config holds an address set by hand. Remove `BaseURL`, `WsURL` and `AuthorizeURL` from the config: the switch fills in the sandbox addresses |
| `... the saved login at PATH is for production; log in with: go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login --sandbox` (or `is for the sandbox` and the same command without `--sandbox`) | The token file holds the other environment's login, for example `token.json` copied to `sandbox-token.json`, or a token-file variable pointing at the other file. Remove it with the logout of its own environment (`tradesmart logout --token-file PATH` for a production login, add `--sandbox` for a sandbox one, with `TRADESMART_ENVIRONMENT` unset), or point the variable at the right file, then log in again |
| `PATH holds a production login; use another --token-file, or remove it with: go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 logout --token-file 'PATH'` (exit 2) or `PATH holds a production login; not removed; remove it with: ...` (exit 1); for a sandbox login the command has `logout --sandbox` | The login or logout command refused to overwrite or remove the other environment's login. Run the command it names (it removes that file with its own environment's logout), or use another `--token-file`. The path in the command is quoted for your shell: in single quotes on Linux and macOS, on Windows in double quotes, or in single quotes when only PowerShell can take it. A path quoted for PowerShell only is followed by ` (PowerShell)`; the message ends with ` (unset TRADESMART_ENVIRONMENT first)` while that variable is set, since the command it names is the other environment's |
| `... (selected by TRADESMART_ENVIRONMENT=sandbox; unset it, or set it to production, for your live account)` at the end of a `FromEnv` error, or as a line of `login`, `token-path` or `logout` | `TRADESMART_ENVIRONMENT=sandbox`, not the config or `--sandbox`, chose the sandbox. Unset it (or set it to `production`) for your live account |
| `... (a sandbox login exists at PATH; for the sandbox set environment sandbox or TRADESMART_ENVIRONMENT=sandbox)` at the end of a production `FromEnv` error (or `... (a sandbox login exists at PATH; for the sandbox set environment sandbox in the config)` when the config itself sets production) | There is no production login, but a sandbox login exists. Log in to production with `tradesmart login`, or, if you meant the sandbox, ask for it in the config or with the variable; when the config sets production, only the config can choose the sandbox: set `cfg.Environment = tradesmart.EnvironmentSandbox` |
| WARNING `environment 'production' uses the sandbox host in base_url; for the sandbox set environment sandbox; for production build the client from a default config, not from a sandbox client's config` (or `ws_url`, `authorize_url`) | A production client or stream was built with a sandbox address, usually from a sandbox client's `Config()`. Build it from `tradesmart.DefaultConfig()`, or set `cfg.Environment = tradesmart.EnvironmentSandbox` |
| `*AuthenticationError` ending ` (this client: ENVIRONMENT, HOST)` or ` (this stream: ENVIRONMENT, HOST)` | The server refused the login; the end names the environment and host the call went to. A production login sent to the sandbox, or a sandbox login sent to production, is refused this way: check the environment, then log in again for it |
| `*ConfigurationError: ...; leave Environment unset in the stream's config (or pass no Config) and the stream takes the client's` | `StreamFromClient` was given a config naming the other environment than the client's. Leave `Environment` unset in the stream's config, or pass no config |
| `--sandbox conflicts with TRADESMART_ENVIRONMENT=production; remove one` (exit 2) | Drop `--sandbox` or unset the variable |
| The login prints `SANDBOX: logging in to the TradeSmart sandbox (UAT)...` without `--sandbox` | `TRADESMART_ENVIRONMENT=sandbox` is set in this shell (the next line says so); the login, logout and token-path commands follow it. Unset it (or set it to `production`) for your live account |
| `TRADESMART_CLIENT_ID is ignored in the sandbox; set TRADESMART_SANDBOX_CLIENT_ID` (or the same for the App Key or Secret key) | A sandbox login never reads the production variables. Type the sandbox value at the prompt, or set the `TRADESMART_SANDBOX_*` variable |
| `*ConfigurationError` naming `TRADESMART_SANDBOX_CLIENT_ID` although `TRADESMART_CLIENT_ID` is set | The client is a sandbox client, which reads only the `TRADESMART_SANDBOX_*` variables and `sandbox-token.json`. Run `tradesmart login --sandbox`, or, if you meant production, unset `TRADESMART_ENVIRONMENT` |
| `*ConfigurationError` naming `TRADESMART_CLIENT_ID` and `token.json` right after `tradesmart login --sandbox` | The program built a production client. Build it with `cfg.Environment = tradesmart.EnvironmentSandbox`, or set `TRADESMART_ENVIRONMENT=sandbox` where it runs |
| A program reports production although you set `TRADESMART_ENVIRONMENT=sandbox` | The variable is not set where the program runs (another terminal, an IDE, a scheduled job), its name is misspelled, or the module is older than 2.3.0. Name the environment in the config instead |
| `*APIError` on quotes in the sandbox saying a limit of 120 is exceeded | The sandbox allows fewer quote calls a minute than the SDK's own limiter. Slow down; see [How the sandbox differs](sandbox.md#how-the-sandbox-differs) |
