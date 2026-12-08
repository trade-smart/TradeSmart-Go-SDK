package tradesmart

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/shopspring/decimal"
)

// readServer is a loopback server answering every request with body; it records the requests it saw.
type readServer struct {
	mu   sync.Mutex
	seen []string // "<endpoint> <body>"
}

func (s *readServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.seen)
}

// readClient starts a loopback server answering every request with body and returns a client on it.
func readClient(t *testing.T, body string) (*TradeSmart, *readServer) {
	t.Helper()
	rs := &readServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		rs.mu.Lock()
		rs.seen = append(rs.seen, strings.TrimPrefix(r.URL.Path, "/")+" "+string(raw))
		rs.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	cfg := memClientConfig()
	cfg.BaseURL = loopbackURL(t, srv.URL)
	c, err := newWithDeps(testClientID, &Options{AccessToken: NewSecret(testToken), Config: &cfg}, nil, testEnv(t))
	if err != nil {
		t.Fatalf("newWithDeps: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, rs
}

// fixture returns the text of specifications/test-fixtures/<name>.
func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "test-fixtures/"+name))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(data)
}

// noDataReply is the documented Not_Ok "no data" answer of a read.
const noDataReply = `{"stat":"Not_Ok","request_time":"15:05:38 20-06-2026","emsg":"Error Occurred : 5 \"no data\""}`

func eqDecimal(t *testing.T, what string, got *decimal.Decimal, want string) {
	t.Helper()
	if got == nil || !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("%s = %v, want %s", what, got, want)
	}
}

func eqString(t *testing.T, what string, got *string, want string) {
	t.Helper()
	if got == nil || *got != want {
		t.Errorf("%s = %v, want %q", what, got, want)
	}
}

func TestReadsParseTheirFixtures(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name    string
		fixture string
		check   func(t *testing.T, c *TradeSmart)
	}{
		{"Profile", "user_details_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Profile(ctx)
			if err != nil {
				t.Fatal(err)
			}
			eqString(t, "Uname", got.Uname, "Test User")
		}},
		{"Margins", "limits_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Margins(ctx)
			if err != nil {
				t.Fatal(err)
			}
			eqDecimal(t, "Cash", got.Cash, "0.00")
		}},
		{"Positions", "position_book_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Positions(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].NetQuantity == nil || *got[0].NetQuantity != 5 {
				t.Fatalf("positions = %+v", got)
			}
			eqString(t, "Tradingsymbol", got[0].Tradingsymbol, "TESTCO-EQ")
		}},
		{"Holdings", "holdings_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Holdings(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Holdqty == nil || *got[0].Holdqty != 10 || len(got[0].Instruments) != 1 {
				t.Fatalf("holdings = %+v", got)
			}
			eqDecimal(t, "LastPrice", got[0].Instruments[0].LastPrice, "105.25")
		}},
		{"Orders", "order_book_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Orders(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 13 {
				t.Fatalf("%d orders, want 13", len(got))
			}
			eqString(t, "OrderID", got[0].OrderID, "26062000004241")
		}},
		{"OrderHistory", "single_ord_hist_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.OrderHistory(ctx, "26062000004241")
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 {
				t.Fatalf("%d entries, want 2", len(got))
			}
			eqString(t, "OrderID", got[0].OrderID, "26062000004241")
		}},
		{"Trades", "trade_book_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Trades(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) == 0 {
				t.Fatal("no trades")
			}
			eqDecimal(t, "Flprc", got[0].Flprc, "1498.50")
		}},
		{"PendingGtts", "pending_gtts_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.PendingGtts(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 4 {
				t.Fatalf("%d GTTs, want 4", len(got))
			}
			eqString(t, "AlertID", got[0].AlertID, "26111200000010")
		}},
		{"TriggeredGtts", "triggered_gtts_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.TriggeredGtts(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 3 {
				t.Fatalf("%d GTTs, want 3", len(got))
			}
			eqString(t, "AlertID", got[0].AlertID, "26111200000010")
		}},
		{"GttAlertTypes", "enabled_gtts_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.GttAlertTypes(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 2 || got[0] != "ATP" || got[1] != "LTP" {
				t.Fatalf("alert types = %q", got)
			}
		}},
		{"SearchInstruments", "search_scrip_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.SearchInstruments(ctx, "TCS")
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 3 {
				t.Fatalf("%d matches, want 3", len(got))
			}
			eqString(t, "Tradingsymbol", got[1].Tradingsymbol, "TCS-EQ")
		}},
		{"Quote", "get_quotes_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.Quote(ctx, ExchangeNSE, "11536")
			if err != nil {
				t.Fatal(err)
			}
			eqDecimal(t, "LastPrice", got.LastPrice, "2099.00")
		}},
		{"SecurityInfo", "security_info_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.SecurityInfo(ctx, ExchangeNSE, "11536")
			if err != nil {
				t.Fatal(err)
			}
			if got.Frzqty == nil || *got.Frzqty != 47035 {
				t.Fatalf("Frzqty = %v", got.Frzqty)
			}
		}},
		{"OptionChain", "option_chain_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.OptionChain(ctx, ExchangeNFO, "TCS30JUN26C2280", PriceInt(2280), 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 4 {
				t.Fatalf("%d contracts, want 4", len(got))
			}
			eqDecimal(t, "StrikePrice", got[0].StrikePrice, "2280.00")
		}},
		{"HistoricalData", "tpseries_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.HistoricalData(ctx, ExchangeNSE, "22", nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 5 {
				t.Fatalf("%d candles, want 5", len(got))
			}
			eqDecimal(t, "Intc", got[0].Intc, "1585.25")
		}},
		{"DailyHistory", "eod_chart_success.json", func(t *testing.T, c *TradeSmart) {
			got, err := c.DailyHistory(ctx, ExchangeNSE, "RELIANCE-EQ", Date(2023, 8, 1), Date(2023, 8, 4))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 3 {
				t.Fatalf("%d candles, want 3", len(got))
			}
			eqDecimal(t, "Intc", got[0].Intc, "573.30")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, rs := readClient(t, fixture(t, tt.fixture))
			tt.check(t, c)
			if n := rs.count(); n != 1 {
				t.Errorf("%d request(s) sent, want 1", n)
			}
		})
	}
}

func TestListReadsReturnAnEmptySliceOnNoData(t *testing.T) {
	ctx := context.Background()
	calls := map[string]func(c *TradeSmart) (int, bool, error){
		"Positions": func(c *TradeSmart) (int, bool, error) { v, err := c.Positions(ctx); return len(v), v == nil, err },
		"Holdings":  func(c *TradeSmart) (int, bool, error) { v, err := c.Holdings(ctx, nil); return len(v), v == nil, err },
		"Orders":    func(c *TradeSmart) (int, bool, error) { v, err := c.Orders(ctx); return len(v), v == nil, err },
		"OrderHistory": func(c *TradeSmart) (int, bool, error) {
			v, err := c.OrderHistory(ctx, "1")
			return len(v), v == nil, err
		},
		"Trades":        func(c *TradeSmart) (int, bool, error) { v, err := c.Trades(ctx); return len(v), v == nil, err },
		"PendingGtts":   func(c *TradeSmart) (int, bool, error) { v, err := c.PendingGtts(ctx); return len(v), v == nil, err },
		"TriggeredGtts": func(c *TradeSmart) (int, bool, error) { v, err := c.TriggeredGtts(ctx); return len(v), v == nil, err },
		"GttAlertTypes": func(c *TradeSmart) (int, bool, error) { v, err := c.GttAlertTypes(ctx); return len(v), v == nil, err },
		"SearchInstruments": func(c *TradeSmart) (int, bool, error) {
			v, err := c.SearchInstruments(ctx, "X")
			return len(v), v == nil, err
		},
		"OptionChain": func(c *TradeSmart) (int, bool, error) {
			v, err := c.OptionChain(ctx, ExchangeNFO, "X", PriceInt(1), 1)
			return len(v), v == nil, err
		},
		"HistoricalData": func(c *TradeSmart) (int, bool, error) {
			v, err := c.HistoricalData(ctx, ExchangeNSE, "22", nil)
			return len(v), v == nil, err
		},
		"DailyHistory": func(c *TradeSmart) (int, bool, error) {
			v, err := c.DailyHistory(ctx, ExchangeNSE, "X", Epoch(1), Epoch(2))
			return len(v), v == nil, err
		},
	}
	for name, run := range calls {
		t.Run(name, func(t *testing.T) {
			c, _ := readClient(t, noDataReply)
			n, isNil, err := run(c)
			if err != nil {
				t.Fatalf("err = %v, want none", err)
			}
			if n != 0 || isNil {
				t.Fatalf("len = %d, nil = %v; want an empty, non-nil slice", n, isNil)
			}
		})
	}
}

func TestReadsRefuseMalformedSuccessReplies(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name, reply string
		run         func(c *TradeSmart) error
	}{
		{"values missing", `{"stat":"Ok"}`, func(c *TradeSmart) error { _, err := c.SearchInstruments(ctx, "X"); return err }},
		{"values not a list", `{"stat":"Ok","values":{}}`, func(c *TradeSmart) error {
			_, err := c.OptionChain(ctx, ExchangeNFO, "X", PriceInt(1), 1)
			return err
		}},
		{"list item not an object", `[1]`, func(c *TradeSmart) error { _, err := c.Orders(ctx); return err }},
		{"ai_ts not a list", `{"stat":"Ok","ai_ts":"LTP"}`, func(c *TradeSmart) error { _, err := c.GttAlertTypes(ctx); return err }},
		{"ai_ts item without text", `{"stat":"Ok","ai_ts":[{"ai_t":1}]}`, func(c *TradeSmart) error {
			_, err := c.GttAlertTypes(ctx)
			return err
		}},
		{"ai_ts item not an object", `{"stat":"Ok","ai_ts":["LTP"]}`, func(c *TradeSmart) error {
			_, err := c.GttAlertTypes(ctx)
			return err
		}},
		{"EOD element not JSON", `["{not json"]`, func(c *TradeSmart) error {
			_, err := c.DailyHistory(ctx, ExchangeNSE, "X", Epoch(1), Epoch(2))
			return err
		}},
		{"EOD element not an object", `["[1]"]`, func(c *TradeSmart) error {
			_, err := c.DailyHistory(ctx, ExchangeNSE, "X", Epoch(1), Epoch(2))
			return err
		}},
		{"EOD row fails", `["{\"ssboe\":{}}"]`, func(c *TradeSmart) error {
			_, err := c.DailyHistory(ctx, ExchangeNSE, "X", Epoch(1), Epoch(2))
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _, _ := memClient(t, nil, okReply(tt.reply))
			err := tt.run(c)
			var parse *ResponseParseError
			if !errors.As(err, &parse) {
				t.Fatalf("err = %v, want *ResponseParseError", err)
			}
		})
	}
}

func TestDailyHistoryAcceptsObjectElements(t *testing.T) {
	c, _, _ := memClient(t, nil, okReply(`[{"intc":"573.30"}]`))
	got, err := c.DailyHistory(context.Background(), ExchangeNSE, "X", Epoch(1), Epoch(2))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("%d rows, want 1", len(got))
	}
	eqDecimal(t, "Intc", got[0].Intc, "573.30")
}

func TestReadArgumentChecksSendNothing(t *testing.T) {
	ctx := context.Background()
	c, mem, _ := memClient(t, nil, okReply(`{"stat":"Ok"}`))
	checks := map[string]struct {
		field string
		run   func() error
	}{
		"SecurityInfo exchange": {"exch", func() error { _, err := c.SecurityInfo(ctx, "XYZ", "1"); return err }},
		"OptionChain exchange": {"exch", func() error {
			_, err := c.OptionChain(ctx, "XYZ", "X", PriceInt(1), 1)
			return err
		}},
		"OptionChain no strike":    {"strprc", func() error { _, err := c.OptionChain(ctx, ExchangeNFO, "X", Price{}, 1); return err }},
		"OptionChain blank strike": {"strprc", func() error { _, err := c.OptionChain(ctx, ExchangeNFO, "X", PriceText(" "), 1); return err }},
		"OptionChain bad strike":   {"strprc", func() error { _, err := c.OptionChain(ctx, ExchangeNFO, "X", PriceText("x"), 1); return err }},
		"HistoricalData exchange": {"exch", func() error {
			_, err := c.HistoricalData(ctx, "XYZ", "22", nil)
			return err
		}},
		"HistoricalData to": {"time", func() error {
			_, err := c.HistoricalData(ctx, ExchangeNSE, "22", &HistoricalDataOptions{To: TimeText("x")})
			return err
		}},
		"DailyHistory exchange": {"exch", func() error {
			_, err := c.DailyHistory(ctx, "XYZ", "X", Epoch(1), Epoch(2))
			return err
		}},
		"DailyHistory no from": {"time", func() error {
			_, err := c.DailyHistory(ctx, ExchangeNSE, "X", TimeInput{}, Epoch(2))
			return err
		}},
		"DailyHistory bad to": {"time", func() error {
			_, err := c.DailyHistory(ctx, ExchangeNSE, "X", Epoch(1), Date(2026, 2, 30))
			return err
		}},
	}
	for name, check := range checks {
		t.Run(name, func(t *testing.T) {
			err := check.run()
			var rve *RequestValidationError
			if !errors.As(err, &rve) || len(rve.Errors) != 1 || strings.Join(rve.Errors[0].Loc, ".") != check.field {
				t.Fatalf("err = %v, want one error on %s", err, check.field)
			}
		})
	}
	if n := mem.count(); n != 0 {
		t.Fatalf("%d request(s) sent, want none", n)
	}
}

func TestObjectReadsFailOnNoData(t *testing.T) {
	c, _ := readClient(t, noDataReply)
	_, err := c.Profile(context.Background())
	var api *APIError
	if !errors.As(err, &api) {
		t.Fatalf("err = %v, want an *APIError", err)
	}
}

func TestHistoricalDataRefusesANaiveDateTime(t *testing.T) {
	c, rs := readClient(t, fixture(t, "tpseries_success.json"))
	_, err := c.HistoricalData(context.Background(), ExchangeNSE, "22",
		&HistoricalDataOptions{From: TimeText("2026-11-30T09:15:00")})
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("err = %v, want *RequestValidationError", err)
	}
	if len(rve.Errors) != 1 || strings.Join(rve.Errors[0].Loc, ".") != "time" {
		t.Fatalf("errors = %+v, want field time", rve.Errors)
	}
	assertNoValueInError(t, err, "2026-11-30T09:15:00")
	if n := rs.count(); n != 0 {
		t.Fatalf("%d request(s) sent, want none", n)
	}
}

func TestReadValidationErrorsHoldNoValue(t *testing.T) {
	c, rs := readClient(t, `{"stat":"Ok"}`)
	ctx := context.Background()
	_, err := c.Quote(ctx, Exchange("SECRETX"), "2885")
	assertNoValueInError(t, err, "SECRETX")
	_, err = c.Holdings(ctx, &HoldingsOptions{Product: Product("SECRETP")})
	assertNoValueInError(t, err, "SECRETP")
	_, err = c.OptionChain(ctx, ExchangeNFO, "X", PriceText("SECRET1"), 99)
	var rve *RequestValidationError
	if !errors.As(err, &rve) || len(rve.Errors) != 2 {
		t.Fatalf("err = %v, want strprc and cnt refused together", err)
	}
	assertNoValueInError(t, err, "SECRET1", "99")
	_, err = c.HistoricalData(ctx, ExchangeNSE, "22", &HistoricalDataOptions{Interval: "SECRETI"})
	assertNoValueInError(t, err, "SECRETI")
	if n := rs.count(); n != 0 {
		t.Fatalf("%d request(s) sent, want none", n)
	}
}
