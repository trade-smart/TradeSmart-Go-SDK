package tradesmart

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// orderReply is one scripted answer of orderServer.
type orderReply struct {
	status int
	body   string
}

// orderServer is a loopback server for the order tests: it answers each request with the next scripted
// reply (the last one again once the script is used up) and records "<endpoint> <body>" per request.
type orderServer struct {
	mu      sync.Mutex
	replies []orderReply
	seen    []string
}

func (s *orderServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.seen...)
}

// orderClient starts an orderServer with replies and returns a client over the real HTTP transport to it,
// logging into a recorder.
func orderClient(t *testing.T, replies ...orderReply) (*TradeSmart, *orderServer, *logRecorder) {
	t.Helper()
	s := &orderServer{replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.seen = append(s.seen, strings.TrimPrefix(r.URL.Path, "/")+" "+string(raw))
		reply := orderReply{status: http.StatusInternalServerError, body: "no reply scripted"}
		if n := len(s.replies); n > 0 {
			reply = s.replies[0]
			if n > 1 {
				s.replies = s.replies[1:]
			}
		}
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(reply.status)
		_, _ = w.Write([]byte(reply.body))
	}))
	t.Cleanup(srv.Close)
	rec := newLogRecorder()
	c := loopbackClient(t, srv, nil, slog.New(rec))
	return c, s, rec
}

func ok(body string) orderReply { return orderReply{status: http.StatusOK, body: body} }

// limitBuy is a valid PlaceOrder: a LIMIT buy of one share at price.
func limitBuy(price Price) PlaceOrderParams {
	return PlaceOrderParams{
		Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 1, TransactionType: TransactionTypeBuy,
		Product: ProductCNC, OrderType: OrderTypeLimit, Price: price, Tag: "test-order-1",
	}
}

// testGtt is a valid GTT below the last price.
func testGtt() PlaceGttParams {
	return PlaceGttParams{
		Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", AlertType: GttAlertTypeLTPBelow, TriggerValue: PriceText("1500"),
		Quantity: 1, TransactionType: TransactionTypeBuy, Product: ProductCNC, OrderType: OrderTypeLimit,
		Tag: "test-gtt-1", Price: PriceText("1500"),
	}
}

// testOco is a valid BUY OCO (it closes a short: the stop-loss trigger above the target trigger).
func testOco() PlaceOcoParams {
	return PlaceOcoParams{
		Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", TransactionType: TransactionTypeBuy, Quantity: 1,
		Product:  ProductCNC,
		StopLoss: OcoLeg{TriggerValue: PriceText("1430"), Price: PriceText("1440")},
		Target:   OcoLeg{TriggerValue: PriceText("1170"), Price: PriceText("1160")},
	}
}

func modifyGtt() ModifyGttParams {
	p := ModifyGttParams(testGtt())
	p.Validity, p.AlertValidity = ValidityDay, GttValidityGTT
	return p
}

func modifyOco() ModifyOcoParams {
	p := ModifyOcoParams(testOco())
	p.Validity, p.AlertValidity = ValidityDay, GttValidityGTT
	return p
}

// sentBody returns the body of the one request, failing unless exactly one was sent.
func sentBody(t *testing.T, s *orderServer) string {
	t.Helper()
	seen := s.requests()
	if len(seen) != 1 {
		t.Fatalf("%d request(s) reached the server, want 1: %q", len(seen), seen)
	}
	return seen[0]
}

func TestPlaceOrderReturnsTheOrderID(t *testing.T) {
	c, s, rec := orderClient(t, ok(fixture(t, "place_order_success.json")))
	id, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("2000.05")))
	if err != nil {
		t.Fatal(err)
	}
	if id != "26110700000001" {
		t.Errorf("order id = %q", id)
	}
	if got := sentBody(t, s); !strings.HasPrefix(got, "PlaceOrder jData=") {
		t.Errorf("request %q", got)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder accepted order_id=26110700000001", true)
}

func TestPlaceOrderAnswered503IsUnknownAndSentOnce(t *testing.T) {
	c, s, rec := orderClient(t, orderReply{status: http.StatusServiceUnavailable, body: "<html>Service Unavailable</html>"})
	_, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("2000.05")))
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v (%T), want *OrderStatusUnknownError", err, err)
	}
	sentBody(t, s)
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder unknown order_id=-", true)
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn),
		"PlaceOrder: order status unknown; check orders() before acting", false)
	assertNoValueInError(t, err, "TESTCO-EQ", "2000.05", "test-order-1")
}

func TestPlaceOrderAckWithoutAnOrderIDIsUnknown(t *testing.T) {
	for _, body := range []string{`{"stat":"Ok"}`, `{"stat":"Ok","norenordno":"  "}`, `{"stat":"Ok","norenordno":{"a":1}}`} {
		c, s, _ := orderClient(t, ok(body))
		_, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("2000.05")))
		var unknown *OrderStatusUnknownError
		if !errors.As(err, &unknown) {
			t.Errorf("%s: err = %v (%T), want *OrderStatusUnknownError", body, err, err)
		}
		sentBody(t, s)
	}
}

func TestPlaceOrderAckIDIsKeptAsReceived(t *testing.T) {
	c, _, _ := orderClient(t, ok(`{"stat":"Ok","norenordno":26110700000002}`), ok(`{"stat":"Ok","norenordno":" 0042 "}`))
	if id, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("1"))); err != nil || id != "26110700000002" {
		t.Errorf("a numeric id: %q, %v", id, err)
	}
	if id, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("1"))); err != nil || id != " 0042 " {
		t.Errorf("an id is not trimmed: %q, %v", id, err)
	}
}

func TestEveryOrderCallLogsOneOutcomeLine(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name  string
		reply string
		call  func(c *TradeSmart) error
		line  string
	}{
		{"PlaceOrder", fixture(t, "place_order_success.json"), func(c *TradeSmart) error {
			_, err := c.PlaceOrder(ctx, limitBuy(PriceText("1")))
			return err
		}, "PlaceOrder accepted order_id=26110700000001"},
		{"ModifyOrder", `{"stat":"Ok","result":"26111000000001"}`, func(c *TradeSmart) error {
			_, err := c.ModifyOrder(ctx, "26111000000001", ModifyOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ",
				Quantity: 1, Price: PriceText("1"), OrderType: OrderTypeLimit, Product: ProductCNC})
			return err
		}, "ModifyOrder accepted order_id=26111000000001"},
		{"CancelOrder", fixture(t, "cancel_order_success.json"), func(c *TradeSmart) error {
			_, err := c.CancelOrder(ctx, "26111000000001")
			return err
		}, "CancelOrder accepted order_id=26111000000001"},
		{"ExitOrder", `{"stat":"Not_Ok","emsg":"Rejected : not open"}`, func(c *TradeSmart) error {
			_, err := c.ExitOrder(ctx, "26111000000001", ProductBO)
			return err
		}, "ExitSNOOrder rejected order_id=26111000000001"},
		{"PlaceGtt", fixture(t, "place_gtt_success.json"), func(c *TradeSmart) error {
			_, err := c.PlaceGtt(ctx, testGtt())
			return err
		}, "PlaceGTTOrder accepted al_id=26111200000010"},
		{"ModifyGtt", fixture(t, "modify_gtt_success.json"), func(c *TradeSmart) error {
			_, err := c.ModifyGtt(ctx, "26111200000010", modifyGtt())
			return err
		}, "ModifyGTTOrder accepted al_id=26111200000010"},
		{"CancelGtt", fixture(t, "cancel_gtt_success.json"), func(c *TradeSmart) error {
			_, err := c.CancelGtt(ctx, "26111200000010")
			return err
		}, "CancelGTTOrder accepted al_id=26111200000010"},
		{"PlaceOco", fixture(t, "place_oco_success.json"), func(c *TradeSmart) error {
			_, err := c.PlaceOco(ctx, testOco())
			return err
		}, "PlaceOCOOrder accepted al_id=26111800000001"},
		{"ModifyOco", fixture(t, "modify_oco_invalid.json"), func(c *TradeSmart) error {
			_, err := c.ModifyOco(ctx, "26111800000001", modifyOco())
			return err
		}, "ModifyOCOOrder rejected al_id=26111800000001"},
		{"CancelOco", fixture(t, "cancel_oco_success.json"), func(c *TradeSmart) error {
			_, err := c.CancelOco(ctx, "26111800000001")
			return err
		}, "CancelOCOOrder accepted al_id=26111800000001"},
		{"OrderMargin is a read: no line", fixture(t, "order_margin_success.json"), func(c *TradeSmart) error {
			_, err := c.OrderMargin(ctx, OrderMarginParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 1,
				Price: PriceText("1"), Product: ProductCNC, TransactionType: TransactionTypeBuy, OrderType: OrderTypeLimit})
			return err
		}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, s, rec := orderClient(t, ok(tt.reply))
			_ = tt.call(c)
			sentBody(t, s)
			var want any
			if tt.line != "" {
				want = tt.line
			}
			checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), want, true)
		})
	}
}

func TestPriceFloatAndPriceIntWireText(t *testing.T) {
	c, s, _ := orderClient(t, ok(fixture(t, "place_order_success.json")))
	if _, err := c.PlaceOrder(context.Background(), limitBuy(PriceFloat(101.1))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PlaceOrder(context.Background(), limitBuy(PriceInt(2000))); err != nil {
		t.Fatal(err)
	}
	seen := s.requests()
	if len(seen) != 2 {
		t.Fatalf("%d requests", len(seen))
	}
	if !strings.Contains(seen[0], `"prc":"101.1"`) {
		t.Errorf("PriceFloat(101.1): %s", seen[0])
	}
	if !strings.Contains(seen[1], `"prc":"2000"`) {
		t.Errorf("PriceInt(2000): %s", seen[1])
	}
}

// A price read from the order book goes back to ModifyOrder with its exact wire text.
func TestPriceRoundTripFromTheOrderBookToModifyOrder(t *testing.T) {
	book := `[{"stat":"Ok","norenordno":"26111000000001","exch":"NSE","tsym":"TESTCO-EQ","qty":"1","prc":"101.10",` +
		`"prctyp":"LMT","prd":"C","trantype":"B","status":"OPEN"}]`
	c, s, _ := orderClient(t, ok(book), ok(`{"stat":"Ok","result":"26111000000001"}`))
	ctx := context.Background()
	orders, err := c.Orders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(orders) != 1 || orders[0].Price == nil {
		t.Fatalf("orders = %+v", orders)
	}
	o := orders[0]
	id, err := c.ModifyOrder(ctx, *o.OrderID, ModifyOrderParams{
		Exchange: ExchangeNSE, Tradingsymbol: *o.Tradingsymbol, Quantity: 1, Price: PriceOf(*o.Price),
		OrderType: OrderTypeLimit, Product: ProductCNC,
	})
	if err != nil || id != "26111000000001" {
		t.Fatalf("ModifyOrder = %q, %v", id, err)
	}
	seen := s.requests()
	if len(seen) != 2 || !strings.Contains(seen[1], `"prc":"101.10"`) {
		t.Fatalf("the modify did not send prc 101.10: %q", seen)
	}
}

func TestModifyOrderAcknowledgement(t *testing.T) {
	ctx := context.Background()
	params := ModifyOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 1, Price: PriceText("1"),
		OrderType: OrderTypeLimit, Product: ProductCNC}
	for _, tt := range []struct{ body, want string }{
		{`{"stat":"Ok","norenordno":" 26111000000007 "}`, "26111000000007"},
		{`{"stat":"Ok","norenordno":"  ","result":"26111000000008"}`, "26111000000008"},
		{`{"stat":"Ok","result":26111000000009}`, "26111000000009"},
		{`{"stat":"Ok","result":true}`, "26111000000001"},
		{`{"stat":"Ok"}`, "26111000000001"},
	} {
		c, _, _ := orderClient(t, ok(tt.body))
		id, err := c.ModifyOrder(ctx, "26111000000001", params)
		if err != nil || id != tt.want {
			t.Errorf("%s: %q, %v; want %q", tt.body, id, err, tt.want)
		}
	}
}

func TestCancelAndExitReturnTheCallersID(t *testing.T) {
	ctx := context.Background()
	c, s, _ := orderClient(t, ok(fixture(t, "cancel_order_ack_live_shape.json")))
	if id, err := c.CancelOrder(ctx, "26111000000005"); err != nil || id != "26111000000005" {
		t.Errorf("CancelOrder = %q, %v", id, err)
	}
	if id, err := c.ExitOrder(ctx, "26111000000006", ProductCO); err != nil || id != "26111000000006" {
		t.Errorf("ExitOrder = %q, %v", id, err)
	}
	seen := s.requests()
	if len(seen) != 2 || seen[1] != `ExitSNOOrder jData={"uid":"TEST123","norenordno":"26111000000006","prd":"H"}` {
		t.Errorf("requests %q", seen)
	}
}

func TestOrderMarginIsARead(t *testing.T) {
	c, s, _ := orderClient(t, orderReply{status: http.StatusServiceUnavailable, body: "busy"},
		ok(fixture(t, "order_margin_success.json")))
	m, err := c.OrderMargin(context.Background(), OrderMarginParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ",
		Quantity: 1, Price: PriceText("2000.05"), Product: ProductCNC, TransactionType: TransactionTypeBuy,
		OrderType: OrderTypeLimit})
	if err != nil {
		t.Fatal(err)
	}
	eqDecimal(t, "Ordermargin", m.Ordermargin, "1598.00")
	if n := len(s.requests()); n != 2 {
		t.Errorf("%d requests, want 2 (a read is retried)", n)
	}
}

func TestGttSuccessWordIgnoresCaseAndNeedsAnAlertID(t *testing.T) {
	ctx := context.Background()
	c, _, _ := orderClient(t, ok(`{"stat":"oi CREATED","al_id":"26111200000011"}`))
	if id, err := c.PlaceGtt(ctx, testGtt()); err != nil || id != "26111200000011" {
		t.Fatalf("PlaceGtt = %q, %v", id, err)
	}
	for _, body := range []string{`{"stat":"Oi created","al_id":"  "}`, `{"stat":"Oi created"}`,
		`{"stat":"Oi created","al_id":"26111200000011","emsg":"failed"}`, `{"stat":"Ok","al_id":"26111200000011"}`} {
		c, s, rec := orderClient(t, ok(body))
		_, err := c.PlaceGtt(ctx, testGtt())
		var unknown *OrderStatusUnknownError
		if !errors.As(err, &unknown) {
			t.Errorf("%s: err = %v (%T), want *OrderStatusUnknownError", body, err, err)
		}
		sentBody(t, s)
		checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn),
			"PlaceGTTOrder: order status unknown; check pending_gtts() before acting", false)
	}
}

func TestOcoSuccessWords(t *testing.T) {
	ctx := context.Background()
	c, s, _ := orderClient(t, ok(fixture(t, "place_oco_success.json")), ok(fixture(t, "modify_oco_success.json")),
		ok(fixture(t, "cancel_oco_success.json")))
	if id, err := c.PlaceOco(ctx, testOco()); err != nil || id != "26111800000001" {
		t.Errorf("PlaceOco = %q, %v", id, err)
	}
	if id, err := c.ModifyOco(ctx, "26111800000001", modifyOco()); err != nil || id != "26111800000001" {
		t.Errorf("ModifyOco = %q, %v", id, err)
	}
	if id, err := c.CancelOco(ctx, "26111800000001"); err != nil || id != "26111800000001" {
		t.Errorf("CancelOco = %q, %v", id, err)
	}
	if n := len(s.requests()); n != 3 {
		t.Errorf("%d requests, want 3", n)
	}
}

func TestInvalidOiIsARejection(t *testing.T) {
	ctx := context.Background()
	invalid := fixture(t, "modify_oco_invalid.json")
	calls := map[string]func(c *TradeSmart) error{
		"ModifyOco": func(c *TradeSmart) error { _, err := c.ModifyOco(ctx, "26111800000001", modifyOco()); return err },
		"CancelOco": func(c *TradeSmart) error { _, err := c.CancelOco(ctx, "26111800000001"); return err },
		"ModifyGtt": func(c *TradeSmart) error { _, err := c.ModifyGtt(ctx, "26111200000010", modifyGtt()); return err },
		"CancelGtt": func(c *TradeSmart) error { _, err := c.CancelGtt(ctx, "26111200000010"); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			c, s, _ := orderClient(t, ok(invalid))
			err := call(c)
			var rejected *OrderRejectedError
			if !errors.As(err, &rejected) {
				t.Fatalf("err = %v (%T), want *OrderRejectedError", err, err)
			}
			if rejected.Emsg != "Invalid Oi" {
				t.Errorf("Emsg = %q", rejected.Emsg)
			}
			sentBody(t, s)
		})
	}
	// On a place, Invalid Oi is not documented: an unknown outcome.
	c, _, _ := orderClient(t, ok(invalid))
	_, err := c.PlaceOco(ctx, testOco())
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) {
		t.Errorf("PlaceOco on Invalid Oi: err = %v (%T), want *OrderStatusUnknownError", err, err)
	}
}

func TestDocumentedDeleteWordIsUnknown(t *testing.T) {
	ctx := context.Background()
	body := `{"stat":"Oi delete success","al_id":"26111200000010"}`
	for name, call := range map[string]func(c *TradeSmart) error{
		"CancelGtt": func(c *TradeSmart) error { _, err := c.CancelGtt(ctx, "26111200000010"); return err },
		"CancelOco": func(c *TradeSmart) error { _, err := c.CancelOco(ctx, "26111200000010"); return err },
	} {
		c, s, _ := orderClient(t, ok(body))
		err := call(c)
		var unknown *OrderStatusUnknownError
		if !errors.As(err, &unknown) {
			t.Errorf("%s: err = %v (%T), want *OrderStatusUnknownError", name, err, err)
		}
		sentBody(t, s)
	}
}

func TestModifyWithoutValiditiesSendsNothing(t *testing.T) {
	ctx := context.Background()
	c, s, rec := orderClient(t, ok(fixture(t, "modify_oco_success.json")))
	p := modifyOco()
	p.Validity = ""
	_, err := c.ModifyOco(ctx, "26111800000001", p)
	var rve *RequestValidationError
	if !errors.As(err, &rve) || !equalStrings(refusedFields(rve), []string{"ret"}) {
		t.Errorf("ModifyOco without a validity: %v", err)
	}
	p = modifyOco()
	p.AlertValidity = ""
	_, err = c.ModifyOco(ctx, "26111800000001", p)
	if !errors.As(err, &rve) || !equalStrings(refusedFields(rve), []string{"validity"}) {
		t.Errorf("ModifyOco without an alert validity: %v", err)
	}
	g := modifyGtt()
	g.Validity, g.AlertValidity = "", ""
	_, err = c.ModifyGtt(ctx, "26111200000010", g)
	if !errors.As(err, &rve) || !equalStrings(refusedFields(rve), []string{"ret", "validity"}) {
		t.Errorf("ModifyGtt without validities: %v", err)
	}
	if n := len(s.requests()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
	if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
		t.Errorf("outcome lines %q, want none", lines)
	}
}

func equalStrings(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }

// A modify or cancel acknowledged with another alert id returns the server's id and says so at DEBUG,
// without the ids.
func TestAcknowledgedAlertIDThatDiffers(t *testing.T) {
	c, _, rec := orderClient(t, ok(`{"stat":"OI deleted","al_id":"26111800000002"}`))
	id, err := c.CancelOco(context.Background(), "26111800000001")
	if err != nil || id != "26111800000002" {
		t.Fatalf("CancelOco = %q, %v", id, err)
	}
	checkOneLine(t, "DEBUG", rec.of(logRoot, slog.LevelDebug),
		"CancelOCOOrder: the acknowledged alert id differs from the one sent", false)
}

// The caller's ctx cancelled after the request head was written (the server holds the request): the
// PlaceOrder is an unknown outcome that is also context.Canceled, sent once and never again.
func TestPlaceOrderCancelledAfterSendingIsUnknown(t *testing.T) {
	checkNoLeaks(t)
	srv, requests, _ := blockingServer(t)
	rec := newLogRecorder()
	c := loopbackClient(t, srv, func(cfg *ClientConfig) { cfg.ReadTimeout = time.Minute }, slog.New(rec))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errs := make(chan error, 1)
	go func() {
		_, err := c.PlaceOrder(ctx, limitBuy(PriceText("2000.05")))
		errs <- err
	}()
	waitFor(t, func() bool { return requests.Load() == 1 })
	cancel()
	err := <-errs
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v (%T), want an *OrderStatusUnknownError that is context.Canceled", err, err)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("the server saw %d requests, want 1", n)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder unknown order_id=-", true)
	_ = c.Close()
}

// A deadline shorter than the read timeout ends the write at the deadline, as an unknown outcome.
func TestPlaceOrderDeadlineShorterThanTheReadTimeout(t *testing.T) {
	checkNoLeaks(t)
	srv, requests, _ := blockingServer(t)
	c := loopbackClient(t, srv, func(cfg *ClientConfig) { cfg.ReadTimeout = 30 * time.Second }, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.PlaceOrder(ctx, limitBuy(PriceText("2000.05")))
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v (%T), want an *OrderStatusUnknownError that is context.DeadlineExceeded", err, err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the write ended after %v, not at the 200 ms deadline", elapsed)
	}
	if n := requests.Load(); n != 1 {
		t.Fatalf("the server saw %d requests, want 1", n)
	}
	_ = c.Close()
}

// ClientConfig.AlgoID is sent on PlaceOrder and ModifyOrder unless the call gives its own; never on a cancel,
// a GTT or OCO write, or a margin.
func TestConfiguredAlgoID(t *testing.T) {
	s := &orderServer{replies: []orderReply{ok(`{"stat":"Ok","norenordno":"26110700000001"}`)}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.seen = append(s.seen, string(raw))
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"stat":"Ok","norenordno":"26110700000001"}`))
	}))
	t.Cleanup(srv.Close)
	c := loopbackClient(t, srv, func(cfg *ClientConfig) { cfg.AlgoID = "100001" }, nil)
	ctx := context.Background()
	own := "100002"
	p := limitBuy(PriceText("1"))
	_, _ = c.PlaceOrder(ctx, p)
	p.AlgoID = &own
	_, _ = c.PlaceOrder(ctx, p)
	_, _ = c.CancelOrder(ctx, "26110700000001")
	seen := s.requests()
	if len(seen) != 3 || !strings.HasSuffix(seen[0], `"algo_id":"100001"}`) ||
		!strings.HasSuffix(seen[1], `"algo_id":"100002"}`) || strings.Contains(seen[2], "algo_id") {
		t.Errorf("requests %q", seen)
	}
}
