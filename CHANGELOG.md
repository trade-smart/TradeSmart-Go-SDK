# Changelog

All notable changes to the TradeSmart SDK for Go (module `github.com/trade-smart/TradeSmart-Go-SDK/v2`)
are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the
project uses [Semantic Versioning](https://semver.org/).

## [2.4.1] — 2026-12-28

Default `User-Agent`: `tradesmart-go/2.4.1`. A security fix of the WebSocket library; nothing else changes.

### Security

- **The WebSocket library `github.com/coder/websocket` is 1.8.17 (was 1.8.15), which fixes
  [GHSA-33vc-2298-wqj8](https://github.com/coder/websocket/security/advisories)** (High): a
  malicious server, or a proxy that can change its replies, could make one stream connection attempt allocate about
  1 GiB of memory. It affects availability only. Nothing changes in how you call the SDK. On an earlier version of
  the SDK, run `go get github.com/coder/websocket@v1.8.17` in your own module.

## [2.4.0] — 2026-12-28

Default `User-Agent`: `tradesmart-go/2.4.0`. A minor release: one stream takes up to 5,000 subscriptions.

### Changed

- **A stream takes up to 5,000 subscriptions (was 1,000).** The count is as before: the distinct touchline
  instruments plus the distinct depth instruments. One more is a `*SubscriptionLimitError`, nothing sent, and
  its message reads `Subscription limit exceeded: 5001 > 5000 per connection`. The limit is still that of the
  whole login, since TradeSmart keeps only the newest stream connection of a login.
- **A long list of instruments goes out in messages of at most 100**, in order: your subscribe and unsubscribe
  calls, a live option chain's instruments, and everything that is subscribed again after a reconnect. Before,
  the whole list was one message. Nothing changes in how you call the SDK, but unsubscribing from more than
  100 instruments in one call now brings several `*UnsubscribeAck` messages, one per 100, instead of one.

## [2.3.0] — 2026-12-21

Default `User-Agent`: `tradesmart-go/2.3.0`. A minor release: the sandbox switch, which lets the same
program run against TradeSmart's sandbox (its test environment) and against your live account.

### Added

- **`ClientConfig.Environment`** (an `Environment`: `EnvironmentProduction` or `EnvironmentSandbox`; the
  empty value, not set, means production), the four constants `SandboxBaseURL`, `SandboxWsURL`,
  `SandboxAuthorizeURL` and `SandboxScriptMasterBaseURL`, and the methods `Environment()` on `*TradeSmart`
  and `*TradeSmartStream`. In the sandbox every address left at its production default is replaced when the
  client or stream is built, and the production host, a non-ASCII host and a `%` or `\` in the host part (an
  encoded host) are refused in `BaseURL`, `WsURL` and `AuthorizeURL`.
  `String()` of a client or stream shows the environment, and a sandbox client or stream logs one INFO line
  (`sandbox environment: REST host <host>`). Any other value of the `ConfigFromMap` key `environment` is a
  `*ConfigurationError`.
- **`TRADESMART_ENVIRONMENT`**, read by `FromEnv`, `FromEnvWith`, `StreamFromEnv` and the `login`, `token-path` and
  `logout` commands, nowhere else (`production` or
  `sandbox`; a bad value, or one that contradicts the config, is a `*ConfigurationError`). The sandbox
  reads its own variables (`TRADESMART_SANDBOX_CLIENT_ID`, `TRADESMART_SANDBOX_ACCESS_TOKEN`,
  `TRADESMART_SANDBOX_APP_KEY`, `TRADESMART_SANDBOX_SECRET_KEY`, `TRADESMART_SANDBOX_TOKEN_FILE`) and its own
  saved login; neither environment reads the other's.
- **`tradesmart login --sandbox`**, also `token-path --sandbox` and `logout --sandbox` (or
  `TRADESMART_ENVIRONMENT=sandbox`): the sandbox login page, `sandbox-token.json` (it holds
  `"environment": "sandbox"`) and `sandbox-credentials.json`. The command never saves over or removes a
  login of the other environment, and a client refuses a saved login of the other environment.
- The guide [The sandbox](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/docs/guide/sandbox.md),
  the example `examples/sandbox` and the conformance vectors `environment.json`.
- Guidance that keeps the two environments apart: a production client or stream with an address on the
  sandbox host logs a WARNING per field (`environment 'production' uses the sandbox host in base_url; ...`);
  an `*AuthenticationError` from the server ends with ` (this client: <environment>, <host>)` (a stream's with
  ` (this stream: ...)`); a `FromEnv` error ends with
  `(selected by TRADESMART_ENVIRONMENT=sandbox; unset it, or set it to production, for your live account)`
  when the variable chose the sandbox, and a production one with
  ` (a sandbox login exists at <path>; for the sandbox set environment sandbox or TRADESMART_ENVIRONMENT=sandbox)`
  when only a sandbox login exists (` ...; for the sandbox set environment sandbox in the config)` when the
  config itself sets production: set `cfg.Environment = tradesmart.EnvironmentSandbox` then). The login
  command prints the same note after its first line
  (`token-path` and `logout` on stderr), asks `Sandbox client id: `, `Sandbox app key: ` and
  `Sandbox secret key: ` in the sandbox, and names on stderr a set production variable it ignores right
  before asking for that value.
- `StreamFromClient` with a config naming the other environment is refused with a fix: the
  `*ConfigurationError` ends `; leave Environment unset in the stream's config (or pass no Config) and the
  stream takes the client's`; a bad `Environment` value there is `environment must be 'production' or
  'sandbox'`, checked first.
- In the sandbox the token-file messages name `TRADESMART_SANDBOX_TOKEN_FILE`, not `TRADESMART_TOKEN_FILE`.
- When a `FromEnv` token-file problem already names the login command (a saved login of the other
  environment), the error does not repeat it; it names the other SDKs' login commands instead.
- The compose file's `login` service passes `TRADESMART_ENVIRONMENT` and the `TRADESMART_SANDBOX_*` client
  id, keys and token (`docker compose run --rm --service-ports login --sandbox --client-id <ID>`).

### Changed

- **One stream per login is now documented, and the log says when it is the likely problem.** TradeSmart
  keeps only the newest stream connection of a login, so two streams of one login close each other in a
  loop. When the server closes a stream normally (code 1000), the warning now reads `WebSocket connection
  closed by the server (code 1000); reconnecting. If this repeats, another stream is probably using this
  login: ...` instead of `WebSocket connection lost; reconnecting`. Reconnecting itself is unchanged.
- **The live option chain takes common names on BFO.** `stream.OptionChain(ctx, tradesmart.ExchangeBFO,
  "SENSEX", opts)` now opens the options the exchange files under `BSXOPT`; so do `BANKEX`, `SENSEX50` and the
  BSE stock names. The codes work as before. When nothing matches on BFO, the error lists the closest names
  with their codes (`SENSEX (BSXOPT)`).
- `HistoricalData` (`TPSeries`) calls are now limited client-side to 500 per minute (was 1000); the
  per-second limit (100) and the quote limits are unchanged. A refusal reads
  `client-side rate limit for tpseries (500 per minute)`.
- `Config()` of a client holds the resolved configuration (its `Environment` set); `DefaultConfig()` itself
  leaves it unset.
- The `String()` of a client shows the environment in both environments
  (`TradeSmart(client_id=X, environment=production)`), and so does a stream's.
- For production users: `Config()` of a client built from a configuration that leaves `Environment` empty
  reports `EnvironmentProduction`, so it is no longer equal (`==`) to the configuration passed in;
  `FromEnv`, `FromEnvWith` and `StreamFromEnv` return a `*ConfigurationError` when `TRADESMART_ENVIRONMENT`
  holds anything but `production` or `sandbox` (blank is unset), instead of ignoring it; `ConfigFromMap`
  refuses a present empty `environment` text (only `nil` or no key means not set); and `tradesmart login`
  and `logout` first read the existing token file's environment: they refuse to save over, or remove, a
  sandbox login. The refusal names the logout of the file's own environment with the path quoted for the
  shell: `<path> holds a sandbox login; use another --token-file, or remove it with: go run
  github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 logout --sandbox --token-file '<path>'`
  (the path is quoted for your shell; logout: `...; not removed; remove it with: ...`), followed by ` (unset TRADESMART_ENVIRONMENT first)` while
  that variable is set.
- For production users too: an `*AuthenticationError` the server causes (a refused `GenerateSession`, a REST call
  refused for its login, a refused stream login) ends with ` (this client: production, <host>)` or
  ` (this stream: production, <host>)`, so code that compares its whole message sees a longer text.
- Repository only: the release workflow's API compatibility check runs `scripts/gorelease-check.sh`, which
  runs `gorelease` against the previous release tag and lets through exactly one incompatible change, the new
  value of the constant `Version` (gorelease reports any change of a constant's value as incompatible); any
  other incompatible change still stops the release.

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
