package tradesmart

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// PlaceSlicedOrder over real loopback HTTP (contract section 5.7): the script master and GetSecurityInfo
// resolve the contract, then the slices go out one after another as ordinary PlaceOrder calls, never retried,
// and the run stops at the first failure.

// slicedNFOText is the synthetic NFO script master of the sliced-order tests: lot 65.
const slicedNFOText = "Exchange,Token,LotSize,Symbol,TradingSymbol,Instrument,TickSize,\n" +
	"NFO,35001,65,TESTIDX,TESTIDX26DECFUT,FUTIDX,0.10,\n" +
	"NFO,35002,,TESTIDX,TESTIDX26DEC100CE,OPTIDX,0.05,\n"

// slicedSecurityInfo is a GetSecurityInfo answer with lot size ls and freeze quantity frzqty (raw JSON
// values, for example `"65"`, `""` or `"abc"`).
func slicedSecurityInfo(ls, frzqty string) string {
	return `{"stat":"Ok","exch":"NFO","tsym":"TESTIDX26DECFUT","token":"35001","ls":` + ls + `,"frzqty":` + frzqty + `}`
}

// slicedServer is one loopback server for the script master (GET) and the REST endpoints (POST): it answers
// GetSecurityInfo with info and each PlaceOrder with the next scripted reply (the last one again once the
// script is used up), recording "<endpoint> <qty>" per POST. onPlace, when set, runs as the n-th PlaceOrder
// (1-based) arrives, before it is answered; a reply with status 0 holds the request until the client goes
// away.
type slicedServer struct {
	zip     []byte
	mu      sync.Mutex
	info    string
	replies []orderReply
	seen    []string
	onPlace func(n int)
}

func (s *slicedServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		_, _ = w.Write(s.zip)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	endpoint := strings.TrimPrefix(r.URL.Path, "/")
	var payload map[string]any
	_ = json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "jData=")), &payload)
	s.mu.Lock()
	qty, _ := payload["qty"].(string)
	s.seen = append(s.seen, strings.TrimSpace(endpoint+" "+qty))
	reply := orderReply{status: http.StatusOK, body: s.info}
	places := 0
	if endpoint == "PlaceOrder" {
		for _, line := range s.seen {
			if strings.HasPrefix(line, "PlaceOrder ") {
				places++
			}
		}
		reply = orderReply{status: http.StatusInternalServerError, body: "no reply scripted"}
		if n := len(s.replies); n > 0 {
			reply = s.replies[0]
			if n > 1 {
				s.replies = s.replies[1:]
			}
		}
	}
	onPlace := s.onPlace
	s.mu.Unlock()
	if places > 0 && onPlace != nil {
		onPlace(places)
	}
	if reply.status == 0 {
		<-r.Context().Done()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.status)
	_, _ = w.Write([]byte(reply.body))
}

func (s *slicedServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

// placed is how many PlaceOrder requests reached the server.
func (s *slicedServer) placed() int {
	n := 0
	for _, line := range s.requests() {
		if strings.HasPrefix(line, "PlaceOrder") {
			n++
		}
	}
	return n
}

// slicedClient starts a slicedServer answering GetSecurityInfo with info and PlaceOrder with replies, and
// returns a client over the real HTTP transport to it. change (when not nil) edits the configuration and
// handler (when not nil) receives every log record; otherwise a recorder does.
func slicedClient(t *testing.T, info string, change func(*ClientConfig), handler slog.Handler,
	replies ...orderReply) (*TradeSmart, *slicedServer, *logRecorder) {
	t.Helper()
	s := &slicedServer{zip: zipOf(t, "NFO_symbols.txt", slicedNFOText), info: info, replies: replies}
	srv := httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(srv.Close)
	rec := newLogRecorder()
	if handler == nil {
		handler = rec
	}
	c := loopbackClient(t, srv, func(cfg *ClientConfig) {
		cfg.ScriptMasterBaseURL = loopbackURL(t, srv.URL)
		cfg.ReadTimeout = 10 * time.Second
		if change != nil {
			change(cfg)
		}
	}, slog.New(handler))
	return c, s, rec
}

// slicedBuy is a valid sliced LIMIT buy of quantity units of the synthetic future.
func slicedBuy(quantity int64) PlaceSlicedOrderParams {
	return PlaceSlicedOrderParams{
		Exchange: ExchangeNFO, Tradingsymbol: "testidx26decfut ", Quantity: quantity,
		TransactionType: TransactionTypeBuy, Product: ProductNRML, OrderType: OrderTypeLimit,
		Price: PriceText("20000.10"), Tag: "sliced-test-1",
	}
}

func placeOK(id string) orderReply { return ok(`{"stat":"Ok","norenordno":"` + id + `"}`) }

// wantSlicedResult checks every field of r but Error.
func wantSlicedResult(t *testing.T, r *SlicedOrderResult, requested int64, plan []int64, ids []string, complete bool) {
	t.Helper()
	if r == nil {
		t.Fatal("no result")
	}
	placed := int64(0)
	for i := range ids {
		placed += plan[i]
	}
	if r.RequestedQuantity != requested || !slices.Equal(r.SliceQuantities, plan) || !slices.Equal(r.OrderIDs, ids) ||
		r.PlacedQuantity != placed || r.UnsentQuantity != requested-placed || r.Complete != complete {
		t.Fatalf("result %+v, want requested %d, slices %v, ids %v, placed %d, unsent %d, complete %v",
			*r, requested, plan, ids, placed, requested-placed, complete)
	}
	if r.OrderIDs == nil {
		t.Errorf("OrderIDs is nil, want an empty list")
	}
}

func TestPlaceSlicedOrderPlacesTheSlicesInOrder(t *testing.T) {
	checkNoLeaks(t)
	c, s, rec := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, nil,
		placeOK("1001"), placeOK("1002"), placeOK("1003"))
	r, err := c.PlaceSlicedOrder(context.Background(), slicedBuy(3965))
	if err != nil {
		t.Fatal(err)
	}
	wantSlicedResult(t, r, 3965, []int64{1755, 1755, 455}, []string{"1001", "1002", "1003"}, true)
	if r.Error != nil {
		t.Errorf("Error = %v, want nil", r.Error)
	}
	want := []string{"GetSecurityInfo", "PlaceOrder 1755", "PlaceOrder 1755", "PlaceOrder 455"}
	if got := s.requests(); !slices.Equal(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
	if got := rec.of(logOrders, slog.LevelInfo); len(got) != 4 ||
		got[3] != "place_sliced_order complete: 3/3 slices placed, quantity 3965 placed, 0 unsent" {
		t.Fatalf("orders INFO lines %q", got)
	}
	if got := rec.of(logOrders, slog.LevelWarn); len(got) != 0 {
		t.Fatalf("orders WARNING lines %q, want none", got)
	}
}

// Every PlaceOrder argument but the quantity goes out unchanged on every slice.
func TestPlaceSlicedOrderSendsTheSameArgumentsOnEverySlice(t *testing.T) {
	bodies := make(chan string, 4)
	zipBody := zipOf(t, "NFO_symbols.txt", slicedNFOText)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write(zipBody)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.HasSuffix(r.URL.Path, "/PlaceOrder") {
			bodies <- string(raw)
			_, _ = w.Write([]byte(`{"stat":"Ok","norenordno":"1"}`))
			return
		}
		_, _ = w.Write([]byte(slicedSecurityInfo(`"65"`, `"1801"`)))
	}))
	t.Cleanup(srv.Close)
	c := loopbackClient(t, srv, func(cfg *ClientConfig) { cfg.ScriptMasterBaseURL = loopbackURL(t, srv.URL) }, nil)
	p := slicedBuy(1820)
	p.DisclosedQuantity = ptr(int64(65))
	p.AlgoID = ptr("algo-7")
	if _, err := c.PlaceSlicedOrder(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	close(bodies)
	var got []string
	for b := range bodies {
		got = append(got, b)
	}
	common := `"uid":"TEST123","actid":"TEST123","exch":"NFO","tsym":"testidx26decfut ","qty":"%s","prc":"20000.10",` +
		`"dscqty":"65","prd":"M","trantype":"B","prctyp":"LMT","ret":"DAY","amo":"No","remarks":"sliced-test-1",` +
		`"ordersource":"API","algo_id":"algo-7"}`
	want := []string{
		"jData={" + strings.Replace(common, "%s", "1755", 1),
		"jData={" + strings.Replace(common, "%s", "65", 1),
	}
	if !slices.Equal(got, want) {
		t.Fatalf("bodies\n got %q\nwant %q", got, want)
	}
}

// A rejected second slice stops the run: one placed, one rejected, one never sent; the rejection is returned
// in the result, not as the error.
func TestPlaceSlicedOrderRejectedSliceStopsTheRun(t *testing.T) {
	c, s, rec := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, nil,
		placeOK("1001"), ok(`{"stat":"Not_Ok","emsg":"RMS: margin exceeds"}`), placeOK("1003"))
	r, err := c.PlaceSlicedOrder(context.Background(), slicedBuy(3965))
	if err != nil {
		t.Fatalf("err = %v, want nil (a definite failure is returned in the result)", err)
	}
	wantSlicedResult(t, r, 3965, []int64{1755, 1755, 455}, []string{"1001"}, false)
	var rejected *OrderRejectedError
	if !errors.As(r.Error, &rejected) {
		t.Fatalf("Error = %v (%T), want an *OrderRejectedError", r.Error, r.Error)
	}
	if got, want := s.requests(), []string{"GetSecurityInfo", "PlaceOrder 1755", "PlaceOrder 1755"}; !slices.Equal(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn),
		"place_sliced_order stopped (OrderRejectedError): 1/3 slices placed, quantity 1755 placed, 2210 unsent", false)
}

// A price-band refusal of a slice is recorded as a *PriceBandError (also an *OrderRejectedError) in the
// result; the run stops and nothing more is sent.
func TestSlicedPriceBandRecorded(t *testing.T) {
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, nil,
		placeOK("1001"), notOkReply(lppNSE), placeOK("1003"))
	r, err := c.PlaceSlicedOrder(context.Background(), slicedBuy(3965))
	if err != nil {
		t.Fatalf("err = %v, want nil (a definite failure is returned in the result)", err)
	}
	wantSlicedResult(t, r, 3965, []int64{1755, 1755, 455}, []string{"1001"}, false)
	var band *PriceBandError
	if !errors.As(r.Error, &band) {
		t.Fatalf("Error = %v (%T), want a *PriceBandError", r.Error, r.Error)
	}
	var rejected *OrderRejectedError
	if !errors.As(r.Error, &rejected) {
		t.Fatalf("Error = %v (%T), want it to match *OrderRejectedError too", r.Error, r.Error)
	}
	if got, want := s.requests(), []string{"GetSecurityInfo", "PlaceOrder 1755", "PlaceOrder 1755"}; !slices.Equal(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
}

// An unknown outcome on a slice stops the run and returns the *OrderStatusUnknownError with the partial
// result; the slice is never resent.
func TestPlaceSlicedOrderUnknownSliceCarriesThePartialResult(t *testing.T) {
	checkNoLeaks(t)
	c, s, rec := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, nil,
		placeOK("1001"), orderReply{status: http.StatusServiceUnavailable, body: "<html>unavailable</html>"},
		placeOK("1003"))
	r, err := c.PlaceSlicedOrder(context.Background(), slicedBuy(3965))
	if r != nil {
		t.Errorf("result %+v returned with the unknown outcome, want nil (it is on the error)", *r)
	}
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v (%T), want an *OrderStatusUnknownError", err, err)
	}
	if unknown.Endpoint != "PlaceOrder" || unknown.HTTPStatus == nil || *unknown.HTTPStatus != http.StatusServiceUnavailable {
		t.Errorf("Endpoint %q, HTTPStatus %v", unknown.Endpoint, unknown.HTTPStatus)
	}
	wantSlicedResult(t, unknown.SlicedResult, 3965, []int64{1755, 1755, 455}, []string{"1001"}, false)
	if unknown.SlicedResult.Error != nil {
		t.Errorf("SlicedResult.Error = %v, want nil", unknown.SlicedResult.Error)
	}
	for _, want := range []string{"slice 2 of 3 has an unknown outcome", "1 slice(s) placed", "check orders()"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q does not say %q", err.Error(), want)
		}
	}
	if got, want := s.requests(), []string{"GetSecurityInfo", "PlaceOrder 1755", "PlaceOrder 1755"}; !slices.Equal(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
	warnings := rec.of(logOrders, slog.LevelWarn)
	if !slices.Contains(warnings, "place_sliced_order unknown: 1/3 slices placed, quantity 1755 placed, 2210 unsent") {
		t.Fatalf("orders WARNING lines %q", warnings)
	}
}

// cancelOnHandler passes every record to the recorder and cancels when a record's message starts with
// prefix.
type cancelOnHandler struct {
	*logRecorder
	prefix string
	cancel context.CancelFunc
}

func (h cancelOnHandler) Handle(ctx context.Context, r slog.Record) error {
	if strings.HasPrefix(r.Message, h.prefix) {
		h.cancel()
	}
	return h.logRecorder.Handle(ctx, r)
}

func (h cancelOnHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return cancelOnHandler{h.logRecorder.WithAttrs(attrs).(*logRecorder), h.prefix, h.cancel}
}

// The ctx cancelled between slices (as the first slice's outcome line is written, after its answer was
// read): no further slice is sent, the context error comes back unchanged with the partial result.
func TestPlaceSlicedOrderCancelledBetweenSlicesStops(t *testing.T) {
	checkNoLeaks(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := newLogRecorder()
	handler := cancelOnHandler{logRecorder: rec, prefix: "PlaceOrder accepted", cancel: cancel}
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, handler,
		placeOK("1001"), placeOK("1002"), placeOK("1003"))
	r, err := c.PlaceSlicedOrder(ctx, slicedBuy(3965))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v (%T), want context.Canceled", err, err)
	}
	if err != context.Canceled { //nolint:errorlint // the context error comes back unchanged
		t.Errorf("err = %#v, want the context error itself", err)
	}
	wantSlicedResult(t, r, 3965, []int64{1755, 1755, 455}, []string{"1001"}, false)
	if got, want := s.requests(), []string{"GetSecurityInfo", "PlaceOrder 1755"}; !slices.Equal(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn),
		"place_sliced_order interrupted (context.Canceled): 1/3 slices placed, quantity 1755 placed, 2210 unsent", false)
}

// The ctx cancelled while a slice is at the server: that slice is an unknown outcome (also context.Canceled),
// carrying the partial result, and nothing more is sent.
func TestPlaceSlicedOrderCancelledWhileASliceIsSentIsUnknown(t *testing.T) {
	checkNoLeaks(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, nil,
		placeOK("1001"), orderReply{status: 0}, placeOK("1003"))
	s.mu.Lock()
	s.onPlace = func(n int) {
		if n == 2 {
			cancel()
		}
	}
	s.mu.Unlock()
	_, err := c.PlaceSlicedOrder(ctx, slicedBuy(3965))
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v (%T), want an *OrderStatusUnknownError that is context.Canceled", err, err)
	}
	wantSlicedResult(t, unknown.SlicedResult, 3965, []int64{1755, 1755, 455}, []string{"1001"}, false)
	if n := s.placed(); n != 2 {
		t.Fatalf("%d PlaceOrder requests reached the server, want 2", n)
	}
}

// Every refusal of contract section 5.7 comes before any order is sent.
func TestPlaceSlicedOrderRefusalsSendNoOrder(t *testing.T) {
	good := slicedSecurityInfo(`"65"`, `"1801"`)
	type refusal struct {
		name   string
		info   string
		change func(*ClientConfig)
		edit   func(*PlaceSlicedOrderParams)
		want   func(error) bool
		reads  int // GetSecurityInfo requests expected
	}
	invalid := func(err error) bool { var e *RequestValidationError; return errors.As(err, &e) }
	config := func(err error) bool { var e *ConfigurationError; return errors.As(err, &e) }
	parse := func(err error) bool { var e *ResponseParseError; return errors.As(err, &e) }
	cases := []refusal{
		{name: "unknown exchange", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Exchange = "XYZ" }, want: invalid},
		{name: "blank trading symbol", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Tradingsymbol = "  " }, want: invalid},
		{name: "quantity zero", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Quantity = 0 }, want: invalid},
		{name: "max slices negative", info: good, edit: func(p *PlaceSlicedOrderParams) { p.MaxSlices = -1 }, want: invalid},
		{name: "max slice quantity zero", info: good, edit: func(p *PlaceSlicedOrderParams) { p.MaxSliceQuantity = ptr(int64(0)) },
			want: invalid},
		{name: "no script master row", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Tradingsymbol = "NOSUCH" }, want: invalid},
		{name: "no lot size in the script master", info: good,
			edit: func(p *PlaceSlicedOrderParams) { p.Tradingsymbol = "TESTIDX26DEC100CE" }, want: invalid},
		{name: "lot size differs", info: slicedSecurityInfo(`"75"`, `"1801"`), want: invalid, reads: 1},
		{name: "freeze unknown without max slice quantity", info: slicedSecurityInfo(`"65"`, `""`), want: invalid, reads: 1},
		{name: "freeze quantity not an integer", info: slicedSecurityInfo(`"65"`, `"abc"`), want: parse, reads: 1,
			edit: func(p *PlaceSlicedOrderParams) { p.MaxSliceQuantity = ptr(int64(130)) }},
		{name: "not a whole number of lots", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Quantity = 100 },
			want: invalid, reads: 1},
		{name: "more slices than the default 25", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Quantity = 45630 },
			want: invalid, reads: 1},
		{name: "disclosed quantity above the smallest slice", info: good,
			edit: func(p *PlaceSlicedOrderParams) { p.Quantity = 3965; p.DisclosedQuantity = ptr(int64(520)) },
			want: invalid, reads: 1},
		{name: "place order's own check", info: good, edit: func(p *PlaceSlicedOrderParams) { p.Price = Price{} },
			want: invalid, reads: 1},
		{name: "raise mode with more slices than per second", info: good,
			change: func(cfg *ClientConfig) { cfg.RateLimitMode = RateLimitRaise },
			edit:   func(p *PlaceSlicedOrderParams) { p.Quantity = 11 * 65; p.MaxSliceQuantity = ptr(int64(65)) },
			want:   config, reads: 1},
		{name: "max wait below one second with more slices than per second", info: good,
			change: func(cfg *ClientConfig) { cfg.OrderRateLimitMaxWait = 999 * time.Millisecond },
			edit:   func(p *PlaceSlicedOrderParams) { p.Quantity = 11 * 65; p.MaxSliceQuantity = ptr(int64(65)) },
			want:   config, reads: 1},
		{name: "more slices than per minute", info: good,
			change: func(cfg *ClientConfig) { cfg.OrderRateLimitPerSecond, cfg.OrderRateLimitPerMinute = 2, 2 },
			edit:   func(p *PlaceSlicedOrderParams) { p.Quantity = 3 * 65; p.MaxSliceQuantity = ptr(int64(65)) },
			want:   config, reads: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, s, rec := slicedClient(t, tc.info, tc.change, nil, placeOK("1"))
			p := slicedBuy(1755)
			if tc.edit != nil {
				tc.edit(&p)
			}
			r, err := c.PlaceSlicedOrder(context.Background(), p)
			if r != nil || !tc.want(err) {
				t.Fatalf("PlaceSlicedOrder = %+v, %v (%T); want the refusal", r, err, err)
			}
			if n := s.placed(); n != 0 {
				t.Fatalf("%d PlaceOrder requests reached the server, want none", n)
			}
			reads := 0
			for _, line := range s.requests() {
				if line == "GetSecurityInfo" {
					reads++
				}
			}
			if reads != tc.reads {
				t.Errorf("%d GetSecurityInfo requests, want %d", reads, tc.reads)
			}
			if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
				t.Errorf("orders lines %q, want none", lines)
			}
		})
	}
}

// Other orders already sent this minute leave too little room for every slice: a *RateLimitError for
// PlaceOrder (no HTTP status, RetryAfter until the whole order fits) and nothing is sent.
func TestPlaceSlicedOrderNoRoomInTheMinute(t *testing.T) {
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`),
		func(cfg *ClientConfig) { cfg.OrderRateLimitPerMinute = 12 }, nil, placeOK("1"))
	for range 10 {
		if err := c.limiter.acquire(context.Background(), rateGroupOrders, "PlaceOrder"); err != nil {
			t.Fatal(err)
		}
	}
	p := slicedBuy(3 * 65)
	p.MaxSliceQuantity = ptr(int64(65))
	r, err := c.PlaceSlicedOrder(context.Background(), p)
	var limited *RateLimitError
	if r != nil || !errors.As(err, &limited) {
		t.Fatalf("PlaceSlicedOrder = %+v, %v (%T); want a *RateLimitError", r, err, err)
	}
	if limited.Endpoint != "PlaceOrder" || limited.HTTPStatus != nil || limited.RetryAfter == nil ||
		*limited.RetryAfter <= 50*time.Second || *limited.RetryAfter > time.Minute {
		t.Fatalf("Endpoint %q, HTTPStatus %v, RetryAfter %v", limited.Endpoint, limited.HTTPStatus, limited.RetryAfter)
	}
	if err.Error() != "client-side rate limit for orders (12 per minute)" {
		t.Errorf("message %q", err.Error())
	}
	if n := s.placed(); n != 0 {
		t.Fatalf("%d PlaceOrder requests reached the server, want none", n)
	}
}

// A blank freeze quantity with MaxSliceQuantity slices by MaxSliceQuantity.
func TestPlaceSlicedOrderFreezeUnknownUsesMaxSliceQuantity(t *testing.T) {
	c, s, _ := slicedClient(t, slicedSecurityInfo(`""`, `""`), nil, nil, placeOK("1"), placeOK("2"))
	p := slicedBuy(260)
	p.MaxSliceQuantity = ptr(int64(130))
	r, err := c.PlaceSlicedOrder(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	wantSlicedResult(t, r, 260, []int64{130, 130}, []string{"1", "2"}, true)
	if got, want := s.requests(), []string{"GetSecurityInfo", "PlaceOrder 130", "PlaceOrder 130"}; !slices.Equal(got, want) {
		t.Fatalf("requests %q, want %q", got, want)
	}
}

// Close while a slice is at the server: that slice is an unknown outcome carrying the partial result, nothing
// more is sent, and the run's summary line is logged while the run is still registered, so before Close
// returns (Close waits for the whole run, not only for the slice in flight).
func TestPlaceSlicedOrderClosedWhileASliceIsSentLogsTheSummaryBeforeCloseReturns(t *testing.T) {
	checkNoLeaks(t)
	handler := newRegisteredWhenLogged("place_sliced_order")
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, handler,
		placeOK("1001"), orderReply{status: 0}, placeOK("1003"))
	handler.client.Store(c)
	atServer := make(chan struct{})
	s.mu.Lock()
	s.onPlace = func(n int) {
		if n == 2 {
			close(atServer)
		}
	}
	s.mu.Unlock()
	errs := make(chan error, 1)
	go func() {
		_, err := c.PlaceSlicedOrder(context.Background(), slicedBuy(3965))
		errs <- err
	}()
	select {
	case <-atServer:
	case <-time.After(10 * time.Second):
		t.Fatal("the second slice did not reach the server")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	// Close has returned: the summary must already be there.
	var summaries []string
	for _, line := range handler.of(logOrders, slog.LevelWarn) {
		if strings.HasPrefix(line, "place_sliced_order") {
			summaries = append(summaries, line)
		}
	}
	checkOneLine(t, "WARNING", summaries,
		"place_sliced_order unknown: 1/3 slices placed, quantity 1755 placed, 2210 unsent", false)
	if got := handler.registered(); len(got) != 1 || got[0] < 1 {
		t.Fatalf("registered calls as the summary was logged: %v, want [>=1] (logged before the run ended)", got)
	}
	err := <-errs
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v (%T), want an *OrderStatusUnknownError", err, err)
	}
	wantSlicedResult(t, unknown.SlicedResult, 3965, []int64{1755, 1755, 455}, []string{"1001"}, false)
	if n := s.placed(); n != 2 {
		t.Fatalf("%d PlaceOrder requests reached the server, want 2", n)
	}
}

// A closed client refuses before anything is read.
func TestPlaceSlicedOrderOnAClosedClient(t *testing.T) {
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`), nil, nil, placeOK("1"))
	_ = c.Close()
	_, err := c.PlaceSlicedOrder(context.Background(), slicedBuy(65))
	var config *ConfigurationError
	if !errors.As(err, &config) {
		t.Fatalf("err = %v (%T), want a *ConfigurationError", err, err)
	}
	if got := s.requests(); len(got) != 0 {
		t.Fatalf("requests %q, want none", got)
	}
}
