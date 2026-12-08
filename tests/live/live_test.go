//go:build live

package live

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"testing"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// suite is what TestMain sets up for the live tests: the client, the run's own account ids (for the
// recorder's *_matches), or why every live test skips.
var suite struct {
	skip    string
	client  *tradesmart.TradeSmart
	own     []string
	equity  *equityContract
	masters map[tradesmart.Exchange][]map[string]string
}

// equityContract is the NSE equity the market-data tests read.
type equityContract struct {
	symbol, tradingsymbol, token string
}

func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

// runSuite refuses to reach the server without the opt-in (the live tests skip; the offline tests of the
// helpers still run), takes the live-run lock (a second run at the same time is refused and fails), builds
// the client from the environment and the saved login with an outcome log on stderr, then runs the tests.
// An expired login, or no token for TRADESMART_CLIENT_ID, skips the live tests (isNoLogin); no
// TRADESMART_CLIENT_ID and no saved login at all fails the run with that error, since an opted-in run is
// attended and must log in first.
func runSuite(m *testing.M) int {
	if reason := optInRefusal(os.Getenv); reason != "" {
		suite.skip = reason
		return m.Run()
	}
	release, err := takeLock(os.TempDir())
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "live suite refused:", err)
		return 2
	}
	defer release()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	client, err := tradesmart.FromEnvWith(&tradesmart.FromEnvOptions{Logger: logger})
	switch {
	case err != nil && isNoLogin(err):
		suite.skip = fmt.Sprintf("no usable login (%T): log in first", err)
	case err != nil:
		_, _ = fmt.Fprintln(os.Stderr, "live suite: building the client failed:", err)
		return 1
	default:
		defer func() { _ = client.Close() }()
		suite.client = client
		suite.own = []string{client.ClientID()}
	}
	return m.Run()
}

// liveClient returns the suite's client, or skips the test with the reason there is none.
func liveClient(t *testing.T) *tradesmart.TradeSmart {
	t.Helper()
	if suite.client == nil {
		t.Skip(suite.skip)
	}
	return suite.client
}

// callContext is a context for one test, ended after d or when the test ends.
func callContext(t *testing.T, d time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	t.Cleanup(cancel)
	return ctx
}

// record appends what the test observed (shapes, counts, latencies) to sdk-go/.live-results/.
func record(t *testing.T, data map[string]any) {
	t.Helper()
	folder, err := resultsFolder()
	if err == nil {
		err = appendRecord(folder, recordLine(time.Now(), t.Name(), data, suite.own))
	}
	if err != nil {
		t.Errorf("recording the observation: %v", err)
	}
}

// failOrSkip ends the test on err: a skip for an answer that means "no data" (*NotFoundError), else a
// failure.
func failOrSkip(t *testing.T, what string, err error) {
	t.Helper()
	var notFound *tradesmart.NotFoundError
	if errors.As(err, &notFound) {
		t.Skipf("%s: no data (%T)", what, err)
	}
	t.Fatalf("%s: %v", what, err)
}

// timed runs call and returns its result, its latency in milliseconds and its error.
func timed[T any](call func() (T, error)) (T, int64, error) {
	start := time.Now()
	result, err := call()
	return result, time.Since(start).Milliseconds(), err
}

// ---- account reads ----

func TestProfile(t *testing.T) {
	c := liveClient(t)
	ctx := callContext(t, time.Minute)
	details, ms, err := timed(func() (*tradesmart.UserDetails, error) { return c.Profile(ctx) })
	if err != nil {
		t.Fatalf("Profile: %v", err)
	}
	for _, id := range []*string{details.UserID, details.AccountID} {
		if id != nil && *id != "" {
			suite.own = append(suite.own, *id)
		}
	}
	record(t, map[string]any{"ms": ms, "shape": shapeOf(details, suite.own)})
}

func TestAccountReads(t *testing.T) {
	c := liveClient(t)
	reads := []struct {
		name string
		call func(ctx context.Context) (any, error)
	}{
		{"Margins", func(ctx context.Context) (any, error) { return c.Margins(ctx) }},
		{"Positions", func(ctx context.Context) (any, error) { return c.Positions(ctx) }},
		{"Holdings", func(ctx context.Context) (any, error) { return c.Holdings(ctx, nil) }},
		{"Orders", func(ctx context.Context) (any, error) { return c.Orders(ctx) }},
		{"Trades", func(ctx context.Context) (any, error) { return c.Trades(ctx) }},
		{"PendingGtts", func(ctx context.Context) (any, error) { return c.PendingGtts(ctx) }},
		{"TriggeredGtts", func(ctx context.Context) (any, error) { return c.TriggeredGtts(ctx) }},
		{"GttAlertTypes", func(ctx context.Context) (any, error) { return c.GttAlertTypes(ctx) }},
	}
	for _, read := range reads {
		t.Run(read.name, func(t *testing.T) {
			ctx := callContext(t, time.Minute)
			result, ms, err := timed(func() (any, error) { return read.call(ctx) })
			if err != nil {
				failOrSkip(t, read.name, err)
			}
			record(t, map[string]any{"ms": ms, "shape": shapeOf(result, suite.own)})
		})
	}
}

func TestOrderHistory(t *testing.T) {
	c := liveClient(t)
	ctx := callContext(t, time.Minute)
	orders, err := c.Orders(ctx)
	if err != nil {
		failOrSkip(t, "Orders", err)
	}
	var orderID string
	for _, o := range orders {
		if o.OrderID != nil && *o.OrderID != "" {
			orderID = *o.OrderID
			break
		}
	}
	if orderID == "" {
		t.Skip("no order in today's order book to read the history of")
	}
	history, ms, err := timed(func() ([]tradesmart.OrderHistoryEntry, error) { return c.OrderHistory(ctx, orderID) })
	if err != nil {
		failOrSkip(t, "OrderHistory", err)
	}
	record(t, map[string]any{"ms": ms, "count": len(history), "shape": shapeOf(history, suite.own)})
}

// ---- market data ----

// liveEquity finds the first of touchlineSymbols on NSE through SearchInstruments, once per run. A search
// that fails for a server, transport or no-data reason drops that symbol; with none left the test skips.
func liveEquity(t *testing.T) equityContract {
	t.Helper()
	if suite.equity != nil {
		return *suite.equity
	}
	c := liveClient(t)
	var reasons []string
	for _, symbol := range touchlineSymbols {
		ctx := callContext(t, time.Minute)
		matches, err := c.SearchInstruments(ctx, symbol)
		var server *tradesmart.ServerError
		var transport *tradesmart.TransportError
		var notFound *tradesmart.NotFoundError
		switch {
		case errors.As(err, &server) || errors.As(err, &transport) || errors.As(err, &notFound):
			reasons = append(reasons, fmt.Sprintf("%s (%T)", symbol, err))
			continue
		case err != nil:
			t.Fatalf("SearchInstruments %s: %v", symbol, err)
		}
		if match, ok := nseEquity(matches, symbol); ok {
			suite.equity = &equityContract{symbol: symbol, tradingsymbol: *match.Tradingsymbol, token: text(match.Token)}
			return *suite.equity
		}
		reasons = append(reasons, symbol+" (no NSE -EQ match)")
	}
	t.Skipf("no NSE equity found: %v", reasons)
	return equityContract{}
}

func TestSearchQuoteAndSecurityInfo(t *testing.T) {
	c := liveClient(t)
	eq := liveEquity(t)
	ctx := callContext(t, time.Minute)
	quote, quoteMs, err := timed(func() (*tradesmart.Quote, error) { return c.Quote(ctx, tradesmart.ExchangeNSE, eq.token) })
	if err != nil {
		failOrSkip(t, "Quote", err)
	}
	info, infoMs, err := timed(func() (*tradesmart.SecurityInfo, error) {
		return c.SecurityInfo(ctx, tradesmart.ExchangeNSE, eq.token)
	})
	if err != nil {
		failOrSkip(t, "SecurityInfo", err)
	}
	if quote.Token == nil || *quote.Token != eq.token {
		t.Errorf("Quote: token of another instrument")
	}
	record(t, map[string]any{"quote_ms": quoteMs, "quote": shapeOf(quote, suite.own),
		"info_ms": infoMs, "info": shapeOf(info, suite.own)})
}

func TestHistoricalData(t *testing.T) {
	c := liveClient(t)
	eq := liveEquity(t)
	ctx := callContext(t, time.Minute)
	end := time.Now().In(ist)
	candles, ms, err := timed(func() ([]tradesmart.Candle, error) {
		return c.HistoricalData(ctx, tradesmart.ExchangeNSE, eq.token, &tradesmart.HistoricalDataOptions{
			From: tradesmart.At(end.Add(-72 * time.Hour)), To: tradesmart.At(end), Interval: "5"})
	})
	if err != nil {
		failOrSkip(t, "HistoricalData", err)
	}
	// An empty answer (a closed market, no trades) is a pass.
	record(t, map[string]any{"ms": ms, "count": len(candles), "shape": shapeOf(candles, suite.own)})
}

func TestDailyHistory(t *testing.T) {
	c := liveClient(t)
	eq := liveEquity(t)
	ctx := callContext(t, time.Minute)
	today := time.Now().In(ist)
	from := today.AddDate(0, 0, -30)
	candles, ms, err := timed(func() ([]tradesmart.DailyCandle, error) {
		return c.DailyHistory(ctx, tradesmart.ExchangeNSE, eq.tradingsymbol,
			tradesmart.Date(from.Year(), from.Month(), from.Day()),
			tradesmart.Date(today.Year(), today.Month(), today.Day()))
	})
	if err != nil {
		failOrSkip(t, "DailyHistory", err)
	}
	record(t, map[string]any{"ms": ms, "count": len(candles), "shape": shapeOf(candles, suite.own)})
}

func TestOrderMargin(t *testing.T) {
	c := liveClient(t)
	eq := liveEquity(t)
	ctx := callContext(t, time.Minute)
	quote, err := c.Quote(ctx, tradesmart.ExchangeNSE, eq.token)
	if err != nil {
		failOrSkip(t, "Quote", err)
	}
	if quote.LastPrice == nil || !quote.LastPrice.IsPositive() {
		t.Skip("no last price to compute the margin at")
	}
	margin, ms, err := timed(func() (*tradesmart.OrderMargin, error) {
		return c.OrderMargin(ctx, tradesmart.OrderMarginParams{
			Exchange: tradesmart.ExchangeNSE, Tradingsymbol: eq.tradingsymbol, Quantity: 1,
			Price: tradesmart.PriceOf(*quote.LastPrice), Product: tradesmart.ProductCNC,
			TransactionType: tradesmart.TransactionTypeBuy, OrderType: tradesmart.OrderTypeLimit,
		})
	})
	var api *tradesmart.APIError
	var auth *tradesmart.AuthenticationError
	if errors.As(err, &api) && !errors.As(err, &auth) {
		// An account the server refuses a margin read for (such as one without funds) is not an SDK fault.
		t.Skipf("OrderMargin: the account's margin read was refused (%T)", err)
	}
	if err != nil {
		t.Fatalf("OrderMargin: %v", err)
	}
	record(t, map[string]any{"ms": ms, "shape": shapeOf(margin, suite.own)})
}

// ---- script master and option chain ----

// nfoRows is the NFO script master (scriptRows).
func nfoRows(t *testing.T) []map[string]string {
	t.Helper()
	return scriptRows(t, tradesmart.ExchangeNFO)
}

// scriptRows downloads the script master of exchange once per run (DownloadInstruments, into the client's
// cache folder) and reads its rows from the saved file (Instruments, no further download while it is fresh).
func scriptRows(t *testing.T, exchange tradesmart.Exchange) []map[string]string {
	t.Helper()
	if rows, ok := suite.masters[exchange]; ok {
		return rows
	}
	c := liveClient(t)
	ctx := callContext(t, 3*time.Minute)
	path, downloadMs, err := timed(func() (string, error) { return c.DownloadInstruments(ctx, exchange, nil) })
	if err != nil {
		t.Fatalf("DownloadInstruments %s: %v", exchange, err)
	}
	stat, err := os.Stat(path)
	if err != nil || stat.Size() == 0 {
		t.Fatalf("DownloadInstruments %s: the saved file is missing or empty (%v)", exchange, err)
	}
	rows, readMs, err := timed(func() ([]map[string]string, error) { return c.Instruments(ctx, exchange, nil) })
	if err != nil {
		t.Fatalf("Instruments %s: %v", exchange, err)
	}
	if len(rows) == 0 {
		t.Fatalf("Instruments %s: no rows", exchange)
	}
	record(t, map[string]any{"exchange": string(exchange), "download_ms": downloadMs, "bytes": stat.Size(),
		"read_ms": readMs, "rows": len(rows), "row": shapeOf(rows[0], suite.own)})
	if suite.masters == nil {
		suite.masters = map[tradesmart.Exchange][]map[string]string{}
	}
	suite.masters[exchange] = rows
	return rows
}

func TestScriptMaster(t *testing.T) {
	_ = nfoRows(t)
}

func TestOptionChain(t *testing.T) {
	c := liveClient(t)
	option, ok := niftyOption(nfoRows(t), time.Now().In(ist))
	if !ok {
		t.Skip("no NIFTY index option of a current expiry in the NFO script master")
	}
	ctx := callContext(t, time.Minute)
	chain, ms, err := timed(func() ([]tradesmart.OptionContract, error) {
		return c.OptionChain(ctx, tradesmart.ExchangeNFO, cell(option.row, "TradingSymbol"),
			tradesmart.PriceOf(option.strike), 5)
	})
	if err != nil {
		failOrSkip(t, "OptionChain", err)
	}
	record(t, map[string]any{"ms": ms, "count": len(chain), "shape": shapeOf(chain, suite.own)})
	if len(chain) == 0 {
		t.Error("OptionChain around an existing option came back empty")
	}
}

// ---- stream ----

// liveStream builds and starts a stream from the suite's client with opts; it is closed when the test ends.
func liveStream(ctx context.Context, t *testing.T, opts *tradesmart.StreamOptions) *tradesmart.TradeSmartStream {
	t.Helper()
	stream, err := tradesmart.StreamFromClient(liveClient(t), opts) //nolint:contextcheck // building a stream takes no context
	if err != nil {
		if isNoLogin(err) {
			t.Skipf("no usable login for the stream (%T)", err)
		}
		t.Fatalf("StreamFromClient: %v", err)
	}
	t.Cleanup(func() { _ = stream.Close() }) //nolint:contextcheck // Close is Stop with its own 5 s timeout
	start := time.Now()
	if err := stream.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Logf("stream connected in %d ms", time.Since(start).Milliseconds())
	return stream
}

// waitFor polls done until it is true or wait has passed.
func waitFor(ctx context.Context, wait time.Duration, done func() bool) {
	deadline := time.Now().Add(wait)
	for !done() && time.Now().Before(deadline) && ctx.Err() == nil {
		time.Sleep(250 * time.Millisecond)
	}
}

func TestTouchlineThroughHandlerAndMessages(t *testing.T) {
	eq := liveEquity(t)
	keys := []string{"NSE|" + eq.token}
	handler := &touchlineTicks{keys: keys}
	loop := &touchlineTicks{keys: keys}
	ctx := callContext(t, 3*time.Minute)
	stream := liveStream(ctx, t, &tradesmart.StreamOptions{
		OnTouchline: func(m tradesmart.StreamMessage) { handler.observe(m) },
	})

	loopCtx, stopLoop := context.WithCancel(ctx)
	done := make(chan struct{})
	var loopErr error
	go func() {
		defer close(done)
		for m, err := range stream.Messages(loopCtx) {
			if err != nil {
				if loopCtx.Err() == nil {
					loopErr = err
				}
				return
			}
			loop.observe(m)
		}
	}()

	key, err := tradesmart.ParseScripKey(keys[0])
	if err != nil {
		t.Fatalf("ParseScripKey: %v", err)
	}
	if err := stream.SubscribeTouchline(ctx, key); err != nil {
		t.Fatalf("SubscribeTouchline: %v", err)
	}
	waitFor(ctx, tickWait, func() bool { return handler.ticks() > 0 && loop.ticks() > 0 })
	stopLoop()
	<-done

	snapshot, err := stream.Snapshot(keys[0])
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	record(t, map[string]any{"handler_ticks": handler.ticks(), "loop_ticks": loop.ticks(),
		"heartbeat_acks": stream.HeartbeatAcks(), "reconnects": stream.ReconnectCount(),
		"snapshot_fields": len(snapshot)})
	if loopErr != nil {
		t.Fatalf("Messages: %v", loopErr)
	}
	switch {
	case handler.ticks() == 0 && loop.ticks() == 0:
		t.Skipf("no touchline tick from %s within %s (market closed?)", keys[0], tickWait)
	case handler.ticks() == 0:
		t.Error("the range loop got touchline ticks but the handler got none")
	case loop.ticks() == 0:
		t.Error("the handler got touchline ticks but the range loop got none")
	}
}

func TestLiveOptionChain(t *testing.T) {
	future, ok := niftyFuture(nfoRows(t), time.Now().In(ist))
	if !ok {
		t.Skip("no NIFTY index future of a current expiry in the NFO script master")
	}
	ticks := &chainTicks{}
	ctx := callContext(t, 3*time.Minute)
	stream := liveStream(ctx, t, nil)
	chain, err := stream.OptionChain(ctx, tradesmart.ExchangeNFO, "NIFTY", &tradesmart.OptionChainOptions{
		Count:      2,
		Underlying: "NFO|" + cell(future.row, "Token"),
		OnUpdate:   func(_ *tradesmart.LiveOptionChain, row *analytics.ChainRow) { ticks.observe(row) },
	})
	if isNoContract(err) {
		t.Skipf("no NIFTY option contracts for the nearest expiry (%T)", err)
	}
	if err != nil {
		t.Fatalf("OptionChain: %v", err)
	}
	t.Cleanup(func() { _ = chain.Close() })
	waitFor(ctx, tickWait, func() bool { return ticks.ticks() >= 3 })

	strikes, rows := chain.Strikes(), chain.Rows()
	var firstRow any
	if len(rows) > 0 {
		firstRow = shapeOf(rows[0], suite.own)
	}
	record(t, map[string]any{"ticks": ticks.ticks(), "strikes": len(strikes), "rows": len(rows),
		"row": firstRow, "centre_known": chain.Centre() != nil})
	if ticks.ticks() == 0 {
		t.Skipf("no live tick of the chain within %s (market closed?)", tickWait)
	}
	if len(strikes) == 0 || len(strikes) > 5 {
		t.Errorf("strikes: %d, want 1 to 5 for Count 2", len(strikes))
	}
	if len(rows) == 0 {
		t.Error("a ticking chain has no rows")
	}
}
