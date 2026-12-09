# Changelog

All notable changes to the TradeSmart SDK for Go (module `github.com/trade-smart/TradeSmart-Go-SDK/v2`)
are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the
project uses [Semantic Versioning](https://semver.org/).

## [2.2.0] — 2026-12-09

**TradeSmart SDK behaviour 2.0 — full.** The first release of the Go SDK. Every item of the shared
behaviour contract is implemented, the recommended ones (option Greeks, analytics, the login command)
and the optional offline broker included, and every conformance vector case runs (the few whose input
Go's type system cannot express are pinned with their reasons). The version, 2.2.0, matches the
other TradeSmart SDKs' release with the live option chain; the major version 2 is in the module path.

### Added

- `*PriceBandError`, a subtype of `*OrderRejectedError` for an observed price-band refusal (LPP range or
  circuit limit) of `PlaceOrder`, `PlaceMultiOrder`, `ModifyOrder` or `ExitOrder`, with every field kept
  (`errors.As` matches it as itself, as `*OrderRejectedError`, `*APIError` and `*TradeSmartError`), and
  `RejectionKind(text)` (`"price_band"` or the empty string; ASCII letter case ignored) for any refusal
  text such as an order-book row's `RejectReason`. GTT, OCO and iceberg calls and `CancelOrder` still
  return `*OrderRejectedError`. Match rejections with `errors.As` into `*OrderRejectedError`; a direct
  type assertion misses a `*PriceBandError`.
- `TradeSmart`, one client whose every network method takes a `context.Context` first and returns
  `(T, error)`: login (`LoginURL`, `GenerateSession`), account reads (`Profile`, `Margins`,
  `Positions`, `Holdings`, `Orders`, `OrderHistory`, `Trades`), orders (`PlaceOrder`, `ModifyOrder`,
  `CancelOrder`, `ExitOrder`, `OrderMargin`), `PlaceSlicedOrder`, GTT orders (`PlaceGtt`, `ModifyGtt`,
  `CancelGtt`, `PendingGtts`, `TriggeredGtts`, `GttAlertTypes`), OCO orders (`PlaceOco`, `ModifyOco`,
  `CancelOco`, with `OcoLeg` and the readers `IsOco`, `StopLoss` and `Target` on `Gtt` and
  `TriggeredGtt`), market data (`SearchInstruments`, `Quote`, `SecurityInfo`, `OptionChain`,
  `HistoricalData`, `DailyHistory`), the script master (`Instruments`, `DownloadInstruments`) and the
  low-level `Request`.
- `New`, `FromEnv` and `FromEnvWith`; the saved login shared with every TradeSmart SDK's login command;
  `ClientConfig`, `DefaultConfig` and `ConfigFromMap`.
- `TradeSmartStream`: touchline, depth, order and position subscriptions over the WebSocket, with
  heartbeats, reconnects with backoff and resubscription; handler functions and a `range` loop over
  `Messages(ctx)`; a bounded backlog that merges ticks instead of blocking the reader; `Snapshot`.
- Live option chains on the stream (`OptionChain`, `LiveOptionChain`), with automatic recentring on
  the underlying.
- Exact numbers: `decimal.Decimal` for prices and money, request prices through `Price`
  (`PriceOf`, `PriceText`, `PriceInt`, `PriceFloat`) whose wire text keeps its digits, and
  `RoundToTick`.
- Order safety: the state-changing calls reach the server at most once and are never retried; an
  ambiguous outcome is an `*OrderStatusUnknownError` (which also unwraps to the context's error after a
  cancellation); one outcome line per order on the `tradesmart.orders` logger.
- Client-side rate limits per client (orders, quotes, candles, option chains), read retries with
  backoff, a connection pool per client; several accounts in one process share nothing.
- Order rate of 600 per minute: TradeSmart allows 600 order calls per user per minute, modifications and
  cancellations included (2026-12-05). `OrderRateLimitPerMinute` defaults to 600 (was 200), and the
  orders rate group (named `orders`, was `place_order`) now counts `PlaceOrder`, `PlaceMultiOrder`,
  `ModifyOrder`, `CancelOrder` and `ExitSNOOrder` together, in both the per-second and the per-minute
  window; GTT, OCO and iceberg calls are not counted. A cancel in a heavy burst can therefore wait up to
  `OrderRateLimitMaxWait` or fail with a `*RateLimitError` before it is sent (nothing was sent, so sending
  it again is safe). The refusal message reads `client-side rate limit for orders (<N> per second)` or
  `(<N> per minute)` and names the window with the longer wait (the per-second window on a tie).
  `PlaceSlicedOrder`'s up-front check of room in the minute counts the cancels, modifies and exits too.
  Lower `OrderRateLimitPerMinute` for an account still on a lower limit.
- Error types for every contract error, found with `errors.As` through their ancestors.
- Logging through your own `*slog.Logger` only, with redaction of tokens, keys and payloads.
- Option Greeks: the package `greeks` (`Black76`, `BlackScholes`, `ImpliedVolatility`,
  `GreeksFromPrice`, with expiry-day safety and a `Status` on every result; a non-finite value is `nil`)
  and the client method `OptionGreeks` (`OptionGreeksOptions`), which selects the underlying future from
  the script master, quotes it and the option, and carries a future of another expiry to the option's.
- Analytics: the package `analytics` (`PCR`, `MaxPainOf`, `ClassifyBuildup`, `BuildupFromSnapshot`,
  with `PCR` and `MaxPain` methods on `OptionChainSnapshot`) and the client methods
  `OptionChainSnapshot` and `Buildup`.
- The login command `cmd/tradesmart` (`login`, `token-path`, `logout`;
  `go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest`) and `RunCommand`:
  browser login with a local callback or a pasted code, the saved App Key and Secret Key
  (`credentials.json`) shared with every TradeSmart SDK's login command.
- The offline broker for tests, package `tradesmarttest`: a local TradeSmart server on `127.0.0.1` whose
  real clients and streams are already logged in; orders driven by the test (`Accept`, `Fill`,
  `Trigger`, `Cancel`, `Reject`, `TriggerGtt`), market and account state, REST and stream failure drills,
  order and position updates on the stream, live option chains, and `NewOfflineBrokerForTest`.
- Linux, macOS and Windows: the token file and the saved keys are private to you (`0600` files in a
  `0700` folder, and a file others can read is refused; on Windows an owner-only access list, and a save
  that cannot set it fails), and several clients and programs can share the script-master folder (a
  download replaces the file atomically; on Windows the SDK reads it with delete sharing). The Greeks
  are also checked for linux/arm64, under emulation in Docker and in a Linux arm64 CI job.
- Size limits on what the SDK reads (response bodies, script-master downloads, the token file, stream
  messages, JSON depth), so a broken server or file cannot use up memory.
- A user guide, godoc examples and runnable examples (Greeks, analytics and the offline broker run
  offline).
- `Options` and `ClientConfig` print and log masked (`%v`, `%+v`, `%#v`, `slog`): secrets show as `***`.
  `Options` marshals to JSON without its secrets; `ClientConfig` marshals as an ordinary object.
  `Options.AccessToken`, `Options.AppKey` and `Options.SecretKey` are `Secret` values
  (`tradesmart.NewSecret(text)`), so an `Options` held in an unexported field of your own type, which
  `fmt` prints field by field, still never shows them.
- A DEBUG record "rate limit wait" on the `tradesmart.transport` logger whenever a client-side limit makes a call wait.
- A panicking log handler (`Enabled`, `Handle` or `WithAttrs`) never escapes into the SDK's calls or
  goroutines.
- `analytics.ClassifyBuildupFloat`, the buildup classification for `float64` inputs.
- `OptionChainSnapshot` treats a `count` of 0 as the default, 25.
- A WARN when a REST or stream URL is unencrypted (`http://`, `ws://`); loopback addresses are exempt.
- The login command's local callback server serves at most 8 connections, bounds every phase of each
  connection (headers, body, reply, idle) at about 10 s and refuses headers over about 16 KiB.
- The versioning policy page (`docs/guide/versioning.md`): version numbers, the `/v2` module path,
  retraction of a broken release.
- For maintainers: the release workflow checks the release text before publishing.
