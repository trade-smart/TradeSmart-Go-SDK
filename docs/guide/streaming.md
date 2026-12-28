# Streaming

`*tradesmart.TradeSmartStream` is TradeSmart's WebSocket feed: touchline (last price, best bid and
ask, volume) and market depth for instruments, and order and position updates for your account. It
reconnects and resubscribes by itself, and it is safe for concurrent use.

## Create, start, stop

| Constructor | Credentials |
| --- | --- |
| `tradesmart.StreamFromClient(client, opts)` | the client's client id, token, configuration and logger |
| `tradesmart.StreamFromEnv(opts)` | the environment and the saved login, as `FromEnv` |
| `tradesmart.NewStream(clientID, token, opts)` | a token as text (never checked for expiry) |
| `tradesmart.NewStreamWithToken(clientID, accessToken, opts)` | an `AccessToken`, checked for expiry before each connect |

A stream is single-use: `Start(ctx)` connects once and returns when the stream is `CONNECTED` (a
failed first connect is not retried); `Stop(ctx)` or `Close()` ends it, and every goroutine the stream
started has ended when they return. `Run(ctx)` starts the stream if needed and blocks until it ends:
it returns the error that ended the stream, `nil` after `Stop`, or `ctx`'s error (after stopping the
stream) when `ctx` ends first.

```go
s, err := tradesmart.StreamFromClient(client, nil)
if err != nil {
	return err
}
defer s.Close()
if err := s.Start(ctx); err != nil {
	return err // *AuthenticationError, *RequestTimeoutError, *NetworkError or ctx's error
}
fmt.Println(s.State()) // CONNECTED
```

## Subscriptions

An instrument is a `tradesmart.ScripKey{Exchange, Token}`, written `EXCH|TOKEN` on the wire;
`tradesmart.ParseScripKey("NSE|22")` reads the text form. The subscribe methods take any number of
keys:

| Method | Messages |
| --- | --- |
| `SubscribeTouchline(ctx, keys...)` | `*TouchlineAck` (`tk`), then `*TouchlineFeed` (`tf`) |
| `SubscribeDepth(ctx, keys...)` | `*DepthAck` (`dk`), then `*DepthFeed` (`df`) |
| `SubscribeOrders(ctx)` | `*OrderUpdate` (`om`) |
| `SubscribePositions(ctx)` | `*PositionAck` (`pk`), then `*PositionUpdate` (`pm`) |

Each has an `Unsubscribe...` twin. A subscription made while the stream is not connected is
registered and sent on (re)connect; after a reconnect every subscription is sent again. More than
5000 subscriptions is a `*SubscriptionLimitError` (nothing sent); an invalid key a
`*RequestValidationError` that names the key's position, never its value. An instrument subscribed for
both touchline and depth counts twice. You may pass thousands of instruments in one call: the SDK sends
them in messages of at most 100, so unsubscribing from more than 100 brings several `*UnsubscribeAck`.
The limit of 5000 was measured on TradeSmart's live server; the sandbox's own limit has not been measured.

**Unsubscribe from an instrument before you subscribe to it again.** The SDK counts it once but sends it
again, and TradeSmart's server seems to count each repeat as one more subscription for as long as the
connection lasts (TradeSmart has not confirmed this). Repeats add up, and the server may then refuse new
instruments without any message, although the SDK's own count is below 5000. After a reconnect the SDK sends
each instrument once by itself, so do not subscribe again in `OnConnect` or `OnReconnect`: subscribe once.
A live option chain's instruments are subscribed already, so subscribing to one of them yourself is a repeat,
even the first time, and `UnsubscribeTouchline` sends nothing while the chain uses it: subscribe to it before
you open the chain, or leave room below 5000 for it.

**Use one stream per login.** TradeSmart keeps only the newest stream connection of a login: when a
second one opens, in the same program or in another, the server closes the first. Both streams then
reconnect and close each other again and again, and each misses updates meanwhile. Run one stream and
share its data. The 5,000 subscriptions are therefore in practice the limit of the whole login. The
sign is this WARN of the logger `tradesmart.stream`, repeated:

```text
WebSocket connection closed by the server (code 1000); reconnecting. If this repeats, another stream is probably using this login: TradeSmart keeps only the newest stream connection of a login
```

No log line appears until you set up logging ([Logging](logging.md)); without it, the sign is a reconnect
count (`ReconnectCount()`) that keeps rising.

A subscribe call returns once the subscription is recorded and its frame queued for sending (or,
while the stream is not connected, registered for the next connect), not when TradeSmart has applied
it. An order subscription gets no acknowledgement at all (TradeSmart sends none), so an order placed
at the same moment may bring no update: read `Orders` once after subscribing instead of waiting for a
first update. With the offline broker, a test can sync on the next acknowledged subscription instead
([Testing your code](testing.md#the-offline-broker)).

```go
sbin, err := tradesmart.ParseScripKey("NSE|3045")
if err != nil {
	return err
}
return stream.SubscribeTouchline(ctx, sbin, tradesmart.ScripKey{Exchange: "NSE", Token: "22"})
```

## Two styles: handlers or a range loop

Use either style, or both at once.

### Handlers

Handler functions go in `StreamOptions`. They run one at a time, in arrival order, on the stream's
own dispatch goroutine, never on the goroutine that reads the connection: a slow handler never delays
reading, heartbeats or reconnects. For each message `OnMessage` runs first, then the handler of its
kind. `OnTouchline`, `OnDepth` and `OnPosition` take a `tradesmart.StreamMessage` because they also get
the subscription acknowledgements: switch on the type.

```go
s, err := tradesmart.StreamFromClient(client, &tradesmart.StreamOptions{
	OnTouchline: func(m tradesmart.StreamMessage) {
		switch t := m.(type) {
		case *tradesmart.TouchlineAck:
			if t.Token != nil {
				fmt.Println("subscribed", *t.Token)
			}
		case *tradesmart.TouchlineFeed:
			if t.Token != nil && t.LastPrice != nil {
				fmt.Println(*t.Token, t.LastPrice.String())
			}
		}
	},
	OnOrderUpdate: func(u *tradesmart.OrderUpdate) {
		if u.OrderID != nil && u.Status != nil {
			fmt.Println("order", *u.OrderID, *u.Status)
		}
	},
	OnStateChange: func(st tradesmart.StreamState) { fmt.Println("state", st) },
	OnReconnect:   func() { fmt.Println("reconnected: re-read Orders and Positions") },
	OnError:       func(err error) { fmt.Println("stream:", err) },
})
if err != nil {
	return err
}
if err := s.Start(ctx); err != nil {
	return err
}
if err := s.SubscribeTouchline(ctx, tradesmart.ScripKey{Exchange: "NSE", Token: "22"}); err != nil {
	return err
}
return s.Run(ctx) // blocks until ctx ends or the stream ends
```

A handler may call the subscribe methods, `Stop` and `Close` (inside a handler both only begin the
stop and return at once). `Run` and a `range` over `Messages` are refused inside a handler. A handler
that **panics** is recovered: the panic is logged at ERROR and passed to `OnError`, and the stream goes
on. A handler that **blocks** holds up only the other handlers; `Stop`'s context bounds how long `Stop`
waits for a handler that was already running when `Stop` was called, and the stop's own `OnStateChange`,
`OnDisconnect` and `OnError` get a grace of 2 s more after the context ended (inside a handler `Stop`
ignores its context; a `Stop` from another goroutine that a running handler waits on returns when its
context ends).
A handler that ends the dispatch goroutine (`runtime.Goexit`) stops the stream, and `Run` and the range
loop report a `*TradeSmartError`.

### A range loop

`stream.Messages(ctx)` is an `iter.Seq2[tradesmart.StreamMessage, error]`. The loop gets every message
from the moment it starts; it ends when the stream has stopped (yielding the error that ended it, if
any, last) or when `ctx` ends (yielding `ctx`'s error).

```go
if err := stream.SubscribeOrders(ctx); err != nil {
	return err
}
for msg, err := range stream.Messages(ctx) {
	if err != nil {
		return err
	}
	switch m := msg.(type) {
	case *tradesmart.TouchlineFeed:
		if m.Token != nil && m.LastPrice != nil {
			fmt.Println(*m.Token, m.LastPrice.String())
		}
	case *tradesmart.OrderUpdate:
		if m.Status != nil {
			fmt.Println("order", *m.Status)
		}
	}
}
return nil
```

Breaking out of the loop is safe: the reader is never blocked, and the messages that arrive meanwhile
wait for the next loop under the backlog rule below. One loop at a time: a second loop running at the
same time yields one error and ends.

### Backlog

Messages wait for a slow handler or loop in a queue; nothing is ever dropped. Once
`StreamBacklogLimit` (1000) messages wait, a new touchline or depth tick of an instrument is merged
into the newest waiting tick of that instrument (the latest value of each field wins) instead of
queued. With thousands of instruments one burst of ticks can pass that limit: raise `StreamBacklogLimit`
when you need every tick (to build candles, say). Acknowledgements and order and position updates are never merged. One WARNING is logged when
merging starts and one when the queue has drained to half the limit.

## Reconnects and states

`State()` is one of `CONNECTING`, `AUTHENTICATING`, `CONNECTED`, `RECONNECTING`, `DISCONNECTED` and
`CLOSED`. A lost connection, a missed heartbeat or a failed write reconnects with exponential backoff
(`ReconnectBackoffBase` 1 s to `ReconnectBackoffCap` 60 s, at most `ReconnectMaxAttempts`, 20) and
resubscribes; `OnDisconnect`, `OnConnect` and `OnReconnect` mark each step, and `ReconnectCount()`
counts them. Updates sent while the stream was down are **not** replayed: after `OnReconnect`, read
`Orders` and `Positions` again. When the attempts run out the stream ends with the error, which `Run`
returns and `OnError` gets.

## Snapshots

`Snapshot("NSE|22")` returns a copy of the latest merged fields of one instrument (wire key to exact
wire text, from its `tk`, `tf`, `dk` and `df` messages), `nil` for an instrument never seen, and a
`*RequestValidationError` for an invalid key:

```go
fields, err := stream.Snapshot("NSE|22")
if err != nil {
	return err
}
if lp, ok := fields["lp"]; ok {
	fmt.Println("last price", lp)
}
```

## Live option chains

`stream.OptionChain(ctx, exchange, symbol, opts)` watches one option series live: the CE and PE of
`Count` listed strikes (default 25, up to 50) on each side of a centre, with their values from the
stream's touchline messages and no REST requests after the script master is read. Give `Strike`, or
`Underlying` (its key, such as `"NSE|26000"`) to centre on its price; `AutoRecenter` moves the window
when the underlying is at least 2 listed strikes away, at most once per 5 seconds. `Expiry` defaults to
the nearest expiry that has not closed. `symbol` is the script master's `Symbol` (`NIFTY`, `BANKNIFTY`); on
BFO the common name works too: `SENSEX`, `BANKEX` or a BSE stock's name, as well as the code in the file
(`BSXOPT`).

```go
chain, err := stream.OptionChain(ctx, tradesmart.ExchangeNFO, "NIFTY", &tradesmart.OptionChainOptions{
	Underlying:   "NSE|26000",
	Count:        10,
	AutoRecenter: true,
	OnUpdate: func(c *tradesmart.LiveOptionChain, row *analytics.ChainRow) {
		if row.LastPrice != nil {
			fmt.Println(row.Strike.String(), row.OptionType, row.LastPrice.String())
		}
	},
})
if err != nil {
	return err
}
defer chain.Close()
fmt.Println(chain.Expiry().Format(time.DateOnly), len(chain.Rows()), "rows")
snapshot := chain.Snapshot() // an *analytics.OptionChainSnapshot of the current values
fmt.Println(len(snapshot.Missing), "contracts without values yet")
```

`OnUpdate` runs on the dispatch goroutine with the other handlers. `Recenter(ctx, strike)` moves the
window by hand. Closing or stopping the stream closes its chains; `Close` on a chain releases only the
subscriptions no one else holds.

## Message types

| Type | `MessageType()` | Main fields |
| --- | --- | --- |
| `*TouchlineAck`, `*TouchlineFeed` | `tk`, `tf` | `Token`, `LastPrice`, `Bp1`, `Sp1`, `Volume`, `OpenInterest` |
| `*DepthAck`, `*DepthFeed` | `dk`, `df` | five levels of bids and asks |
| `*OrderUpdate` | `om` | `OrderID`, `Status`, `FilledQuantity`, `AveragePrice`, `Tag`, `RejectReason` |
| `*PositionAck`, `*PositionUpdate` | `pk`, `pm` | the position fields |
| `*ConnectAck`, `*HeartbeatAck`, `*UnsubscribeAck` | `ak`, `hk`, `uk` (also `udk`, `uok`, `upk`) | acknowledgements |
| `*UnknownMessage` | its `t` | a message type the SDK does not know, kept whole in `Raw` |

Every feed field the server may leave out is a pointer; prices are `*decimal.Decimal`, and `Raw` keeps
the message as it came.
