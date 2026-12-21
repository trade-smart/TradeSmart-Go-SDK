# TradeSmart SDK for Go

[![Go Reference](https://pkg.go.dev/badge/github.com/trade-smart/TradeSmart-Go-SDK/v2.svg)](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2)

TradeSmart's official Go client for the [TradeSmart API V2](https://apidocs.tradesmartonline.in/v2/),
for Go 1.26 or newer on Linux, macOS and Windows. Log in once a day, read your account, find
instruments, place and manage orders, and stream live prices and order updates.

> **Version 2.3.0.** Trading involves real money: read the
> [Orders guide](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/orders.md)
> before sending anything that changes state, and try your program in the
> [sandbox](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/sandbox.md) first.

## What you get

- **One client, one stream:** `*tradesmart.TradeSmart` and `*tradesmart.TradeSmartStream`, safe for
  concurrent use; every call takes a `context.Context` and returns `(T, error)`.
- **One-command daily login:** `tradesmart login`; your programs pick the token up with
  `tradesmart.FromEnv(nil)`, so no keys live in your code.
- **Orders:** place, modify, cancel and exit; large orders sent in slices; GTT (good-till-triggered)
  orders; OCO (one-cancels-other) exits. Orders are never retried automatically, and an unclear
  outcome is reported (`*OrderStatusUnknownError`), not guessed.
- **Market data:** instrument search, the script master, quotes, candles, option chains, option Greeks
  (`client.OptionGreeks`, or offline with `greeks.BlackScholes(...)`) and analytics.
- **Live streaming:** prices and order updates over a WebSocket that reconnects and resubscribes by
  itself, as handlers or a `range` loop over `stream.Messages(ctx)`.
- **Exact numbers:** prices and money are `decimal.Decimal`, never `float64`.
- **Offline testing:** `tradesmarttest.NewOfflineBrokerForTest(t, "")` runs your strategy against a
  local fake broker, with no account or network.
- **The sandbox:** one switch (`ClientConfig.Environment = tradesmart.EnvironmentSandbox` or
  `TRADESMART_ENVIRONMENT=sandbox`) runs the same program against TradeSmart's test environment, with
  its own login (`login --sandbox`), files and variables.

## New to TradeSmart? Start trading from code in three steps

1. **[Open a TradeSmart account online][open-account].** TradeSmart Fintech Securities Limited is a
   SEBI-registered stockbroker (NSE, BSE, MCX).
2. **Create your API app** on the TradeSmart web platform's API Dashboard: self-service, with no API
   fee and no approval to wait for, for your own trading.
3. **`go get`** the module, log in with one command, and place your first order. The
   [getting-started guide](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md)
   takes about 10 minutes.

**[Open your TradeSmart account →][open-account]** Already a client? Go straight to
[Get API access](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md#1-get-api-access).

[open-account]: https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic&utm_campaign=SDK_Open_Demat&utm_content=registry&channel=Organic&platform=web

## Install

```bash
go get github.com/trade-smart/TradeSmart-Go-SDK/v2
```

You also need a TradeSmart API app (free, self-service on the TradeSmart web platform's API
Dashboard): its **App Key** (shown as "App ID"), **Secret Key**, your **Client ID**, the Redirect URL
`http://127.0.0.1:8080/callback` and your static IP. Step by step:
[Get API access](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/getting-started.md#1-get-api-access).

## Quick start

Log in once a day (the token is valid until 06:00 IST):

```bash
go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest
tradesmart login
```

or, without installing, `go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login`.

Then, in your program (*illustrative*: inside a function that returns an `error`):

```go
client, err := tradesmart.FromEnv(nil) // uses the saved login
if err != nil {
	return err
}
defer client.Close()

profile, err := client.Profile(ctx)
if err != nil {
	return err
}
if profile.UserID != nil {
	fmt.Println("user", *profile.UserID)
}
```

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
| [Contexts, goroutines and shutdown](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/contexts-goroutines-and-shutdown.md) | Cancellation, deadlines, graceful shutdown, several accounts in one process |
| [The login command](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/login.md) | `tradesmart login`, `token-path`, `logout`, the saved token and keys |
| [Testing your code](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/testing.md) | The offline broker: fills, rejections, lost replies, dropped streams |
| [The sandbox](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/sandbox.md) | TradeSmart's test environment: get access, log in with `--sandbox`, switch your code, go live |
| [Reference](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/reference.md) | Every method, type and error in one page |
| [Versioning and support](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/versioning.md) | Version numbers, supported Go versions, the compatibility promise |

Runnable programs are in
[`examples/`](https://github.com/trade-smart/TradeSmart-Go-SDK/tree/main/examples) (the ones that place
orders are a dry run unless you pass `-place`), and
[pkg.go.dev](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2) has runnable examples too.

## Links

- No TradeSmart account yet? [Open an account](https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic&utm_campaign=SDK_Open_Demat&utm_content=registry_sidebar&channel=Organic&platform=web).
- TradeSmart API V2 documentation: <https://apidocs.tradesmartonline.in/v2/>.
- Bugs and questions: [GitHub issues](https://github.com/trade-smart/TradeSmart-Go-SDK/issues).
- Security issues: the [security policy](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/SECURITY.md).
- Account and API access: <mailto:support@tradesmartonline.in>.
- Changes: [changelog](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CHANGELOG.md).
- Contributing: [CONTRIBUTING.md](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CONTRIBUTING.md).

## Risk notice

Investments in the securities market are subject to market risks; read all the related documents
carefully before investing. Automated and API trading can place orders quickly: test your strategy
offline first and start with small quantities.

## Licence

Apache License 2.0, see [LICENSE](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/LICENSE)
and [NOTICE](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/NOTICE).
Copyright (c) 2026 TradeSmart Fintech Securities Limited.
