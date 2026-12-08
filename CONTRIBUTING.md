# Contributing to the Go SDK

Thanks for helping. The SDK is the Go module at the repository root (`sdk-go/` in the monorepo it is
built in). It implements the behaviour contract in `specifications/`, the same one the
[Python](https://github.com/trade-smart/TradeSmart-Python-SDK),
[JavaScript](https://github.com/trade-smart/TradeSmart-JavaScript-SDK),
[Java](https://github.com/trade-smart/TradeSmart-Java-SDK) and
[.NET](https://github.com/trade-smart/TradeSmart-DotNet-SDK) SDKs follow, and passes the same
conformance vectors.

**Everything runs in Docker from the module folder (the repository root).** Never install Go or
modules on your computer for this project. The module cache lives in a named Docker volume, filled by
the `deps` service (the only build service with a network); the test services run without a network (loopback
only), read modules only from that volume (`GOPROXY=off`) and never change `go.mod` or `go.sum`.

```bash
docker compose build                                              # once, and after Dockerfile changes
docker compose run --rm deps                                      # once, and after go.mod changes (fills the module cache)
docker compose run --rm dev sh -c "gofmt -l . | (! grep .) && go vet ./... && golangci-lint run"
                                                                  # format, vet and lint
docker compose run --rm dev go test -race -shuffle=on -coverprofile=coverage.out ./...
                                                                  # unit, conformance, integration and documentation tests
docker compose run --rm dev sh scripts/coverfloor.sh             # library coverage (root, analytics, greeks) at or above the floor
docker compose run --rm dev sh scripts/crosscompile.sh            # vet and compile the tests for Windows and macOS
docker compose run --rm dev sh scripts/arm64greeks.sh             # the Greeks and conformance tests run as linux/arm64
                                                                  # (needs an arm64 host or arm64 emulation, as Docker Desktop has)
docker compose run --rm go126 go test -race ./...                 # the Go 1.26 floor
docker compose run --rm deps govulncheck ./...                    # known vulnerabilities (needs the network)
docker compose run --rm dev go vet -tags live ./tests/live/...    # the live suite builds (nothing live, no network)
docker compose run --rm dev golangci-lint run --build-tags live ./tests/live/...
                                                                  # and lints clean
docker compose run --rm dev go test -run TestAPI . -update        # after an intended change of the exported API
```

One test: `docker compose run --rm dev go test -run TestVersion .`.

## Gates

- **Every change:** the tests covering it, then the format, vet and lint line, the race test line
  with coverage, the coverage floor, the cross-compile line and the arm64 Greeks line (arm64 fuses a
  multiply and an add, which the Greeks' pinned boundaries must not see); after a change under `tests/live`, also
  the two live-suite build lines.
- **Before a merge:** add the `go126` line, `govulncheck` and the two live-suite build lines.

## Rules

- **No new dependencies.** `go.mod` requires `github.com/shopspring/decimal` and
  `github.com/coder/websocket` only; a test enforces it.
- **No float for a price, money or volume**: `decimal.Decimal`, and wire text that keeps its digits.
- **Never retry a state-changing call** (orders, GTT, OCO, iceberg, `GenAcsTok`); an ambiguous outcome
  is an `*OrderStatusUnknownError`.
- **Never log or put in an error** a token, secret key, checksum, auth code, payload, price or symbol.
  The library logs only through the client's `*slog.Logger` and never prints.
- **No package-level mutable state**; every goroutine the SDK starts ends before `Close` or `Stop`
  returns.
- **Models and enums are generated** from `specifications/models.json` by `scripts/genmodels`;
  never edit the `*_gen.go` files by hand. Run `docker compose run --rm dev go generate ./...`: it
  finds `specifications/models.json` beside `go.mod`; `-models` names another file. The tests fail
  when a generated file is not current.
- **Every exported name has a doc comment**, and the exported API is pinned in `api/v2.txt`.
- **Tests use synthetic values only** and never reach a real server; the live suite is opt-in and
  read-only. Never place a real order from a test.
- **Documentation is tested:** every Go block in `README.md` and `docs/guide/` type-checks against the
  SDK (a block marked `<!-- no-check -->` on the line before its fence is skipped, and their number is
  pinned in `docs_test.go`), and every program in `examples/` builds and passes `go vet`. Example
  programs that place orders are marked for a test account, use a limit price far from the market and
  are a dry run unless given `-place`.
- **The examples are `package main` folders of the module** (`examples/<name>`), linted like the
  library. Run one from the module folder: `go run ./examples/account`. The coverage floor
  (`scripts/coverfloor.sh`) counts the library packages only (the module root, `analytics`, `greeks`),
  not the `package main` folders (`examples/`, `scripts/`, `cmd/`, `tests/`).
- **No other broker's name** anywhere in the SDK.

## Pull requests

Describe the change and the contract section it implements, add tests (a failing test first), and run
the gates above. Report security issues privately, not in a public issue.
