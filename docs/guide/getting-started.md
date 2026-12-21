# Your first order in 10 minutes

A step-by-step path with the TradeSmart SDK for Go: get API access, add the module, log in, make a
first call, find an instrument, and place, check, modify and cancel one order.

Trading involves real money. Every code block that places, modifies or cancels an order changes your
real account: run those only on the sandbox (or a test account), with prices far from the market as
shown here. Blocks that only read are marked "read-only". The blocks that start with `package main` are whole programs;
the shorter ones are the body of a function that has `ctx`, `client` and `stream` (see
[About the code on these pages](README.md#about-the-code-on-these-pages)).

> **Try it in the sandbox first?** TradeSmart runs a sandbox, a test environment that is not your live
> account. Get sandbox access (it replaces step 1), log in with `tradesmart login --sandbox` (instead of
> step 3), and build the client from a config with `cfg.Environment = tradesmart.EnvironmentSandbox`;
> the other steps then work unchanged (the stream of step 9 follows the client). Check that
> `client.Environment()` prints `sandbox` before step 6. See [The sandbox](sandbox.md).

## 1. Get API access

No TradeSmart account yet? [Open one online](https://signup.tradesmartonline.in/?utm_source=GoSDK&utm_medium=Organic&utm_campaign=SDK_Open_Demat&utm_content=getting_started&channel=Organic&platform=web) first.

You need a TradeSmart trading account and an **API application** that you create yourself on the
TradeSmart web platform. For personal use this is self-service, free and immediate. It is a one-time
step in your browser, not in code.

1. Log in at <https://web.tradesmartonline.in> with your user ID, password and two-factor code, then
   open the **API Dashboard** (profile menu, **Tools**, **API**, or <https://web.tradesmartonline.in/api>).
2. Fill in **Generate New API Key**: a **Name** for your app, the **Primary IP Address** (the public
   static IP of the machine that will run your code), an optional secondary IP, and the **Redirect
   URL**. For a login on your own computer use `http://127.0.0.1:8080/callback`. Tick the API terms
   and press **Generate API Key**.
3. TradeSmart requires a registered static IP. A server with a fixed IP is best; home connections
   often change theirs. Requests from other IPs may be refused.
4. The dashboard then lists **App ID** and **Secret Key** under **Active Credentials**.

| Credential | What it is | Keep it |
| --- | --- | --- |
| **Client ID** | Your TradeSmart trading account id | Not secret |
| **App Key** | Identifies your app on the login page. The dashboard calls it "App ID"; the API and this SDK call it the App Key | Private: do not publish it |
| **Secret Key** | Proves that the token request comes from you | Secret: never share it, never put it in code |

If a key leaks, remove the app on the API Dashboard and create a new one.

## 2. Add the SDK

You need **Go 1.26 or newer**, on Linux, macOS or Windows:

```bash
mkdir mytrader && cd mytrader
go mod init example.com/mytrader
go get github.com/trade-smart/TradeSmart-Go-SDK/v2
```

The module needs `github.com/shopspring/decimal` and `github.com/coder/websocket` only. Check the
install (read-only):

```go
package main

import (
	"fmt"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	fmt.Println(tradesmart.Version) // 2.3.0
}
```

## 3. Log in once a day

TradeSmart access tokens are valid until the **next 06:00 IST**, so you log in once per trading day,
on the machine that will trade. There are three ways.

**The login command.** The Go SDK's command opens the login page in your browser and saves the token:

```bash
go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest
tradesmart login
```

(or `go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login` without
installing). It asks for your Client ID, App Key and Secret Key the first time and remembers the keys;
[The login command](login.md) has every option. Every TradeSmart SDK's login command saves the token in
the same per-user file, so the Python SDK's `python -m tradesmart login`, the JavaScript SDK's
`npx tradesmart login`, the Java SDK's `java -jar tradesmart-<version>.jar login`, the .NET SDK's
`dnx TradeSmart.Tool login` or the Rust SDK's `tradesmart login` (`cargo install tradesmart-cli`) work
too. The file is `%APPDATA%\tradesmart\token.json` on Windows and
`$XDG_CONFIG_HOME/tradesmart/token.json` (or `~/.config/tradesmart/token.json`) elsewhere;
`TRADESMART_TOKEN_FILE` moves it.

**Environment variables.** Set `TRADESMART_CLIENT_ID` and `TRADESMART_ACCESS_TOKEN` (both, or
neither). They win over the saved login.

`tradesmart.FromEnv` reads both: the variables first, then the saved login (when its client id matches
and it has not expired). Without a usable token it fails with a `*tradesmart.ConfigurationError` that
names the login commands, or an `*tradesmart.AuthenticationError` when the saved login has expired.

### Your own login flow

A program can log in itself: open `LoginURL()` in a browser, take the `code` from the address the
browser is sent to (your Redirect URL), and exchange it with `GenerateSession`. The code is single-use;
the call is never retried. `examples/login` is a runnable version.

```go
c, err := tradesmart.New(os.Getenv("TRADESMART_CLIENT_ID"), &tradesmart.Options{
	AppKey:    tradesmart.NewSecret(os.Getenv("TRADESMART_APP_KEY")),
	SecretKey: tradesmart.NewSecret(os.Getenv("TRADESMART_SECRET_KEY")),
})
if err != nil {
	return err
}
defer c.Close()

loginURL, err := c.LoginURL()
if err != nil {
	return err
}
fmt.Println("open", loginURL)
// ... the user logs in; your Redirect URL handler receives ?code=... ...
code := "THE_CODE_FROM_THE_REDIRECT"
token, err := c.GenerateSession(ctx, code) // the client now uses the token
if err != nil {
	return err
}
fmt.Println("valid until", token.ExpiresAt().In(tradesmart.IST))
```

`tradesmart.Secret` keeps the secret key out of every `fmt` verb and log record; `token` prints as
`AccessToken(...)` without its value. Keep tokens out of your own logs too.

## 4. Your first call

Read-only:

```go
package main

import (
	"context"
	"fmt"
	"log"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

func main() {
	ctx := context.Background()
	client, err := tradesmart.FromEnv(nil)
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	profile, err := client.Profile(ctx)
	if err != nil {
		log.Fatal(err)
	}
	if profile.Uname != nil {
		fmt.Println("hello,", *profile.Uname)
	}
	positions, err := client.Positions(ctx)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(positions), "positions")
}
```

Every method takes a `context.Context` first. Use `context.WithTimeout` to bound a call, or the
context of your request or service; see
[Contexts, goroutines and shutdown](contexts-goroutines-and-shutdown.md).

Fields the server may leave out are pointers (`*string`, `*decimal.Decimal`, `*int64`): check for `nil`
before you use one. Every model keeps the whole reply in `Raw` and the fields the SDK does not know in
`Extra`.

## 5. Find an instrument

Orders take the exchange and the **trading symbol**; quotes and the stream take the **token**
(read-only):

```go
matches, err := client.SearchInstruments(ctx, "SBIN")
if err != nil {
	return err
}
for _, m := range matches {
	if m.Exchange != nil && m.Tradingsymbol != nil && m.Token != nil {
		fmt.Println(*m.Exchange, *m.Tradingsymbol, *m.Token)
	}
}
quote, err := client.Quote(ctx, tradesmart.ExchangeNSE, "3045")
if err != nil {
	return err
}
if quote.LastPrice != nil && quote.TickSize != nil {
	fmt.Println("last", quote.LastPrice.String(), "tick", quote.TickSize.String())
}
```

## 6. Place your first order, safely

**This places a real order.** Use the sandbox (or a test account). The order below is a one-share LIMIT buy at a price
far below the market, so it should rest unfilled. TradeSmart does not accept MARKET orders from the
API. Prices must be on the instrument's tick grid: `tradesmart.RoundToTick` rounds a price to it.

```go
// A test account only, and a price far from the market.
price, err := tradesmart.RoundToTick(decimal.RequireFromString("250.03"), decimal.RequireFromString("0.05"))
if err != nil {
	return err
}
tag := "first-order-0001" // unique per order; sent as remarks, returned on the order
orderID, err := client.PlaceOrder(ctx, tradesmart.PlaceOrderParams{
	Exchange:        tradesmart.ExchangeNSE,
	Tradingsymbol:   "SBIN-EQ",
	Quantity:        1,
	TransactionType: tradesmart.TransactionTypeBuy,
	Product:         tradesmart.ProductCNC,
	OrderType:       tradesmart.OrderTypeLimit,
	Price:           tradesmart.PriceOf(price),
	Tag:             tag,
})
var rejected *tradesmart.OrderRejectedError
var unknown *tradesmart.OrderStatusUnknownError
switch {
case errors.As(err, &rejected):
	fmt.Println("rejected:", rejected.Emsg) // definite: nothing was placed
case errors.As(err, &unknown):
	// It may exist. Look for the tag in Orders(); never send the order again.
	orders, readErr := client.Orders(ctx)
	if readErr != nil {
		return readErr
	}
	found := 0
	for _, o := range orders {
		if o.Tag != nil && *o.Tag == tag {
			found++
		}
	}
	fmt.Println("outcome unknown; orders with this tag:", found)
case err != nil:
	return err
default:
	fmt.Println("accepted: order id", orderID, "(accepted is not filled)")
}
```

`PlaceOrder` returns the order id only when TradeSmart accepted the request. It is never retried, and
an unclear outcome (a timeout after sending, a dropped connection, an unreadable answer, your context
cancelled after sending) is an `*OrderStatusUnknownError`: see
[Orders](orders.md#recovery-tag-every-order-never-resend-blindly).

## 7. Check the status

The order's row in today's order book (`Orders`, one row per order) holds its current status
(read-only):

```go
orderID := "THE_ORDER_ID"
orders, err := client.Orders(ctx)
if err != nil {
	return err
}
for _, o := range orders {
	if o.OrderID != nil && *o.OrderID == orderID && o.Status != nil {
		fmt.Println("status", *o.Status)
		if o.RejectReason != nil {
			fmt.Println("reason", *o.RejectReason)
		}
	}
}
```

## 8. Modify, then cancel

**Changes a real order** (a test account only). A modify sends the whole order again: exchange,
symbol, quantity, order type, price and validity.

```go
orderID := "THE_ORDER_ID"
_, err := client.ModifyOrder(ctx, orderID, tradesmart.ModifyOrderParams{
	Exchange:      tradesmart.ExchangeNSE,
	Tradingsymbol: "SBIN-EQ",
	Quantity:      1,
	OrderType:     tradesmart.OrderTypeLimit,
	Price:         tradesmart.PriceText("249.95"), // still far from the market
	Validity:      tradesmart.ValidityDay,
})
if err != nil {
	return err
}
if _, err := client.CancelOrder(ctx, orderID); err != nil {
	return err
}
```

## 9. Watch order updates live

The stream pushes order updates as they happen; see [Streaming](streaming.md) for prices and depth.

```go
s, err := tradesmart.StreamFromClient(client, &tradesmart.StreamOptions{
	OnOrderUpdate: func(u *tradesmart.OrderUpdate) {
		if u.OrderID != nil && u.Status != nil {
			fmt.Println("order", *u.OrderID, *u.Status)
		}
	},
})
if err != nil {
	return err
}
if err := s.Start(ctx); err != nil {
	return err
}
if err := s.SubscribeOrders(ctx); err != nil {
	return err
}
return s.Run(ctx) // until ctx ends or the stream ends
```

## 10. If something goes wrong

| You see | It means |
| --- | --- |
| `*ConfigurationError` naming the login commands | No token: log in again (step 3) |
| `*AuthenticationError` | The token is invalid or expired (06:00 IST): log in again |
| `*OrderRejectedError` | TradeSmart refused the order; `Emsg` says why; nothing was placed |
| `*OrderStatusUnknownError` | The order may exist: check `Orders` by tag, never resend blindly |
| `*RequestValidationError` | A parameter failed the SDK's checks; nothing was sent |
| `*RateLimitError` | Too many calls: the SDK paces orders itself; `RetryAfter` says when |

More in [Errors](errors.md).

## Next steps

- [Orders](orders.md): every order call, sliced orders, GTT and OCO.
- [Streaming](streaming.md): live prices and option chains.
- [Contexts, goroutines and shutdown](contexts-goroutines-and-shutdown.md): services that run all day.
- The [examples](https://github.com/trade-smart/TradeSmart-Go-SDK/tree/main/examples): runnable programs.
