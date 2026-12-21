package tradesmarttest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// waitTimeout bounds every wait of the stream tests (load-proof; the broker answers in milliseconds).
const waitTimeout = 5 * time.Second

// waitUntil fails the test when cond is not true within waitTimeout.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// recorder keeps every message a stream delivers, in order.
type recorder struct {
	mu   sync.Mutex
	msgs []tradesmart.StreamMessage
	errs []error
}

func (r *recorder) add(m tradesmart.StreamMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.msgs = append(r.msgs, m)
}

func (r *recorder) addErr(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.errs = append(r.errs, err)
}

// of returns the messages of type t ("om", "tk", ...), in order.
func (r *recorder) of(t string) []tradesmart.StreamMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []tradesmart.StreamMessage
	for _, m := range r.msgs {
		if m.MessageType() == t {
			out = append(out, m)
		}
	}
	return out
}

// types returns the message types received, in order.
func (r *recorder) types() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.msgs))
	for i, m := range r.msgs {
		out[i] = m.MessageType()
	}
	return out
}

// startStream builds a stream of b recording into rec (when not nil), starts it and stops it when the test ends.
func startStream(t *testing.T, b *OfflineBroker, rec *recorder) *tradesmart.TradeSmartStream {
	t.Helper()
	opts := &tradesmart.StreamOptions{}
	if rec != nil {
		opts.OnMessage = rec.add
		opts.OnError = rec.addErr
	}
	s, err := b.Stream(opts)
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return s
}

// barrier returns once the broker has handled every frame s sent before it (as Python's rec.barrier): a
// positions subscription is answered with pk, and the broker reads one connection's frames in order. The
// order subscription ("o") has no acknowledgement (contract 9.2), so a test that needs it registered before
// an order changes calls barrier after SubscribeOrders.
func barrier(t *testing.T, s *tradesmart.TradeSmartStream, rec *recorder) {
	t.Helper()
	acks := len(rec.of("pk"))
	if err := s.SubscribePositions(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the barrier's pk", func() bool { return len(rec.of("pk")) == acks+1 })
}

func key(t *testing.T, s string) tradesmart.ScripKey {
	t.Helper()
	k, err := tradesmart.ParseScripKey(s)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// orderUpdates returns the (status, report type) of every om received.
func orderUpdates(r *recorder) []string {
	var out []string
	for _, m := range r.of("om") {
		u := m.(*tradesmart.OrderUpdate)
		status, report := "", ""
		if u.Status != nil {
			status = string(*u.Status)
		}
		if u.Reporttype != nil {
			report = *u.Reporttype
		}
		out = append(out, status+"/"+report)
	}
	return out
}

func TestStreamOrderAndPositionUpdatesAfterEveryChange(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	rec := &recorder{}
	s := startStream(t, b, rec)
	ctx := context.Background()
	if err := s.SubscribeOrders(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.SubscribePositions(ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the position subscription ack", func() bool { return len(rec.of("pk")) == 1 })
	// The order subscription has no acknowledgement (documented): pk is the only message so far.
	if got := rec.types(); len(got) != 1 || got[0] != "pk" {
		t.Fatalf("messages after subscribing = %v, want only [pk]", got)
	}

	if err := b.SetDefaultPlace("pending"); err != nil {
		t.Fatal(err)
	}
	id := place(t, c, buy(10, "101.50"))
	waitUntil(t, "the NewAck om", func() bool { return len(rec.of("om")) == 1 })
	if err := b.Accept(id); err != nil {
		t.Fatal(err)
	}
	if err := b.Fill(id, dec("101.50"), 4); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the fill's pm", func() bool { return len(rec.of("pm")) == 1 })
	if _, err := c.ModifyOrder(ctx, id, tradesmart.ModifyOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", OrderType: tradesmart.OrderTypeLimit,
		Product: tradesmart.ProductCNC, Quantity: 10, Price: tradesmart.PriceText("101.00"),
	}); err != nil {
		t.Fatalf("ModifyOrder: %v", err)
	}
	if _, err := c.CancelOrder(ctx, id); err != nil {
		t.Fatalf("CancelOrder: %v", err)
	}
	want := []string{"PENDING/NewAck", "OPEN/New", "OPEN/Fill", "OPEN/Replaced", "CANCELED/Canceled"}
	waitUntil(t, "every om", func() bool { return len(rec.of("om")) == len(want) })
	if got := orderUpdates(rec); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("order updates = %v, want %v", got, want)
	}
	fill := rec.of("om")[2].(*tradesmart.OrderUpdate)
	if fill.OrderID == nil || *fill.OrderID != id || fill.Flqty == nil || *fill.Flqty != 4 ||
		fill.Flprc == nil || !fill.Flprc.Equal(dec("101.50")) || fill.FilledQuantity == nil || *fill.FilledQuantity != 4 {
		t.Errorf("fill om = %+v, want order %s, 4 filled at 101.50", fill, id)
	}
	pm := rec.of("pm")[0].(*tradesmart.PositionUpdate)
	if pm.Tradingsymbol == nil || *pm.Tradingsymbol != "TESTCO-EQ" || pm.Daybuyqty == nil || *pm.Daybuyqty != 4 {
		t.Errorf("pm = %+v, want TESTCO-EQ with 4 bought", pm)
	}
	if got := len(rec.of("pm")); got != 1 {
		t.Errorf("pm count = %d, want 1 (only a fill moves a position)", got)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.errs) > 0 {
		t.Errorf("stream errors: %v", rec.errs)
	}
}

func TestStreamOrderUpdatesStopAfterUnsubscribe(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	rec := &recorder{}
	s := startStream(t, b, rec)
	ctx := context.Background()
	if err := s.SubscribeOrders(ctx); err != nil {
		t.Fatal(err)
	}
	barrier(t, s, rec) // "o" has no ack: without this the order can reach the broker first (no om at all)
	place(t, c, buy(1, "100"))
	waitUntil(t, "the om", func() bool { return len(rec.of("om")) == 2 })
	if err := s.UnsubscribeOrders(ctx); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the uok", func() bool { return len(rec.of("uok")) == 1 })
	place(t, c, buy(1, "100"))
	// A touchline subscription afterwards is a sync point: its ack comes after any om the order made.
	if err := s.SubscribeTouchline(ctx, key(t, "NSE|22")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the tk", func() bool { return len(rec.of("tk")) == 1 })
	if got := len(rec.of("om")); got != 2 {
		t.Errorf("om count = %d, want 2 (none after UnsubscribeOrders)", got)
	}
}

func TestStreamTickPushesTouchlineAndDepth(t *testing.T) {
	b := newBroker(t)
	if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "23", Symbol: "OTHER-EQ"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetQuote("NSE", "22", map[string]any{"last_price": "101.50"}); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	s := startStream(t, b, rec)
	ctx := context.Background()
	if err := s.SubscribeTouchline(ctx, key(t, "NSE|22")); err != nil {
		t.Fatal(err)
	}
	if err := s.SubscribeDepth(ctx, key(t, "NSE|22")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "tk and dk", func() bool { return len(rec.of("tk")) == 1 && len(rec.of("dk")) == 1 })
	ack := rec.of("tk")[0].(*tradesmart.TouchlineAck)
	if ack.LastPrice == nil || !ack.LastPrice.Equal(dec("101.50")) || ack.Tradingsymbol == nil ||
		*ack.Tradingsymbol != "TESTCO-EQ" {
		t.Errorf("tk = %+v, want TESTCO-EQ at 101.50", ack)
	}

	if err := b.Tick("NSE", "23", map[string]any{"last_price": "55"}); err != nil { // nobody subscribed
		t.Fatal(err)
	}
	if err := b.Tick("NSE", "22", map[string]any{"last_price": "102.25", "bid": "102.20"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "tf and df", func() bool { return len(rec.of("tf")) == 1 && len(rec.of("df")) == 1 })
	feed := rec.of("tf")[0].(*tradesmart.TouchlineFeed)
	if feed.Token == nil || *feed.Token != "22" || feed.LastPrice == nil || !feed.LastPrice.Equal(dec("102.25")) {
		t.Errorf("tf = %+v, want token 22 at 102.25", feed)
	}
	depth := rec.of("df")[0].(*tradesmart.DepthFeed)
	if depth.LastPrice == nil || !depth.LastPrice.Equal(dec("102.25")) {
		t.Errorf("df = %+v, want 102.25", depth)
	}
	snap, err := s.Snapshot("NSE|22")
	if err != nil || snap["lp"] != "102.25" {
		t.Errorf("Snapshot = %v, %v; want lp 102.25", snap, err)
	}
	// The tick also changed the quote REST serves.
	c := newClient(t, b, nil)
	q, err := c.Quote(ctx, tradesmart.ExchangeNSE, "22")
	if err != nil || q.LastPrice == nil || !q.LastPrice.Equal(dec("102.25")) {
		t.Errorf("Quote after Tick = %+v, %v; want 102.25", q, err)
	}

	if err := s.UnsubscribeTouchline(ctx, key(t, "NSE|22")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the uk", func() bool { return len(rec.of("uk")) == 1 })
	if err := b.Tick("NSE", "22", map[string]any{"last_price": "103"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the second df", func() bool { return len(rec.of("df")) == 2 })
	if got := len(rec.of("tf")); got != 1 {
		t.Errorf("tf count = %d, want 1 (none after UnsubscribeTouchline)", got)
	}
}

func TestStreamTickRefusesBadFields(t *testing.T) {
	b := newBroker(t)
	for name, fields := range map[string]map[string]any{
		"unknown":    {"last_prize": "1"},
		"not number": {"last_price": "abc"},
	} {
		if err := b.Tick("NSE", "22", fields); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: Tick error = %v, want ErrInvalidInput", name, err)
		}
	}
}

func TestStreamDropMakesTheClientReconnectAndResubscribe(t *testing.T) {
	b := newBroker(t)
	if err := b.SetQuote("NSE", "22", map[string]any{"last_price": "101.50"}); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	s := startStream(t, b, rec)
	if err := s.SubscribeTouchline(context.Background(), key(t, "NSE|22")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the tk", func() bool { return len(rec.of("tk")) == 1 })
	started := time.Now()
	b.DropStream()
	waitUntil(t, "the reconnect", func() bool { return s.ReconnectCount() == 1 })
	if elapsed := time.Since(started); elapsed > waitTimeout {
		t.Errorf("reconnect took %v", elapsed)
	}
	waitUntil(t, "the resubscription's tk", func() bool { return len(rec.of("tk")) == 2 })
	if s.State() != tradesmart.StreamStateConnected {
		t.Errorf("state = %s, want CONNECTED", s.State())
	}
}

func TestStreamRefusedLoginIsAnAuthenticationError(t *testing.T) {
	b := newBroker(t)
	b.RefuseStreamLogin()
	s, err := b.Stream(nil)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Start(context.Background())
	var auth *tradesmart.AuthenticationError
	if !errors.As(err, &auth) || !strings.Contains(err.Error(), "s=Not_Ok") {
		t.Fatalf("Start error = %v (%T), want *AuthenticationError naming s=Not_Ok", err, err)
	}
	if s.State() != tradesmart.StreamStateClosed {
		t.Errorf("state = %s, want CLOSED", s.State())
	}
	// Only the next connect is refused.
	next := startStream(t, b, nil)
	if next.State() != tradesmart.StreamStateConnected {
		t.Errorf("next stream state = %s, want CONNECTED", next.State())
	}
}

func TestStreamSilenceIsDetectedThenResumeRecovers(t *testing.T) {
	b := newBroker(t)
	b.SilenceStream()
	s := startStream(t, b, nil)
	started := time.Now()
	waitUntil(t, "the silence to be detected", func() bool { return s.ReconnectCount() >= 1 })
	if elapsed := time.Since(started); elapsed > 4*time.Second { // 2 x the 0.5 s heartbeat, with slack
		t.Errorf("silence detected after %v", elapsed)
	}
	if got := s.HeartbeatAcks(); got != 0 {
		t.Errorf("heartbeat acks while silenced = %d, want 0", got)
	}
	b.ResumeStream()
	waitUntil(t, "a heartbeat ack", func() bool { return s.HeartbeatAcks() >= 1 })
	waitUntil(t, "CONNECTED", func() bool { return s.State() == tradesmart.StreamStateConnected })
}

func TestStreamLiveChainOpensByTheCommonNameOnBFOAndRecentres(t *testing.T) {
	b := newBroker(t)
	expiry := time.Now().In(ist).AddDate(0, 0, 30)
	expiry = time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, time.UTC)
	date := strings.ToUpper(expiry.Format("06Jan"))
	for _, strike := range []int{84000, 84100, 84200, 84300} {
		for _, kind := range []string{"CE", "PE"} {
			strikeDec := dec(fmt.Sprint(strike))
			if err := b.AddInstrument(Instrument{
				Exchange: "BFO", Token: fmt.Sprintf("%d%s", strike, map[string]string{"CE": "1", "PE": "2"}[kind]),
				Symbol: fmt.Sprintf("SENSEX%s%d%s", date, strike, kind), Kind: "OPTIDX", Expiry: expiry,
				Strike: &strikeDec, OptionType: kind, Underlying: "BSXOPT", LotSize: 20,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := startStream(t, b, nil)
	chain, err := s.OptionChain(context.Background(), tradesmart.ExchangeBFO, " sensex ", &tradesmart.OptionChainOptions{
		Expiry: tradesmart.Date(expiry.Year(), expiry.Month(), expiry.Day()), Strike: tradesmart.PriceInt(84000), Count: 1,
	})
	if err != nil {
		t.Fatalf("OptionChain: %v", err)
	}
	t.Cleanup(func() { _ = chain.Close() })
	if got := chain.Symbol(); got != "sensex" { // as passed, trimmed: never the code found for it
		t.Errorf("symbol = %q, want sensex", got)
	}
	if got := fmt.Sprint(chain.Strikes()); got != "[84000 84100]" {
		t.Errorf("strikes = %s, want [84000 84100]", got)
	}
	if err := chain.Recenter(context.Background(), tradesmart.PriceInt(84200)); err != nil {
		t.Fatalf("Recenter: %v", err)
	}
	if got := fmt.Sprint(chain.Strikes()); got != "[84200 84300]" {
		t.Errorf("strikes after Recenter = %s, want [84200 84300]", got)
	}
	if got := chain.Snapshot().Tradingsymbol; got != "sensex" {
		t.Errorf("snapshot tradingsymbol = %q, want sensex", got)
	}
}

func TestStreamLiveOptionChainGetsRowsAndTicks(t *testing.T) {
	b := newBroker(t)
	expiry := time.Now().In(ist).AddDate(0, 0, 30)
	expiry = time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, time.UTC)
	for _, strike := range []int{24900, 24950, 25000, 25050, 25100} {
		for _, kind := range []string{"CE", "PE"} {
			strikeDec := dec(fmt.Sprint(strike))
			if err := b.AddInstrument(Instrument{
				Exchange: "NFO", Token: fmt.Sprintf("%d%s", strike, map[string]string{"CE": "1", "PE": "2"}[kind]),
				Symbol: fmt.Sprintf("NIFTY%d%s", strike, kind), Kind: "OPTIDX", Expiry: expiry,
				Strike: &strikeDec, OptionType: kind, Underlying: "NIFTY", LotSize: 75,
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "26000", Symbol: "Nifty 50", Kind: "INDEX"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetQuote("NFO", "250001", map[string]any{"last_price": "120.5"}); err != nil {
		t.Fatal(err)
	}
	updates := make(chan analytics.ChainRow, 64)
	s := startStream(t, b, nil)
	chain, err := s.OptionChain(context.Background(), tradesmart.ExchangeNFO, "NIFTY", &tradesmart.OptionChainOptions{
		Expiry: tradesmart.Date(expiry.Year(), expiry.Month(), expiry.Day()), Strike: tradesmart.PriceInt(25000),
		Count: 2, Underlying: "NSE|26000",
		OnUpdate: func(_ *tradesmart.LiveOptionChain, row *analytics.ChainRow) { updates <- *row },
	})
	if err != nil {
		t.Fatalf("OptionChain: %v", err)
	}
	t.Cleanup(func() { _ = chain.Close() })
	if got := len(chain.Strikes()); got != 4 { // count 2: the contract window of 4 strikes (as in Python)
		t.Errorf("strikes = %v, want 24950 to 25100", chain.Strikes())
	}
	if got := len(chain.Rows()); got != 8 {
		t.Errorf("rows = %d, want 8", got)
	}
	ceAt := func(strike string) *analytics.ChainRow {
		for _, row := range chain.Rows() {
			if row.OptionType == "CE" && row.Strike.Equal(dec(strike)) {
				return &row
			}
		}
		return nil
	}
	waitUntil(t, "the subscription ack's price", func() bool {
		row := ceAt("25000")
		return row != nil && row.LastPrice != nil && row.LastPrice.Equal(dec("120.5"))
	})
	if err := b.Tick("NFO", "250001", map[string]any{"last_price": "125.75", "oi": "1500"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the tick in the chain", func() bool {
		row := ceAt("25000")
		return row != nil && row.LastPrice != nil && row.LastPrice.Equal(dec("125.75"))
	})
	deadline := time.After(waitTimeout)
	for {
		select {
		case row := <-updates:
			if row.Token == "250001" && row.LastPrice != nil && row.LastPrice.Equal(dec("125.75")) {
				return
			}
		case <-deadline:
			t.Fatal("OnUpdate never saw the tick")
		}
	}
}

// ---- lifecycle: Close with a stream connected, a broker in a sub-test, two brokers at once ----

func TestLifecycleCloseWithAConnectedStream(t *testing.T) {
	checkNoLeaks(t)
	b, err := NewOfflineBroker("")
	if err != nil {
		t.Fatal(err)
	}
	dir := b.InstrumentsDir()
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("InstrumentsDir %q: %v", dir, err)
	}
	if dir != b.Config().InstrumentsDir {
		t.Errorf("InstrumentsDir = %q, Config().InstrumentsDir = %q", dir, b.Config().InstrumentsDir)
	}
	if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		t.Fatal(err)
	}
	c, err := b.Client(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Instruments(context.Background(), tradesmart.ExchangeNSE, nil); err != nil { // fills the folder
		t.Fatalf("Instruments: %v", err)
	}
	rec := &recorder{}
	s, err := b.Stream(&tradesmart.StreamOptions{OnMessage: rec.add})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := s.SubscribeTouchline(context.Background(), key(t, "NSE|22")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the tk", func() bool { return len(rec.of("tk")) == 1 })

	started := time.Now()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Errorf("Close took %v, want under 5 s", elapsed)
	}
	if s.State() != tradesmart.StreamStateClosed {
		t.Errorf("stream state after Close = %s, want CLOSED", s.State())
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("InstrumentsDir after Close: %v, want it gone", err)
	}
	if err := b.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, err := b.Stream(nil); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Stream after Close: %v, want ErrInvalidInput", err)
	}
	if err := b.Tick("NSE", "22", map[string]any{"last_price": "1"}); err != nil {
		t.Errorf("Tick after Close: %v, want nil (nobody to tell)", err)
	}
	b.DropStream() // no-ops after Close
	b.RefuseStreamLogin()
	b.SilenceStream()
	b.ResumeStream()
}

func TestLifecycleStreamRefusesAnotherBrokersURLs(t *testing.T) {
	b := newBroker(t)
	cfg := b.Config()
	cfg.WsURL = "ws://127.0.0.1:1/NorenWSAPI/"
	if _, err := b.Stream(&tradesmart.StreamOptions{Config: cfg}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Stream with another WsURL: %v, want ErrInvalidInput", err)
	}
	cfg = b.Config()
	cfg.HeartbeatInterval = time.Second
	s, err := b.Stream(&tradesmart.StreamOptions{Config: cfg})
	if err != nil {
		t.Fatalf("Stream with a changed heartbeat: %v", err)
	}
	_ = s.Close()
}

func TestLifecycleForTestBrokerInASubtestCleansUp(t *testing.T) {
	checkNoLeaks(t)
	var dir string
	var s *tradesmart.TradeSmartStream
	t.Run("sub", func(t *testing.T) {
		b := NewOfflineBrokerForTest(t, "")
		dir = b.InstrumentsDir()
		var err error
		if s, err = b.Stream(nil); err != nil {
			t.Fatal(err)
		}
		if err := s.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.SubscribeOrders(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
	if s == nil || s.State() != tradesmart.StreamStateClosed {
		t.Errorf("stream after the sub-test = %v, want CLOSED", s)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("InstrumentsDir after the sub-test: %v, want it gone", err)
	}
}

func TestLifecycleTwoBrokersInParallelShareNothing(t *testing.T) {
	checkNoLeaks(t)
	var mu sync.Mutex
	urls, dirs := map[string]string{}, map[string]string{}
	t.Run("group", func(t *testing.T) {
		for _, name := range []string{"a", "b"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				b := NewOfflineBrokerForTest(t, "")
				if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
					t.Fatal(err)
				}
				mu.Lock()
				urls[name], dirs[name] = b.Config().BaseURL, b.InstrumentsDir()
				mu.Unlock()
				c := newClient(t, b, nil)
				s := startStream(t, b, nil)
				if err := s.SubscribeOrders(context.Background()); err != nil {
					t.Fatal(err)
				}
				var wg sync.WaitGroup
				for range 5 {
					wg.Go(func() {
						p := buy(1, "100")
						p.Tag = "broker-" + name
						if _, err := c.PlaceOrder(context.Background(), p); err != nil {
							t.Errorf("PlaceOrder: %v", err)
						}
					})
				}
				wg.Wait()
				orders := b.Orders()
				if len(orders) != 5 {
					t.Errorf("broker %s holds %d orders, want 5", name, len(orders))
				}
				for _, o := range orders {
					if o.Payload["remarks"] != "broker-"+name {
						t.Errorf("broker %s holds an order tagged %v", name, o.Payload["remarks"])
					}
				}
			})
		}
	})
	if urls["a"] == "" || urls["a"] == urls["b"] {
		t.Errorf("base URLs = %v, want two different ports", urls)
	}
	if dirs["a"] == "" || dirs["a"] == dirs["b"] {
		t.Errorf("folders = %v, want two different folders", dirs)
	}
	for _, dir := range dirs {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("folder %s after the sub-tests: %v, want it gone", dir, err)
		}
	}
}

func TestLifecycleLeakCheckerSeesAnUnclosedBroker(t *testing.T) {
	before := goroutineStacks()
	b, err := NewOfflineBroker("")
	if err != nil {
		t.Fatal(err)
	}
	if leaked := newSDKGoroutines(before, goroutineStacks()); len(leaked) == 0 {
		t.Error("the leak checker does not see the goroutines of a broker never closed")
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the broker's goroutines to end", func() bool {
		return len(newSDKGoroutines(before, goroutineStacks())) == 0
	})
}
