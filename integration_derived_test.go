package tradesmart

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// OptionGreeks, OptionChainSnapshot and Buildup over real loopback HTTP (contract sections 10.7, 11.3 and
// 11.4): the script master and the client's own Quote, OptionChain and HistoricalData calls, then the Greeks
// and analytics functions.

// derivedNFOText is the synthetic NFO script master of these tests: two NIFTY futures and options of three
// expiries (the rows of the Python client tests, plus an option that expired before derivedNow).
const derivedNFOText = "Exchange,Token,LotSize,Symbol,TradingSymbol,Expiry,Instrument,OptionType,StrikePrice,TickSize\n" +
	"NFO,1001,75,NIFTY,NIFTY26NOV26F,26-NOV-2026,FUTIDX,XX,-1,0.05\n" +
	"NFO,1002,75,NIFTY,NIFTY31DEC26F,31-DEC-2026,FUTIDX,XX,-1,0.05\n" +
	"NFO,2001,75,NIFTY,NIFTY26NOV26C24000,26-NOV-2026,OPTIDX,CE,24000,0.05\n" +
	"NFO,2002,75,NIFTY,NIFTY26NOV26P24000,26-NOV-2026,OPTIDX,PE,24000,0.05\n" +
	"NFO,2003,75,NIFTY,NIFTY19NOV26C24000,19-NOV-2026,OPTIDX,CE,24000,0.05\n" +
	"NFO,2004,75,NIFTY,NIFTY05NOV26C24000,05-NOV-2026,OPTIDX,CE,24000,0.05\n"

// derivedNow is the client's clock in these tests (the Python client tests' NOW).
var derivedNow = time.Date(2026, 11, 12, 10, 0, 0, 0, IST)

// derivedReply is one scripted answer: status 0 holds the request until the client goes away, status -1
// drops the connection (a transport failure).
type derivedReply struct {
	status int
	body   string
}

// The quote answers of these tests.
var (
	notOkQuote     = derivedReply{http.StatusOK, `{"stat":"Not_Ok","emsg":"Error Occurred : 5 \"no data\""}`}
	notFoundQuote  = derivedReply{http.StatusNotFound, `{"stat":"Not_Ok","emsg":"Not Found"}`}
	unreadable     = derivedReply{http.StatusOK, `this is not json`}
	sessionExpired = derivedReply{http.StatusOK, `{"stat":"Not_Ok","emsg":"Session Expired :  Invalid Session Key"}`}
	tooMany        = derivedReply{http.StatusTooManyRequests, `{"stat":"Not_Ok","emsg":"Too many requests"}`}
	serverFailed   = derivedReply{http.StatusInternalServerError, `{"stat":"Not_Ok","emsg":"Internal error"}`}
	connectionLost = derivedReply{status: -1}
)

// lpQuote is a GetQuotes answer for token with last price lp ("" leaves lp out).
func lpQuote(token, lp string) derivedReply {
	body := `{"stat":"Ok","exch":"NFO","token":"` + token + `"`
	if lp != "" {
		body += `,"lp":"` + lp + `"`
	}
	return derivedReply{http.StatusOK, body + "}"}
}

// derivedServer serves the script master (GET) and GetQuotes (by token), GetOptionChain and TPSeries
// (POST), recording "<endpoint> <token>" per request and the most requests it held at once. onQuote, when
// set, runs as the n-th GetQuotes (1-based) arrives, before it is answered.
type derivedServer struct {
	zip    []byte
	quotes map[string]derivedReply
	chain  derivedReply
	series derivedReply

	mu          sync.Mutex
	seen        []string
	payloads    []map[string]any
	inFlight    int
	maxInFlight int
	onQuote     func(n int)
}

func (s *derivedServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		s.mu.Lock()
		s.seen = append(s.seen, "GET")
		s.mu.Unlock()
		_, _ = w.Write(s.zip)
		return
	}
	raw, _ := io.ReadAll(r.Body)
	endpoint := strings.TrimPrefix(r.URL.Path, "/")
	var payload map[string]any
	_ = json.Unmarshal([]byte(strings.TrimPrefix(string(raw), "jData=")), &payload)
	s.mu.Lock()
	s.inFlight++
	s.maxInFlight = max(s.maxInFlight, s.inFlight)
	token, _ := payload["token"].(string)
	line := endpoint
	reply := derivedReply{http.StatusInternalServerError, `{"stat":"Not_Ok","emsg":"unexpected endpoint"}`}
	quotes := 0
	switch endpoint {
	case "GetQuotes":
		line += " " + token
		reply = lpQuote(token, "")
		if scripted, ok := s.quotes[token]; ok {
			reply = scripted
		}
	case "GetOptionChain":
		reply = s.chain
	case "TPSeries":
		reply = s.series
	}
	s.seen = append(s.seen, line)
	s.payloads = append(s.payloads, payload)
	for _, l := range s.seen {
		if strings.HasPrefix(l, "GetQuotes ") {
			quotes++
		}
	}
	onQuote := s.onQuote
	s.mu.Unlock()
	if endpoint == "GetQuotes" && onQuote != nil {
		onQuote(quotes)
	}
	done := func() {
		s.mu.Lock()
		s.inFlight--
		s.mu.Unlock()
	}
	switch reply.status {
	case 0:
		<-r.Context().Done()
		done()
		return
	case -1:
		done()
		panic(http.ErrAbortHandler)
	}
	done() // before the answer: the client may send its next request as soon as it has read this one
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(reply.status)
	_, _ = w.Write([]byte(reply.body))
}

// requests are the recorded requests, in order.
func (s *derivedServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

// payload is the JSON payload of the i-th POST request.
func (s *derivedServer) payload(i int) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.payloads[i]
}

// derivedClient starts s on a loopback server and returns a client to it: no read retries (each request is
// counted once) and the clock at derivedNow.
func derivedClient(t *testing.T, s *derivedServer) *TradeSmart {
	t.Helper()
	if s.zip == nil {
		s.zip = zipOf(t, "NFO_symbols.txt", derivedNFOText)
	}
	srv := httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(srv.Close)
	c := loopbackClient(t, srv, func(cfg *ClientConfig) {
		cfg.ScriptMasterBaseURL = loopbackURL(t, srv.URL)
		cfg.ReadTimeout = 10 * time.Second
		cfg.MaxRetries = 0
	}, nil)
	c.scripts.now = func() time.Time { return derivedNow }
	return c
}

// wantRequests fails unless the server saw exactly want, in order.
func wantRequests(t *testing.T, s *derivedServer, want ...string) {
	t.Helper()
	if got := s.requests(); !slices.Equal(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

// ---- OptionGreeks (section 10.7) ----

func TestDerivedOptionGreeksRefusesBeforeAnyRequest(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	cases := []struct {
		name     string
		exchange Exchange
		opts     *OptionGreeksOptions
		want     string
	}{
		{"NaN rate", ExchangeNFO, &OptionGreeksOptions{Rate: &nan}, "rate must be a finite number, got nan"},
		{"infinite dividend yield", ExchangeNFO, &OptionGreeksOptions{DividendYield: &inf},
			"dividend_yield must be a finite number, got inf"},
		{"the rate before the prices", ExchangeNFO,
			&OptionGreeksOptions{Rate: &nan, OptionPrice: PriceText("abc")}, "rate must be a finite number"},
		{"option price text", ExchangeNFO, &OptionGreeksOptions{OptionPrice: PriceText("abc")},
			"option_price must be a finite number"},
		{"underlying price text", ExchangeNFO, &OptionGreeksOptions{UnderlyingPrice: PriceText("1,0")},
			"underlying_price must be a finite number"},
		{"spot price text", ExchangeNFO, &OptionGreeksOptions{SpotPrice: PriceText("NaN")},
			"spot_price must be a finite number"},
		{"the prices before both prices", ExchangeNFO,
			&OptionGreeksOptions{SpotPrice: PriceInt(24050), UnderlyingPrice: PriceText("x")}, "underlying_price"},
		{"spot and underlying", ExchangeNFO,
			&OptionGreeksOptions{SpotPrice: PriceInt(24050), UnderlyingPrice: PriceInt(24100)},
			"pass spot_price (Black-Scholes-Merton) or underlying_price (Black-76), not both"},
		{"spot and a NaN underlying", ExchangeNFO,
			&OptionGreeksOptions{SpotPrice: PriceInt(24050), UnderlyingPrice: PriceFloat(nan)}, "not both"},
		{"expiry time 25:00", ExchangeNFO, &OptionGreeksOptions{ExpiryTime: "25:00"}, "expiry_time"},
		{"expiry time 9:15", ExchangeNFO, &OptionGreeksOptions{ExpiryTime: "9:15"}, "expiry_time"},
		{"expiry time 14:60", ExchangeNFO, &OptionGreeksOptions{ExpiryTime: "14:60"}, "expiry_time"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &derivedServer{}
			c := derivedClient(t, s)
			g, err := c.OptionGreeks(context.Background(), tc.exchange, "NIFTY26NOV26C24000", tc.opts)
			if g != nil || !errors.Is(err, greeks.ErrInvalidInput) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, %v; want an error wrapping greeks.ErrInvalidInput with %q", g, err, tc.want)
			}
			wantRequests(t, s)
		})
	}
	t.Run("unknown exchange", func(t *testing.T) {
		s := &derivedServer{}
		c := derivedClient(t, s)
		_, err := c.OptionGreeks(context.Background(), Exchange("XYZ"), "NIFTY26NOV26C24000", nil)
		var refused *RequestValidationError
		if !errors.As(err, &refused) || refused.Errors[0].Loc[0] != "exch" {
			t.Fatalf("error %v, want a *RequestValidationError on exch", err)
		}
		wantRequests(t, s)
	})
	t.Run("a price message never holds the value", func(t *testing.T) {
		c := derivedClient(t, &derivedServer{})
		_, err := c.OptionGreeks(context.Background(), ExchangeNFO, "NIFTY26NOV26C24000",
			&OptionGreeksOptions{OptionPrice: PriceText("123.4x")})
		if err == nil || strings.Contains(err.Error(), "123.4x") {
			t.Fatalf("error %v, want one without the price text", err)
		}
	})
}

// pythonGreeks is the result Python's option_greeks() gives for one case (tests/unit: the same rows and
// clock; floats printed with repr).
type pythonGreeks struct {
	price, iv, delta, gamma, theta, vega, rho *float64
	status                                    string
	years                                     float64
	optionTsym                                string
	optionPrice                               *float64
	underlyingTsym                            *string
	underlyingPrice, forward                  *float64
	sameExpiry                                *bool
	model                                     string
	rate, dividendYield                       float64
	expiry                                    string
}

func fp(v float64) *float64 { return &v }
func sp(v string) *string   { return &v }
func bp(v bool) *bool       { return &v }

// sameFloat compares two optional floats within rel 1e-9 (abs 1e-12 near zero).
func sameFloat(got, want *float64) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	return math.Abs(*got-*want) <= max(1e-12, 1e-9*math.Abs(*want))
}

func checkPythonGreeks(t *testing.T, g *greeks.OptionGreeks, want pythonGreeks) {
	t.Helper()
	floats := []struct {
		name      string
		got, want *float64
	}{
		{"Price", g.Price, want.price}, {"IV", g.IV, want.iv}, {"Delta", g.Delta, want.delta},
		{"Gamma", g.Gamma, want.gamma}, {"Theta", g.Theta, want.theta}, {"Vega", g.Vega, want.vega},
		{"Rho", g.Rho, want.rho}, {"YearsToExpiry", &g.YearsToExpiry, &want.years},
		{"OptionPrice", g.OptionPrice, want.optionPrice}, {"UnderlyingPrice", g.UnderlyingPrice, want.underlyingPrice},
		{"Forward", g.Forward, want.forward}, {"Rate", &g.Rate, &want.rate},
		{"DividendYield", &g.DividendYield, &want.dividendYield},
	}
	for _, f := range floats {
		if !sameFloat(f.got, f.want) {
			t.Errorf("%s = %v, want %v", f.name, valueOf(f.got), valueOf(f.want))
		}
	}
	if g.Status != want.status || g.Model != want.model || g.OptionTradingsymbol != want.optionTsym {
		t.Errorf("status, model, option = %q, %q, %q; want %q, %q, %q", g.Status, g.Model, g.OptionTradingsymbol,
			want.status, want.model, want.optionTsym)
	}
	if (g.UnderlyingTradingsymbol == nil) != (want.underlyingTsym == nil) ||
		(want.underlyingTsym != nil && *g.UnderlyingTradingsymbol != *want.underlyingTsym) {
		t.Errorf("UnderlyingTradingsymbol = %v, want %v", valueOf(g.UnderlyingTradingsymbol), valueOf(want.underlyingTsym))
	}
	if (g.SameExpiryFuture == nil) != (want.sameExpiry == nil) ||
		(want.sameExpiry != nil && *g.SameExpiryFuture != *want.sameExpiry) {
		t.Errorf("SameExpiryFuture = %v, want %v", valueOf(g.SameExpiryFuture), valueOf(want.sameExpiry))
	}
	if got := g.Expiry.Format(time.RFC3339); got != want.expiry {
		t.Errorf("Expiry = %s, want %s", got, want.expiry)
	}
	if got := g.CalculatedAt.Format(time.RFC3339); got != "2026-11-12T10:00:00+05:30" {
		t.Errorf("CalculatedAt = %s, want derivedNow in IST", got)
	}
}

func valueOf[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestDerivedOptionGreeksMatchesPython(t *testing.T) {
	expiredTail := []*float64{nil, fp(1), fp(0), fp(0), fp(0), fp(0)}
	cases := []struct {
		name     string
		tsym     string
		quotes   map[string]derivedReply
		opts     *OptionGreeksOptions
		requests []string
		want     pythonGreeks
	}{
		{
			name: "black76 on a same-expiry future", tsym: "NIFTY26NOV26C24000",
			quotes:   map[string]derivedReply{"1001": lpQuote("1001", "24100"), "2001": lpQuote("2001", "300")},
			requests: []string{"GET", "GetQuotes 1001", "GetQuotes 2001"},
			want: pythonGreeks{
				price: fp(300.0), iv: fp(0.13068127349710662), delta: fp(0.5676469207267871),
				gamma: fp(0.0006303150938668557), theta: fp(-8.510949813192214), vega: fp(18.650554663045902),
				rho: fp(-0.11695205479451984), status: "ok", years: 0.03898401826484018,
				optionTsym: "NIFTY26NOV26C24000", optionPrice: fp(300), underlyingTsym: sp("NIFTY26NOV26F"),
				underlyingPrice: fp(24100), forward: fp(24100), sameExpiry: bp(true), model: "black76",
				rate: 0.065, dividendYield: 0, expiry: "2026-11-26T15:30:00+05:30",
			},
		},
		{
			name: "black76 carried from a later future", tsym: "nifty19nov26c24000 ",
			quotes:   map[string]derivedReply{"1001": lpQuote("1001", "24100"), "2003": lpQuote("2003", "180")},
			opts:     &OptionGreeksOptions{Rate: fp(0.07), DividendYield: fp(0.01)},
			requests: []string{"GET", "GetQuotes 1001", "GetQuotes 2003"},
			want: pythonGreeks{
				price: fp(180.0), iv: fp(0.10461200787147865), delta: fp(0.5829931624344485),
				gamma: fp(0.0010992235637751447), theta: fp(-9.51454463943533), vega: fp(13.197678766523175),
				rho: fp(-0.03565068493150649), status: "ok", years: 0.01980593607305936,
				optionTsym: "NIFTY19NOV26C24000", optionPrice: fp(180), underlyingTsym: sp("NIFTY26NOV26F"),
				underlyingPrice: fp(24100), forward: fp(24072.284442146203), sameExpiry: bp(false), model: "black76",
				rate: 0.07, dividendYield: 0.01, expiry: "2026-11-19T15:30:00+05:30",
			},
		},
		{
			name: "bsm on a given spot", tsym: "NIFTY26NOV26C24000",
			quotes:   map[string]derivedReply{"2001": lpQuote("2001", "300")},
			opts:     &OptionGreeksOptions{DividendYield: fp(0.02), SpotPrice: PriceOf(decimal.RequireFromString("24050"))},
			requests: []string{"GET", "GetQuotes 2001"},
			want: pythonGreeks{
				price: fp(300.0), iv: fp(0.13303206145866084), delta: fp(0.5627874688665987),
				gamma: fp(0.0006230980289302516), theta: fp(-10.35256008322729), vega: fp(18.69086762363473),
				rho: fp(5.159549875412717), status: "ok", years: 0.03898401826484018,
				optionTsym: "NIFTY26NOV26C24000", optionPrice: fp(300), underlyingPrice: fp(24050), model: "bsm",
				rate: 0.065, dividendYield: 0.02, expiry: "2026-11-26T15:30:00+05:30",
			},
		},
		{
			name: "expired: the option is not quoted", tsym: "NIFTY05NOV26C24000",
			quotes:   map[string]derivedReply{"1001": lpQuote("1001", "24100"), "2004": lpQuote("2004", "5")},
			requests: []string{"GET", "GetQuotes 1001"},
			want: pythonGreeks{
				price: fp(10.04091874243386), iv: expiredTail[0], delta: expiredTail[1], gamma: expiredTail[2],
				theta: expiredTail[3], vega: expiredTail[4], rho: expiredTail[5], status: "expired",
				years: -0.018550228310502282, optionTsym: "NIFTY05NOV26C24000", underlyingTsym: sp("NIFTY26NOV26F"),
				underlyingPrice: fp(24100), forward: fp(24010.040918742434), sameExpiry: bp(false), model: "black76",
				rate: 0.065, dividendYield: 0, expiry: "2026-11-05T15:30:00+05:30",
			},
		},
		{
			name: "every price given and an expiry time: nothing quoted", tsym: "NIFTY26NOV26P24000",
			opts: &OptionGreeksOptions{OptionPrice: PriceText(" 210.50 "), UnderlyingPrice: PriceFloat(24100.5),
				ExpiryTime: "14:00"},
			requests: []string{"GET"},
			want: pythonGreeks{
				price: fp(210.5), iv: fp(0.13658733968326345), delta: fp(-0.4319069901884631),
				gamma: fp(0.0006049328296550443), theta: fp(-8.942119923087198), vega: fp(18.627068727570506),
				rho: fp(-0.08170091324200984), status: "ok", years: 0.03881278538812785,
				optionTsym: "NIFTY26NOV26P24000", optionPrice: fp(210.5), underlyingPrice: fp(24100.5),
				forward: fp(24100.5), model: "black76", rate: 0.065, dividendYield: 0,
				expiry: "2026-11-26T14:00:00+05:30",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &derivedServer{quotes: tc.quotes}
			c := derivedClient(t, s)
			g, err := c.OptionGreeks(context.Background(), ExchangeNFO, tc.tsym, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			checkPythonGreeks(t, g, tc.want)
			wantRequests(t, s, tc.requests...)
		})
	}
}

func TestDerivedOptionGreeksOptionPriceGivenSkipsTheOptionQuote(t *testing.T) {
	s := &derivedServer{quotes: map[string]derivedReply{"1001": lpQuote("1001", "24100")}}
	c := derivedClient(t, s)
	g, err := c.OptionGreeks(context.Background(), Exchange("nfo"), "NIFTY26NOV26C24000",
		&OptionGreeksOptions{OptionPrice: PriceInt(300), ExpiryTime: "15:30:00"})
	if err != nil {
		t.Fatal(err)
	}
	if !sameFloat(g.IV, fp(0.13068127349710662)) || g.SameExpiryFuture == nil || !*g.SameExpiryFuture {
		t.Errorf("IV %v, SameExpiryFuture %v; want Python's same-expiry result", valueOf(g.IV), valueOf(g.SameExpiryFuture))
	}
	wantRequests(t, s, "GET", "GetQuotes 1001")
	if p := s.payload(0); p["exch"] != "NFO" || p["token"] != "1001" {
		t.Errorf("quote payload %v, want exch NFO, token 1001", p)
	}
}

func TestDerivedOptionGreeksWithoutAUsablePriceIsNoPrice(t *testing.T) {
	cases := []struct {
		name     string
		tsym     string
		quotes   map[string]derivedReply
		opts     *OptionGreeksOptions
		requests []string
	}{
		{"a NaN option price", "NIFTY26NOV26C24000", map[string]derivedReply{"1001": lpQuote("1001", "24100")},
			&OptionGreeksOptions{OptionPrice: PriceFloat(math.NaN())}, []string{"GET", "GetQuotes 1001"}},
		{"an option price beyond float64", "NIFTY26NOV26C24000",
			map[string]derivedReply{"1001": lpQuote("1001", "24100")},
			&OptionGreeksOptions{OptionPrice: PriceText("1e400")}, []string{"GET", "GetQuotes 1001"}},
		{"an infinite underlying price", "NIFTY26NOV26C24000", nil,
			&OptionGreeksOptions{UnderlyingPrice: PriceFloat(math.Inf(1)), OptionPrice: PriceInt(300)},
			[]string{"GET"}},
		{"a quote without lp", "NIFTY26NOV26C24000",
			map[string]derivedReply{"1001": lpQuote("1001", "24100"), "2001": lpQuote("2001", "")}, nil,
			[]string{"GET", "GetQuotes 1001", "GetQuotes 2001"}},
		{"an expired option whose future is refused", "NIFTY05NOV26C24000",
			map[string]derivedReply{"1001": notOkQuote}, nil, []string{"GET", "GetQuotes 1001"}},
		{"an expired option whose future is not found", "NIFTY05NOV26C24000",
			map[string]derivedReply{"1001": notFoundQuote}, nil, []string{"GET", "GetQuotes 1001"}},
		{"an expired option whose future quote is unreadable", "NIFTY05NOV26C24000",
			map[string]derivedReply{"1001": unreadable}, nil, []string{"GET", "GetQuotes 1001"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &derivedServer{quotes: tc.quotes}
			c := derivedClient(t, s)
			g, err := c.OptionGreeks(context.Background(), ExchangeNFO, tc.tsym, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if g.Status != "no_price" || g.Price != nil || g.IV != nil || g.Delta != nil {
				t.Errorf("status %q, price %v, iv %v; want no_price and no values", g.Status, valueOf(g.Price), valueOf(g.IV))
			}
			wantRequests(t, s, tc.requests...)
		})
	}
	t.Run("the NaN option price is reported as none", func(t *testing.T) {
		c := derivedClient(t, &derivedServer{quotes: map[string]derivedReply{"1001": lpQuote("1001", "24100")}})
		g, err := c.OptionGreeks(context.Background(), ExchangeNFO, "NIFTY26NOV26C24000",
			&OptionGreeksOptions{OptionPrice: PriceFloat(math.NaN())})
		if err != nil || g.OptionPrice != nil || g.UnderlyingPrice == nil {
			t.Fatalf("got %+v, %v; want OptionPrice nil and the quoted underlying", g, err)
		}
	})
}

func TestDerivedOptionGreeksQuoteFailures(t *testing.T) {
	t.Run("a live option's refused future quote is returned", func(t *testing.T) {
		s := &derivedServer{quotes: map[string]derivedReply{"1001": notOkQuote}}
		c := derivedClient(t, s)
		_, err := c.OptionGreeks(context.Background(), ExchangeNFO, "NIFTY26NOV26C24000", nil)
		var api *APIError
		if !errors.As(err, &api) {
			t.Fatalf("error %v, want an *APIError", err)
		}
		wantRequests(t, s, "GET", "GetQuotes 1001")
	})
	t.Run("an expired option's session error is returned", func(t *testing.T) {
		s := &derivedServer{quotes: map[string]derivedReply{"1001": sessionExpired}}
		c := derivedClient(t, s)
		_, err := c.OptionGreeks(context.Background(), ExchangeNFO, "NIFTY05NOV26C24000", nil)
		var auth *AuthenticationError
		if !errors.As(err, &auth) {
			t.Fatalf("error %v, want an *AuthenticationError", err)
		}
	})
	t.Run("a refused option quote is returned", func(t *testing.T) {
		s := &derivedServer{quotes: map[string]derivedReply{"1001": lpQuote("1001", "24100"), "2001": notOkQuote}}
		c := derivedClient(t, s)
		_, err := c.OptionGreeks(context.Background(), ExchangeNFO, "NIFTY26NOV26C24000", nil)
		var api *APIError
		if !errors.As(err, &api) {
			t.Fatalf("error %v, want an *APIError", err)
		}
	})
	t.Run("an option not in the script master", func(t *testing.T) {
		s := &derivedServer{}
		c := derivedClient(t, s)
		_, err := c.OptionGreeks(context.Background(), ExchangeNFO, "NIFTY26NOV26C99999", nil)
		if !errors.Is(err, greeks.ErrInvalidInput) || !strings.Contains(err.Error(), "not found") {
			t.Fatalf("error %v, want greeks.ErrInvalidInput (not found)", err)
		}
		wantRequests(t, s, "GET")
	})
}

// ---- OptionChainSnapshot (section 11.4) ----

// chainQuote is a GetQuotes answer with lp, oi, v and c.
func chainQuote(token, lp, oi, v, c string) derivedReply {
	return derivedReply{http.StatusOK, `{"stat":"Ok","exch":"NFO","token":"` + token + `","lp":"` + lp +
		`","oi":"` + oi + `","v":"` + v + `","c":"` + c + `"}`}
}

func TestDerivedOptionChainSnapshotQuotesEachContractInTurn(t *testing.T) {
	s := &derivedServer{
		chain: derivedReply{http.StatusOK, fixture(t, "option_chain_success.json")},
		quotes: map[string]derivedReply{
			"175200": chainQuote("175200", "50", "1000", "10", "45"),
			"144182": chainQuote("144182", "40", "2000", "20", "35"),
			"175201": chainQuote("175201", "30", "3000", "30", "25"),
			"144183": chainQuote("144183", "60", "500", "40", "55"),
		},
	}
	c := derivedClient(t, s)
	snap, err := c.OptionChainSnapshot(context.Background(), Exchange("nfo"), "TCS30JUN26C2300", PriceInt(2300), 2)
	if err != nil {
		t.Fatal(err)
	}
	wantRequests(t, s, "GetOptionChain", "GetQuotes 175200", "GetQuotes 144182", "GetQuotes 175201",
		"GetQuotes 144183")
	if s.maxInFlight != 1 {
		t.Errorf("at most %d requests in flight, want 1 (sequential)", s.maxInFlight)
	}
	if p := s.payload(0); p["cnt"] != "2" || p["strprc"] != "2300" || p["tsym"] != "TCS30JUN26C2300" {
		t.Errorf("chain payload %v", p)
	}
	if snap.Exchange != "NFO" || snap.Tradingsymbol != "TCS30JUN26C2300" || !snap.FetchedAt.Equal(derivedNow) ||
		snap.FetchedAt.Location() != IST || len(snap.Missing) != 0 {
		t.Errorf("snapshot %s %s %v missing %q", snap.Exchange, snap.Tradingsymbol, snap.FetchedAt, snap.Missing)
	}
	var got []string
	for _, r := range snap.Rows {
		got = append(got, r.Strike.String()+" "+r.OptionType+" "+r.Tradingsymbol+" "+r.Token+" "+
			r.LastPrice.String()+" "+r.OpenInterest.String()+" "+r.Volume.String()+" "+r.Close.String())
		if r.Bid != nil || r.Ask != nil || r.PreviousOpenInterest != nil || r.UpdatedAt != nil {
			t.Errorf("row %s %s: the live-chain fields are set", r.Strike, r.OptionType)
		}
	}
	want := []string{
		"2280 CE TCS30JUN26C2280 175200 50 1000 10 45",
		"2280 PE TCS30JUN26P2280 175201 30 3000 30 25",
		"2300 CE TCS30JUN26C2300 144182 40 2000 20 35",
		"2300 PE TCS30JUN26P2300 144183 60 500 40 55",
	}
	if !slices.Equal(got, want) {
		t.Errorf("rows\n%q\nwant\n%q", got, want)
	}
	pcr, err := snap.PCR("oi")
	if err != nil || pcr == nil || pcr.StringFixed(4) != "1.1667" {
		t.Errorf("PCR(oi) = %v, %v; want 3500/3000", pcr, err)
	}
	if mp := snap.MaxPain(); mp == nil || !mp.Strike.Equal(decimal.NewFromInt(2280)) {
		t.Errorf("MaxPain = %+v, want strike 2280", mp)
	}
}

func TestDerivedOptionChainSnapshotMissingContracts(t *testing.T) {
	chain := `{"stat":"Ok","values":[` +
		`{"exch":"NFO","token":"11","tsym":"OPT2300PE","optt":"PE","strprc":"2300.00"},` +
		`{"exch":"NFO","token":"12","tsym":"OPT2300CE","optt":"CE","strprc":"2300.00"},` +
		`{"exch":"NFO","token":"13","tsym":"OPT2320CE","optt":"CE","strprc":"2320.00"},` +
		`{"exch":"NFO","token":"14","tsym":"OPT2340CE","optt":"CE","strprc":"2340.00"},` +
		`{"exch":"NFO","tsym":"NOTOKEN","optt":"CE","strprc":"2360.00"},` +
		`{"exch":"NFO","optt":"XX","strprc":"2380.00"},` +
		`{"exch":"NFO","token":"9","strprc":"2400.00"},` +
		`{"exch":"NFO"},` +
		`{"exch":"NFO","token":"15","tsym":"OPT2280PE","optt":" pe ","strprc":"2280.00"}` +
		`]}`
	s := &derivedServer{
		chain: derivedReply{http.StatusOK, chain},
		quotes: map[string]derivedReply{
			"11": chainQuote("11", "5", "10", "1", "4"),
			"12": notOkQuote,
			"13": notFoundQuote,
			"14": unreadable,
			"9":  chainQuote("9", "1", "1", "1", "1"),
			"15": chainQuote("15", "7", "20", "2", "6"),
		},
	}
	c := derivedClient(t, s)
	snap, err := c.OptionChainSnapshot(context.Background(), ExchangeNFO, "OPT2300CE", PriceInt(2300), 3)
	if err != nil {
		t.Fatal(err)
	}
	wantRequests(t, s, "GetOptionChain", "GetQuotes 11", "GetQuotes 12", "GetQuotes 13", "GetQuotes 14",
		"GetQuotes 9", "GetQuotes 15")
	wantMissing := []string{"OPT2300CE", "OPT2320CE", "OPT2340CE", "NOTOKEN", "2380.00 XX", "9", "? ?"}
	if !slices.Equal(snap.Missing, wantMissing) {
		t.Errorf("Missing = %q, want %q", snap.Missing, wantMissing)
	}
	var rows []string
	for _, r := range snap.Rows {
		rows = append(rows, r.Tradingsymbol+" "+r.OptionType)
	}
	if want := []string{"OPT2280PE PE", "OPT2300PE PE"}; !slices.Equal(rows, want) {
		t.Errorf("rows %q, want %q", rows, want)
	}
}

func TestDerivedOptionChainSnapshotReturnsOtherErrors(t *testing.T) {
	cases := []struct {
		name  string
		reply derivedReply
		is    func(error) bool
	}{
		{"session expired", sessionExpired, func(err error) bool { var e *AuthenticationError; return errors.As(err, &e) }},
		{"rate limited", tooMany, func(err error) bool { var e *RateLimitError; return errors.As(err, &e) }},
		{"server error", serverFailed, func(err error) bool { var e *ServerError; return errors.As(err, &e) }},
		{"transport", connectionLost, func(err error) bool {
			var e *TransportError
			return errors.As(err, &e)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &derivedServer{
				chain:  derivedReply{http.StatusOK, fixture(t, "option_chain_success.json")},
				quotes: map[string]derivedReply{"175200": chainQuote("175200", "1", "1", "1", "1"), "144182": tc.reply},
			}
			c := derivedClient(t, s)
			snap, err := c.OptionChainSnapshot(context.Background(), ExchangeNFO, "TCS30JUN26C2300", PriceInt(2300), 2)
			if snap != nil || !tc.is(err) {
				t.Fatalf("got %v, %v (%T)", snap, err, err)
			}
			wantRequests(t, s, "GetOptionChain", "GetQuotes 175200", "GetQuotes 144182")
		})
	}
	t.Run("the chain call's own failure", func(t *testing.T) {
		s := &derivedServer{chain: derivedReply{http.StatusOK, `{"stat":"Not_Ok","emsg":"Invalid Trading Symbol"}`}}
		c := derivedClient(t, s)
		_, err := c.OptionChainSnapshot(context.Background(), ExchangeNFO, "TCS30JUN26C2300", PriceInt(2300), 2)
		var api *APIError
		if !errors.As(err, &api) {
			t.Fatalf("error %v, want an *APIError", err)
		}
		wantRequests(t, s, "GetOptionChain")
	})
	for _, count := range []int{-1, 51} {
		t.Run("count "+strconv.Itoa(count), func(t *testing.T) {
			s := &derivedServer{}
			c := derivedClient(t, s)
			_, err := c.OptionChainSnapshot(context.Background(), ExchangeNFO, "TCS30JUN26C2300", PriceInt(2300), count)
			var refused *RequestValidationError
			if !errors.As(err, &refused) || refused.Errors[0].Loc[0] != "cnt" {
				t.Fatalf("error %v, want a *RequestValidationError on cnt", err)
			}
			wantRequests(t, s)
		})
	}
}

// TestOptionChainSnapshotZeroCountUsesDefault: a count of 0 asks for the contract default 25 strikes, as
// Python's option_chain_snapshot(count=25) and the live chain's Count 0 do.
func TestOptionChainSnapshotZeroCountUsesDefault(t *testing.T) {
	s := &derivedServer{
		chain:  derivedReply{http.StatusOK, fixture(t, "option_chain_success.json")},
		quotes: map[string]derivedReply{},
	}
	for _, token := range []string{"175200", "144182", "175201", "144183"} {
		s.quotes[token] = chainQuote(token, "1", "1", "1", "1")
	}
	c := derivedClient(t, s)
	if _, err := c.OptionChainSnapshot(context.Background(), ExchangeNFO, "TCS30JUN26C2300", PriceInt(2300), 0); err != nil {
		t.Fatal(err)
	}
	if p := s.payload(0); p["cnt"] != "25" {
		t.Errorf("chain payload cnt = %q, want 25", p["cnt"])
	}
}

func TestDerivedOptionChainSnapshotCancelledStopsTheQuotes(t *testing.T) {
	checkNoLeaks(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &derivedServer{
		chain:  derivedReply{http.StatusOK, fixture(t, "option_chain_success.json")},
		quotes: map[string]derivedReply{"175201": {status: 0}},
		onQuote: func(n int) {
			if n == 3 {
				cancel()
			}
		},
	}
	c := derivedClient(t, s)
	snap, err := c.OptionChainSnapshot(ctx, ExchangeNFO, "TCS30JUN26C2300", PriceInt(2300), 2)
	if snap != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, %v; want context.Canceled", snap, err)
	}
	_ = c.Close()
	wantRequests(t, s, "GetOptionChain", "GetQuotes 175200", "GetQuotes 144182", "GetQuotes 175201")
}

// ---- Buildup (section 11.3) ----

func TestDerivedBuildupSinceOpen(t *testing.T) {
	s := &derivedServer{
		quotes: map[string]derivedReply{"11536": {http.StatusOK, fixture(t, "get_quotes_success.json")}},
		series: derivedReply{http.StatusOK, fixture(t, "tpseries_success.json")},
	}
	c := derivedClient(t, s)
	b, err := c.Buildup(context.Background(), Exchange("nse"), "11536")
	if err != nil {
		t.Fatal(err)
	}
	wantRequests(t, s, "GetQuotes 11536", "TPSeries")
	p := s.payload(1)
	midnight := time.Date(2026, 11, 12, 0, 0, 0, 0, IST)
	if p["exch"] != "NSE" || p["token"] != "11536" || p["intrv"] != "1" ||
		p["st"] != strconv.FormatInt(midnight.Unix(), 10) || p["et"] != strconv.FormatInt(derivedNow.Unix(), 10) {
		t.Errorf("TPSeries payload %v, want 00:00 IST to now at interval 1", p)
	}
	if b.Basis != "since_open" || b.State != analytics.BuildupNeutral || b.PriceChange == nil ||
		b.PriceChange.String() != "-26" || b.OIChange == nil || !b.OIChange.IsZero() {
		t.Errorf("reading %+v (price %v, oi %v), want neutral, -26, 0", b, valueOf(b.PriceChange), valueOf(b.OIChange))
	}
}

func TestDerivedBuildupStates(t *testing.T) {
	series := func(intois ...string) derivedReply {
		var items []string
		for i, v := range intois {
			item := `{"stat":"Ok","time":"12-11-2026 09:1` + strconv.Itoa(i) + `:00","intc":"10"`
			if v != "" {
				item += `,"intoi":"` + v + `"`
			}
			items = append(items, item+"}")
		}
		return derivedReply{http.StatusOK, "[" + strings.Join(items, ",") + "]"}
	}
	cases := []struct {
		name      string
		quote     derivedReply
		series    derivedReply
		state     analytics.Buildup
		price, oi string
	}{
		{"short buildup", lpCloseQuote("99.5", "100"), series("1500", "", "-200"), analytics.BuildupShortBuildup,
			"-0.5", "1300"},
		{"long buildup", lpCloseQuote("101", "100"), series("5"), analytics.BuildupLongBuildup, "1", "5"},
		{"no intoi", lpCloseQuote("101", "100"), series("", ""), analytics.BuildupNeutral, "1", ""},
		{"no close", lpQuote("1", "101"), series("5"), analytics.BuildupNeutral, "", "5"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &derivedServer{quotes: map[string]derivedReply{"1": tc.quote}, series: tc.series}
			c := derivedClient(t, s)
			b, err := c.Buildup(context.Background(), ExchangeNFO, "1")
			if err != nil {
				t.Fatal(err)
			}
			text := func(d *decimal.Decimal) string {
				if d == nil {
					return ""
				}
				return d.String()
			}
			if b.State != tc.state || text(b.PriceChange) != tc.price || text(b.OIChange) != tc.oi {
				t.Errorf("reading %s %q %q, want %s %q %q", b.State, text(b.PriceChange), text(b.OIChange), tc.state,
					tc.price, tc.oi)
			}
		})
	}
	t.Run("a failed quote sends no series request", func(t *testing.T) {
		s := &derivedServer{quotes: map[string]derivedReply{"1": sessionExpired}}
		c := derivedClient(t, s)
		_, err := c.Buildup(context.Background(), ExchangeNFO, "1")
		var auth *AuthenticationError
		if !errors.As(err, &auth) {
			t.Fatalf("error %v, want an *AuthenticationError", err)
		}
		wantRequests(t, s, "GetQuotes 1")
	})
}

// lpCloseQuote is a GetQuotes answer for token 1 with lp and c.
func lpCloseQuote(lp, c string) derivedReply {
	return derivedReply{http.StatusOK, `{"stat":"Ok","exch":"NFO","token":"1","lp":"` + lp + `","c":"` + c + `"}`}
}

func TestDerivedOptionGreeksRateOverflowIsRefusedAfterTheQuotes(t *testing.T) {
	quotes := map[string]derivedReply{
		"1001": lpQuote("1001", "24100"), "2001": lpQuote("2001", "300"), "2003": lpQuote("2003", "180"),
	}
	for _, tc := range []struct{ name, tsym, want string }{
		{"the carry factor", "NIFTY19NOV26C24000", "rate - dividend_yield is out of range"},
		{"the discount factor", "NIFTY26NOV26C24000", "rate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &derivedServer{quotes: quotes}
			c := derivedClient(t, s)
			_, err := c.OptionGreeks(context.Background(), ExchangeNFO, tc.tsym, &OptionGreeksOptions{Rate: fp(-1e6)})
			if !errors.Is(err, greeks.ErrInvalidInput) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want greeks.ErrInvalidInput with %q", err, tc.want)
			}
			if got := len(s.requests()); got != 3 {
				t.Errorf("%d requests, want the download and both quotes", got)
			}
		})
	}
}
