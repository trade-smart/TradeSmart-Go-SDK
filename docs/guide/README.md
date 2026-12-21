# TradeSmart SDK for Go: user guide

`github.com/trade-smart/TradeSmart-Go-SDK/v2` is TradeSmart's official Go module for the
[TradeSmart API V2](https://apidocs.tradesmartonline.in/v2/): log in, read your account, find
instruments, place and manage orders, stream live prices and order updates, estimate option Greeks and
analyse option chains, and test your strategy offline, from Go 1.26 or newer.

This guide is for traders and developers who want to automate trading on a TradeSmart account. You do
not need to read the SDK's source code: everything you need is here, in the [reference](reference.md)
and on [pkg.go.dev](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2). **TradeSmart SDK
behaviour 2.0 — full**: everything the shared behaviour contract describes is implemented, the
recommended parts (option Greeks, analytics, the login command) and the offline broker for tests
included.

## The 10-minute path

1. **Get API access** on the TradeSmart web platform (<https://web.tradesmartonline.in/api>): generate
   an API key with your static IP and the Redirect URL `http://127.0.0.1:8080/callback`. The dashboard
   shows an **App ID**; that is the **App Key** of this SDK.
2. **Add the module**: `go get github.com/trade-smart/TradeSmart-Go-SDK/v2`.
3. **Log in** once a day (the token is valid until 06:00 IST) with the login command
   (`go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login`, or any other
   TradeSmart SDK's), or from your own program.
4. **Call the API** with `tradesmart.FromEnv(nil)`: no keys in your code.
5. **Place, check, modify and cancel** your first order.

Step by step, with copy-paste code: **[Your first order in 10 minutes](getting-started.md)**.

## Pages

| Page | What is in it |
| --- | --- |
| [Getting started](getting-started.md) | API access, install, login, first call, first order (place, status, modify, cancel), live updates, common errors |
| [Configuration](configuration.md) | Creating a client, environment variables, every `ClientConfig` setting, rate limits, retries, connections |
| [Orders](orders.md) | Every order call, prices, validation, the status lifecycle, recovery by tag, rate limits, sliced orders, GTT and OCO orders |
| [Streaming](streaming.md) | `TradeSmartStream`: handlers, the `range` loop, backlog, reconnects, snapshots, live option chains |
| [Instruments and market data](instruments.md) | Search, the script master, quotes, candles, option chains, account reads, raw requests |
| [Option Greeks](greeks.md) | `OptionGreeks`, the `greeks` package, the models, statuses and expiry-day rules |
| [Analytics](analytics.md) | Option-chain snapshots, put-call ratio, max pain, open-interest buildup |
| [Errors](errors.md) | The error types, `errors.As` and `errors.Is`, what "unknown" means, troubleshooting |
| [Logging](logging.md) | `log/slog`, the logger names, what is logged and what never is |
| [Contexts, goroutines and shutdown](contexts-goroutines-and-shutdown.md) | Cancellation and deadlines, the SDK's goroutines, handler panics, graceful shutdown, several accounts |
| [The login command](login.md) | `tradesmart login`, `token-path` and `logout`, the saved token and keys, `--sandbox`, `RunCommand` |
| [Testing your code](testing.md) | The offline broker and its drills, your own interface, a local test server, `FromEnv` in tests, the SDK's own tests |
| [The sandbox](sandbox.md) | TradeSmart's test environment: get access, log in with `--sandbox`, switch your code, go live, how it differs |
| [Reference](reference.md) | Every function, method, type, enum and error in one page |
| [Versioning and support](versioning.md) | Version numbers, supported Go versions, what counts as the public API, deprecation, retracted versions |
| [Deviations](deviations.md) | Where the Go SDK differs from the Python reference SDK, and why |
| [Architecture](architecture.md) | How the SDK is built, and the map of its files |

## About the code on these pages

Every Go block in this guide is type-checked against the SDK by its test suite, so it matches the real
API. A block that starts with `package` is a whole file. A shorter block is the body of a function
like this one, so it uses `ctx`, `client` and `stream` without declaring them and may `return` an
error:

```text
func example(ctx context.Context, client *tradesmart.TradeSmart, stream *tradesmart.TradeSmartStream) error {
	// the block
	return nil
}
```

with these imports:

```text
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)
```

## More

- [Examples](https://github.com/trade-smart/TradeSmart-Go-SDK/tree/main/examples): runnable
  programs (login, read your account, place and cancel on a test account, a stream with handlers, a
  stream with a `range` loop, a live option chain, a sliced order, GTT, OCO, a graceful-shutdown
  service skeleton, several accounts in one process, Greeks, analytics and the offline broker, the
  three offline ones, and a read-only sandbox check).
- [Changelog](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CHANGELOG.md).

> Trading involves real money. The SDK never retries an order and tells you when an order's outcome is
> unknown; read [Orders](orders.md#recovery-tag-every-order-never-resend-blindly) before running a
> strategy.
