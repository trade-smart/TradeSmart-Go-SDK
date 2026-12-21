# Architecture

How the Go SDK is built, for readers who want to know why it behaves as it does or want to contribute.

## One contract, several SDKs

TradeSmart's SDKs (Python, JavaScript, Java, .NET and Go) implement one behaviour contract and pass
the same conformance vectors: JSON files of inputs and expected results for request building, reply
classification, success words, rate limits, retries, prices, times, the script master and the
stream. The Go tests run every vector case (a pinned list skips the few whose input Go's type system
cannot express). The models are generated from the shared model definitions by `scripts/genmodels`.

## Dependencies

The standard library plus two modules: `github.com/shopspring/decimal` (exact prices and money) and
`github.com/coder/websocket` (the stream). `go.mod` requires nothing else, and a test enforces it.

## Packages

| Package | What |
| --- | --- |
| `tradesmart` (the module root) | the client, the stream, models, errors and everything else |
| `analytics` | option-chain records shared with the live chain (`ChainRow`, `OptionChainSnapshot`, ...) and the analytics: put-call ratio, max pain, buildup |
| `greeks` | the pricing models, implied volatility and the Greeks records |
| `tradesmarttest` | the offline broker for tests; it uses only the public API of the other three |
| `cmd/tradesmart` | the login command, a thin `main` around `RunCommand` |

There is no internal package: unexported names keep the implementation private.

## Areas

The root package's files, grouped by what they do:

| Area | Files |
| --- | --- |
| Package documentation and version | `doc.go`, `version.go` |
| Client and calls | `tradesmart.go`, `options.go`, `engine.go`, `request.go`, `outcomelog.go` |
| Configuration and credentials | `config.go`, `urlwarn.go`, `credentials.go`, `environment.go`, `sandbox.go`, `secret.go`, `accesstoken.go`, `auth.go`, `tokenstore.go`, `tokenstore_unix.go`, `tokenstore_windows.go`, `keyfile.go` |
| Requests | `jdata.go`, `requestnames.go`, `payload.go`, `price.go`, `roundtotick.go`, `timeinput.go` |
| Replies | `classify.go`, `rejections.go`, `successwords.go`, `jsontree.go`, `rawobject.go`, `decimals.go`, `fieldtypes.go`, `modelsupport.go` |
| Models and enums (generated) | `models_gen.go`, `enums_gen.go`, `stream_messages_gen.go` |
| Errors and logging | `errors.go`, `redact.go`, `sdklog.go` |
| Transport | `httpclient.go`, `transport.go`, `failurekinds.go`, `connpermits.go`, `ratelimit.go`, `retry.go` |
| Reads | `reads.go`, `readoptions.go` |
| Orders, GTT and OCO | `orders.go`, `orderparams.go`, `ordervalidation.go`, `gtt.go`, `oco.go`, `ocoreaders.go`, `sliced.go`, `sliceplan.go` |
| Script master | `instruments.go`, `scriptmaster.go`, `freshness.go`, `cachefolder.go`, `rowcache.go`, `openshared_windows.go`, `openshared_other.go` |
| Stream | `stream.go`, `streamoptions.go`, `streamengine.go`, `streamproto.go`, `streamstate.go`, `scripkey.go`, `heartbeat.go`, `reconnect.go`, `snapshots.go`, `dialer.go`, `backlog.go`, `dispatcher.go` |
| Live option chain | `livechain.go`, `livechainoptions.go`, `chainwindow.go`, `chainholders.go` |
| Option contracts and carry | `optioncontracts.go`, `carry.go` |
| Login command (`RunCommand`; the program is `cmd/tradesmart`) | `cli.go`, `clilogin.go`, `clicallback.go`, `cliprompt.go`, `cliprompt_unix.go`, `cliprompt_linux.go`, `cliprompt_darwin.go`, `cliprompt_windows.go`, `cliprompt_other.go`, `browser.go` |
| Greeks, chain snapshot and buildup on the client | `derived.go`, `derivedoptions.go` |
| Documentation link | `signup.go` |
| Live-order driver seam (only in builds with the `livedriver` tag, for the test driver in `tests/livedriver`; not part of the public API) | `livedrivertap.go` |

## Layers

1. **Request building** (no I/O): parameters are validated, prices and times turned into wire text,
   and the `jData=<json>` body built with its keys in the documented order.
2. **The call engine**: rate limiting, the connection permit, one HTTP attempt, classification of the
   reply (`stat`, `emsg`, the HTTP status, the success words), retries for reads only, and the order
   outcome log.
3. **Reply decoding** (no I/O): the JSON tree keeps every number's exact text until a field type
   converts it, so a price is never read through a `float64`.
4. **The stream engine**: one reader, one dispatcher for the handlers and the `range` loop, a
   heartbeat and reconnect supervisor, and a bounded backlog that merges ticks instead of blocking the
   reader.

## Order safety

A state-changing request reaches the server at most once. Its HTTP request has no way to be re-sent
(the body cannot be re-read), redirects are never followed, and the engine never retries it. Any
failure after the first byte was written is an `*OrderStatusUnknownError`, and success is only the
documented word with an id. The tests prove each of these with loopback servers.

## Models

Every model is a struct of pointer fields (absent is `nil`), with `decimal.Decimal` for prices and
money, `int64` for quantities and `time.Time` in IST for times; `Raw` keeps the reply and `Extra` the
fields the SDK does not know, so a field TradeSmart adds is never lost. Enums are open string types:
an unknown wire word is kept.

## No global state

Nothing in the package is mutable at package level. Every limiter, pool, logger and cache belongs to
one client or stream, which is what makes several accounts in one process independent.

## Testing

Unit, conformance and loopback integration tests run offline in Docker with the race detector; the
coverage floor is checked after every run. The documentation is tested too: every Go block on the
guide pages type-checks and every example builds.
