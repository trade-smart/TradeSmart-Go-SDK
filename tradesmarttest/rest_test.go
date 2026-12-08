package tradesmarttest

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// newBroker is a broker for one test, checked for left goroutines after it is closed.
func newBroker(t *testing.T) *OfflineBroker {
	t.Helper()
	checkNoLeaks(t)
	b := NewOfflineBrokerForTest(t, "")
	if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		t.Fatal(err)
	}
	return b
}

// newClient is a client of b, changed by change first (when not nil), closed when the test ends.
func newClient(t *testing.T, b *OfflineBroker, change func(*tradesmart.ClientConfig)) *tradesmart.TradeSmart {
	t.Helper()
	var cfg *tradesmart.ClientConfig
	if change != nil {
		cfg = b.Config()
		change(cfg)
	}
	c, err := b.Client(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func buy(qty int64, price string) tradesmart.PlaceOrderParams {
	return tradesmart.PlaceOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: qty,
		TransactionType: tradesmart.TransactionTypeBuy, Product: tradesmart.ProductCNC,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText(price), Tag: "offline-test",
	}
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func place(t *testing.T, c *tradesmart.TradeSmart, p tradesmart.PlaceOrderParams) string {
	t.Helper()
	id, err := c.PlaceOrder(context.Background(), p)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}
	return id
}

func bookRow(t *testing.T, c *tradesmart.TradeSmart, id string) tradesmart.Order {
	t.Helper()
	rows, err := c.Orders(context.Background())
	if err != nil {
		t.Fatalf("Orders: %v", err)
	}
	for _, row := range rows {
		if row.OrderID != nil && *row.OrderID == id {
			return row
		}
	}
	t.Fatalf("order %s is not in the order book", id)
	return tradesmart.Order{}
}

func status(t *testing.T, c *tradesmart.TradeSmart, id string) tradesmart.OrderStatus {
	t.Helper()
	row := bookRow(t, c, id)
	if row.Status == nil {
		t.Fatalf("order %s has no status", id)
	}
	return *row.Status
}

func wantEmsg(t *testing.T, err error, emsg string) {
	t.Helper()
	var rejected *tradesmart.OrderRejectedError
	if !errors.As(err, &rejected) {
		t.Fatalf("err = %v (%T), want *OrderRejectedError %q", err, err, emsg)
	}
	if rejected.Emsg != emsg {
		t.Errorf("emsg = %q, want %q", rejected.Emsg, emsg)
	}
}

func requestsTo(b *OfflineBroker, endpoint string) []OfflineRequest {
	var out []OfflineRequest
	for _, r := range b.Requests() {
		if r.Endpoint == endpoint {
			out = append(out, r)
		}
	}
	return out
}

// ---- login ----

func TestClientTokenIsTextWithNoExpiry(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	if c.ClientID() != "OFFLINE01" || b.ClientID() != "OFFLINE01" {
		t.Errorf("client id = %q / %q, want OFFLINE01", c.ClientID(), b.ClientID())
	}
	user, err := c.Profile(context.Background())
	if err != nil {
		t.Fatalf("Profile: %v", err)
	}
	if user.UserID == nil || *user.UserID != "OFFLINE01" {
		t.Errorf("uid = %v", user.UserID)
	}
	// A deliberate Go deviation from contract section 16 (a synthetic login valid for 24 hours): the public API
	// cannot build a token with an explicit expiry, so the broker sets its synthetic token as text, which the
	// client never expires; an offline token that never expires cannot fail at 06:00 IST either. AccessToken()
	// is therefore nil, and Token() gives the text (for a stream).
	if b.Token() == "" || !strings.HasPrefix(b.Token(), "offline-token-") {
		t.Error("Token() is not the synthetic token")
	}
	if c.AccessToken() != nil {
		t.Error("the synthetic login is an AccessToken with an expiry, want a token set as text")
	}
	if !c.Config().CheckTokenExpiry {
		t.Error("the broker's configuration turns the expiry check off")
	}
}

func TestGenAcsTokLoginHasThe0600Expiry(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	token, err := c.GenerateSession(context.Background(), "offline-auth-code")
	if err != nil {
		t.Fatalf("GenerateSession: %v", err)
	}
	at := token.ExpiresAt().In(ist)
	if at.Hour() != 6 || at.Minute() != 0 || at.Second() != 0 {
		t.Errorf("expiry %v, want 06:00 IST", at)
	}
	if left := time.Until(at); left <= 0 || left > 24*time.Hour {
		t.Errorf("expiry in %v, want the next 06:00 IST", left)
	}
	got := requestsTo(b, "GenAcsTok")
	if len(got) != 1 {
		t.Fatalf("%d GenAcsTok requests, want 1", len(got))
	}
	if got[0].Payload["checksum"] != "***" || got[0].Payload["code"] != "***" {
		t.Errorf("GenAcsTok recorded with secrets: %v", got[0].Payload)
	}
	for _, r := range b.Requests() {
		for _, v := range r.Payload {
			if s, ok := v.(string); ok && strings.Contains(s, "offline-auth-code") {
				t.Errorf("%s records the auth code", r.Endpoint)
			}
		}
	}
}

func TestClientRefusesAConfigurationPointingElsewhere(t *testing.T) {
	b := newBroker(t)
	cfg := b.Config()
	cfg.BaseURL = "https://example.invalid/NorenWClientAPIv2"
	if _, err := b.Client(cfg); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("err = %v, want ErrInvalidInput", err)
	}
	if first, second := b.Config(), b.Config(); first == second {
		t.Error("Config returns the same pointer twice, want a fresh copy")
	}
	u, err := url.Parse(b.Config().BaseURL)
	if err != nil || u.Hostname() != "127.0.0.1" {
		t.Errorf("BaseURL %q is not on 127.0.0.1", b.Config().BaseURL)
	}
}

// ---- orders ----

func TestOrderLifecycleThroughTheRealClient(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	if err := b.SetDefaultPlace("pending"); err != nil {
		t.Fatal(err)
	}
	id := place(t, c, buy(10, "100"))
	if got := status(t, c, id); got != tradesmart.OrderStatusPending {
		t.Fatalf("status = %s, want PENDING", got)
	}
	if err := b.Accept(id); err != nil {
		t.Fatal(err)
	}
	if got := status(t, c, id); got != tradesmart.OrderStatusOpen {
		t.Fatalf("status = %s, want OPEN", got)
	}
	if err := b.Fill(id, dec("100"), 4); err != nil {
		t.Fatal(err)
	}
	row := bookRow(t, c, id)
	if *row.Status != tradesmart.OrderStatusOpen || *row.FilledQuantity != 4 {
		t.Errorf("after a partial fill: %s, filled %d", *row.Status, *row.FilledQuantity)
	}
	if err := b.Fill(id, dec("102"), 0); err != nil {
		t.Fatal(err)
	}
	row = bookRow(t, c, id)
	if *row.Status != tradesmart.OrderStatusComplete || *row.FilledQuantity != 10 || !row.AveragePrice.Equal(dec("101.2")) {
		t.Errorf("after the last fill: %s, filled %d, avg %s", *row.Status, *row.FilledQuantity, row.AveragePrice)
	}
	if err := b.Fill(id, dec("102"), 1); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("a fill of a complete order: %v, want ErrInvalidInput", err)
	}

	history, err := c.OrderHistory(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var reports []string
	for _, h := range history {
		reports = append(reports, *h.Rpt+"/"+string(*h.Status))
	}
	want := "Fill/COMPLETE Fill/OPEN New/OPEN NewAck/PENDING"
	if strings.Join(reports, " ") != want {
		t.Errorf("history (newest first) = %q, want %q", reports, want)
	}

	trades, err := c.Trades(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 2 || *trades[0].Flqty != 4 || !trades[1].Flprc.Equal(dec("102")) {
		t.Errorf("trades = %d rows", len(trades))
	}
	positions, err := c.Positions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(positions) != 1 || *positions[0].NetQuantity != 10 || !positions[0].Netavgprc.Equal(dec("101.2")) {
		t.Errorf("positions = %+v", positions)
	}

	orders := b.Orders()
	if len(orders) != 1 || orders[0].Status != "COMPLETE" || orders[0].FilledQuantity != 10 ||
		!orders[0].AveragePrice.Equal(dec("101.2")) || orders[0].Price == nil || !orders[0].Price.Equal(dec("100")) {
		t.Errorf("Orders() = %+v", orders)
	}
	if len(orders[0].History) != 4 {
		t.Errorf("Orders() history has %d rows, want 4", len(orders[0].History))
	}
}

func TestStopOrderTriggerCancelAndReject(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	stop := buy(1, "101")
	stop.OrderType, stop.TriggerPrice = tradesmart.OrderTypeSL, tradesmart.PriceText("100")
	id := place(t, c, stop)
	if got := status(t, c, id); got != tradesmart.OrderStatusTriggerPending {
		t.Fatalf("status = %s, want TRIGGER_PENDING", got)
	}
	if err := b.Trigger(id); err != nil {
		t.Fatal(err)
	}
	if got := status(t, c, id); got != tradesmart.OrderStatusOpen {
		t.Fatalf("status = %s, want OPEN", got)
	}
	if err := b.Cancel(id); err != nil {
		t.Fatal(err)
	}
	if got := status(t, c, id); got != tradesmart.OrderStatusCanceled {
		t.Fatalf("status = %s, want CANCELED", got)
	}
	if err := b.Trigger(id); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("trigger of a cancelled order: %v", err)
	}

	other := place(t, c, buy(1, "100"))
	if err := b.Reject(other, "RMS:Margin Exceeds"); err != nil {
		t.Fatal(err)
	}
	row := bookRow(t, c, other)
	if *row.Status != tradesmart.OrderStatusRejected || *row.RejectReason != "RMS:Margin Exceeds" {
		t.Errorf("rejected row: %s %q", *row.Status, *row.RejectReason)
	}

	if err := b.SetDefaultPlace("reject"); err != nil {
		t.Fatal(err)
	}
	third := place(t, c, buy(1, "100"))
	if row := bookRow(t, c, third); *row.Status != tradesmart.OrderStatusRejected ||
		*row.RejectReason != b.DefaultRejectMessage() {
		t.Errorf("default reject: %s %q", *row.Status, *row.RejectReason)
	}
	if err := b.SetDefaultPlace("filled"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("SetDefaultPlace(filled) = %v", err)
	}
	if err := b.SetDefaultRejectMessage("RMS:Blocked"); err != nil || b.DefaultRejectMessage() != "RMS:Blocked" {
		t.Errorf("SetDefaultRejectMessage: %v, %q", err, b.DefaultRejectMessage())
	}
	if err := b.Accept("nope"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Accept(unknown) = %v", err)
	}
}

func TestModifyCancelExitAndTheirRefusals(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	id := place(t, c, buy(5, "100"))
	got, err := c.ModifyOrder(ctx, id, tradesmart.ModifyOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 6, Product: tradesmart.ProductCNC,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText("99.5"),
	})
	if err != nil || got != id {
		t.Fatalf("ModifyOrder = %q, %v", got, err)
	}
	if row := bookRow(t, c, id); *row.Quantity != 6 || !row.Price.Equal(dec("99.5")) {
		t.Errorf("modified row: qty %d price %s", *row.Quantity, row.Price)
	}
	if got, err := c.CancelOrder(ctx, id); err != nil || got != id {
		t.Fatalf("CancelOrder = %q, %v", got, err)
	}
	_, err = c.ModifyOrder(ctx, id, tradesmart.ModifyOrderParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 6, Product: tradesmart.ProductCNC,
		OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText("99"),
	})
	wantEmsg(t, err, "order is not open to modify")
	_, err = c.CancelOrder(ctx, id)
	wantEmsg(t, err, "order is not open to cancel")
	_, err = c.CancelOrder(ctx, "26010100009999")
	wantEmsg(t, err, "Order not found to Cancel")
	_, err = c.ExitOrder(ctx, "26010100009999", tradesmart.ProductCO)
	wantEmsg(t, err, "Order not found to Exit")
	_, err = c.ExitOrder(ctx, id, tradesmart.ProductCO)
	wantEmsg(t, err, "order is not a cover or bracket order")
}

func TestOrderRateLimitStillApplies(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	start := time.Now()
	for range 11 {
		place(t, c, buy(1, "100"))
	}
	if elapsed := time.Since(start); elapsed < 500*time.Millisecond {
		t.Errorf("11 orders took %v, want the 11th to wait for the next second", elapsed)
	}

	b2 := NewOfflineBrokerForTest(t, "OFFLINE02")
	raise := newClient(t, b2, func(cfg *tradesmart.ClientConfig) { cfg.RateLimitMode = tradesmart.RateLimitRaise })
	var limited *tradesmart.RateLimitError
	for i := range 11 {
		_, err := raise.PlaceOrder(context.Background(), buy(1, "100"))
		if i < 10 && err != nil {
			t.Fatalf("order %d: %v", i+1, err)
		}
		if i == 10 && !errors.As(err, &limited) {
			t.Fatalf("the 11th order: %v, want *RateLimitError", err)
		}
	}
	if n := len(requestsTo(b2, "PlaceOrder")); n != 10 {
		t.Errorf("the broker saw %d orders, want 10", n)
	}
}

// ---- GTT and OCO ----

func gttParams(alert tradesmart.GttAlertType) tradesmart.PlaceGttParams {
	return tradesmart.PlaceGttParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", AlertType: alert,
		TriggerValue: tradesmart.PriceText("95"), Quantity: 2, TransactionType: tradesmart.TransactionTypeBuy,
		Product: tradesmart.ProductCNC, OrderType: tradesmart.OrderTypeLimit, Price: tradesmart.PriceText("95.5"),
		Tag: "offline-gtt",
	}
}

func modifyGttParams(alert tradesmart.GttAlertType) tradesmart.ModifyGttParams {
	p := tradesmart.ModifyGttParams(gttParams(alert))
	p.Validity, p.AlertValidity = tradesmart.ValidityDay, tradesmart.GttValidityGTT
	return p
}

func TestGttPlaceModifyTriggerCancel(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	if _, err := c.PendingGtts(ctx); err != nil {
		t.Fatalf("PendingGtts with none: %v", err)
	}
	alert, err := c.PlaceGtt(ctx, gttParams(tradesmart.GttAlertTypeLTPBelow))
	if err != nil {
		t.Fatalf("PlaceGtt: %v", err)
	}
	if _, err := c.ModifyGtt(ctx, alert, modifyGttParams(tradesmart.GttAlertTypeLTPAbove)); err != nil {
		wantEmsg(t, err, "ai_t cannot be modified")
	} else {
		t.Fatal("a modify that changes ai_t was accepted")
	}
	if got, err := c.ModifyGtt(ctx, alert, modifyGttParams(tradesmart.GttAlertTypeLTPBelow)); err != nil || got != alert {
		t.Fatalf("ModifyGtt = %q, %v", got, err)
	}
	_, err = c.ModifyGtt(ctx, "26010100009999", modifyGttParams(tradesmart.GttAlertTypeLTPBelow))
	wantEmsg(t, err, "GTT not found to Modify")
	pending, err := c.PendingGtts(ctx)
	if err != nil || len(pending) != 1 || *pending[0].AlertID != alert || *pending[0].Quantity != 2 || pending[0].IsOco() {
		t.Fatalf("PendingGtts = %+v, %v", pending, err)
	}

	orderID, err := b.TriggerGtt(alert)
	if err != nil {
		t.Fatalf("TriggerGtt: %v", err)
	}
	row := bookRow(t, c, orderID)
	if v, _ := row.Raw.Get("add_ord_id"); v != alert {
		t.Errorf("add_ord_id = %v, want %s", v, alert)
	}
	if *row.Quantity != 2 || !row.Price.Equal(dec("95.5")) {
		t.Errorf("the GTT's order: qty %d price %s", *row.Quantity, row.Price)
	}
	triggered, err := c.TriggeredGtts(ctx)
	if err != nil || len(triggered) != 1 || *triggered[0].AlertID != alert || triggered[0].Norentm == nil {
		t.Fatalf("TriggeredGtts = %+v, %v", triggered, err)
	}
	if _, err := b.TriggerGtt(alert); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("a second trigger: %v", err)
	}
	_, err = c.CancelGtt(ctx, alert)
	wantEmsg(t, err, "GTT not found to Cancel")

	second, err := c.PlaceGtt(ctx, gttParams(tradesmart.GttAlertTypeLTPBelow))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := c.CancelGtt(ctx, second); err != nil || got != second {
		t.Fatalf("CancelGtt = %q, %v", got, err)
	}
	types, err := c.GttAlertTypes(ctx)
	if err != nil || strings.Join(types, ",") != "ATP,LTP" {
		t.Errorf("GttAlertTypes = %q, %v", types, err)
	}
}

func ocoParams() tradesmart.PlaceOcoParams {
	return tradesmart.PlaceOcoParams{
		Exchange: tradesmart.ExchangeNSE, Tradingsymbol: "TESTCO-EQ", TransactionType: tradesmart.TransactionTypeSell,
		Quantity: 3, Product: tradesmart.ProductCNC, Tag: "offline-oco",
		StopLoss: tradesmart.OcoLeg{TriggerValue: tradesmart.PriceText("90"), Price: tradesmart.PriceText("89.5")},
		Target:   tradesmart.OcoLeg{TriggerValue: tradesmart.PriceText("120"), Price: tradesmart.PriceText("119.5")},
	}
}

func TestOcoPlaceModifyCancelAndRows(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	alert, err := c.PlaceOco(ctx, ocoParams())
	if err != nil {
		t.Fatalf("PlaceOco: %v", err)
	}
	pending, err := c.PendingGtts(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatalf("PendingGtts = %+v, %v", pending, err)
	}
	row := pending[0]
	if !row.IsOco() || *row.AlertID != alert {
		t.Fatalf("the OCO row is not an OCO: %+v", row)
	}
	if sl := row.StopLoss(); sl == nil || !sl.TriggerValue.Equal(dec("90")) || !sl.Leg.Price.Equal(dec("89.5")) {
		t.Errorf("StopLoss = %+v", sl)
	}
	if tg := row.Target(); tg == nil || !tg.TriggerValue.Equal(dec("120")) || *tg.Leg.Quantity != 3 {
		t.Errorf("Target = %+v", tg)
	}

	modify := tradesmart.ModifyOcoParams(ocoParams())
	modify.Validity, modify.AlertValidity = tradesmart.ValidityDay, tradesmart.GttValidityGTT
	modify.Target.TriggerValue = tradesmart.PriceText("125")
	if got, err := c.ModifyOco(ctx, alert, modify); err != nil || got != alert {
		t.Fatalf("ModifyOco = %q, %v", got, err)
	}
	pending, _ = c.PendingGtts(ctx)
	if tg := pending[0].Target(); tg == nil || !tg.TriggerValue.Equal(dec("125")) {
		t.Errorf("Target after the modify = %+v", tg)
	}

	_, err = b.TriggerGtt(alert)
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "OCO alerts are never triggered") {
		t.Errorf("TriggerGtt on an OCO = %v", err)
	}
	_, err = c.CancelGtt(ctx, alert)
	wantEmsg(t, err, "GTT not found to Cancel")

	if got, err := c.CancelOco(ctx, alert); err != nil || got != alert {
		t.Fatalf("CancelOco = %q, %v", got, err)
	}
	triggered, err := c.TriggeredGtts(ctx)
	if err != nil || len(triggered) != 1 {
		t.Fatalf("TriggeredGtts = %+v, %v", triggered, err)
	}
	if !triggered[0].IsOco() || *triggered[0].Stat != "CANCELLED" || triggered[0].StopLoss() == nil {
		t.Errorf("the cancelled OCO row: %+v", triggered[0])
	}

	var rejected *tradesmart.OrderRejectedError
	if _, err := c.ModifyOco(ctx, alert, modify); !errors.As(err, &rejected) {
		t.Errorf("ModifyOco of a cancelled OCO = %v, want *OrderRejectedError", err)
	}
	if _, err := c.CancelOco(ctx, alert); !errors.As(err, &rejected) {
		t.Errorf("CancelOco of a cancelled OCO = %v, want *OrderRejectedError", err)
	}
	if _, err := c.CancelOco(ctx, "26010100009999"); !errors.As(err, &rejected) {
		t.Errorf("CancelOco of an unknown alert = %v, want *OrderRejectedError", err)
	}
	if _, err := c.ModifyOco(ctx, "26010100009999", modify); !errors.As(err, &rejected) {
		t.Errorf("ModifyOco of an unknown alert = %v, want *OrderRejectedError", err)
	}
	if modifies := requestsTo(b, "ModifyOCOOrder"); len(modifies) != 3 {
		t.Errorf("%d ModifyOCOOrder requests, want 3", len(modifies))
	}
}

// ---- market data, account, script master ----

func TestCandlesNewestFirstAndFiltered(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	at := func(minute int) time.Time { return time.Date(2026, 11, 2, 10, minute, 0, 0, ist) }
	candles := []map[string]any{
		{"time": at(1), "open": "100", "high": "101", "low": "99", "close": "100.5", "volume": 10},
		{"time": at(2), "open": "100.5", "high": "102", "low": "100", "close": "101.5", "volume": "20"},
		{"time": at(3), "open": "101.5", "high": "103", "low": "101", "close": "102", "intv": "30"},
		{"open": "1", "high": "1", "low": "1", "close": "1"},
	}
	if err := b.SetCandles("NSE", "22", candles); err != nil {
		t.Fatal(err)
	}
	got, err := c.HistoricalData(ctx, tradesmart.ExchangeNSE, "22",
		&tradesmart.HistoricalDataOptions{From: tradesmart.At(at(2)), To: tradesmart.At(at(3))})
	if err != nil {
		t.Fatalf("HistoricalData: %v", err)
	}
	if len(got) != 3 || !got[0].Time.Equal(at(3)) || !got[1].Time.Equal(at(2)) || got[2].Time != nil {
		t.Fatalf("candles = %+v, want 10:03, 10:02 and the untimed one", got)
	}
	if !got[0].Intc.Equal(dec("102")) || !got[1].Intv.Equal(dec("20")) {
		t.Errorf("candle values: %s %s", got[0].Intc, got[1].Intv)
	}

	day := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, ist) }
	daily := []map[string]any{
		{"time": day(2), "open": "1", "high": "2", "low": "1", "close": "2"},
		{"time": day(3), "open": "2", "high": "3", "low": "2", "close": "3"},
		{"time": day(4), "open": "3", "high": "4", "low": "3", "close": "4"},
	}
	if err := b.SetCandles("NSE", "22", daily); err != nil {
		t.Fatal(err)
	}
	days, err := c.DailyHistory(ctx, tradesmart.ExchangeNSE, "TESTCO-EQ", tradesmart.Date(2026, 11, 3),
		tradesmart.Date(2026, 11, 4))
	if err != nil {
		t.Fatalf("DailyHistory: %v", err)
	}
	if len(days) != 2 || !days[0].Intc.Equal(dec("4")) || !days[1].Intc.Equal(dec("3")) {
		t.Errorf("daily candles = %+v", days)
	}
}

func TestSettersRefuseUnknownFieldsAndNonNumbers(t *testing.T) {
	b := newBroker(t)
	checks := map[string]error{
		"quote unknown field":     b.SetQuote("NSE", "22", map[string]any{"lastprice": "1"}),
		"quote non-number":        b.SetQuote("NSE", "22", map[string]any{"last_price": "abc"}),
		"quote unsupported value": b.SetQuote("NSE", "22", map[string]any{"last_price": struct{}{}}),
		"candle unknown field":    b.SetCandles("NSE", "22", []map[string]any{{"opn": "1"}}),
		"candle non-number":       b.SetCandles("NSE", "22", []map[string]any{{"open": "x"}}),
		"candle time":             b.SetCandles("NSE", "22", []map[string]any{{"time": 5}}),
		"position quantity":       b.SetPositions([]map[string]any{{"exch": "NSE", "tsym": "TESTCO-EQ", "prd": "C", "netqty": "1.5"}}),
		"position product":        b.SetPositions([]map[string]any{{"exch": "NSE", "tsym": "TESTCO-EQ", "prd": "X"}}),
		"reply not an object":     b.SetReply("GetOrderMargin", "text"),
		"drill not from a helper": b.FailNext("PlaceOrder", Drill{}),
		"instrument tick":         b.AddInstrument(Instrument{Exchange: "NSE", Token: "23", Symbol: "X-EQ", TickSize: "abc"}),
		"instrument blank":        b.AddInstrument(Instrument{Exchange: "NSE", Symbol: "Y-EQ"}),
	}
	for name, err := range checks {
		if !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	c := newClient(t, b, nil)
	if err := b.SetQuote("NSE", "22", map[string]any{"last_price": "101.5", "bp1": dec("101.45"), "volume": 1200}); err != nil {
		t.Fatal(err)
	}
	q, err := c.Quote(context.Background(), tradesmart.ExchangeNSE, "22")
	if err != nil {
		t.Fatal(err)
	}
	if !q.LastPrice.Equal(dec("101.5")) || !q.Bp1.Equal(dec("101.45")) || !q.Volume.Equal(dec("1200")) {
		t.Errorf("quote = lp %s bp1 %s v %s", q.LastPrice, q.Bp1, q.Volume)
	}
}

func TestAccountReadsAndPositions(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	if err := b.SetFunds(map[string]any{"cash": "100000"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetUser(map[string]any{"uname": "Strategy Tester"}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetHoldings([]map[string]any{{"holdqty": "5"}}); err != nil {
		t.Fatal(err)
	}
	if err := b.SetPositions([]map[string]any{{"exch": "NSE", "tsym": "TESTCO-EQ", "prd": "CNC", "netqty": "4", "netavgprc": "90"}}); err != nil {
		t.Fatal(err)
	}
	limits, err := c.Margins(ctx)
	if err != nil || !limits.Cash.Equal(dec("100000")) {
		t.Fatalf("Margins = %+v, %v", limits, err)
	}
	user, err := c.Profile(ctx)
	if err != nil || *user.Uname != "Strategy Tester" {
		t.Fatalf("Profile = %+v, %v", user, err)
	}
	holdings, err := c.Holdings(ctx, nil)
	if err != nil || len(holdings) != 1 || *holdings[0].Holdqty != 5 {
		t.Fatalf("Holdings = %+v, %v", holdings, err)
	}
	id := place(t, c, buy(6, "100"))
	if err := b.Fill(id, dec("100"), 0); err != nil {
		t.Fatal(err)
	}
	positions, err := c.Positions(ctx)
	if err != nil || len(positions) != 1 {
		t.Fatalf("Positions = %+v, %v", positions, err)
	}
	if p := positions[0]; *p.NetQuantity != 10 || !p.Netavgprc.Equal(dec("96")) || *p.Product != tradesmart.ProductCNC {
		t.Errorf("position: net %d avg %s prd %s", *p.NetQuantity, p.Netavgprc, *p.Product)
	}
}

func TestInstrumentsSearchSecurityInfoAndChain(t *testing.T) {
	b := newBroker(t)
	expiry := time.Date(2026, 12, 29, 0, 0, 0, 0, ist)
	for i, strike := range []string{"95", "100", "105", "110"} {
		s := dec(strike)
		for j, kind := range []string{"CE", "PE"} {
			err := b.AddInstrument(Instrument{
				Exchange: "NFO", Token: "5" + strike + kind, Symbol: "TESTCO29DEC26" + kind[:1] + strike, LotSize: 50,
				Kind: "OPTSTK", Expiry: expiry, Strike: &s, OptionType: kind, Underlying: "TESTCO",
			})
			if err != nil {
				t.Fatalf("option %d/%d: %v", i, j, err)
			}
		}
	}
	if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "24", Symbol: "BIGCO-EQ",
		WireExtra: map[string]string{"frzqty": "1801"}}); err != nil {
		t.Fatal(err)
	}
	c := newClient(t, b, nil)
	ctx := context.Background()
	matches, err := c.SearchInstruments(ctx, "bigco")
	if err != nil || len(matches) != 1 || *matches[0].Tradingsymbol != "BIGCO-EQ" {
		t.Fatalf("SearchInstruments = %+v, %v", matches, err)
	}
	info, err := c.SecurityInfo(ctx, tradesmart.ExchangeNSE, "24")
	if err != nil || info.Frzqty == nil || *info.Frzqty != 1801 {
		t.Fatalf("SecurityInfo = %+v, %v", info, err)
	}
	chain, err := c.OptionChain(ctx, tradesmart.ExchangeNFO, "TESTCO29DEC26C100", tradesmart.PriceText("102"), 1)
	if err != nil {
		t.Fatalf("OptionChain: %v", err)
	}
	var strikes []string
	for _, row := range chain {
		strikes = append(strikes, row.StrikePrice.String()+*row.OptionType)
	}
	if strings.Join(strikes, " ") != "100CE 100PE 105CE 105PE" {
		t.Errorf("chain = %q", strikes)
	}
	rows, err := c.Instruments(ctx, tradesmart.ExchangeNFO, nil)
	if err != nil || len(rows) != 8 {
		t.Fatalf("Instruments(NFO) = %d rows, %v", len(rows), err)
	}
	if err := b.AddInstrument(Instrument{Exchange: "NFO", Token: "6", Symbol: "TESTCO29DEC26FUT", Kind: "FUTSTK",
		Expiry: expiry, Underlying: "TESTCO"}); err != nil {
		t.Fatal(err)
	}
	rows, err = c.Instruments(ctx, tradesmart.ExchangeNFO, nil)
	if err != nil || len(rows) != 9 {
		t.Errorf("Instruments(NFO) after an add = %d rows, %v (the cached file must be dropped)", len(rows), err)
	}
}

func TestNotModelledEndpointsAndSetReply(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	_, err := c.Request(ctx, "GetOrderMargin", nil, nil)
	var api *tradesmart.APIError
	if !errors.As(err, &api) || !strings.Contains(api.Emsg, "does not model GetOrderMargin") {
		t.Fatalf("GetOrderMargin = %v, want the not-modelled answer", err)
	}
	if err := b.SetReply("GetOrderMargin", map[string]any{"stat": "Ok", "cash": "1000"}); err != nil {
		t.Fatal(err)
	}
	got, err := c.Request(ctx, "GetOrderMargin", nil, nil)
	if err != nil {
		t.Fatalf("GetOrderMargin with a reply: %v", err)
	}
	if obj, ok := got.(*tradesmart.RawObject); !ok {
		t.Errorf("reply = %T", got)
	} else if v, _ := obj.Get("cash"); v != "1000" {
		t.Errorf("cash = %v", v)
	}
	_, err = c.Request(ctx, "PlaceMultiOrder", nil, &tradesmart.RequestOptions{StateChanging: true})
	if !errors.As(err, &api) || !strings.Contains(api.Emsg, "does not model PlaceMultiOrder") {
		t.Errorf("PlaceMultiOrder = %v", err)
	}
}

// ---- drills ----

func TestDrillsGiveTheClientErrors(t *testing.T) {
	ctx := context.Background()
	t.Run("reject", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, nil)
		if err := b.FailNext("PlaceOrder", DrillReject("RMS:Blocked by the test")); err != nil {
			t.Fatal(err)
		}
		_, err := c.PlaceOrder(ctx, buy(1, "100"))
		wantEmsg(t, err, "RMS:Blocked by the test")
		if _, err := c.PlaceOrder(ctx, buy(1, "100")); err != nil { // the drill fired once
			t.Fatal(err)
		}
	})
	t.Run("timeout after send", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, func(cfg *tradesmart.ClientConfig) {
			cfg.ReadTimeout, cfg.MaxRetries = 200*time.Millisecond, 0
		})
		if err := b.FailNext("PlaceOrder", DrillTimeoutAfterSend()); err != nil {
			t.Fatal(err)
		}
		_, err := c.PlaceOrder(ctx, buy(1, "100"))
		var unknown *tradesmart.OrderStatusUnknownError
		if !errors.As(err, &unknown) {
			t.Fatalf("err = %v, want *OrderStatusUnknownError", err)
		}
		if len(b.Orders()) != 1 {
			t.Errorf("%d orders, want the one that took effect", len(b.Orders()))
		}
		if err := b.FailNext("Limits", DrillTimeoutAfterSend()); err != nil {
			t.Fatal(err)
		}
		var timeout *tradesmart.RequestTimeoutError
		if _, err := c.Margins(ctx); !errors.As(err, &timeout) {
			t.Errorf("read err = %v, want *RequestTimeoutError", err)
		}
		if n := len(requestsTo(b, "Limits")); n != 1 {
			t.Errorf("%d Limits requests, want 1", n)
		}
	})
	t.Run("server error", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, nil)
		if err := b.FailNext("PlaceOrder", DrillServerError(0, false)); err != nil {
			t.Fatal(err)
		}
		var unknown *tradesmart.OrderStatusUnknownError
		if _, err := c.PlaceOrder(ctx, buy(1, "100")); !errors.As(err, &unknown) || *unknown.HTTPStatus != 503 {
			t.Fatalf("order err = %v, want *OrderStatusUnknownError (503)", err)
		}
		attempts := c.Config().MaxRetries + 1
		for range attempts {
			if err := b.FailNext("Limits", DrillServerError(0, false)); err != nil {
				t.Fatal(err)
			}
		}
		var server *tradesmart.ServerError
		if _, err := c.Margins(ctx); !errors.As(err, &server) {
			t.Fatalf("read err = %v, want *ServerError", err)
		}
		if n := len(requestsTo(b, "Limits")); n != attempts {
			t.Errorf("%d Limits requests, want %d (the read retries)", n, attempts)
		}
		if err := b.FailNext("PlaceOrder", DrillServerError(500, true)); err != nil {
			t.Fatal(err)
		}
		var rejected *tradesmart.OrderRejectedError
		if _, err := c.PlaceOrder(ctx, buy(1, "100")); !errors.As(err, &rejected) {
			t.Errorf("order err with a JSON body = %v, want *OrderRejectedError", err)
		}
		if len(b.Orders()) != 0 {
			t.Errorf("%d orders, want none", len(b.Orders()))
		}
		if err := b.FailNext("Limits", DrillServerError(404, false)); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("a server error with status 404: %v", err)
		}
	})
	t.Run("rate limit", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, nil)
		wait := 2 * time.Second
		if err := b.FailNext("PlaceOrder", DrillRateLimit(&wait)); err != nil {
			t.Fatal(err)
		}
		var limited *tradesmart.RateLimitError
		if _, err := c.PlaceOrder(ctx, buy(1, "100")); !errors.As(err, &limited) {
			t.Fatalf("err = %v, want *RateLimitError", err)
		}
		if limited.RetryAfter == nil || *limited.RetryAfter != wait {
			t.Errorf("RetryAfter = %v, want %v", limited.RetryAfter, wait)
		}
		half := 500 * time.Millisecond // Retry-After is whole delta-seconds, rounded up
		if err := b.FailNext("PlaceOrder", DrillRateLimit(&half)); err != nil {
			t.Fatal(err)
		}
		if _, err := c.PlaceOrder(ctx, buy(1, "100")); !errors.As(err, &limited) {
			t.Fatalf("err = %v, want *RateLimitError", err)
		}
		if limited.RetryAfter == nil || *limited.RetryAfter != time.Second {
			t.Errorf("RetryAfter of a 500 ms drill = %v, want 1s", limited.RetryAfter)
		}
		if got := retryAfterSeconds(0); got != "0" {
			t.Errorf("retryAfterSeconds(0) = %q", got)
		}
	})
	t.Run("session expired", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, nil)
		if err := b.FailNext("Limits", DrillSessionExpired()); err != nil {
			t.Fatal(err)
		}
		var auth *tradesmart.AuthenticationError
		if _, err := c.Margins(ctx); !errors.As(err, &auth) {
			t.Errorf("err = %v, want *AuthenticationError", err)
		}
	})
	t.Run("bad body", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, nil)
		if err := b.FailNext("Limits", DrillBadBody()); err != nil {
			t.Fatal(err)
		}
		var parse *tradesmart.ResponseParseError
		if _, err := c.Margins(ctx); !errors.As(err, &parse) {
			t.Errorf("err = %v, want *ResponseParseError", err)
		}
	})
	t.Run("connect error", func(t *testing.T) {
		b := newBroker(t)
		c := newClient(t, b, func(cfg *tradesmart.ClientConfig) { cfg.MaxRetries = 0 })
		if err := b.FailNext("Limits", DrillConnectError()); err != nil {
			t.Fatal(err)
		}
		var network *tradesmart.NetworkError
		if _, err := c.Margins(ctx); !errors.As(err, &network) {
			t.Errorf("read err = %v, want *NetworkError", err)
		}
		if err := b.FailNext("PlaceOrder", DrillConnectError()); err != nil {
			t.Fatal(err)
		}
		// The connection is reset after the request head arrived: for the SDK the order may have been
		// sent (connection_reset), so the outcome is unknown; the broker applied and recorded nothing.
		var unknown *tradesmart.OrderStatusUnknownError
		if _, err := c.PlaceOrder(ctx, buy(1, "100")); !errors.As(err, &unknown) {
			t.Errorf("order err = %v, want *OrderStatusUnknownError", err)
		}
		if len(b.Orders()) != 0 || len(requestsTo(b, "PlaceOrder")) != 0 || len(requestsTo(b, "Limits")) != 0 {
			t.Errorf("a connect error was applied or recorded: %d orders, requests %v", len(b.Orders()), b.Requests())
		}
		if _, err := c.Margins(ctx); err != nil {
			t.Errorf("a read after the drills: %v", err)
		}
	})
}

// ---- lifecycle ----

func TestCloseRemovesThePrivateFolderAndIsIdempotent(t *testing.T) {
	checkNoLeaks(t)
	b, err := NewOfflineBroker("")
	if err != nil {
		t.Fatal(err)
	}
	dir := b.Config().InstrumentsDir
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("the private folder %s: %v", dir, err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Errorf("a second Close: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the private folder is still there after Close: %v", err)
	}
	if _, err := b.Client(nil); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("Client after Close = %v, want ErrInvalidInput", err)
	}
}

func TestCloseASecondConcurrentCloseWaitsForTheFirst(t *testing.T) {
	checkNoLeaks(t)
	b, err := NewOfflineBroker("")
	if err != nil {
		t.Fatal(err)
	}
	dir := b.InstrumentsDir()
	entered, release := make(chan struct{}), make(chan struct{})
	b.removeDir = func(d string) error {
		close(entered)
		<-release
		return os.RemoveAll(d)
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- b.Close() }()
	<-entered // the first Close is deleting the folder
	go func() { second <- b.Close() }()
	select {
	case err := <-second:
		t.Fatalf("the second Close returned (%v) while the first was still deleting the folder", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	for name, ch := range map[string]chan error{"first": first, "second": second} {
		if err := <-ch; err != nil {
			t.Errorf("the %s Close: %v", name, err)
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the private folder is still there after Close: %v", err)
	}
}

func TestCloseReportsAFolderErrorAgainAndALaterCloseRetries(t *testing.T) {
	checkNoLeaks(t)
	b, err := NewOfflineBroker("")
	if err != nil {
		t.Fatal(err)
	}
	dir := b.InstrumentsDir()
	held := errors.New("the folder is held")
	calls, fail := 0, 2
	b.removeDir = func(d string) error {
		calls++
		if calls <= fail {
			return held
		}
		return os.RemoveAll(d)
	}
	if err := b.Close(); !errors.Is(err, held) {
		t.Fatalf("Close = %v, want the folder's error", err)
	}
	if err := b.Close(); !errors.Is(err, held) {
		t.Fatalf("a second Close = %v, want the folder's error again", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("a third Close (the folder free again) = %v", err)
	}
	if err := b.Close(); err != nil || calls != 3 {
		t.Errorf("a Close after the folder went = %v after %d removals, want nil after 3", err, calls)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("the private folder is still there: %v", err)
	}
}

func TestRemoveFolderRetriesOnlyWhenAskedAndWithinItsBudget(t *testing.T) {
	held := errors.New("held")
	failing := func(n int, calls *int) func(string) error {
		return func(string) error {
			*calls++
			if *calls <= n {
				return held
			}
			return nil
		}
	}
	var calls int
	if err := removeFolder("x", failing(2, &calls), true, time.Second); err != nil || calls != 3 {
		t.Errorf("with retries: %v after %d calls, want nil after 3", err, calls)
	}
	calls = 0
	if err := removeFolder("x", failing(2, &calls), false, time.Second); !errors.Is(err, held) || calls != 1 {
		t.Errorf("without retries: %v after %d calls, want the error after 1", err, calls)
	}
	calls = 0
	start := time.Now()
	if err := removeFolder("x", failing(1<<30, &calls), true, 50*time.Millisecond); !errors.Is(err, held) {
		t.Errorf("a folder that stays held: %v, want the error", err)
	}
	if took := time.Since(start); took > time.Second || calls < 2 {
		t.Errorf("a folder that stays held: %d calls in %v, want several within the budget", calls, took)
	}
	if !folderRemovalRetries("windows") || folderRemovalRetries("linux") || folderRemovalRetries("darwin") {
		t.Error("the folder removal must retry on Windows only")
	}
}

func TestExitOfACoverOrderAndUnusableInput(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	ctx := context.Background()
	write := &tradesmart.RequestOptions{StateChanging: true}
	cover := tradesmart.Payload{{Key: "exch", Value: "NSE"}, {Key: "tsym", Value: "TESTCO-EQ"}, {Key: "qty", Value: "2"},
		{Key: "prc", Value: "100"}, {Key: "trgprc", Value: "95"}, {Key: "prd", Value: "H"}, {Key: "trantype", Value: "B"},
		{Key: "prctyp", Value: "LMT"}, {Key: "ret", Value: "DAY"}, {Key: "blprc", Value: "5"}}
	if _, err := c.Request(ctx, "PlaceOrder", cover, write); err != nil {
		t.Fatalf("PlaceOrder (cover): %v", err)
	}
	id := b.Orders()[0].ID
	if row := bookRow(t, c, id); !row.BookLossPrice.Equal(dec("5")) {
		t.Errorf("blprc = %v", row.BookLossPrice)
	}
	if got, err := c.ExitOrder(ctx, id, tradesmart.ProductCO); err != nil || got != id {
		t.Fatalf("ExitOrder = %q, %v", got, err)
	}
	if got := status(t, c, id); got != tradesmart.OrderStatusCanceled {
		t.Errorf("status after the exit = %s, want CANCELED", got)
	}
	_, err := c.ExitOrder(ctx, id, tradesmart.ProductCO)
	wantEmsg(t, err, "order is not open to exit")

	bad := tradesmart.Payload{{Key: "exch", Value: "NSE"}, {Key: "tsym", Value: "TESTCO-EQ"}, {Key: "qty", Value: "two"}}
	_, err = c.Request(ctx, "PlaceOrder", bad, write)
	wantEmsg(t, err, "Invalid Input : qty must be a number")
	_, err = c.Request(ctx, "PlaceGTTOrder", tradesmart.Payload{{Key: "exch", Value: "NSE"}}, write)
	wantEmsg(t, err, "Invalid Input : tsym, ai_t, d, validity, remarks, trantype, prctyp, prd, ret, qty, prc required")
	_, err = c.Request(ctx, "PlaceOCOOrder", tradesmart.Payload{{Key: "exch", Value: "NSE"}, {Key: "tsym", Value: "X"},
		{Key: "ai_t", Value: "LMT_BOS_O"}, {Key: "validity", Value: "GTT"}}, write)
	wantEmsg(t, err, "Invalid Input : oivariable required: one trigger each for x and y")
	_, err = c.Request(ctx, "TPSeries", tradesmart.Payload{{Key: "exch", Value: "NSE"}, {Key: "token", Value: "22"},
		{Key: "st", Value: "yesterday"}}, nil)
	var api *tradesmart.APIError
	if !errors.As(err, &api) || api.Emsg != "Invalid Input : st and et must be epoch seconds" {
		t.Errorf("TPSeries with a bad bound = %v", err)
	}
	if b.DefaultPlace() != "open" {
		t.Errorf("DefaultPlace = %q", b.DefaultPlace())
	}
}

func TestWireValuesOfTheSetters(t *testing.T) {
	b := newBroker(t)
	price := dec("101.50")
	err := b.SetFunds(map[string]any{"cash": price, "payin": &price, "brkcollamt": int64(5), "daycash": 7,
		"payout": int8(-3), "aux_daycash": uint16(9), "turnoverlmt": uint(11),
		"remarks_text": true, "blk_amt": nil, "list": []any{"a"}, "obj": map[string]any{"k": "v"}})
	if err != nil {
		t.Fatal(err)
	}
	b.s.mu.Lock()
	got := maps.Clone(b.s.funds)
	b.s.mu.Unlock()
	want := map[string]any{"cash": "101.50", "payin": "101.50", "brkcollamt": "5", "daycash": "7",
		"remarks_text": "true", "blk_amt": nil, "payout": "-3", "aux_daycash": "9", "turnoverlmt": "11", "list": []any{"a"}, "obj": map[string]any{"k": "v"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("funds = %#v\nwant %#v", got, want)
	}
	if err := b.SetFunds(map[string]any{"cash": 1.5}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("a float = %v, want ErrInvalidInput", err)
	}
	if got := priceText(&price, ""); got != "101.50" {
		t.Errorf("priceText = %q", got)
	}
	fine := dec("101.125")
	if got := priceText(&fine, ""); got != "101.125" {
		t.Errorf("priceText of a finer price = %q", got)
	}
	if got := averageText(&fine, ""); got != "101.13" {
		t.Errorf("averageText = %q (half up)", got)
	}
	if got := averageText(nil, "-"); got != "-" {
		t.Errorf("averageText(nil) = %q", got)
	}
	if got := decimalText(dec("1E+2")); got != "100" {
		t.Errorf("decimalText(1E+2) = %q", got)
	}
}

func TestOrdersReturnsSnapshots(t *testing.T) {
	b := newBroker(t)
	c := newClient(t, b, nil)
	stop := buy(4, "101")
	stop.OrderType, stop.TriggerPrice = tradesmart.OrderTypeSL, tradesmart.PriceText("100")
	id := place(t, c, stop)
	if err := b.Fill(id, dec("101"), 1); err != nil {
		t.Fatal(err)
	}
	got := b.Orders()[0]
	done := make(chan struct{})
	go func() { // a concurrent change of the broker's book: -race finds any shared value
		defer close(done)
		_ = b.Fill(id, dec("102"), 1)
	}()
	*got.Price, *got.TriggerPrice, *got.AveragePrice = dec("1"), dec("2"), dec("3")
	got.Payload["qty"], got.History[0]["status"] = "999", "CHANGED"
	<-done
	again := b.Orders()[0]
	if !again.Price.Equal(dec("101")) || !again.TriggerPrice.Equal(dec("100")) || !again.AveragePrice.Equal(dec("101.5")) {
		t.Errorf("the broker's order changed: price %s trigger %s avg %s", again.Price, again.TriggerPrice, again.AveragePrice)
	}
	if again.Payload["qty"] != "4" || again.History[1]["status"] == "CHANGED" {
		t.Errorf("the broker's payload or history changed: %v %v", again.Payload["qty"], again.History[1]["status"])
	}
}

func TestCloseEndsARequestHeldByTimeoutAfterSend(t *testing.T) {
	checkNoLeaks(t)
	b, err := NewOfflineBroker("")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.AddInstrument(Instrument{Exchange: "NSE", Token: "22", Symbol: "TESTCO-EQ"}); err != nil {
		t.Fatal(err)
	}
	cfg := b.Config()
	cfg.ReadTimeout = time.Minute
	c, err := b.Client(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := b.FailNext("PlaceOrder", DrillTimeoutAfterSend()); err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 1)
	go func() {
		_, err := c.PlaceOrder(context.Background(), buy(1, "100"))
		errs <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(b.Orders()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	start := time.Now()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("Close took %v with a held request", took)
	}
	var unknown *tradesmart.OrderStatusUnknownError
	if err := <-errs; !errors.As(err, &unknown) {
		t.Errorf("the held order = %v, want *OrderStatusUnknownError", err)
	}
}
