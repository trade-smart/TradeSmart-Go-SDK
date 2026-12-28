package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// The live option chain over an in-memory WebSocket server and an in-memory script master (inside synctest
// bubbles, so every wait is exact and the 5-second rules run on the bubble's clock), plus one test over real
// loopback HTTP and WebSocket servers that checks the script-master GET is the only HTTP request.

// chainUnderlying is the underlying instrument of the test chains.
const chainUnderlying = "NSE|26000"

// chainToken is the token of the CE at strike (its PE is the next number) on expiry 0 (the nearer) or 1.
func chainToken(strike int, kind string, expiry int) string {
	n := 50000 + 2*((strike-24000)/50)
	if expiry == 1 {
		n += 10000
	}
	if kind == "PE" {
		n++
	}
	return strconv.Itoa(n)
}

// chainWindowKeys are the NFO keys of the CE and PE of every strike from..to (step 50) on expiry 0.
func chainWindowKeys(from, to int) []string {
	var keys []string
	for strike := from; strike <= to; strike += 50 {
		keys = append(keys, "NFO|"+chainToken(strike, "CE", 0), "NFO|"+chainToken(strike, "PE", 0))
	}
	return keys
}

// chainExpiries are the two expiries of the test series, as the script master writes them (dd-MMM-yyyy):
// one and two weeks after now (the bubble's clock inside synctest).
func chainExpiries() [2]time.Time {
	now := time.Now().In(IST)
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, IST)
	return [2]time.Time{day.AddDate(0, 0, 7), day.AddDate(0, 0, 14)}
}

// chainMaster builds the NFO script master of the tests: NIFTY options 24000..26000 (step 50) on both expiries
// (only the second when firstExpiry is false), an extra strike on the first expiry when extra > 0, and one
// BANKNIFTY option.
func chainMaster(expiries [2]time.Time, extra int, firstExpiry bool) string {
	var b strings.Builder
	b.WriteString("Exchange,Token,LotSize,Symbol,TradingSymbol,Expiry,Instrument,OptionType,StrikePrice,TickSize,\n")
	row := func(token, symbol, tradingSymbol, expiry, kind string, strike int) {
		b.WriteString("NFO," + token + ",75," + symbol + "," + tradingSymbol + "," + expiry + ",OPTIDX," + kind + "," +
			strconv.Itoa(strike) + ",0.05,\n")
	}
	for i, expiry := range expiries {
		if i == 0 && !firstExpiry {
			continue
		}
		text := strings.ToUpper(expiry.Format("02-Jan-2006"))
		code := strings.ToUpper(expiry.Format("02Jan06"))
		for strike := 24000; strike <= 26000; strike += 50 {
			for _, kind := range []string{"CE", "PE"} {
				row(chainToken(strike, kind, i), "NIFTY", "NIFTY"+code+strconv.Itoa(strike)+kind, text, kind, strike)
			}
		}
	}
	if extra > 0 {
		text := strings.ToUpper(expiries[0].Format("02-Jan-2006"))
		for _, kind := range []string{"CE", "PE"} {
			row(chainToken(extra, kind, 0), "NIFTY", "NIFTYX"+strconv.Itoa(extra)+kind, text, kind, extra)
		}
	}
	b.WriteString("NFO,70001,75,BANKNIFTY,BANKNIFTYX52000CE," + strings.ToUpper(expiries[0].Format("02-Jan-2006")) +
		",OPTIDX,CE,52000,0.05,\n")
	return b.String()
}

// chainHarness is a stream over an in-memory WebSocket server whose script master answers from memory. The
// server acknowledges each touchline subscription with a tk per key while enabled: options with lp 10.00, c
// 10.10, bp1 9.95, sp1 10.05, oi 100, poi 90, v 5; the underlying with lp underlyingPrice.
type chainHarness struct {
	t    *testing.T
	srv  *wsServer
	s    *TradeSmartStream
	logs *logRecorder
	dir  string

	ackOptions    atomic.Bool
	ackUnderlying atomic.Bool

	mu              sync.Mutex
	content         string
	status          int
	fetched         []string
	underlyingPrice string
}

// newChainHarness builds the harness (inside a synctest bubble); the stream is not started.
func newChainHarness(t *testing.T, opts *StreamOptions) *chainHarness {
	t.Helper()
	h := &chainHarness{t: t, srv: newPipeWSServer(t), dir: t.TempDir(), status: http.StatusOK,
		content: chainMaster(chainExpiries(), 0, true), underlyingPrice: "25010.00"}
	h.ackOptions.Store(true)
	h.ackUnderlying.Store(true)
	h.srv.setScript(h.script)
	h.s, h.logs = newTestStream(t, h.srv, opts, func(c *ClientConfig) { c.InstrumentsDir = h.dir })
	h.s.scriptEnv = testEnv(t)
	scripts := newScriptMaster(h.s.engine.cfg, h.s.scriptEnv, h.s.log)
	scripts.fetch = h.fetch
	h.s.chainScripts = scripts
	return h
}

// fetch answers a script-master download from memory, recording its URL.
func (h *chainHarness) fetch(_ context.Context, url string, _ http.Header) (rawResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.fetched = append(h.fetched, url)
	if h.status != http.StatusOK {
		return rawResponse{Status: h.status, Header: http.Header{}, Body: []byte(`{"emsg":"no"}`)}, nil
	}
	return rawResponse{Status: http.StatusOK, Header: http.Header{}, Body: zipOf(h.t, "NFO_symbols.txt", h.content)}, nil
}

func (h *chainHarness) downloads() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.fetched)
}

func (h *chainHarness) setUnderlyingPrice(price string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.underlyingPrice = price
}

// script answers the connect frame, heartbeats and touchline subscriptions.
func (h *chainHarness) script(sc *wsServerConn, frame string) {
	switch frameType(frame) {
	case "a":
		sc.send(`{"t":"ak","uid":"TEST123","s":"Ok"}`)
	case "h":
		sc.send(`{"t":"hk","ft":"1730966400"}`)
	case "t":
		_, keys := frameKeys(h.t, frame)
		for _, key := range keys {
			exchange, token, _ := strings.Cut(key, "|")
			switch {
			case key == chainUnderlying && h.ackUnderlying.Load():
				h.mu.Lock()
				price := h.underlyingPrice
				h.mu.Unlock()
				sc.send(`{"t":"tk","e":"NSE","tk":"26000","lp":"` + price + `"}`)
			case exchange == "NFO" && h.ackOptions.Load():
				sc.send(`{"t":"tk","e":"NFO","tk":"` + token + `","lp":"10.00","c":"10.10","bp1":"9.95","sp1":"10.05",` +
					`"oi":"100","poi":"90","v":"5"}`)
			}
		}
	}
}

// start starts the stream.
func (h *chainHarness) start() {
	h.t.Helper()
	startOrFail(h.t, h.s)
	synctest.Wait()
}

// conn is the server's newest connection.
func (h *chainHarness) conn() *wsServerConn { return h.srv.conn(h.srv.count() - 1) }

// send sends a frame from the server and waits until everything it causes has settled.
func (h *chainHarness) send(frame string) {
	h.conn().send(frame)
	synctest.Wait()
}

// tick sends a touchline feed of key with last price lp.
func (h *chainHarness) tick(key, lp string) {
	exchange, token, _ := strings.Cut(key, "|")
	h.send(`{"t":"tf","e":"` + exchange + `","tk":"` + token + `","lp":"` + lp + `"}`)
}

// frames returns the t or u frames connection i received, as their key lists.
func (h *chainHarness) frames(i int, kind string) [][]string {
	var out [][]string
	for _, f := range h.srv.conn(i).received() {
		if k, keys := frameKeys(h.t, f); k == kind {
			out = append(out, keys)
		}
	}
	return out
}

// chain builds a chain on NIFTY (NFO) or fails the test.
func (h *chainHarness) chain(opts *OptionChainOptions) *LiveOptionChain {
	h.t.Helper()
	c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", opts)
	if err != nil {
		h.t.Fatalf("OptionChain: %v", err)
	}
	synctest.Wait()
	return c
}

// updates records OnUpdate calls: each row, and whether it ran on the dispatch goroutine.
type updates struct {
	mu     sync.Mutex
	rows   []analytics.ChainRow
	onLoop []bool
}

func (u *updates) handler(s **TradeSmartStream, also func(*LiveOptionChain, *analytics.ChainRow)) func(*LiveOptionChain, *analytics.ChainRow) {
	return func(c *LiveOptionChain, row *analytics.ChainRow) {
		u.mu.Lock()
		u.rows = append(u.rows, *row)
		u.onLoop = append(u.onLoop, (*s).onDispatcher())
		u.mu.Unlock()
		if also != nil {
			also(c, row)
		}
	}
}

func (u *updates) all() []analytics.ChainRow {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.rows)
}

func (u *updates) count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.rows)
}

// holdDispatcher returns stream options whose order-update handler blocks the dispatch goroutine on an order
// update "hold" until release is called, so chain updates read meanwhile wait for one delivery.
func holdDispatcher() (opts *StreamOptions, release func()) {
	gate := make(chan struct{})
	return &StreamOptions{OnOrderUpdate: func(m *OrderUpdate) {
		if m.OrderID != nil && *m.OrderID == "hold" {
			<-gate
		}
	}}, func() { close(gate) }
}

// dec is decimal text as a decimal.
func dec(t *testing.T, text string) decimal.Decimal {
	t.Helper()
	d, ok := parseDecimalText(text)
	if !ok {
		t.Fatalf("decimal %q", text)
	}
	return d
}

func decimalsOf(t *testing.T, texts ...string) []decimal.Decimal {
	t.Helper()
	out := make([]decimal.Decimal, 0, len(texts))
	for _, s := range texts {
		out = append(out, dec(t, s))
	}
	return out
}

// rowKey is the NFO key of a row.
func rowKey(r analytics.ChainRow) string { return "NFO|" + r.Token }

// decimalText is a decimal pointer as plain text, "nil" for nil.
func decimalText(d *decimal.Decimal) string {
	if d == nil {
		return "nil"
	}
	return plainDecimal(*d)
}

// ---- building and reading ----

func TestLiveChainWindowIsCountListedStrikesOnEachSideWithCEAndPE(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "  nifty ",
			&OptionChainOptions{Strike: PriceInt(25000), Count: 3})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !sameDecimals(c.Strikes(), decimalsOf(t, "24900", "24950", "25000", "25050", "25100", "25150")) {
			t.Fatalf("Strikes = %v", c.Strikes())
		}
		if centre := c.Centre(); centre == nil || !centre.Equal(dec(t, "25000")) {
			t.Fatalf("Centre = %v", centre)
		}
		if c.Exchange() != ExchangeNFO || c.Symbol() != "nifty" || !c.Expiry().Equal(chainExpiries()[0]) {
			t.Fatalf("Exchange %s Symbol %q Expiry %v", c.Exchange(), c.Symbol(), c.Expiry())
		}
		sent := h.frames(0, "t")
		if len(sent) != 1 || !slices.Equal(sortedCopy(sent[0]), sortedCopy(chainWindowKeys(24900, 25150))) {
			t.Fatalf("t frames %v", sent)
		}
		rows := c.Rows()
		if len(rows) != 12 {
			t.Fatalf("%d rows", len(rows))
		}
		for i, r := range rows {
			want := chainWindowKeys(24900, 25150)[i]
			if rowKey(r) != want {
				t.Fatalf("row %d is %s, want %s (by strike, CE before PE)", i, rowKey(r), want)
			}
		}
		if !strings.Contains(c.String(), "symbol=nifty") || !strings.Contains(c.String(), "centre=25000") {
			t.Fatalf("String = %s", c.String())
		}
		// Count 0 is the default, 25: here 21 strikes at or below the pivot, 20 above.
		wide := h.chain(&OptionChainOptions{Strike: PriceInt(25000)})
		if n := len(wide.Strikes()); n != 41 {
			t.Fatalf("default count: %d strikes", n)
		}
	})
}

func TestLiveChainAnExpiryCanBeChosen(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		second := chainExpiries()[1]
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, Expiry: At(second.Add(10 * time.Hour))})
		if !c.Expiry().Equal(second) {
			t.Fatalf("Expiry = %v, want %v", c.Expiry(), second)
		}
		if got := rowKey(c.Rows()[0]); got != "NFO|"+chainToken(25000, "CE", 1) {
			t.Fatalf("first row %s", got)
		}
		dated := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1,
			Expiry: Date(second.Year(), second.Month(), second.Day())})
		if !dated.Expiry().Equal(second) {
			t.Fatalf("Expiry = %v", dated.Expiry())
		}
	})
}

func TestLiveChainTicksUpdateRowsAndCallOnUpdateOnTheDispatchGoroutine(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		var u updates
		var s *TradeSmartStream
		h := newChainHarness(t, nil)
		s = h.s
		h.start()
		acked := time.Now()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, OnUpdate: u.handler(&s, nil)})
		rows := c.Rows()
		if len(rows) != 4 {
			t.Fatalf("%d rows", len(rows))
		}
		r := rows[0]
		if decimalText(r.LastPrice) != "10.00" || decimalText(r.Close) != "10.10" || decimalText(r.Bid) != "9.95" ||
			decimalText(r.Ask) != "10.05" || decimalText(r.OpenInterest) != "100" ||
			decimalText(r.PreviousOpenInterest) != "90" || decimalText(r.Volume) != "5" {
			t.Fatalf("row %+v", r)
		}
		if r.UpdatedAt == nil || !r.UpdatedAt.Equal(acked) || r.UpdatedAt.Location() != IST {
			t.Fatalf("UpdatedAt = %v", r.UpdatedAt)
		}
		if r.OptionType != "CE" || !r.Strike.Equal(dec(t, "25000")) || !strings.HasPrefix(r.Tradingsymbol, "NIFTY") {
			t.Fatalf("row %+v", r)
		}
		if u.count() != 4 {
			t.Fatalf("%d updates for the acknowledgements, want 4", u.count())
		}
		time.Sleep(time.Second)
		ce := "NFO|" + chainToken(25050, "CE", 0)
		h.tick(ce, "11.50")
		all := u.all()
		last := all[len(all)-1]
		if rowKey(last) != ce || decimalText(last.LastPrice) != "11.50" || !last.UpdatedAt.Equal(acked.Add(time.Second)) {
			t.Fatalf("last update %+v", last)
		}
		if got := decimalText(c.Rows()[2].LastPrice); got != "11.50" {
			t.Fatalf("row after the tick: %s", got)
		}
		for i, on := range u.onLoop {
			if !on {
				t.Fatalf("update %d did not run on the dispatch goroutine", i)
			}
		}
	})
}

func TestLiveChainSnapshotNamesTheContractsWithNoTickYet(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.ackOptions.Store(false)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1})
		ce := "NFO|" + chainToken(25000, "CE", 0)
		h.tick(ce, "12.00")
		snap := c.Snapshot()
		if snap.Exchange != "NFO" || snap.Tradingsymbol != "NIFTY" || !snap.FetchedAt.Equal(time.Now()) ||
			snap.FetchedAt.Location() != IST {
			t.Fatalf("snapshot %+v", snap)
		}
		if len(snap.Rows) != 1 || rowKey(snap.Rows[0]) != ce || decimalText(snap.Rows[0].LastPrice) != "12.00" {
			t.Fatalf("rows %+v", snap.Rows)
		}
		if len(snap.Missing) != 3 || !strings.HasPrefix(snap.Missing[0], "NIFTY") {
			t.Fatalf("missing %v", snap.Missing)
		}
		rows := c.Rows()
		if rows[1].LastPrice != nil || rows[1].UpdatedAt != nil {
			t.Fatalf("a row with no tick %+v", rows[1])
		}
	})
}

func TestLiveChainOnUpdateFollowsTheClientsOwnTouchlineHandlerForASharedKey(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		log := newHandlerLog()
		opts := &StreamOptions{OnTouchline: func(m StreamMessage) { log.add("touchline " + m.MessageType()) }}
		h := newChainHarness(t, opts)
		h.ackOptions.Store(false)
		h.start()
		ce := "NFO|" + chainToken(25000, "CE", 0)
		key, _ := ParseScripKey(ce)
		if err := h.s.SubscribeTouchline(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1,
			OnUpdate: func(_ *LiveOptionChain, r *analytics.ChainRow) { log.add("update " + rowKey(*r)) }})
		pe := "NFO|" + chainToken(25000, "PE", 0)
		h.tick(ce, "1.00")
		h.tick(pe, "2.00")
		want := []string{"touchline tf", "update " + ce, "update " + pe}
		if got := log.all(); !slices.Equal(got, want) {
			t.Fatalf("handlers %q, want %q", got, want)
		}
	})
}

// ---- refusals ----

func TestLiveChainACountOutside1To50IsRefusedAndNothingIsSubscribed(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		for _, count := range []int{-1, 51} {
			_, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY",
				&OptionChainOptions{Strike: PriceInt(25000), Count: count})
			var invalid *RequestValidationError
			if !errors.As(err, &invalid) || invalid.Errors[0].Loc[0] != "count" {
				t.Fatalf("count %d: %v", count, err)
			}
		}
		synctest.Wait()
		if len(h.frames(0, "t")) != 0 || len(h.downloads()) != 0 {
			t.Fatalf("subscribed %v, downloaded %v", h.frames(0, "t"), h.downloads())
		}
	})
}

func TestLiveChainInvalidArgumentsAreRefusedBeforeAnyDownload(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		cases := []struct {
			name     string
			exchange Exchange
			symbol   string
			opts     *OptionChainOptions
			field    string
		}{
			{"exchange without options", ExchangeNSE, "NIFTY", &OptionChainOptions{Strike: PriceInt(1)}, "exchange"},
			{"unknown exchange", Exchange("XYZ"), "NIFTY", &OptionChainOptions{Strike: PriceInt(1)}, "exchange"},
			{"blank symbol", ExchangeNFO, "  ", &OptionChainOptions{Strike: PriceInt(1)}, "symbol"},
			{"no strike, no underlying", ExchangeNFO, "NIFTY", nil, "strike"},
			{"auto recentre without underlying", ExchangeNFO, "NIFTY",
				&OptionChainOptions{Strike: PriceInt(1), AutoRecenter: true}, "auto_recenter"},
			{"bad strike", ExchangeNFO, "NIFTY", &OptionChainOptions{Strike: PriceText("x")}, "strike"},
			{"bad underlying", ExchangeNFO, "NIFTY", &OptionChainOptions{Underlying: "NSE"}, "underlying"},
			{"two underlyings", ExchangeNFO, "NIFTY", &OptionChainOptions{Underlying: "NSE|1#NSE|2"}, "underlying"},
			{"bad expiry", ExchangeNFO, "NIFTY", &OptionChainOptions{Strike: PriceInt(1), Expiry: TimeText("soon")}, "expiry"},
		}
		for _, tc := range cases {
			_, err := h.s.OptionChain(context.Background(), tc.exchange, tc.symbol, tc.opts)
			var invalid *RequestValidationError
			if !errors.As(err, &invalid) || invalid.Errors[0].Loc[0] != tc.field {
				t.Fatalf("%s: %v", tc.name, err)
			}
		}
		synctest.Wait()
		if len(h.frames(0, "t")) != 0 || len(h.downloads()) != 0 {
			t.Fatalf("subscribed %v, downloaded %v", h.frames(0, "t"), h.downloads())
		}
	})
}

func TestLiveChainNoMatchingSeriesIsRefusedBeforeSubscribing(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		_, err := h.s.OptionChain(context.Background(), ExchangeNFO, "SENSEX", &OptionChainOptions{Strike: PriceInt(1)})
		want := `no option contracts for symbol "SENSEX" on NFO expiring the nearest unexpired expiry; ` +
			`no option symbol of NFO starts with "S"`
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %s", err, want)
		}
		_, err = h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTYX", &OptionChainOptions{Strike: PriceInt(1)})
		if err == nil || !strings.HasSuffix(err.Error(), `option symbols of NFO starting with "N": NIFTY`) {
			t.Fatalf("err = %v", err)
		}
		synctest.Wait()
		if len(h.frames(0, "t")) != 0 {
			t.Fatalf("subscribed %v", h.frames(0, "t"))
		}
	})
}

func TestLiveChainAScriptMasterFailureSubscribesNothingAndTheStreamStaysUsable(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.status = http.StatusNotFound
		h.start()
		_, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{Strike: PriceInt(1)})
		var notFound *NotFoundError
		if !errors.As(err, &notFound) {
			t.Fatalf("err = %v", err)
		}
		if err := h.s.SubscribeTouchline(context.Background(), ScripKey{"NSE", "22"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := h.frames(0, "t"); len(got) != 1 || !slices.Equal(got[0], []string{"NSE|22"}) {
			t.Fatalf("t frames %v", got)
		}
	})
}

// ---- holders, recentres and close ----

func TestLiveChainCloseUnsubscribesItsInstrumentsOnce(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, Underlying: chainUnderlying})
		before := c.Rows()
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		want := append(chainWindowKeys(25000, 25050), chainUnderlying)
		if got := h.frames(0, "u"); len(got) != 1 || !slices.Equal(sortedCopy(got[0]), sortedCopy(want)) {
			t.Fatalf("u frames %v", got)
		}
		if !c.IsClosed() || !slices.EqualFunc(c.Rows(), before, func(a, b analytics.ChainRow) bool {
			return a.Token == b.Token && decimalText(a.LastPrice) == decimalText(b.LastPrice)
		}) {
			t.Fatal("a closed chain keeps its last values")
		}
		if err := c.Recenter(context.Background(), PriceInt(25100)); err == nil ||
			err.Error() != "live option chain is closed" {
			t.Fatalf("Recenter after Close: %v", err)
		}
	})
}

func TestLiveChainTheClientsUnsubscribeKeepsAChainHeldKey(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		log := newHandlerLog()
		var u updates
		var s *TradeSmartStream
		opts := &StreamOptions{OnTouchline: func(StreamMessage) { log.add("touchline") }}
		h := newChainHarness(t, opts)
		s = h.s
		h.ackOptions.Store(false)
		h.start()
		ce := "NFO|" + chainToken(25000, "CE", 0)
		key, _ := ParseScripKey(ce)
		if err := h.s.SubscribeTouchline(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, OnUpdate: u.handler(&s, nil)})
		if err := h.s.UnsubscribeTouchline(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := h.frames(0, "u"); len(got) != 0 {
			t.Fatalf("u frames %v", got)
		}
		h.tick(ce, "3.00")
		if log.count("touchline") != 0 || u.count() != 1 || decimalText(u.all()[0].LastPrice) != "3.00" {
			t.Fatalf("client %v, updates %d", log.all(), u.count())
		}
	})
}

func TestLiveChainRecenterSubscribesTheNewContractsFirstThenReleasesTheDroppedOnes(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 2})
		kept := "NFO|" + chainToken(25050, "CE", 0)
		h.tick(kept, "7.00")
		h.ackOptions.Store(false)
		if err := c.Recenter(context.Background(), PriceText("25100")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		var order []string
		for _, f := range h.srv.conn(0).received() {
			if kind, keys := frameKeys(t, f); kind == "t" || kind == "u" {
				order = append(order, kind+" "+strings.Join(sortedCopy(keys), "#"))
			}
		}
		want := []string{
			"t " + strings.Join(sortedCopy(chainWindowKeys(24950, 25100)), "#"),
			"t " + strings.Join(sortedCopy(chainWindowKeys(25150, 25200)), "#"),
			"u " + strings.Join(sortedCopy(chainWindowKeys(24950, 25000)), "#"),
		}
		if !slices.Equal(order, want) {
			t.Fatalf("frames %q, want %q", order, want)
		}
		if !sameDecimals(c.Strikes(), decimalsOf(t, "25050", "25100", "25150", "25200")) {
			t.Fatalf("Strikes = %v", c.Strikes())
		}
		if got := decimalText(c.Rows()[0].LastPrice); rowKey(c.Rows()[0]) != kept || got != "7.00" {
			t.Fatalf("kept row %s %s", rowKey(c.Rows()[0]), got)
		}
		if n := len(h.downloads()); n != 1 {
			t.Fatalf("%d downloads (a fresh file is read again, not downloaded)", n)
		}
	})
}

func TestLiveChainAnExplicitRecenterReadsTheScriptMasterAgain(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1})
		rewrite := func(content string) {
			path := filepath.Join(h.dir, "NFO_symbols.txt")
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			modified := info.ModTime().Add(time.Second)
			if err := os.Chtimes(path, modified, modified); err != nil {
				t.Fatal(err)
			}
		}
		rewrite(chainMaster(chainExpiries(), 26050, true))
		if err := c.Recenter(context.Background(), PriceInt(26050)); err != nil {
			t.Fatal(err)
		}
		if !sameDecimals(c.Strikes(), decimalsOf(t, "26050")) {
			t.Fatalf("Strikes = %v", c.Strikes())
		}
		rewrite(chainMaster(chainExpiries(), 0, false))
		err := c.Recenter(context.Background(), PriceInt(25000))
		if err == nil || !strings.Contains(err.Error(), "no option contracts for symbol \"NIFTY\" on NFO expiring "+
			chainExpiries()[0].Format(time.DateOnly)) {
			t.Fatalf("Recenter on a vanished expiry: %v", err)
		}
		if !sameDecimals(c.Strikes(), decimalsOf(t, "26050")) {
			t.Fatalf("the chain changed: %v", c.Strikes())
		}
		if n := len(h.downloads()); n != 1 {
			t.Fatalf("%d downloads", n)
		}
	})
}

func TestLiveChainAutoRecenterNeedsTwoListedStrikesAndTriesAtMostOncePerFiveSeconds(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, Underlying: chainUnderlying,
			AutoRecenter: true})
		centre := func() string { return plainDecimal(*c.Centre()) }
		// The acknowledgement (25010.00) is near the pivot: no move.
		if centre() != "25000" {
			t.Fatalf("centre %s", centre())
		}
		h.tick(chainUnderlying, "25060") // one listed strike away
		if centre() != "25000" {
			t.Fatalf("one strike moved the window: %s", centre())
		}
		h.tick(chainUnderlying, "25110") // two: moves
		if centre() != "25100" {
			t.Fatalf("centre %s, want 25100", centre())
		}
		time.Sleep(3 * time.Second)
		h.tick(chainUnderlying, "25210") // two again, within 5 s of the last try
		if centre() != "25100" {
			t.Fatalf("moved within 5 s: %s", centre())
		}
		time.Sleep(2 * time.Second)
		h.tick(chainUnderlying, "25210")
		if centre() != "25200" {
			t.Fatalf("centre %s, want 25200", centre())
		}
	})
}

func TestLiveChainARefusedAutomaticRecentreGoesToOnErrorAndStillStartsTheWait(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		var errs []error
		opts := &StreamOptions{OnError: func(err error) {
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}}
		errorCount := func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(errs)
		}
		h := newChainHarness(t, opts)
		h.start()
		filler := make([]ScripKey, 0, 4995)
		for i := 1; i <= 4995; i++ {
			filler = append(filler, ScripKey{"NSE", strconv.Itoa(i)})
		}
		if err := h.s.SubscribeTouchline(context.Background(), filler...); err != nil {
			t.Fatal(err)
		}
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, Underlying: chainUnderlying,
			AutoRecenter: true}) // 4995 + 4 + 1 = 5000
		h.tick(chainUnderlying, "25110")
		var limit *SubscriptionLimitError
		if errorCount() != 1 || !errors.As(errs[0], &limit) {
			t.Fatalf("errors %v", errs)
		}
		if got := h.logs.of(logStream, slog.LevelWarn); !slices.ContainsFunc(got, func(m string) bool { return strings.Contains(m, "old window kept") }) {
			t.Fatalf("warnings %q", got)
		}
		if plainDecimal(*c.Centre()) != "25000" {
			t.Fatalf("centre %s", plainDecimal(*c.Centre()))
		}
		if err := h.s.UnsubscribeTouchline(context.Background(), filler[:10]...); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		h.tick(chainUnderlying, "25110") // the refused try started the 5-second wait
		if errorCount() != 1 || plainDecimal(*c.Centre()) != "25000" {
			t.Fatalf("retried within 5 s: %d errors, centre %s", errorCount(), plainDecimal(*c.Centre()))
		}
		time.Sleep(4 * time.Second)
		h.tick(chainUnderlying, "25110")
		if errorCount() != 1 || plainDecimal(*c.Centre()) != "25100" {
			t.Fatalf("after 5 s: %d errors, centre %s", errorCount(), plainDecimal(*c.Centre()))
		}
	})
}

func TestLiveChainWithoutAStrikeTheFirstWindowComesFromTheUnderlyingsAcknowledgement(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.ackUnderlying.Store(false)
		h.start()
		c := h.chain(&OptionChainOptions{Count: 1, Underlying: chainUnderlying})
		if len(c.Rows()) != 0 || c.Centre() != nil {
			t.Fatalf("rows %d, centre %v before the underlying's price", len(c.Rows()), c.Centre())
		}
		if got := h.frames(0, "t"); len(got) != 1 || !slices.Equal(got[0], []string{chainUnderlying}) {
			t.Fatalf("t frames %v", got)
		}
		h.send(`{"t":"tk","e":"NSE","tk":"26000","lp":"0"}`) // not a price: ignored
		if c.Centre() != nil {
			t.Fatal("a zero price made a window")
		}
		time.Sleep(5 * time.Second)
		h.send(`{"t":"tk","e":"NSE","tk":"26000","lp":"25030.00"}`)
		if centre := c.Centre(); centre == nil || plainDecimal(*centre) != "25050" || len(c.Rows()) != 4 {
			t.Fatalf("centre %v rows %d", centre, len(c.Rows()))
		}
	})
}

func TestLiveChainWithoutAStrikeAKnownUnderlyingPriceFillsTheWindowBeforeReturning(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		key, _ := ParseScripKey(chainUnderlying)
		if err := h.s.SubscribeTouchline(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY",
			&OptionChainOptions{Count: 1, Underlying: chainUnderlying})
		if err != nil {
			t.Fatal(err)
		}
		if centre := c.Centre(); centre == nil || plainDecimal(*centre) != "25000" || len(c.Rows()) != 4 {
			t.Fatalf("centre %v rows %d when the factory returned", centre, len(c.Rows()))
		}
	})
}

func TestLiveChainAReconnectReplaysEveryHeldKeyOnceAndKeepsTheRows(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		acked := time.Now()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, Underlying: chainUnderlying})
		h.ackOptions.Store(false)
		h.ackUnderlying.Store(false)
		h.srv.conn(0).drop()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if h.srv.count() != 2 || h.s.State() != StreamStateConnected {
			t.Fatalf("%d connections, state %s", h.srv.count(), h.s.State())
		}
		want := append(chainWindowKeys(25000, 25050), chainUnderlying)
		if got := h.frames(1, "t"); len(got) != 1 || !slices.Equal(got[0], sortedCopy(want)) {
			t.Fatalf("replay %v", got)
		}
		r := c.Rows()[0]
		if decimalText(r.LastPrice) != "10.00" || r.UpdatedAt == nil || !r.UpdatedAt.Equal(acked) {
			t.Fatalf("row after the reconnect %+v", r)
		}
		if n := len(h.downloads()); n != 1 {
			t.Fatalf("%d downloads", n)
		}
	})
}

func TestLiveChainAnOnUpdateThatPanicsGoesToOnErrorAndTheChainGoesOn(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		log := newHandlerLog()
		opts := &StreamOptions{OnError: func(err error) { log.add("error " + err.Error()) }}
		h := newChainHarness(t, opts)
		h.ackOptions.Store(false)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1,
			OnUpdate: func(*LiveOptionChain, *analytics.ChainRow) { panic("boom") }})
		ce := "NFO|" + chainToken(25000, "CE", 0)
		h.tick(ce, "1.00")
		h.tick(ce, "2.00")
		if got := log.count("error tradesmart: OnUpdate handler panicked: boom"); got != 2 {
			t.Fatalf("errors %q", log.all())
		}
		if got := decimalText(c.Rows()[0].LastPrice); got != "2.00" {
			t.Fatalf("row %s", got)
		}
	})
}

func TestLiveChainClosingTheChainFromInsideOnUpdateReturnsAndStopsTheUpdates(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		opts, release := holdDispatcher()
		h := newChainHarness(t, opts)
		h.start()
		h.send(`{"t":"om","norenordno":"hold"}`)
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1,
			OnUpdate: func(c *LiveOptionChain, _ *analytics.ChainRow) {
				calls.Add(1)
				_ = c.Close()
			}})
		release() // the whole first window waits for one delivery
		synctest.Wait()
		if got := h.frames(0, "u"); len(got) != 1 || !slices.Equal(sortedCopy(got[0]), sortedCopy(chainWindowKeys(25000, 25050))) {
			t.Fatalf("u frames %v", got)
		}
		h.tick("NFO|"+chainToken(25000, "CE", 0), "1.10")
		if calls.Load() != 1 || !c.IsClosed() {
			t.Fatalf("%d updates, closed %v", calls.Load(), c.IsClosed())
		}
	})
}

// A chain closed by its own first OnUpdate before OptionChain returned: the factory still returns the chain,
// closed, with its keys released and no further update. The seam holds the factory once the first window is
// held until the dispatch goroutine (held until every acknowledgement was read, so all four rows wait for one
// delivery) has run that first OnUpdate.
func TestLiveChainClosedFromItsFirstOnUpdateBeforeTheFactoryReturnsIsReturnedClosed(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		opts, release := holdDispatcher()
		h := newChainHarness(t, opts)
		h.start()
		h.send(`{"t":"om","norenordno":"hold"}`)
		closed := make(chan struct{})
		h.s.afterChainHeld = func() {
			synctest.Wait() // every acknowledgement was read
			release()
			<-closed
		}
		c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{Strike: PriceInt(25000),
			Count: 1, OnUpdate: func(c *LiveOptionChain, _ *analytics.ChainRow) {
				if calls.Add(1) == 1 {
					_ = c.Close()
					close(closed)
				}
			}})
		if err != nil {
			t.Fatalf("OptionChain: %v", err)
		}
		synctest.Wait()
		if !c.IsClosed() {
			t.Fatal("the chain is open")
		}
		if got := h.frames(0, "u"); len(got) != 1 || !slices.Equal(sortedCopy(got[0]), sortedCopy(chainWindowKeys(25000, 25050))) {
			t.Fatalf("u frames %v", got)
		}
		h.tick("NFO|"+chainToken(25000, "CE", 0), "1.10")
		if calls.Load() != 1 {
			t.Fatalf("%d updates", calls.Load())
		}
	})
}

// A stream stop racing a close from a running OnUpdate: the stop closes the chain first, then the handler
// closes it. The factory reports the closed chain of a stopped stream, as an error: only a chain closed by its
// own Close first is returned.
func TestLiveChainAStreamStopThatClosesTheChainFirstFailsTheFactoryEvenWhenOnUpdateClosesItAfter(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		inHandler := make(chan struct{})
		closed := make(chan struct{})
		h.s.afterChainHeld = func() { <-closed }
		var first atomic.Bool
		type result struct {
			c   *LiveOptionChain
			err error
		}
		done := make(chan result, 1)
		go func() {
			c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{
				Strike: PriceInt(25000), Count: 1, OnUpdate: func(c *LiveOptionChain, _ *analytics.ChainRow) {
					if !first.CompareAndSwap(false, true) {
						return
					}
					close(inHandler)
					<-c.stopped // the stream's stop closes the chain
					_ = c.Close()
					close(closed)
				}})
			done <- result{c, err}
		}()
		<-inHandler
		if err := h.s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		r := <-done
		var base *TradeSmartError
		if r.c != nil || !errors.As(r.err, &base) || r.err.Error() != "live option chain is closed" {
			t.Fatalf("OptionChain = %v, %v", r.c, r.err)
		}
		if got := h.frames(0, "u"); len(got) != 0 {
			t.Fatalf("u frames %v", got)
		}
	})
}

func TestLiveChainStoppingTheStreamClosesItsChainsWithoutU(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, Underlying: chainUnderlying})
		if err := h.s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if !c.IsClosed() {
			t.Fatal("the chain is open")
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		if got := h.frames(0, "u"); len(got) != 0 {
			t.Fatalf("u frames %v", got)
		}
		_, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{Strike: PriceInt(1)})
		var base *TradeSmartError
		if !errors.As(err, &base) || err.Error() != closedStreamMessage {
			t.Fatalf("OptionChain after Stop: %v", err)
		}
		if n := len(h.downloads()); n != 1 {
			t.Fatalf("%d downloads", n)
		}
	})
}

func TestLiveChainAStreamThatEndsClosesItsChains(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1})
		h.srv.setScript(ackScript("Not_Ok")) // the reconnect is refused: a terminal error
		h.srv.conn(0).drop()
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if h.s.State() != StreamStateClosed || !c.IsClosed() {
			t.Fatalf("state %s, chain closed %v", h.s.State(), c.IsClosed())
		}
	})
}

func TestLiveChainChainOnlyTicksCoalesceWhileTheHandlersAreBehind(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		var u updates
		var s *TradeSmartStream
		opts, release := holdDispatcher()
		h := newChainHarness(t, opts)
		s = h.s
		h.ackOptions.Store(false)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1, OnUpdate: u.handler(&s, nil)})
		h.send(`{"t":"om","norenordno":"hold"}`)
		ce := "NFO|" + chainToken(25000, "CE", 0)
		for i := 1; i <= 2000; i++ {
			h.conn().send(`{"t":"tf","e":"NFO","tk":"` + chainToken(25000, "CE", 0) + `","lp":"` + strconv.Itoa(i) + `"}`)
		}
		synctest.Wait()
		if n := h.s.queue.length(); n > 2 {
			t.Fatalf("%d entries wait", n)
		}
		release()
		synctest.Wait()
		all := u.all()
		if len(all) != 1 || rowKey(all[0]) != ce || decimalText(all[0].LastPrice) != "2000" {
			t.Fatalf("updates %d, last %+v", len(all), all)
		}
		_ = c
	})
}

func TestLiveChainBuiltBeforeStartSubscribesOnConnect(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1})
		h.start()
		if got := h.frames(0, "t"); len(got) != 1 || !slices.Equal(got[0], sortedCopy(chainWindowKeys(25000, 25050))) {
			t.Fatalf("t frames %v", got)
		}
		synctest.Wait()
		if decimalText(c.Rows()[0].LastPrice) != "10.00" {
			t.Fatalf("row %+v", c.Rows()[0])
		}
	})
}

// ---- over real loopback servers ----

// Building, reading, recentring, reconnecting and closing a chain send no REST request: the script-master GET
// is the only HTTP request (the REST base URL points at the same server, so any REST call would show).
func TestLiveChainSendsNoRESTRequestOverLoopback(t *testing.T) {
	checkNoLeaks(t)
	master := startMasterServer(t, zipOf(t, "NFO_symbols.txt", chainMaster(chainExpiries(), 0, true)), time.Time{})
	srv := newLoopbackWSServer(t)
	h := &chainHarness{t: t, srv: srv}
	h.ackOptions.Store(true)
	h.ackUnderlying.Store(true)
	h.underlyingPrice = "25010.00"
	srv.setScript(h.script)
	var mu sync.Mutex
	var seen []string
	updated := make(chan struct{}, 1)
	s, _ := newTestStream(t, srv, nil, func(c *ClientConfig) {
		c.ScriptMasterBaseURL = master.url
		c.BaseURL = master.url
		c.InstrumentsDir = t.TempDir()
	})
	s.scriptEnv = testEnv(t)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	c, err := s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{Strike: PriceInt(25000),
		Count: 1, Underlying: chainUnderlying, OnUpdate: func(_ *LiveOptionChain, r *analytics.ChainRow) {
			mu.Lock()
			seen = append(seen, r.Token)
			mu.Unlock()
			select {
			case updated <- struct{}{}:
			default:
			}
		}})
	if err != nil {
		t.Fatal(err)
	}
	updatesSeen := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(seen)
	}
	waitForUpdates := func(n int) {
		t.Helper()
		deadline := time.NewTimer(10 * time.Second)
		defer deadline.Stop()
		for updatesSeen() < n {
			select {
			case <-updated:
			case <-deadline.C:
				t.Fatalf("timed out waiting for %d updates", n)
			}
		}
	}
	waitForUpdates(4) // the window's acknowledgements
	_ = c.Rows()
	_ = c.Snapshot()
	if err := c.Recenter(context.Background(), PriceInt(25100)); err != nil {
		t.Fatal(err)
	}
	waitForUpdates(8) // the new window's acknowledgements
	srv.conn(0).drop()
	srv.waitFor(t, "the reconnect", func() bool { return srv.count() == 2 })
	srv.waitFor(t, "the replay", func() bool { return len(srv.conn(1).received()) >= 2 })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	srv.waitFor(t, "the unsubscribe", func() bool {
		for _, f := range srv.conn(1).received() {
			if frameType(f) == "u" {
				return true
			}
		}
		return false
	})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	requests := master.seen()
	if len(requests) == 0 {
		t.Fatal("no script-master request")
	}
	for _, r := range requests {
		if r.Method != http.MethodGet || r.URL.Path != "/NFO_symbols.txt.zip" {
			t.Fatalf("request %s %s", r.Method, r.URL.Path)
		}
	}
}

// With no strike and an underlying the stream already holds at a known price, an underlying tick while the
// factory subscribes makes the feed start the first window: the factory then waits for that move instead of
// making its own. The move is held (test seam) until the factory waits; its first OnUpdate closes the chain,
// and the factory returns the chain, which ends closed with its keys released and no further update.
func TestLiveChainTheFactoryWaitsForTheFirstWindowTheFeedStarted(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		opts, release := holdDispatcher()
		h := newChainHarness(t, opts)
		h.start()
		key, _ := ParseScripKey(chainUnderlying)
		if err := h.s.SubscribeTouchline(context.Background(), key); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		h.send(`{"t":"om","norenordno":"hold"}`)
		moves := make(chan func(), 1)
		h.s.queueChainMove = func(run func()) { moves <- run }
		helped := make(chan struct{})
		h.s.afterChainHeld = func() {
			h.tick(chainUnderlying, "25010") // the feed starts the first window
			run := <-moves
			h.s.chainsMu.Lock()
			c := h.s.chains[0]
			h.s.chainsMu.Unlock()
			c.mu.Lock()
			queued, centre := c.moveQueued, c.centre
			c.mu.Unlock()
			if !queued || centre != nil {
				t.Errorf("no move waits: queued %v, centre %v", queued, centre)
			}
			go func() {
				defer close(helped)
				synctest.Wait() // the factory waits for the move
				run()
				synctest.Wait() // every acknowledgement was read
				release()
			}()
		}
		c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{Count: 1,
			Underlying: chainUnderlying, OnUpdate: func(c *LiveOptionChain, _ *analytics.ChainRow) {
				calls.Add(1)
				_ = c.Close()
			}})
		if err != nil {
			t.Fatalf("OptionChain: %v", err)
		}
		if c.Centre() == nil {
			t.Fatal("the factory returned before the first window")
		}
		<-helped
		synctest.Wait()
		if !c.IsClosed() || calls.Load() != 1 || plainDecimal(*c.Centre()) != "25000" {
			t.Fatalf("closed %v, %d updates, centre %v", c.IsClosed(), calls.Load(), c.Centre())
		}
		// The client still holds the underlying: only the window is released.
		if got := h.frames(0, "u"); len(got) != 1 || !slices.Equal(sortedCopy(got[0]), sortedCopy(chainWindowKeys(25000, 25050))) {
			t.Fatalf("u frames %v", got)
		}
	})
}

// The other order of the same race: the chain's own Close runs first (from its first OnUpdate, while the
// factory is still held after the first window), then the stream stops. The factory still returns the chain,
// closed, with no error: the stop that came after does not turn the user's own close into a failure.
func TestLiveChainClosedByItsFirstOnUpdateThenTheStreamStopsIsStillReturnedClosed(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		closedByUser := make(chan struct{})
		stopped := make(chan struct{})
		h.s.afterChainHeld = func() {
			<-closedByUser
			<-stopped // the stream stops while the factory is still held
		}
		var first atomic.Bool
		type result struct {
			c   *LiveOptionChain
			err error
		}
		done := make(chan result, 1)
		go func() {
			c, err := h.s.OptionChain(context.Background(), ExchangeNFO, "NIFTY", &OptionChainOptions{
				Strike: PriceInt(25000), Count: 1, OnUpdate: func(c *LiveOptionChain, _ *analytics.ChainRow) {
					if first.CompareAndSwap(false, true) {
						_ = c.Close()
						close(closedByUser)
					}
				}})
			done <- result{c, err}
		}()
		<-closedByUser
		if err := h.s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		close(stopped)
		r := <-done
		if r.err != nil || r.c == nil {
			t.Fatalf("OptionChain = %v, %v; want the chain, closed", r.c, r.err)
		}
		if !r.c.IsClosed() {
			t.Fatal("the chain is open")
		}
	})
}

// The narrow window of that order: the chain's own Close has marked it closed but has not yet left the stream's
// list when the stream stops, so the stop reaches the closed chain. The stop must not mark it as closed by the
// stream: the factory still returns it.
func TestLiveChainAStopThatReachesAChainItsOwnCloseAlreadyClosedLeavesItReturnable(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		h := newChainHarness(t, nil)
		h.start()
		c := h.chain(&OptionChainOptions{Strike: PriceInt(25000), Count: 1})
		c.mu.Lock()
		c.closed = true // Close's first step; the chain is still in the stream's list
		c.mu.Unlock()
		if err := h.s.Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := c.finishStart(nil); err != nil {
			t.Fatalf("finishStart = %v; want the chain returned", err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
