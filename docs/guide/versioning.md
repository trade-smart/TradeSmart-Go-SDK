# Versioning and support

## Version numbers

The TradeSmart SDK for Go follows [Semantic Versioning](https://semver.org/): `MAJOR.MINOR.PATCH`,
released as the git tag `vMAJOR.MINOR.PATCH` of this repository.

- **PATCH** (2.2.**1**): bug fixes only; no change to how you call the SDK.
- **MINOR** (2.**3**.0): new features that keep existing code working.
- **MAJOR** (**3**.0.0): changes that can require you to change your code. Each one is listed in
  the [changelog](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CHANGELOG.md).

The major version is part of the module path, as Go's module system requires: every 2.x release is
`github.com/trade-smart/TradeSmart-Go-SDK/v2`, and a 3.0.0 would be a new module path ending in `/v3`,
so `go get -u` never moves your code to a new major version. The major version 2 matches the other
TradeSmart SDKs; **2.2.0 was the first release of the Go SDK**, so there is nothing to migrate from; 2.3.0 adds the sandbox switch (see [The sandbox](sandbox.md)), 2.4.0 raises the stream's limit to 5,000 subscriptions (see [Streaming](streaming.md)) and 2.4.1 is a security fix of the WebSocket library (see the [changelog](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/CHANGELOG.md)).

Check the version your program uses:

```bash
go list -m github.com/trade-smart/TradeSmart-Go-SDK/v2
```

or read `tradesmart.Version` in code (requests carry it in the `User-Agent` header).

A release tag is never moved or deleted: the Go module proxy and the checksum database keep the
contents of a version forever. A broken release is fixed by a new patch version whose `go.mod`
**retracts** the broken one (with the reason); `go get` then skips the retracted version and
`go list -m -u` reports it.

## Supported Go versions

The floor is the `go` line of `go.mod` (today **Go 1.26**). The SDK's tests run on the floor and on the
newest Go release (today **Go 1.27**) on Linux, and the repository's CI runs them with the newest Go
on Windows and macOS too, and the Greeks tests natively on Linux arm64. Support for a Go version is
dropped only in a minor or major release, and announced in the changelog first; the floor follows the
Go project's own support window (the two newest Go releases).

The `go` line is a minimum, and this module's says `go 1.26.0`, so it does not require a patch
release. Build with the newest patch of your Go version all the same: the SDK uses `net/http` and
`crypto/tls` from the standard library, and their security fixes arrive in Go's patch releases.

Runtime dependencies, downloaded by `go get`: `github.com/shopspring/decimal` and
`github.com/coder/websocket`; nothing else.

## What counts as the public API

The exported names of the library packages, as
[pkg.go.dev](https://pkg.go.dev/github.com/trade-smart/TradeSmart-Go-SDK/v2) shows them and the
[reference](reference.md) lists them: the module root package `tradesmart` (the client, the stream,
`ClientConfig`, the enums, errors and models, `Request`, `RunCommand`), `greeks`, `analytics` and
`tradesmarttest` (the offline broker), and the `tradesmart` command (`cmd/tradesmart`: `login`,
`token-path`, `logout`). The repository pins this API in the file `api/v2.txt`: a test fails on any
change to it that is not written down, and before each release `gorelease` compares the API with the
previous release and refuses an incompatible change in a minor or patch version (`scripts/gorelease-check.sh`;
the one change it lets through is the new value of the constant `Version`, which every release makes).

What a minor release may still add, as every Go module does:

- **New fields in structs** (options, parameters, models). Write struct literals with field names
  (`tradesmart.PlaceOrderParams{Quantity: 1, ...}`), never positionally, so a new field never breaks
  your code.
- **New constants of the open enums** (`Exchange`, `OrderType`, `OrderStatus`, ...). A `switch` over
  an enum keeps a `default` case: TradeSmart can send a value the SDK has no constant for, and the SDK
  keeps it (`IsKnown` reports `false`).
- **New methods** on the SDK's types. Your own interface over the client (see
  [Testing your code](testing.md)) keeps working; a type of yours that implements one of the SDK's
  interfaces is not covered.

Response models keep the whole reply in `Raw` and fields TradeSmart adds later in `Extra`, so new
server fields never break your code.

Not public API, and changed in any release without notice:

- code that exists only with a **build tag**: `livedriver` (the live-order driver of TradeSmart's
  shared test harness, with `WireTap` and `WireEntry`) and `live` (the SDK's own read-only live
  tests). Neither `api/v2.txt` nor `gorelease` sees them, and a normal build never compiles them;
- the programs under `examples/`, `scripts/` and `tests/`, and anything the repository holds only
  for its own tests;
- the text of log messages and error messages: match errors with `errors.As` and `errors.Is` and the
  error types and fields (see [Errors](errors.md)), never with their text.

## Deprecation policy

1. A name to be removed is first **deprecated in a minor release**: it keeps working, its
   documentation starts a paragraph with `Deprecated:` and names the replacement (so pkg.go.dev and
   linters such as staticcheck flag it), and the changelog says so.
2. It is **removed in the next major release** at the earliest, which is a new module path.

Exception: when TradeSmart changes or withdraws an API endpoint, the SDK follows TradeSmart's
schedule; such changes are flagged prominently in the changelog.

## Reporting bugs and security issues

- **Bugs and questions:** open an issue on
  [GitHub](https://github.com/trade-smart/TradeSmart-Go-SDK/issues) with the SDK version, your Go
  version (`go version`), the steps, and the full error message. Never include tokens, keys, login
  codes or account details.
- **Security vulnerabilities:** do **not** open a public issue. Follow the repository's
  [security policy](https://github.com/trade-smart/TradeSmart-Go-SDK/blob/main/SECURITY.md).
