# Logging

The SDK logs through the standard library's `log/slog`, and only to the `*slog.Logger` you give it.
Without one it logs nothing: it never writes to the console and never uses `slog.Default()`.

```go
logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
c, err := tradesmart.FromEnvWith(&tradesmart.FromEnvOptions{Logger: logger})
if err != nil {
	return err
}
defer c.Close()
s, err := tradesmart.StreamFromClient(c, nil) // the stream logs to the client's logger
if err != nil {
	return err
}
defer s.Close()
```

`tradesmart.FromEnv` gives a silent client; use `FromEnvWith` (or `Options.Logger` with
`tradesmart.New`, `StreamOptions.Logger` for a stream) to see the order outcome log.

## Logger names

Every record carries the attribute `logger` with one of five names, so a handler can route or filter
them:

| `logger` | What |
| --- | --- |
| `tradesmart` | reply shapes the SDK does not know (WARNING, never a value); one INFO line when a sandbox client or stream is built, `sandbox environment: REST host <host>` (nothing in production); one WARNING per field when a production client or stream has an address on the sandbox host, `environment 'production' uses the sandbox host in base_url; ...` (see [The sandbox](sandbox.md)) |
| `tradesmart.transport` | each request, its HTTP status and retries (DEBUG); a client built with a plain `http://` URL to a host other than loopback (WARN `unencrypted connection`, attribute `url_kind`: a comma-separated list such as `rest,authorize`); each client-side rate-limit wait (DEBUG `rate limit wait`, attributes `endpoint` and `wait`); with `LogPayloads`, redacted bodies |
| `tradesmart.orders` | one line per order write: `accepted`, `rejected`, `not_sent` or `unknown`; a WARNING for `unknown` |
| `tradesmart.stream` | a stream built with a plain `ws://` or `http://` URL to a host other than loopback (WARN `unencrypted connection`, attribute `url_kind`: a comma-separated list such as `stream,script_master`); connects, reconnects, heartbeats, backlog merging, handler panics (ERROR) |
| `tradesmart.instruments` | script-master downloads and checks |

A JSON handler, with an attribute of your own on every record:

```go
base := slog.NewJSONHandler(os.Stdout, nil)
logger := slog.New(base).With("app", "mytrader")
c, err := tradesmart.New("YOUR_CLIENT_ID", &tradesmart.Options{Logger: logger})
if err != nil {
	return err
}
defer c.Close()
```

Filter on the `logger` attribute in your handler (or your log pipeline) to keep `tradesmart.orders`
at INFO and the rest at WARNING.

## What is logged, and what never is

The order outcome line names the endpoint, the outcome word, the order or alert id and the time taken,
for example `PlaceOrder accepted order_id=24112600000123 in 84 ms`. Never logged, at any level: tokens,
secret keys, checksums, auth codes, request payloads (except redacted with `LogPayloads`), prices and
symbols. `Secret`, `AccessToken`, `ClientConfig`, `Options`, a client and a stream implement `slog.LogValuer` and
`fmt.Formatter` (or `String`) so that logging one shows no secret.

### Values that print masked

An `Options` or `ClientConfig` value passed directly to `fmt`, to `slog` or to `json.Marshal`, or held in
a field of your own struct, shows no secret:

- Every `fmt` verb (`%v`, `%+v`, `%#v`, `%s`, ...) and `slog.Any` with the text or the JSON handler show
  an `Options` with its `AccessToken`, `AppKey` and `SecretKey` as `***` when set and as `""` when unset
  (a bare `Secret` prints `***` either way). Its `Token` and `Config` are shown through their own masked
  `String`, and its `Logger` as `set` or `nil`.
- `json.Marshal` of an `Options` writes an object without `AccessToken`, `Token`, `AppKey` and
  `SecretKey` (they are tagged `json:"-"`). `Config` and `Logger` are kept.
- A `ClientConfig` prints and logs as its `String` text, with the algo id as `***` when set. It marshals
  to JSON as an ordinary object of its fields (the algo id included, as it is not a secret), and that
  object reads back with `json.Unmarshal`.

Limits:

- Go's `fmt` cannot call a method on a value in an **unexported** field. An `Options` held in an
  unexported field of your own struct (`type service struct{ opts tradesmart.Options }`) is therefore
  printed field by field, without its own `String`. Its `AccessToken`, `AppKey` and `SecretKey` still stay
  hidden with `%v`, `%+v` and `%#v`, because each is a `Secret`, which keeps its text behind a pointer: the
  output shows an address, never the text. The other fields show as raw values (`Token` and `Config` as
  addresses).
- Embedding `Options` or `ClientConfig` in your own struct promotes their `String`, `Format` and
  `LogValue` to that struct. It then prints and logs as the embedded value alone, without its own
  fields. JSON is not affected.
- A nil `*Options` passed to `slog` logs a "LogValue panicked" error from slog instead of a value. No
  secret is shown.

A handler that fails or panics, in `Enabled` or in `Handle`, never disturbs the call that logged, on the
REST path and on the stream's goroutines alike; a panic in `Enabled` counts as "disabled" and the record is
dropped. A handler whose `WithAttrs` panics (called once per logger name when the client or stream is
created) never fails `New` or `NewStream`: that logger then discards its records, so none is written
without its `logger` attribute.
