// Package tradesmart is the Go SDK for the TradeSmart API V2: REST calls for accounts, orders, GTT and OCO
// alerts, market data and instruments, and a WebSocket stream for live quotes, order updates and live option
// chains.
//
// Beyond the API calls, the client estimates option Greeks (OptionGreeks, with the package greeks), reads
// option-chain snapshots and open-interest buildups for the package analytics (OptionChainSnapshot,
// Buildup), and RunCommand is the tradesmart login command (cmd/tradesmart) as a function. The package
// tradesmarttest is an offline broker for testing code that uses the SDK.
//
// TradeSmart's sandbox, a test environment with its own login and account, is reached with
// ClientConfig.Environment set to EnvironmentSandbox (or TRADESMART_ENVIRONMENT=sandbox, read by FromEnv,
// FromEnvWith, StreamFromEnv and the login command only) and `tradesmart login --sandbox`; Environment() on a
// client or stream reports which environment it uses.
//
// The client methods take a [context.Context] first and return a value and an error. Prices and money are
// [github.com/shopspring/decimal.Decimal] values, never floating-point numbers. State-changing calls
// (placing, modifying and cancelling orders, GTT and OCO alerts) are never retried: when the outcome is not
// known, the call returns an *OrderStatusUnknownError, and the order book decides what happened.
//
// The SDK needs only two modules besides the standard library: github.com/shopspring/decimal and
// github.com/coder/websocket.
package tradesmart

//go:generate go run ./scripts/genmodels -out .
