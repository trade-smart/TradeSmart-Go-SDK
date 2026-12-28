# Deviations from the Python reference

Every TradeSmart SDK implements the same behaviour contract and passes the same conformance vectors;
the Python SDK is the reference. The Go SDK follows Go's conventions where the contract lets each
language choose, and differs in the few places below. Each item says what Go does and why.

## Shape of the API

- **One client and one stream type, every method blocking with a `context.Context`.** Python has
  `TradeSmart` and `AsyncTradeSmart`; Go needs no async twin: goroutines give concurrency, and the
  context gives cancellation and deadlines.
- **Cancellation is the context.** A call whose context ends returns `ctx.Err()`; after a
  state-changing request was sent it returns an `*OrderStatusUnknownError` that unwraps to `ctx.Err()`
  (Python raises the interruption itself). This is the one SDK error that wraps a cause, so that both
  `errors.As` and `errors.Is` answer correctly.
- **Optional parameters are option structs and zero values.** Required parameters are positional;
  optional ones go in a trailing `*<Method>Options` (`nil` means the defaults) or in fields whose zero
  value means "not set" (a zero `Price`, a `nil` pointer, an empty string). Go has no keyword arguments.
  `OptionChainSnapshot`'s `count` 0 means the contract default 25, as the live chain's `Count` 0 does;
  `OptionChain`, whose `count` has no default, refuses 0.
- **An empty `Tag` is not sent; an empty `Tradingsymbol` is sent as given; `AlgoID` is a `*string`.**
  The zero value is how Go says "not given", so an empty tag cannot mean an empty `remarks`, and `nil`
  is the only way to tell "use the configured algo ID" from a value.
- **Errors are pointer types found with `errors.As`.** Each embeds its parent and has an `As` method,
  so a family matches as Python's class hierarchy does.
- **`MaxPain.Payouts` is a `[]analytics.Payout{Strike, Amount}`**, not a map: a Go map cannot use a
  decimal as its key.
- **`analytics.ClassifyBuildup` takes decimals; float changes go to `analytics.ClassifyBuildupFloat`**
  (Python's `classify_buildup` takes a `Decimal`, an integer or a float). Both take pointers, so `nil` is
  the contract's null; the float form also reads NaN and an infinity as `neutral`, which a decimal cannot
  hold.
- **Max pain is `analytics.MaxPainOf(snapshot)`** (Python: `max_pain(snapshot)`): the type `MaxPain`
  already owns the name in the package. The method `snapshot.MaxPain()` has the usual name.
- **The contract's `ValueError` is an error wrapping a sentinel**: `greeks.ErrInvalidInput`,
  `analytics.ErrInvalidInput` or `tradesmarttest.ErrInvalidInput`, found with `errors.Is`. The SDK's own
  error types are for calls to TradeSmart; a bad argument to a helper is an ordinary Go error.
- **The saved keys (`credentials.json`) are reachable only through the `tradesmart` command**
  (`login` saves and reads them, `logout --forget-keys` forgets them); the package has no function that
  reads them for your program. A program gets its keys from its own configuration, or logs in with the
  command and uses the saved token.
- **Handler panics are recovered and reported like callback exceptions**: logged at ERROR and passed
  to `OnError`, so a panicking handler never kills the process or the stream.
- **`Request` sends a `map[string]any` payload with its keys sorted**; a `tradesmart.Payload` keeps its
  order. Go maps have no order.
- **Proxies come from the environment, and there is no option for your own HTTP client.** The SDK
  must control redirects and re-sends to keep every order at most once.

## Values and validation

- **A float price is sent as its shortest round-trip text**: `PriceFloat(101.1)` is `101.1`,
  `PriceFloat(2000.0)` is `2000` and `-0.0` is `0` (Python sends `2000.0` and `-0.0`). Go floats carry
  no "was written with .0" information; use `PriceOf`, `PriceText` or `RoundToTick` for exact text.
- **`PriceText` sends plain decimal text**: `"1e2"` is sent as `100` and `"+007.50"` as `7.50`. Its
  grammar is the stricter one of the JavaScript and Java SDKs (no `_` separators, no other digits, no
  NaN or Infinity), so a typo never becomes a price.
- **Settings are typed.** A `ClientConfig` field holds its own type; `ConfigFromMap` takes untyped
  values as Python does and checks them strictly. Its messages say "true or false" and "or nil" (Go's
  words); a number of seconds that rounds to 0 ns, or is 1e300 or more, is refused because it does not
  fit a `time.Duration` (Python accepts them).
- **`ClientConfig.Environment` is an `Environment` string whose empty value means "not set"** (Python: `None`).
  In a `ClientConfig` struct the empty value is the zero value, so it cannot be told from "not set".
  `ConfigFromMap` can tell them apart: there `nil` (or no key) is not set and a present empty text is
  refused like any other unknown value, as the contract says.
- **Some invalid inputs cannot be written in Go at all**, so their conformance cases are skipped (a
  pinned list in the tests): a number where a token, id or tag is a `string`, a bool where a quantity
  is an `int64`, a float time where `Epoch` takes integer seconds.
- **A naive date-time is refused.** `TimeText` accepts an RFC 3339 date-time with an offset or a date;
  a date-time without an offset is refused, because its instant would depend on a guessed zone.
- **A modify without a validity is a `*RequestValidationError`** (Python: a language-level argument
  error); Go has no required keyword arguments.
- **An unknown exchange in `Instruments` and `DownloadInstruments` is a `*RequestValidationError`** on
  `exch` (Python: `ValueError`), like every other parameter check.
- **A `Request` payload value must be text, a decimal, a `Price`, an integer, a bool, an SDK enum, a
  nested `Payload` or `map[string]any`, or a `[]any` of these.** A `float64`, a `nil`, a key given twice
  in a `Payload`, or nesting deeper than 100 levels is a `*RequestValidationError` naming the key path,
  before anything is sent (Python sends a float as written, and its `None` is a `TypeError`). A float is
  binary and cannot carry an exact price, and the depth limit keeps a cyclic map from using up memory.
- **The decimal text the SDK reads is the strict grammar** (an optional sign, ASCII digits, an optional
  fraction and exponent): `_` separators and other scripts' digits are refused, as in a `PriceText`, and
  so is an exponent beyond ±1000. This applies to the script master's strikes, tick and lot sizes and
  to `BuildupFromSnapshot`'s values (Python's `Decimal` accepts `1_000` and other digits). A lot size
  beyond `int64` is refused; a tick size of `NaN` or `Infinity` is read as none (`nil`).
- **`OptionGreeksOptions.ExpiryTime` accepts `HH:MM:SS` as well as `HH:MM`** (as the .NET SDK does).
- **Float text in error messages of the `greeks` package and of the futures carry is Go's**: `NaN`,
  `+Inf`, `-1e+06` (Python writes `nan`, `inf`, `-1000000.0`). The input checks of `OptionGreeks` itself
  write Python's text.
- **`PCR` rounds its quotient to 28 decimal places, half away from zero** (Python: 28 significant digits,
  half to even, its decimal context); Go's decimals have no context, so the precision is fixed in
  places. A `nil` snapshot gives a `nil` ratio, and `by` `""` means `"oi"`.
- **A `credentials.json` whose `version` is `true` is refused** as not version 1 (as the .NET SDK does;
  Python's `True == 1` accepts it).
- **A response timestamp needs exactly one space between its date and its time** (`HH:MM:SS DD-MM-YYYY`
  and the other documented IST forms); Python accepts any run of white space there. A value with more is
  read as `nil` and its shape is logged once at WARNING, like any other unrecognised format.

## Size limits

The Go SDK abandons or refuses input beyond these limits, which the Python SDK does not have: each keeps
a broken or hostile server, file or caller from using up memory. Real data stays far below every one.

- **A REST response body over 64 MiB** is abandoned: a read is a `*NetworkError` and is not retried, a
  state-changing call an `*OrderStatusUnknownError`.
- **A script-master download over 64 MiB** is abandoned with a `*NetworkError`; a zip whose chosen file
  inflates beyond 512 MiB, or that holds more than 256 entries, is a `*ResponseParseError`. Nothing is
  saved either way.
- **A token file over 64 KiB** is refused with a `*ConfigurationError` that asks you to delete it and
  log in again (a real one is under 1 KiB).
- **A stream message over 1 MiB** drops the connection (logged at WARNING), which then reconnects.
- **The login command's local redirect server** serves at most 8 connections at once (a ninth waits), each
  for about 10 s per phase (a client sending valid keep-alive requests keeps its slot), and refuses request headers over about 16 KiB (HTTP 431).
- **JSON nested deeper than 512 levels** is not parsed: a response is treated as a body that is not
  JSON.
- **A decimal whose exponent is beyond ±1000** is refused as a price and by `RoundToTick`, and is not
  read as a decimal from a response; its plain text would be huge and no real price comes near it.

## Errors and logging

- **`APIError.Emsg` is a `string`**: a null, missing or non-string `emsg` is `""`. `Raw` is `nil` for an
  array or non-JSON body.
- **A client-side `*AuthenticationError`** (an expired token, nothing sent) **carries the endpoint**
  (Python leaves it empty): it tells you which call was refused.
- **`Emsg` and error messages are redacted when the error is built**, not when printed, so every way of
  printing an error is safe.
- **`Options.AccessToken`, `Options.AppKey` and `Options.SecretKey` are `Secret` values, not text**
  (`tradesmart.NewSecret(text)`), so an `Options` never prints them, even held in an unexported field of
  your own struct, where Go's `fmt` cannot call the masking methods and prints field by field. Java's
  `TradeSmart.Options` masks the token and keys in its `toString` and keeps them in private fields with no
  public getter. .NET's `TradeSmartOptions` masks them in its `ToString`, but its `AccessToken`, `AppKey`
  and `SecretKey` are public text properties with no `[JsonIgnore]`, so a JSON serializer writes them in
  clear. Python takes them as keyword arguments, with no options value to print. See
  [Logging](logging.md#values-that-print-masked).
- **`json.Marshal` of an `Options` leaves out the token and keys** (`json:"-"`). A `ClientConfig`
  marshals as an ordinary object, the algo id included, as .NET's record does.
- **A plain `http://` or `ws://` URL to a host other than loopback logs one WARN `unencrypted connection`**
  per client or stream (attribute `url_kind`, never the URL), as the Java SDK does; Python accepts it
  silently. See [Configuration](configuration.md#every-setting).

## Transport and stream

- **A state-changing request is never re-sent**: pooled connections are used, and the request body is
  never re-read, a redirect never followed and nothing retried, so the request reaches the server at
  most once.
- **`PlaceSlicedOrder` with a context cancelled between slices** returns the partial result together
  with the unchanged context error (the placed ids are only in the result); `MaxSlices` 0 means the
  default of 25.
- **A failed heartbeat or stream write is treated as a lost connection and reconnects** (the contract
  says it ends the stream with a `NetworkError`); a stream that runs all day recovers from a transient
  write failure like from any other drop.

- **A stream takes up to 5,000 subscriptions** (Python: 1,000), counted the same way, and a list of more than
  100 instruments goes out as several messages of at most 100 (Python sends one message).

## Offline broker (`tradesmarttest`)

- **A broker-built client's token is text with no expiry** (Python: a synthetic login valid for 24 hours).
  The public API cannot build a token with an explicit expiry, and a token that never expires cannot fail
  at 06:00 IST either; `AccessToken()` is `nil` on such a client, and `OfflineBroker.Token()` gives the text.
- **Setters refuse floats**: values are text, `decimal.Decimal` or integers, so a test never sets a binary
  float as a price (Python accepts floats).
- **The broker is a real loopback HTTP server**, not an in-memory transport: the SDK takes no injected
  HTTP client or transport (it must control re-sends to keep every order at most once), so a broker's
  clients are ordinary clients whose `ClientConfig` points at it. `OfflineBroker.Config()` returns that
  configuration (the broker's URLs, its private folder, a 1 ms back-off, a 0.5 s heartbeat): change
  any other setting in it and pass it to `Client`. Two drills therefore reach the SDK differently:
  `DrillTimeoutAfterSend` holds the request until the client's `ReadTimeout` ends it (set a short one).
  `DrillConnectError` resets the connection as soon as the request head arrives: nothing takes effect and
  nothing is recorded, but the SDK has already written the request, so it cannot know nothing was
  executed. A state-changing call gets `*OrderStatusUnknownError` (Python: a definitive `NetworkError`,
  raised before anything is sent). A read is retried like any network failure, so with the default
  retry count it succeeds on the next attempt; it gets `*NetworkError` only from a client built with
  `MaxRetries` 0, or when the drill is armed once per attempt.
- **`DrillRateLimit` sends `Retry-After` in whole seconds, rounded up** (500 ms is sent as `1`).
- **A broker-built stream's token is text too**: `OfflineBroker.Stream` builds it with `NewStream` and
  `Token()`, so it never checks an expiry (Python: the 24-hour synthetic login). Build a stream of the
  broker with `Stream`, not `StreamFromClient` on a broker-built client.
- **A broker that is never closed is not cleaned up when it is garbage** (Python and JavaScript stop the
  server and delete the folder from a finalizer): its server and private folder stay until the process
  ends. The broker's clients hold no reference to it (they are ordinary clients pointed at its address),
  so the broker can become garbage while a client still uses its server; a cleanup at that moment would
  stop a server still in use. Use `NewOfflineBrokerForTest`, or `defer broker.Close()`.
- **`Close` stops only the streams `Stream` built** (as Python stops its sync streams); a stream built some
  other way against the broker has its connection cut and tries to reconnect until you close it or its
  reconnect budget runs out.
- **`Orders()` returns snapshots** (Python: the live order objects): a copy of every order as it is at
  the call, so a test ported from Python that keeps an order and reads its `Status` again sees the old
  value; call `Orders()` again after the change.
- **`SetDefaultRejectMessage` refuses a blank message** (Python accepts it), and **`NewOfflineBroker`
  refuses a client id with white space** (Python takes it as given); both wrap `ErrInvalidInput`.
- **`Close` retries deleting the private folder on Windows for up to 2 s, and a failure fails the test of
  `NewOfflineBrokerForTest`** (Python logs it and goes on); a later `Close` returns the failure again and
  tries the deletion again (on Windows that attempt is itself the brief retry loop, about 2 s), and one running at the same time as the first waits for it.
