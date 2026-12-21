# Reference

Every exported name of the module, by package. The full documentation of each is on
[pkg.go.dev](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2); the module's exported API
is also pinned in `api/v2.txt`, which the tests compare with the code.

## Package `tradesmart`

Import it as `tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"`.

### Creating a client

| Name | Purpose |
| --- | --- |
| `New(clientID, *Options) (*TradeSmart, error)` | a client with what you pass |
| `FromEnv(*ClientConfig) (*TradeSmart, error)` | the environment and the saved login; silent |
| `FromEnvWith(*FromEnvOptions) (*TradeSmart, error)` | the same, with a logger |
| `Options` | `AccessToken`, `Token`, `AppKey`, `SecretKey`, `Config`, `Logger` |
| `ClientConfig`, `DefaultConfig()`, `ConfigFromMap(map[string]any)` | settings ([Configuration](configuration.md)) |
| `RateLimitMode`: `RateLimitWait`, `RateLimitRaise` | the rate-limit mode |
| `BuildAuthorizeURL(cfg, appKey)`, `ComputeChecksum(appKey, secretKey, code)` | the login primitives |
| `RunCommand(ctx, args, stdin, stdout, stderr) int` | the `tradesmart` command (`login`, `token-path`, `logout`) as a function ([The login command](login.md)) |
| `Environment`: `EnvironmentProduction`, `EnvironmentSandbox`; `ClientConfig.Environment` | the environment a client or stream is built for ([The sandbox](sandbox.md)); `client.Environment()` and `stream.Environment()` read it |
| `SandboxBaseURL`, `SandboxWsURL`, `SandboxAuthorizeURL`, `SandboxScriptMasterBaseURL` | the sandbox addresses (use the switch; never hand-set them) |
| `Version` | `"2.3.0"` |

### Client methods (`*TradeSmart`)

Every network method takes `ctx context.Context` first and returns `(T, error)`.

| Area | Methods |
| --- | --- |
| Login and token | `LoginURL`, `GenerateSession`, `SetAccessToken`, `SetToken`, `AccessToken`, `ClientID`, `Config`, `Environment`, `Close` |
| Account | `Profile`, `Margins`, `Positions`, `Holdings` |
| Orders | `PlaceOrder`, `ModifyOrder`, `CancelOrder`, `ExitOrder`, `PlaceSlicedOrder`, `OrderMargin`, `Orders`, `OrderHistory`, `Trades` |
| GTT and OCO | `PlaceGtt`, `ModifyGtt`, `CancelGtt`, `PlaceOco`, `ModifyOco`, `CancelOco`, `PendingGtts`, `TriggeredGtts`, `GttAlertTypes` |
| Market data | `SearchInstruments`, `Quote`, `SecurityInfo`, `OptionChain`, `HistoricalData`, `DailyHistory` |
| Greeks and analytics | `OptionGreeks` (with `OptionGreeksOptions`; [Option Greeks](greeks.md)), `OptionChainSnapshot`, `Buildup` ([Analytics](analytics.md)) |
| Script master | `Instruments`, `DownloadInstruments` |
| Any endpoint | `Request` (with `Payload`, `Field`, `RequestOptions`) |

Parameter structs: `PlaceOrderParams`, `ModifyOrderParams`, `PlaceSlicedOrderParams`,
`OrderMarginParams`, `PlaceGttParams`, `ModifyGttParams`, `PlaceOcoParams`, `ModifyOcoParams`,
`OcoLeg`. Option structs (`nil` means the defaults): `HoldingsOptions`, `HistoricalDataOptions`,
`InstrumentsOptions`, `DownloadInstrumentsOptions`, `OptionGreeksOptions`.

### Values

| Name | Purpose |
| --- | --- |
| `Price`: `PriceOf`, `PriceText`, `PriceInt`, `PriceFloat` | a request price ([Orders](orders.md#prices-and-quantities)) |
| `RoundToTick(price, tick)` | a price on the tick grid |
| `TimeInput`: `At`, `Epoch`, `Date`, `TimeText`; `IST` | request times; India Standard Time |
| `AccessToken`, `NewAccessToken(token, issuedAt)` | a token with its issue and expiry times |
| `Secret`, `NewSecret(v)` | a secret that never prints (`Reveal` returns it) |
| `ScripKey`, `ParseScripKey` | a stream instrument, `EXCH\|TOKEN` |
| `RawObject` | a JSON object with its keys in order (`Get`, `Keys`, `Len`) |

### Enums

Open string types, each with `Parse<Name>(s)` (a wire code or a word, any letter case) and `IsKnown()`:

| Type | Constants |
| --- | --- |
| `Exchange` | `ExchangeNSE`, `ExchangeBSE`, `ExchangeNFO`, `ExchangeBFO`, `ExchangeCDS`, `ExchangeBCD`, `ExchangeMCX` |
| `TransactionType` | `TransactionTypeBuy`, `TransactionTypeSell` |
| `Product` | `ProductCNC`, `ProductMIS`, `ProductNRML`, `ProductMTF`, `ProductCO`, `ProductBO` |
| `OrderType` | `OrderTypeLimit`, `OrderTypeMarket`, `OrderTypeSL`, `OrderTypeSLM` |
| `Validity` | `ValidityDay`, `ValidityIOC`, `ValidityEOS` |
| `OrderStatus` | `OrderStatusPending`, `OrderStatusOpen`, `OrderStatusTriggerPending`, `OrderStatusComplete`, `OrderStatusCanceled`, `OrderStatusRejected` |
| `GttAlertType` | `GttAlertTypeLTPAbove`, `GttAlertTypeLTPBelow`, `GttAlertTypeATPAbove`, `GttAlertTypeATPBelow`, `GttAlertTypeChangePercentAbove`, `GttAlertTypeChangePercentBelow`, `GttAlertTypeHigh52WAbove`, `GttAlertTypeHigh52WBelow`, `GttAlertTypeOIAbove`, `GttAlertTypeOIBelow`, `GttAlertTypeTOIAbove`, `GttAlertTypeTOIBelow`, `GttAlertTypeVolumeAbove`, `GttAlertTypeOCOBuy`, `GttAlertTypeOCOSell` |
| `GttValidity` | `GttValidityGTT`, `GttValidityDay` |
| `StreamState` | `StreamStateConnecting`, `StreamStateAuthenticating`, `StreamStateConnected`, `StreamStateReconnecting`, `StreamStateDisconnected`, `StreamStateClosed` |

### Models

Generated from the shared model definitions. Every field the server may leave out is a pointer;
prices and money are `*decimal.Decimal`, quantities `*int64`, times `*time.Time` (IST). Each model
keeps the reply in `Raw` and the unknown fields in `Extra`.

| Model | From |
| --- | --- |
| `UserDetails`, `ProductInfo` | `Profile` |
| `Limits` | `Margins` |
| `Position`, `Holding`, `HoldingInstrument` | `Positions`, `Holdings` |
| `Order`, `OrderHistoryEntry`, `Trade`, `OrderAck`, `OrderMargin` | the order book and order calls |
| `Gtt`, `TriggeredGtt`, `OcoLegRow`, `OcoTrigger`, `OcoSide` | `PendingGtts`, `TriggeredGtts`; `IsOco`, `StopLoss`, `Target` |
| `SlicedOrderResult` | `PlaceSlicedOrder` |
| `ScripMatch`, `SecurityInfo`, `Quote`, `OptionContract`, `Candle`, `DailyCandle` | market data |

### Stream

| Name | Purpose |
| --- | --- |
| `NewStream`, `NewStreamWithToken`, `StreamFromEnv`, `StreamFromClient` | create a stream |
| `StreamOptions` | `Config`, `Logger` and the handlers `OnTouchline`, `OnDepth`, `OnOrderUpdate`, `OnPosition`, `OnMessage`, `OnConnect`, `OnDisconnect`, `OnReconnect`, `OnStateChange`, `OnError` |
| `Start`, `Run`, `Stop`, `Close`, `Messages` | life cycle and the `range` loop |
| `SubscribeTouchline`, `SubscribeDepth`, `SubscribeOrders`, `SubscribePositions` and their `Unsubscribe...` | subscriptions |
| `State`, `ReconnectCount`, `HeartbeatAcks`, `Snapshot`, `Environment` | status and the merged latest fields |
| `StreamMessage` and `ConnectAck`, `TouchlineAck`, `TouchlineFeed`, `DepthAck`, `DepthFeed`, `OrderUpdate`, `PositionAck`, `PositionUpdate`, `UnsubscribeAck`, `HeartbeatAck`, `UnknownMessage` | messages |
| `OptionChain`, `OptionChainOptions`, `LiveOptionChain` | live option chains: `Rows`, `Snapshot`, `Strikes`, `Centre`, `Expiry`, `Exchange`, `Symbol`, `Recenter`, `Close`, `IsClosed` |

### Errors

`TradeSmartError`, `ConfigurationError`, `RequestValidationError` (`FieldError`),
`SubscriptionLimitError`, `ResponseParseError`, `OrderStatusUnknownError`, `TransportError`,
`NetworkError`, `RequestTimeoutError`, `APIError`, `AuthenticationError`, `OrderRejectedError`,
`RateLimitError`, `NotFoundError`, `ServerError`: see [Errors](errors.md).

## Package `analytics`

`github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics` ([Analytics](analytics.md)):

| Name | Purpose |
| --- | --- |
| `PCR(snapshot, by)`, `(*OptionChainSnapshot).PCR(by)` | the put-call ratio by `"oi"` (or `""`) or `"volume"` |
| `MaxPainOf(snapshot)`, `(*OptionChainSnapshot).MaxPain()` | the max-pain strike and every candidate's payout |
| `ClassifyBuildup(priceChange, oiChange)`, `ClassifyBuildupFloat(priceChange, oiChange)`, `BuildupFromSnapshot(map[string]string)` | the open-interest buildup |
| `OptionChainSnapshot`, `ChainRow`, `MaxPain`, `Payout`, `BuildupReading` | the records |
| `Buildup`: `BuildupLongBuildup`, `BuildupShortCovering`, `BuildupShortBuildup`, `BuildupLongUnwinding`, `BuildupNeutral` | the buildup states |
| `ErrInvalidInput` | wrapped by every error of the package |

## Package `greeks`

`github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks` ([Option Greeks](greeks.md)):

| Name | Purpose |
| --- | --- |
| `Black76`, `BlackScholes` | price and Greeks from a volatility |
| `ImpliedVolatility` (with `IVOptions`) | the volatility a price implies, or nil |
| `GreeksFromPrice` (with `FromPriceOptions`) | implied volatility and Greeks of a traded price, with the expiry-day rules |
| `Greeks`, `OptionGreeks` | the results; every non-finite value is nil |
| `DefaultRate`, `DefaultDividendYield`, `MinYears`, `NearExpiryYears` | the defaults and the expiry-day thresholds |
| `ErrInvalidInput` | wrapped by every error of the package |

## Package `tradesmarttest`

`github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest`, the offline broker for tests
([Testing your code](testing.md#the-offline-broker)):

| Name | Purpose |
| --- | --- |
| `NewOfflineBroker(clientID)`, `NewOfflineBrokerForTest(t, clientID)` | start a broker (the second closes it when the test ends) |
| `Client`, `Stream`, `Config`, `Token`, `ClientID`, `InstrumentsDir`, `Close` | its clients, streams and settings |
| `AddInstrument` (`Instrument`), `SetQuote`, `SetCandles`, `SetFunds`, `SetHoldings`, `SetPositions`, `SetUser`, `SetReply` | the state a test sets |
| `Accept`, `Fill`, `Trigger`, `Cancel`, `Reject`, `TriggerGtt`, `SetDefaultPlace`, `DefaultPlace`, `SetDefaultRejectMessage`, `DefaultRejectMessage` | the orders a test drives |
| `FailNext` with `DrillReject`, `DrillTimeoutAfterSend`, `DrillConnectError`, `DrillRateLimit`, `DrillServerError`, `DrillBadBody`, `DrillSessionExpired` (`Drill`) | REST failure drills |
| `Tick`, `DropStream`, `RefuseStreamLogin`, `SilenceStream`, `ResumeStream` | the stream feed and its drills |
| `Orders` (`OfflineOrder`), `Requests` (`OfflineRequest`) | what the strategy sent |
| `ErrInvalidInput` | wrapped by every error of a broker method given an unusable value |

## The command `cmd/tradesmart`

`go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest`: `tradesmart login`,
`tradesmart token-path`, `tradesmart logout` ([The login command](login.md)); each takes `--sandbox` to work in
the sandbox ([The sandbox](sandbox.md)).
