# Testing your code

How to test a program that uses the SDK without a TradeSmart account or a network, and how the SDK
tests itself. Three ways, from the most realistic: the **offline broker** (a local TradeSmart that the
real client talks to), a fake behind **your own interface**, and a **local HTTP server** with canned
replies.

## The offline broker

The package `github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest` is a small TradeSmart server
on `127.0.0.1` for tests. Its clients and streams are the SDK's real `*tradesmart.TradeSmart` and
`*tradesmart.TradeSmartStream`, already logged in, so your strategy code runs unchanged: no account,
keys, network or market hours.

```go
package strategy

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

func TestBuysAndHolds(t *testing.T) {
	broker := tradesmarttest.NewOfflineBrokerForTest(t, "") // closed when the test ends
	if err := broker.AddInstrument(tradesmarttest.Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		t.Fatal(err)
	}
	client, err := broker.Client(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx := context.Background()
	id, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 10,
		TransactionType: tradesmart.TransactionTypeBuy, Product: tradesmart.ProductMIS,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText("100.05"), Tag: "test-0001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Fill(id, decimal.RequireFromString("100.05"), 0); err != nil { // the test is the exchange
		t.Fatal(err)
	}
	if got := broker.Orders()[0].Status; got != "COMPLETE" {
		t.Errorf("status = %s", got)
	}
}
```

**The test drives the market.** The broker never fills, prices or rejects by itself, and has no margin
or funds model. A new order is `OPEN` (`TRIGGER_PENDING` for a stop order); `SetDefaultPlace("pending")`
keeps new orders `PENDING` until `Accept`, and `"reject"` rejects them with `DefaultRejectMessage()`.
Then `Fill` (partial fills accumulate; `0` fills what is still open), `Trigger`, `Cancel` and `Reject`
move an order as the exchange would. Each change updates the order book and history, and pushes an
order update to subscribed streams; a fill also adds a trade, updates the position and pushes a
position update.

**State you set:** `AddInstrument` (search, security info, quotes, option chains, the script master and
so `OptionGreeks`), `SetQuote`, `SetCandles`, `SetFunds`, `SetHoldings`, `SetPositions`, `SetUser`, and
`SetReply` for an endpoint the broker does not model (`PlaceMultiOrder`, `GetOrderMargin`, the iceberg
orders) or to override one. An unknown field name or a value that is not a number is an error at once
(wrapping `tradesmarttest.ErrInvalidInput`); values are text, `decimal.Decimal` or integers, never
floats.

**What the strategy sent:** `Orders()` (fields, status, fills, the raw payload and history) and
`Requests()` (every REST call, secrets masked).

**GTT and OCO:** place, modify and cancel work on a list of pending alerts. A GTT fires only when the
test calls `TriggerGtt`, which places its order as a new order. An OCO is never triggered: no fired OCO
has been observed, so its rows would be invented.

**Failure drills.** `FailNext(endpoint, drill)` arms one failure for the next call of an endpoint; each
drill fires once, and drills armed again queue up:

| Drill | An order (never retried) gets | A read gets |
| --- | --- | --- |
| `DrillReject(message)` | `*OrderRejectedError` (`Not_Ok` with that message) | `*APIError` with that message |
| `DrillTimeoutAfterSend()` | `*OrderStatusUnknownError`: the order **is** placed, then no answer until the client's `ReadTimeout` (set a short one) | retried, so it succeeds; `*RequestTimeoutError` only as below |
| `DrillConnectError()` | `*OrderStatusUnknownError`: the connection is reset after the request head and nothing takes effect, but the SDK cannot know that | retried, so it succeeds; `*NetworkError` only as below |
| `DrillRateLimit(retryAfter)` | `*RateLimitError` (HTTP 429), with `RetryAfter` when given | retried, so it succeeds; `*RateLimitError` only as below |
| `DrillServerError(status, json)` | an HTML 5xx page by default: `*OrderStatusUnknownError`; with `json` true a `Not_Ok`: `*OrderRejectedError` | retried, so it succeeds; `*ServerError` only as below |
| `DrillBadBody()` | a body that is not JSON: `*OrderStatusUnknownError` | `*ResponseParseError` (not retried) |
| `DrillSessionExpired()` | `*AuthenticationError` (HTTP 401 "Session Expired") | `*AuthenticationError` (not retried) |

A broker's clients keep the production retry count for reads (with a 1 ms back-off, and a server's
`Retry-After` capped to it), so a read drill that is retried is answered normally on the next attempt. To
see the read's error, build the client from `broker.Config()` with `MaxRetries` set to `0`, or arm the
drill once per attempt (`client.Config().MaxRetries + 1` times):

```go
package strategy

import (
	"context"
	"errors"
	"testing"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

func TestReportsANetworkFailure(t *testing.T) {
	broker := tradesmarttest.NewOfflineBrokerForTest(t, "")
	cfg := broker.Config()
	cfg.MaxRetries = 0 // a read's drill reaches the caller at once
	client, err := broker.Client(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := broker.FailNext("Limits", tradesmarttest.DrillConnectError()); err != nil {
		t.Fatal(err)
	}
	var network *tradesmart.NetworkError
	if _, err := client.Margins(context.Background()); !errors.As(err, &network) {
		t.Errorf("err = %v, want *tradesmart.NetworkError", err)
	}
}
```

Stream drills: `DropStream` (the client reconnects and resubscribes), `RefuseStreamLogin`,
`SilenceStream` and `ResumeStream` (heartbeat silence).

**Streams.** `broker.Stream(opts)` builds a real stream (not started) on the broker. `Tick` pushes
touchline and depth values; a live option chain runs on the broker's script master and ticks, and sends
no REST request. `Close` stops the streams `Stream` built.

**One stream per login is not enforced.** The broker keeps every stream open, where TradeSmart closes
the older stream of a login ([Streaming](streaming.md)). Use one stream in your code, even if two work in a test.

**Wait for a subscription before you drive the broker.** `SubscribeOrders`, `SubscribeTouchline` and
the other subscribe calls return once the frame is queued for sending, not when the broker has applied
it, and your test's REST calls travel on another connection, so they can overtake it. An order
subscription gets no acknowledgement at all (as on TradeSmart): an order placed right after
`SubscribeOrders` may send no order update, and a test that waits for one then fails now and then.
The broker handles one stream's frames in order, so sync on an acknowledged subscription of the same
stream: after `SubscribeOrders`, call `SubscribePositions` and wait for its `*tradesmart.PositionAck`.
For touchline and depth, wait for the `*tradesmart.TouchlineAck` (or `*tradesmart.DepthAck`)
before `Tick`: a `Tick` that overtakes the subscription is not pushed as a feed (the
acknowledgement then carries the new values).

```go
package strategy

import (
	"context"
	"testing"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

func TestSeesItsOrderUpdate(t *testing.T) {
	broker := tradesmarttest.NewOfflineBrokerForTest(t, "")
	if err := broker.AddInstrument(tradesmarttest.Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		t.Fatal(err)
	}
	client, err := broker.Client(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	messages := make(chan tradesmart.StreamMessage, 64)
	stream, err := broker.Stream(&tradesmart.StreamOptions{OnMessage: func(m tradesmart.StreamMessage) { messages <- m }})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	ctx := context.Background()
	if err := stream.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := stream.SubscribeOrders(ctx); err != nil {
		t.Fatal(err)
	}
	// No acknowledgement for orders: the positions one, on the same stream, proves both were applied.
	if err := stream.SubscribePositions(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor[*tradesmart.PositionAck](t, messages)

	if _, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 10,
		TransactionType: tradesmart.TransactionTypeBuy, Product: tradesmart.ProductMIS,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText("100.05"), Tag: "test-0002",
	}); err != nil {
		t.Fatal(err)
	}
	waitFor[*tradesmart.OrderUpdate](t, messages)
}

// waitFor returns the first message of type T, failing the test after 5 s.
func waitFor[T tradesmart.StreamMessage](t *testing.T, messages <-chan tradesmart.StreamMessage) T {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-messages:
			if v, ok := m.(T); ok {
				return v
			}
		case <-timeout:
			var zero T
			t.Fatalf("no %T within 5 s", zero)
			return zero
		}
	}
}
```

**Timing.** Reads keep the production retry count with a back-off of about 1 ms, and the heartbeat is
0.5 s, so a retried drill costs no real time, except `DrillTimeoutAfterSend`, which waits for the
client's `ReadTimeout`, and `SilenceStream`, about 1 s until the silence is found; orders are never retried. The client-side order rate limit still
applies (10 order calls a second, 600 a minute, places, modifies, cancels and exits counted together; an
order call waits at most 1 s for a slot, then gets `*RateLimitError`). 600 a minute is the largest
`OrderRateLimitPerMinute`, so a test that sends more than 600 order calls in a minute builds its client
from `broker.Config()` with a larger `OrderRateLimitMaxWait` (up to a minute): the test then really waits
for slots to free. The pace of 10 a second stays unless the configuration has an `AlgoID`. `Config()` is also how you change any other setting of a broker's client.

**Cleaning up.** `Close` stops the server and deletes the broker's private script-master folder (on
Windows it retries for up to 2 s while a virus scanner or an indexer briefly holds a file there; a later
`Close` returns a failure again and tries once more). A second `Close` waits for the first. Prefer
`NewOfflineBrokerForTest(t, "")`, which closes it when the test ends; two brokers in parallel tests share
nothing. `examples/offlinebroker` is a runnable program, and `ExampleOfflineBroker` on pkg.go.dev a short
one.

### Assumed shapes

The broker's replies use the API's documented field names and the reply shapes the SDK is tested
against. The details below are not confirmed by TradeSmart yet; the broker assumes them, and this list
will change when TradeSmart confirms them.

- Order history report types: `NewAck`, `New`, `Replaced`, `Fill`, `Canceled`, `Rejected`.
- A new order sends two order updates: `NewAck`, then `New`. `Trigger` sends `New`.
- An accepted stop-loss order is `TRIGGER_PENDING`. A partly filled order modified to `SL-LMT` is
  `TRIGGER_PENDING` too.
- Order history is newest first (as seen live). The trade book is in fill order, oldest first.
- `ExitOrder` (`ExitSNOOrder`) cancels the whole cover or bracket order. The broker models no stop-loss or
  target legs, so your test fills any square-off itself. Its error texts ("Order not found to Exit",
  "order is not a cover or bracket order", "order is not open to exit") are the broker's own.
- The body of an HTTP 429 (`DrillRateLimit`) and of `DrillServerError(status, true)` is a JSON `Not_Ok`;
  TradeSmart does not document these bodies.
- Average prices have 2 decimals.
- Modifying an unknown order: "Order not found to Modify". Modifying to a quantity not above the filled
  quantity: "quantity must be more than the filled quantity N".
- Cancelling or modifying a closed order is refused at once. (Live, NSE first acknowledged such a cancel
  and then refused it in the order book.)
- An instrument with no `SetQuote` answers `Quote` with the "no data" error.
- An empty pending or triggered GTT list is the "no data" error.
- Holdings are a list with one record per row you set (missing amounts are zero); the API's shape for a
  non-empty holdings list is not confirmed.

The offline broker suits fast tests and failure drills a real server cannot produce on cue; its replies
are the SDK's understanding of the API, not TradeSmart's systems.

## Keep the SDK behind your own interface

Your strategy needs a few calls, not the whole client. Name them in an interface of your own; the
real client satisfies it, and a fake in your tests does too:

```go
package strategy

import (
	"context"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// Broker is what the strategy needs from TradeSmart.
type Broker interface {
	Positions(ctx context.Context) ([]tradesmart.Position, error)
	PlaceOrder(ctx context.Context, p tradesmart.PlaceOrderParams) (string, error)
}

var _ Broker = (*tradesmart.TradeSmart)(nil)

// fakeBroker records the orders a test's strategy places.
type fakeBroker struct {
	placed []tradesmart.PlaceOrderParams
}

func (f *fakeBroker) Positions(context.Context) ([]tradesmart.Position, error) { return nil, nil }

func (f *fakeBroker) PlaceOrder(_ context.Context, p tradesmart.PlaceOrderParams) (string, error) {
	f.placed = append(f.placed, p)
	return "TEST-ORDER-1", nil
}

var _ Broker = (*fakeBroker)(nil)
```

Return the SDK's own error types from a fake to test your error handling, for example
`&tradesmart.OrderStatusUnknownError{Endpoint: "PlaceOrder"}` or
`&tradesmart.OrderRejectedError{APIError: tradesmart.APIError{Emsg: "RMS: margin exceeds"}}`.

## A local HTTP server

To test the client itself against canned replies, point `BaseURL` at an `httptest.Server`. Every REST
call is a `POST /<Endpoint>` with a form body `jData=<json>`; the reply is JSON with `stat` `Ok` or
`Not_Ok`.

```go
package strategy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func TestReadsTheProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/UserDetails" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"stat":"Ok","uname":"TEST USER","actid":"AB1234"}`))
	}))
	defer srv.Close()

	cfg := tradesmart.DefaultConfig()
	cfg.BaseURL = srv.URL
	c, err := tradesmart.New("AB1234", &tradesmart.Options{AccessToken: tradesmart.NewSecret("test-token"), Config: &cfg})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	profile, err := c.Profile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if profile.Uname == nil || *profile.Uname != "TEST USER" {
		t.Errorf("uname = %v", profile.Uname)
	}
}
```

A stream works the same way with `WsURL` pointing at a local WebSocket server (`ws://`).

## `FromEnv` in tests

`FromEnv` reads the `TRADESMART_*` variables and the saved login. In a test, set them with
`t.Setenv`, and point `TRADESMART_TOKEN_FILE` at a file in `t.TempDir()` so a real login on the
machine is never read. Also call `t.Setenv("TRADESMART_ENVIRONMENT", "")` (an empty value counts as
unset): when it is `sandbox` in your shell, `FromEnv` builds a sandbox client that ignores every
`TRADESMART_*` value above and reads your real `sandbox-token.json`. Do not set
`cfg.Environment = tradesmart.EnvironmentProduction` in the test for this: with the variable set to
`sandbox` that is refused as a conflict.

## The sandbox

The offline broker needs no account and answers on cue; TradeSmart's own sandbox answers like the real
systems and needs sandbox access, keys and a network. Use the sandbox for a final end-to-end run of a
program, not for unit tests (an order fills there only against a matching opposite order). Build its
client with `ClientConfig.Environment` set to `tradesmart.EnvironmentSandbox`, or run with
`TRADESMART_ENVIRONMENT=sandbox`; in a test, `t.Setenv` the `TRADESMART_SANDBOX_*` variables, and point
`TRADESMART_SANDBOX_TOKEN_FILE` at a file in `t.TempDir()` so a real sandbox login is never read. See
[The sandbox](sandbox.md).

## Never place real orders in automated tests

Use fakes or a local server. If you must test against TradeSmart, use read-only calls; any order test
belongs on a test account, with a limit price far from the market, run by hand.

## The SDK's own tests

The SDK's tests run in Docker, offline (the test containers have no network; every server is a
loopback one), from the module folder (the repository root):

```bash
docker compose run --rm dev go test -race -shuffle=on ./...
```

They include the shared conformance vectors of the TradeSmart SDK behaviour contract, loopback
integration tests of the REST client and the stream, and checks of this guide: every Go block on these
pages type-checks against the SDK, and every example builds. See
[CONTRIBUTING.md](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CONTRIBUTING.md).
