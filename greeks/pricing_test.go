package greeks_test

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// ptr returns a pointer to v.
func ptr(v float64) *float64 { return &v }

// near reports |got − want| ≤ 1e-9 + 1e-9·|want| for a non-nil got.
func near(got *float64, want float64) bool {
	return got != nil && math.Abs(*got-want) <= 1e-9+1e-9*math.Abs(want)
}

// checkFinite fails for a NaN or infinite field: every result field is a finite number or nil.
func checkFinite(t *testing.T, label string, g greeks.Greeks) {
	t.Helper()
	fields := map[string]*float64{
		"Price": g.Price, "IV": g.IV, "Delta": g.Delta, "Gamma": g.Gamma,
		"Theta": g.Theta, "Vega": g.Vega, "Rho": g.Rho, "YearsToExpiry": &g.YearsToExpiry,
	}
	for name, v := range fields {
		if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0)) {
			t.Errorf("%s: %s = %v, want a finite number or nil", label, name, *v)
		}
	}
}

// TestGreeksStayFiniteAtTheEdges calls every function over tiny, zero and negative times, strikes a
// millionth to a million times the underlying, the volatility bracket's ends and absurd rates: nothing
// panics, an error only wraps ErrInvalidInput, and every value is finite or nil.
func TestGreeksStayFiniteAtTheEdges(t *testing.T) {
	const underlying = 100.0
	for _, years := range []float64{1e-9, 3.0 / (365 * 24 * 3600), 0, -1} {
		for _, ratio := range []float64{1e-6, 1, 1e6} {
			for _, vol := range []float64{1e-4, 4.999} {
				for _, rate := range []float64{0, 1e300, -1e300} {
					for _, optionType := range []string{"CE", "PE"} {
						strike := underlying * ratio
						label := fmt.Sprintf("years=%g strike/underlying=%g vol=%g rate=%g %s", years, ratio, vol, rate, optionType)
						edgeCase(t, label, func() (greeks.Greeks, error) {
							return greeks.Black76(underlying, strike, years, rate, vol, optionType)
						})
						edgeCase(t, label+" bsm", func() (greeks.Greeks, error) {
							return greeks.BlackScholes(underlying, strike, years, rate, vol, optionType, 0.02)
						})
						for _, model := range []string{"black76", "bsm"} {
							for _, price := range []float64{1e-9, vol * underlying, 1e9} {
								l := fmt.Sprintf("%s %s price=%g", label, model, price)
								edgeCase(t, l+" iv", func() (greeks.Greeks, error) {
									iv, err := greeks.ImpliedVolatility(price, underlying, strike, years, rate, optionType,
										&greeks.IVOptions{Model: model, DividendYield: 0.02})
									return greeks.Greeks{IV: iv}, err
								})
								edgeCase(t, l+" from price", func() (greeks.Greeks, error) {
									return greeks.GreeksFromPrice(ptr(price), ptr(underlying), strike, years, rate, optionType,
										&greeks.FromPriceOptions{Model: model, DividendYield: 0.02, TickSize: 0.05})
								})
							}
						}
					}
				}
			}
		}
	}
}

// edgeCase runs one call: no panic, an error only wrapping ErrInvalidInput, every value finite or nil.
func edgeCase(t *testing.T, label string, call func() (greeks.Greeks, error)) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("%s: panic: %v", label, r)
		}
	}()
	g, err := call()
	if err != nil && !errors.Is(err, greeks.ErrInvalidInput) {
		t.Errorf("%s: error %v does not wrap ErrInvalidInput", label, err)
	}
	checkFinite(t, label, g)
}

func TestConstants(t *testing.T) {
	if greeks.DefaultRate != 0.065 || greeks.DefaultDividendYield != 0 {
		t.Errorf("defaults = %v, %v", greeks.DefaultRate, greeks.DefaultDividendYield)
	}
	if greeks.MinYears*365*24*60 != 1 || greeks.NearExpiryYears != 30*greeks.MinYears {
		t.Errorf("MinYears = %v, NearExpiryYears = %v", greeks.MinYears, greeks.NearExpiryYears)
	}
}

// TestTextbookValues checks Hull's Black-Scholes-Merton and Black-76 examples.
func TestTextbookValues(t *testing.T) {
	g, err := greeks.BlackScholes(42, 40, 0.5, 0.1, 0.2, "CE", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !near(g.Price, 4.759422392871535) || !near(g.Delta, 0.779131290942669) || !near(g.Rho, 0.1398204591336028) ||
		!near(g.Theta, -0.012490663546829112) || !near(g.IV, 0.2) || g.Status != "ok" {
		t.Errorf("BSM call = %+v", g)
	}
	g, err = greeks.Black76(20, 20, 1.0/3, 0.09, 0.25, "PE")
	if err != nil {
		t.Fatal(err)
	}
	if !near(g.Price, 1.116641456558943) || !near(g.Delta, -0.4573067303602805) || !near(g.Rho, -0.00372213818852981) ||
		!near(g.Gamma, 0.13376450266134562) || !near(g.Vega, 0.044588167553781866) {
		t.Errorf("Black-76 put = %+v", g)
	}
}

func TestOptionTypeAndModelSpellings(t *testing.T) {
	call, err := greeks.Black76(100, 100, 0.25, 0.065, 0.2, " call\t")
	if err != nil {
		t.Fatal(err)
	}
	ce, _ := greeks.Black76(100, 100, 0.25, 0.065, 0.2, "ce")
	if *call.Price != *ce.Price || *call.Delta <= 0 {
		t.Errorf("' call' = %+v, 'ce' = %+v", call, ce)
	}
	put, err := greeks.Black76(100, 100, 0.25, 0.065, 0.2, "\x1cPut ")
	if err != nil || *put.Delta >= 0 {
		t.Errorf("'Put' = %+v, %v", put, err)
	}
	price := *ce.Price
	byDefault, err := greeks.ImpliedVolatility(price, 100, 100, 0.25, 0.065, "CE", nil)
	if err != nil || !near(byDefault, 0.2) {
		t.Errorf("nil options: iv %v, %v", byDefault, err)
	}
	named, err := greeks.ImpliedVolatility(price, 100, 100, 0.25, 0.065, "CE", &greeks.IVOptions{Model: " Black76 "})
	if err != nil || !near(named, 0.2) {
		t.Errorf("' Black76 ': iv %v, %v", named, err)
	}
	bsmPrice, _ := greeks.BlackScholes(100, 100, 0.25, 0.065, 0.3, "PE", 0.01)
	bsm, err := greeks.ImpliedVolatility(*bsmPrice.Price, 100, 100, 0.25, 0.065, "PE", &greeks.IVOptions{Model: "BSM", DividendYield: 0.01})
	if err != nil || !near(bsm, 0.3) {
		t.Errorf("'BSM': iv %v, %v", bsm, err)
	}
	fromPrice, err := greeks.GreeksFromPrice(ptr(price), ptr(100), 100, 0.25, 0.065, "CE", nil)
	if err != nil || fromPrice.Status != "ok" || !near(fromPrice.IV, 0.2) || *fromPrice.Price != price {
		t.Errorf("GreeksFromPrice with nil options = %+v, %v", fromPrice, err)
	}
	if _, err := greeks.ImpliedVolatility(price, 100, 100, 0.25, 0.065, "CE", &greeks.IVOptions{Model: "  "}); !errors.Is(err, greeks.ErrInvalidInput) {
		t.Errorf("a blank model: %v, want ErrInvalidInput", err)
	}
}

// TestInvalidInputs checks each refusal wraps ErrInvalidInput and that no price-like value or option type
// reaches the message.
func TestInvalidInputs(t *testing.T) {
	nan, inf := math.NaN(), math.Inf(1)
	cases := []struct {
		name, want string
		err        error
	}{
		{"option type", "option_type must be", second(greeks.Black76(100, 100, 1, 0, 0.2, "SECRETSYM"))},
		{"model", "model must be", second(greeks.GreeksFromPrice(ptr(1), ptr(100), 100, 1, 0, "CE", &greeks.FromPriceOptions{Model: "heston"}))},
		{"forward", "underlying price must be a positive finite number", second(greeks.Black76(-12345.5, 100, 1, 0, 0.2, "CE"))},
		{"spot", "underlying price must be a positive finite number", second(greeks.BlackScholes(nan, 100, 1, 0, 0.2, "CE", 0))},
		{"strike", "strike must be a positive finite number", second(greeks.GreeksFromPrice(nil, nil, 0, 1, 0, "CE", nil))},
		{"volatility", "volatility must be a positive finite number", second(greeks.BlackScholes(100, 100, 1, 0, inf, "PE", 0))},
		{"zero volatility", "volatility must be", second(greeks.Black76(100, 100, 1, 0, 0, "PE"))},
		{"years", "years must be a finite number, got NaN", second(greeks.Black76(100, 100, nan, 0, 0.2, "CE"))},
		{"rate", "rate must be a finite number, got +Inf", second(greeks.ImpliedVolatility(1, 100, 100, 1, inf, "CE", nil))},
		{"yield", "dividend_yield must be a finite number", second(greeks.BlackScholes(100, 100, 1, 0, 0.2, "CE", -inf))},
		{"tick size", "tick_size must be a finite number", second(greeks.GreeksFromPrice(nil, nil, 100, 1, 0, "CE", &greeks.FromPriceOptions{TickSize: nan}))},
		{"from-price years", "years must be", second(greeks.GreeksFromPrice(nil, nil, 100, inf, 0, "CE", nil))},
		{"from-price rate", "rate must be", second(greeks.GreeksFromPrice(nil, nil, 100, 1, nan, "CE", nil))},
		{"from-price yield", "dividend_yield must be", second(greeks.GreeksFromPrice(nil, nil, 100, 1, 0, "CE", &greeks.FromPriceOptions{DividendYield: inf}))},
		{"from-price option type", "option_type", second(greeks.GreeksFromPrice(nil, nil, 100, 1, 0, "X", nil))},
		{"iv option type", "option_type", second(greeks.ImpliedVolatility(1, 100, 100, 1, 0, "X", nil))},
		{"iv model", "model must be", second(greeks.ImpliedVolatility(1, 100, 100, 1, 0, "CE", &greeks.IVOptions{Model: "x"}))},
		{"iv strike", "strike must be", second(greeks.ImpliedVolatility(1, 100, -1, 1, 0, "CE", nil))},
		{"bsm option type", "option_type", second(greeks.BlackScholes(100, 100, 1, 0, 0.2, "", 0))},
		{"rate overflow", "rate is out of range: exp(-rate * years) overflows a float (rate=-1e+06, years=0.25)",
			second(greeks.Black76(100, 100, 0.25, -1e6, 0.2, "CE"))},
		{"yield overflow", "dividend_yield is out of range", second(greeks.BlackScholes(100, 100, 0.25, 0, 0.2, "CE", -1e6))},
		{"iv rate overflow", "rate is out of range", second(greeks.ImpliedVolatility(3, 100, 100, 0.25, -1e6, "CE", nil))},
		{"from-price rate overflow", "rate is out of range", second(greeks.GreeksFromPrice(ptr(3), ptr(100), 100, 0.25, -1e6, "CE", nil))},
		{"from-price yield overflow", "dividend_yield is out of range",
			second(greeks.GreeksFromPrice(ptr(3), ptr(100), 100, 0.25, 0, "CE", &greeks.FromPriceOptions{Model: "bsm", DividendYield: -1e6}))},
	}
	for _, c := range cases {
		if !errors.Is(c.err, greeks.ErrInvalidInput) {
			t.Errorf("%s: error %v, want one wrapping ErrInvalidInput", c.name, c.err)
			continue
		}
		msg := c.err.Error()
		if !strings.HasPrefix(msg, "greeks: invalid input: ") || !strings.Contains(msg, c.want) {
			t.Errorf("%s: message %q, want it to contain %q", c.name, msg, c.want)
		}
		if strings.Contains(msg, "SECRETSYM") || strings.Contains(msg, "12345") || strings.Contains(msg, "heston") {
			t.Errorf("%s: message %q carries an input value", c.name, msg)
		}
	}
}

// second returns the error of a two-result call.
func second[T any](_ T, err error) error { return err }

func TestDirectModelsAtAndNearExpiry(t *testing.T) {
	g, err := greeks.Black76(105, 100, 0, 0.065, 0.2, "CE")
	if err != nil || g.Status != "expired" || *g.Price != 5 || *g.Delta != 1 || g.IV != nil || *g.Gamma != 0 {
		t.Errorf("expired ITM call = %+v, %v", g, err)
	}
	g, _ = greeks.BlackScholes(100, 100, -1, 0.065, 0.2, "PE", 0)
	if g.Status != "expired" || *g.Price != 0 || *g.Delta != -0.5 || g.YearsToExpiry != -1 {
		t.Errorf("expired ATM put = %+v", g)
	}
	g, _ = greeks.Black76(95, 100, -0.5, 0.065, 0.2, "PE")
	if *g.Price != 5 || *g.Delta != -1 {
		t.Errorf("expired ITM put = %+v", g)
	}
	g, _ = greeks.Black76(105, 100, -0.5, 0.065, 0.2, "PE")
	if *g.Price != 0 || *g.Delta != 0 {
		t.Errorf("expired OTM put = %+v", g)
	}
	g, _ = greeks.Black76(100, 100, 5*greeks.MinYears, 0.065, 0.2, "CE")
	if g.Status != "near_expiry" || g.YearsToExpiry != 5*greeks.MinYears {
		t.Errorf("five minutes left = %+v", g)
	}
	floored, _ := greeks.Black76(100, 100, greeks.MinYears/2, 0.065, 0.2, "CE")
	minute, _ := greeks.Black76(100, 100, greeks.MinYears, 0.065, 0.2, "CE")
	if *floored.Price != *minute.Price || floored.YearsToExpiry != greeks.MinYears/2 {
		t.Errorf("half a minute = %+v, one minute = %+v", floored, minute)
	}
}

// TestVolatilityUnderflow: σ√t underflowing to 0 takes d1's limit and reports gamma nil, never a NaN.
func TestVolatilityUnderflow(t *testing.T) {
	tiny := math.SmallestNonzeroFloat64
	atm, err := greeks.Black76(100, 100, 0.25, 0, tiny, "CE")
	if err != nil || atm.Gamma != nil || atm.Price == nil || atm.Delta == nil {
		t.Errorf("ATM (d1 = 0) = %+v, %v", atm, err)
	}
	itm, _ := greeks.Black76(105, 100, 0.25, 0, tiny, "CE")
	if itm.Gamma != nil || !near(itm.Price, 5) || !near(itm.Delta, 1) {
		t.Errorf("ITM (d1 = +40) = %+v", itm)
	}
	otm, _ := greeks.Black76(95, 100, 0.25, 0, tiny, "PE")
	if otm.Gamma != nil || !near(otm.Price, 5) || !near(otm.Delta, -1) {
		t.Errorf("ITM put (d1 = -40) = %+v", otm)
	}
}

func TestImpliedVolatilityWithoutASolution(t *testing.T) {
	for name, iv := range map[string]*float64{
		"zero price":           first(greeks.ImpliedVolatility(0, 100, 100, 0.25, 0.065, "CE", nil)),
		"NaN price":            first(greeks.ImpliedVolatility(math.NaN(), 100, 100, 0.25, 0.065, "CE", nil)),
		"expired":              first(greeks.ImpliedVolatility(3, 100, 100, 0, 0.065, "CE", nil)),
		"below intrinsic":      first(greeks.ImpliedVolatility(1, 120, 100, 0.25, 0.065, "CE", nil)),
		"above the forward":    first(greeks.ImpliedVolatility(150, 100, 100, 0.25, 0.065, "CE", nil)),
		"above 500 % (stale)":  first(greeks.ImpliedVolatility(99, 100, 100, 0.01, 0.065, "CE", nil)),
		"bsm above the spot":   first(greeks.ImpliedVolatility(101, 100, 100, 0.25, 0.065, "CE", &greeks.IVOptions{Model: "bsm"})),
		"put below intrinsic":  first(greeks.ImpliedVolatility(1, 80, 100, 0.25, 0.065, "PE", nil)),
		"put above the strike": first(greeks.ImpliedVolatility(120, 100, 100, 0.25, 0.065, "PE", nil)),
	} {
		if iv != nil {
			t.Errorf("%s: iv = %v, want nil", name, *iv)
		}
	}
}

// first returns the value of a two-result call.
func first[T any](v T, _ error) T { return v }

// TestImpliedVolatilityAtTheBracketEnds: a price within the tolerance of the price at 0.01 % or 500 %
// returns that end.
func TestImpliedVolatilityAtTheBracketEnds(t *testing.T) {
	for _, vol := range []float64{1e-4, 5.0} {
		g, err := greeks.Black76(100, 100, 0.5, 0.065, vol, "CE")
		if err != nil {
			t.Fatal(err)
		}
		iv, err := greeks.ImpliedVolatility(*g.Price, 100, 100, 0.5, 0.065, "CE", nil)
		if err != nil || iv == nil || *iv != vol {
			t.Errorf("price at vol %v: iv %v, %v, want exactly %v", vol, iv, err, vol)
		}
	}
}

func TestGreeksFromPriceStatuses(t *testing.T) {
	g, err := greeks.GreeksFromPrice(ptr(3), nil, 100, 0.25, 0.065, "CE", nil)
	if err != nil || g.Status != "no_price" || g.Price != nil || g.Delta != nil || g.YearsToExpiry != 0.25 {
		t.Errorf("no underlying = %+v, %v", g, err)
	}
	g, _ = greeks.GreeksFromPrice(ptr(3), ptr(math.Inf(1)), 100, 0.25, 0.065, "CE", nil)
	if g.Status != "no_price" {
		t.Errorf("infinite underlying = %+v", g)
	}
	g, _ = greeks.GreeksFromPrice(nil, ptr(105), 100, 0, 0.065, "CE", nil)
	if g.Status != "expired" || *g.Price != 5 {
		t.Errorf("expired without a price = %+v", g)
	}
	for _, price := range []*float64{nil, ptr(0), ptr(-1), ptr(math.NaN())} {
		g, _ = greeks.GreeksFromPrice(price, ptr(100), 100, 0.25, 0.065, "PE", nil)
		if g.Status != "no_price" || g.Price != nil {
			t.Errorf("option price %v = %+v", price, g)
		}
	}
	g, _ = greeks.GreeksFromPrice(ptr(4), ptr(110), 100, 0.25, 0.065, "CE", nil)
	if g.Status != "price_at_or_below_intrinsic" || g.IV != nil || *g.Price != 4 || *g.Delta != 1 || *g.Vega != 0 {
		t.Errorf("below intrinsic = %+v", g)
	}
	g, _ = greeks.GreeksFromPrice(ptr(4), ptr(90), 100, 0.25, 0.065, "PE", &greeks.FromPriceOptions{Model: "bsm"})
	if g.Status != "price_at_or_below_intrinsic" || *g.Delta != -1 {
		t.Errorf("put below intrinsic = %+v", g)
	}
	g, _ = greeks.GreeksFromPrice(ptr(150), ptr(100), 100, 0.25, 0.065, "CE", nil)
	if g.Status != "price_at_or_below_intrinsic" || g.IV != nil || *g.Delta != 0.5 {
		t.Errorf("above the forward = %+v", g)
	}
	ref, _ := greeks.Black76(100, 100, 10*greeks.MinYears, 0.065, 0.3, "CE")
	g, _ = greeks.GreeksFromPrice(ref.Price, ptr(100), 100, 10*greeks.MinYears, 0.065, "CE", &greeks.FromPriceOptions{TickSize: -1})
	if g.Status != "near_expiry" || !near(g.IV, 0.3) || *g.Price != *ref.Price {
		t.Errorf("near expiry = %+v", g)
	}
	// Within half a tick of the discounted intrinsic value: no implied volatility.
	intrinsic := 10 * math.Exp(-0.065*0.25)
	g, _ = greeks.GreeksFromPrice(ptr(intrinsic+0.02), ptr(110), 100, 0.25, 0.065, "CE", &greeks.FromPriceOptions{TickSize: 0.05})
	if g.Status != "price_at_or_below_intrinsic" {
		t.Errorf("within half a tick = %+v", g)
	}
}
