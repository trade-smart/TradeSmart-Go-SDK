//go:build livedriver

// Command offline is TEST ONLY: the live-order driver on the offline broker, for the shared harness's offline
// end-to-end check of the driver seam (specifications/live-driver.md). It is the real driver's protocol loop
// (protocol.Serve: the handshake, one SDK call per request, the wire tap, masked stderr) with one difference:
// the client is an offline broker's, on loopback, so nothing here can reach a network. It reads no order
// opt-in and never builds a client from the environment: no login is read and no real credential exists. The
// handshake reports the account TRADESMART_LIVE_ORDER_ACCOUNT of the given (fake) environment, so the
// harness's account match passes, the environment TRADESMART_ENV (production when unset), and the harness's
// nonce TRADESMART_LIVE_DRIVER_RUN, echoed as the protocol asks.
//
// Test controls (this program's environment only): OFFLINE_DRIVER_PLACE sets how new orders are booked (open,
// pending, reject); OFFLINE_DRIVER_DRILL arms one failure for the next call of an endpoint, as Endpoint:drill
// (PlaceOrder:reject, PlaceOrder:timeoutAfterSend, ...).
//
// Build (from sdk-go/): docker compose run --rm dev sh -c "CGO_ENABLED=0 go build -tags livedriver -trimpath
// -o bin/livedriver-offline ./tests/livedriver/offline"
package main

import (
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tests/livedriver/protocol"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

const (
	accountVariable = "TRADESMART_LIVE_ORDER_ACCOUNT"
	nonceVariable   = "TRADESMART_LIVE_DRIVER_RUN"
	placeVariable   = "OFFLINE_DRIVER_PLACE"
	drillVariable   = "OFFLINE_DRIVER_DRILL"
)

// drills are the failures OFFLINE_DRIVER_DRILL can arm.
var drills = map[string]func() tradesmarttest.Drill{
	"reject":           func() tradesmarttest.Drill { return tradesmarttest.DrillReject("RMS:Margin Exceeds") },
	"timeoutAfterSend": tradesmarttest.DrillTimeoutAfterSend,
	"connectError":     tradesmarttest.DrillConnectError,
	"rateLimit":        func() tradesmarttest.Drill { return tradesmarttest.DrillRateLimit(nil) },
	"serverError":      func() tradesmarttest.Drill { return tradesmarttest.DrillServerError(500, true) },
	"badBody":          tradesmarttest.DrillBadBody,
	"sessionExpired":   tradesmarttest.DrillSessionExpired,
}

func main() { os.Exit(run()) }

func run() int {
	protocolOut := os.Stdout
	os.Stdout = os.Stderr
	value := func(name string) string { return strings.TrimSpace(os.Getenv(name)) }
	nonce := value(nonceVariable)
	stderr := protocol.NewMaskingWriter(os.Stderr, nonce)
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	account := value(accountVariable)
	if account == "" {
		logger.Error("refusing to start: " + accountVariable + " is not set (the offline driver's account)")
		return protocol.ExitRefused
	}
	broker, err := tradesmarttest.NewOfflineBroker(account)
	if err != nil {
		logger.Error("refusing to start: the offline broker: " + err.Error())
		return protocol.ExitRefused
	}
	defer func() { _ = broker.Close() }()
	stderr.Add(broker.Token())
	if err := setUp(broker, value(placeVariable), value(drillVariable)); err != nil {
		logger.Error("refusing to start: " + err.Error())
		return protocol.ExitRefused
	}
	cfg := broker.Config()
	cfg.MaxRetries = 0
	client, err := broker.Client(cfg)
	if err != nil {
		logger.Error("refusing to start: " + err.Error())
		return protocol.ExitRefused
	}
	defer func() { _ = client.Close() }()
	if err := tradesmart.TapResponses(client, protocol.Tap(client)); err != nil {
		logger.Error("refusing to start: " + err.Error())
		return protocol.ExitRefused
	}
	environment := strings.ToLower(value("TRADESMART_ENV"))
	if environment == "" {
		environment = "production"
	}
	return protocol.Serve(os.Stdin, protocolOut, client, protocol.NewHello(environment, client.ClientID(), nonce), logger)
}

// setUp adds the instruments the harness's offline tests trade, sets how orders are booked and arms a drill.
func setUp(broker *tradesmarttest.OfflineBroker, place, drill string) error {
	strike := decimal.RequireFromString("24000")
	for _, in := range []tradesmarttest.Instrument{
		{Exchange: "NFO", Token: "2003", Symbol: "NIFTY27NOV27C24000", LotSize: 75, Kind: "OPTIDX",
			Expiry: time.Date(2027, 11, 25, 0, 0, 0, 0, time.UTC), Strike: &strike, OptionType: "CE",
			Underlying: "NIFTY", WireExtra: map[string]string{"frzqty": "1801"}},
		{Exchange: "NSE", Token: "3045", Symbol: "ITC-EQ"},
	} {
		if err := broker.AddInstrument(in); err != nil {
			return err
		}
	}
	if place != "" {
		if err := broker.SetDefaultPlace(place); err != nil {
			return err
		}
	}
	if drill != "" {
		endpoint, name, found := strings.Cut(drill, ":")
		newDrill, known := drills[name]
		if !found || !known {
			return &usageError{drillVariable + " is not Endpoint:drill with a known drill"}
		}
		if err := broker.FailNext(endpoint, newDrill()); err != nil {
			return err
		}
	}
	return nil
}

type usageError struct{ message string }

func (e *usageError) Error() string { return e.message }
