# Contexts, goroutines and shutdown

Every method takes a `context.Context` first. This page says exactly what happens when it ends, which
goroutines the SDK starts, how to shut down cleanly, and how to run several accounts in one process.

## Cancellation and deadlines

| When the context ends | REST read | State-changing call (order, GTT, OCO) |
| --- | --- | --- |
| Before the request is handed over (validation, rate-limit wait, waiting for a connection) | returns `ctx.Err()`; nothing sent | returns `ctx.Err()`; nothing sent; **no** outcome line logged |
| After the first byte was written | returns `ctx.Err()`; never retried | returns an `*OrderStatusUnknownError` that unwraps to `ctx.Err()`; the outcome line is `unknown` with a WARNING; **never resent** |

So `errors.Is(err, context.Canceled)` (or `context.DeadlineExceeded`) holds in every case, and on an
order call `errors.As(err, &unknown)` tells you whether the order may exist:

```go
callCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
defer cancel()
_, err := client.PlaceOrder(callCtx, tradesmart.PlaceOrderParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	Quantity:        1,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductCNC,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceText("250.05"), // a test account only: far from the market
	Tag:             "ctx-0001",
})
var unknown *tradesmart.OrderStatusUnknownError
switch {
case errors.As(err, &unknown):
	fmt.Println("may exist: look up ctx-0001 in Orders before anything else")
case errors.Is(err, context.DeadlineExceeded):
	fmt.Println("not sent: safe to decide again")
case err != nil:
	return err
}
```

A context with a deadline **shorter** than `ReadTimeout` ends the call at the deadline. A deadline
longer than it changes nothing: `ConnectTimeout` and `ReadTimeout` still bound each attempt.

Use a **fresh** context to look up an order after a cancellation: the cancelled one would fail the
lookup too.

## The SDK's goroutines

- **The client** starts no goroutine of its own for REST calls; the standard library's transport keeps
  one per open connection, and `Close` closes them.
- **The stream** owns its reader, its dispatcher (where handlers run) and its heartbeat and reconnect
  supervisor, plus one short-lived goroutine per automatic move of a live option chain. All of them
  have ended when `Stop` or `Close` returns, except a handler `Stop` gave up on: its goroutine ends when
  the handler returns. When `Stop`'s context ends, a handler that was already running when `Stop` was
  called is given up on at once. The handlers the stop itself runs (`OnStateChange`, `OnDisconnect`,
  `OnError`) get a grace of 2 s after the context ended, also when it had already ended (as in
  `defer stream.Stop(ctx)` after a signal cancelled `ctx`), and the one still running then is given up on.
  From the moment `Stop` is called no message handler starts, not even the next handler of the same message.
- No lock is held across I/O, and nothing in the package is global: every limiter, pool, logger and
  cache belongs to one client or stream.

Both types are safe for concurrent use. Placing orders from many goroutines on one client is fine: each
order still waits for its rate-limit slot and is sent at most once, but waiting calls are not served in
arrival order (each sleeps its own computed wait and they race for the freed slot), so an early caller can
reach `OrderRateLimitMaxWait` while a later one goes through.

## Handlers and panics

Stream handlers run on the dispatch goroutine, one at a time. A handler that panics is recovered: the
panic is logged at ERROR and passed to `OnError`, and the stream goes on; a panic in `OnError` or
`OnStateChange` is only logged. Your process never dies from a handler panic. Inside a handler, `Stop`
and `Close` only begin the stop and return at once; `Run` and a `range` over `Messages` are refused.

## Graceful shutdown

`signal.NotifyContext` turns Ctrl+C or a SIGTERM into a cancelled context. Pass it to the stream loop,
then close the stream and the client with a bounded context of their own:

```go
package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close() // ends calls in flight, closes connections

	stream, err := tradesmart.StreamFromClient(client, &tradesmart.StreamOptions{
		OnOrderUpdate: func(u *tradesmart.OrderUpdate) { /* update your state */ },
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := stream.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if err := stream.SubscribeOrders(ctx); err != nil {
		log.Fatal(err)
	}

	err = stream.Run(ctx) // until a signal, or the stream ends
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if stopErr := stream.Stop(shutdown); stopErr != nil {
		log.Println("stream stop:", stopErr)
	}
	if err != nil && ctx.Err() == nil {
		log.Println("stream ended:", err) // not a signal: reconnects ran out, or the login was refused
	}
}
```

`examples/graceful-shutdown` is the runnable version. `client.Close()` ends every call still in
flight: a call not yet sent returns a `*ConfigurationError` ("client is closed"), and an order that may
already have been sent returns an `*OrderStatusUnknownError`. Do not close a client while orders you
care about are in flight; cancel your own work first.

## Several accounts in one process

Create one client per account. Clients share nothing: each has its own token, rate windows,
connection pool and logger, so one account's eleventh order in a second waits while another account's
first order goes straight through.

```go
accounts := map[string]string{
	"CLIENT_ID_ONE": os.Getenv("TOKEN_ONE"),
	"CLIENT_ID_TWO": os.Getenv("TOKEN_TWO"),
}
clients := map[string]*tradesmart.TradeSmart{}
for id, token := range accounts {
	c, err := tradesmart.New(id, &tradesmart.Options{
		AccessToken: tradesmart.NewSecret(token),
		Logger:      slog.Default().With("account", id),
	})
	if err != nil {
		return err
	}
	defer c.Close()
	clients[id] = c
}
errs := make(chan error, len(clients))
for id, c := range clients {
	go func() {
		positions, err := c.Positions(ctx)
		if err == nil {
			fmt.Println(id, len(positions), "positions")
		}
		errs <- err
	}()
}
for range clients {
	if err := <-errs; err != nil {
		return err
	}
}
```

The saved login holds one account; `FromEnv` serves the account it names. For more accounts, keep each
token yourself (for example from `GenerateSession`) and pass it to `tradesmart.New`. A stream belongs
to one account too: `StreamFromClient(c, ...)` per client.
