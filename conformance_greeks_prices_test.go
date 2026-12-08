package tradesmart

import (
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// TestConformanceGreeksPrices runs every case of greeks_prices.json: Black-76 (underlying = forward) and
// Black-Scholes-Merton (underlying = spot) price and Greeks at a given volatility, within abs 1e-9 and
// rel 1e-9.
func TestConformanceGreeksPrices(t *testing.T) {
	const file = "greeks_prices.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 72 {
		t.Fatalf("%s has %d cases, want 72 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			underlying := vectorFloat(t, input, "underlying")
			strike := vectorFloat(t, input, "strike")
			years := vectorFloat(t, input, "years")
			rate := vectorFloat(t, input, "rate")
			volatility := vectorFloat(t, input, "volatility")
			optionType := vectorString(t, input, "option_type")
			var got greeks.Greeks
			var err error
			switch model := vectorString(t, input, "model"); model {
			case "black76":
				got, err = greeks.Black76(underlying, strike, years, rate, volatility, optionType)
			case "bsm":
				q := vectorOptionalFloat(t, input, "dividend_yield", greeks.DefaultDividendYield)
				got, err = greeks.BlackScholes(underlying, strike, years, rate, volatility, optionType, q)
			default:
				t.Fatalf("unknown model %q", model)
			}
			checkGreeksResult(t, got, err, expected, 1e-9, 1e-9)
		})
	}
}

// greeksFields are the float fields of a Greeks result, by their vector key.
var greeksFields = []struct {
	key string
	get func(g greeks.Greeks) *float64
}{
	{"price", func(g greeks.Greeks) *float64 { return g.Price }},
	{"iv", func(g greeks.Greeks) *float64 { return g.IV }},
	{"delta", func(g greeks.Greeks) *float64 { return g.Delta }},
	{"gamma", func(g greeks.Greeks) *float64 { return g.Gamma }},
	{"theta", func(g greeks.Greeks) *float64 { return g.Theta }},
	{"vega", func(g greeks.Greeks) *float64 { return g.Vega }},
	{"rho", func(g greeks.Greeks) *float64 { return g.Rho }},
}

// checkGreeksResult compares a Greeks result (or its error) with a vector's expected object: an
// {"error": "ValueError"} wants an error wrapping greeks.ErrInvalidInput; otherwise every float field
// within abs + rel·|want| (nil for null), the status and years_to_expiry.
func checkGreeksResult(t *testing.T, got greeks.Greeks, err error, expected *RawObject, abs, rel float64) {
	t.Helper()
	if checkGreeksError(t, err, expected) {
		return
	}
	for _, f := range greeksFields {
		want, ok := expected.Get(f.key)
		if !ok {
			t.Fatalf("expected has no %s", f.key)
		}
		checkFloatPointer(t, f.key, f.get(got), want, abs, rel)
	}
	if want := vectorString(t, expected, "status"); got.Status != want {
		t.Errorf("status = %q, want %q", got.Status, want)
	}
	wantYears := vectorFloat(t, expected, "years_to_expiry")
	if !floatClose(got.YearsToExpiry, wantYears, abs, rel) {
		t.Errorf("years_to_expiry = %v, want %v", got.YearsToExpiry, wantYears)
	}
}

// checkGreeksError handles an {"error": "ValueError"} expectation: it reports whether the case expected an
// error, and fails unless err wraps greeks.ErrInvalidInput then (or fails on an unexpected error).
func checkGreeksError(t *testing.T, err error, expected *RawObject) bool {
	t.Helper()
	if class, ok := expected.Get("error"); ok {
		if class != "ValueError" {
			t.Fatalf("unknown error class %v", class)
		}
		if !errors.Is(err, greeks.ErrInvalidInput) {
			t.Errorf("error = %v, want one wrapping greeks.ErrInvalidInput", err)
		}
		return true
	}
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	return false
}

// checkFloatPointer compares an optional float with a vector value (null = nil).
func checkFloatPointer(t *testing.T, what string, got *float64, want any, abs, rel float64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Errorf("%s = %v, want null", what, *got)
		}
		return
	}
	w := vectorNumber(t, what, want)
	if got == nil {
		t.Errorf("%s = nil, want %v", what, w)
		return
	}
	if !floatClose(*got, w, abs, rel) {
		t.Errorf("%s = %v, want %v (abs %g, rel %g)", what, *got, w, abs, rel)
	}
}

// floatClose reports |got − want| ≤ abs + rel·|want|.
func floatClose(got, want, abs, rel float64) bool {
	return math.Abs(got-want) <= abs+rel*math.Abs(want)
}

// vectorFloat reads a required float input: a JSON number, or the string "NaN", "Infinity" or "-Infinity".
func vectorFloat(t *testing.T, o *RawObject, key string) float64 {
	t.Helper()
	v, ok := o.Get(key)
	if !ok || v == nil {
		t.Fatalf("vector field %s is missing or null, want a number", key)
	}
	return vectorNumber(t, key, v)
}

// vectorOptionalFloat reads a float input that may be absent (then def).
func vectorOptionalFloat(t *testing.T, o *RawObject, key string, def float64) float64 {
	t.Helper()
	if _, ok := o.Get(key); !ok {
		return def
	}
	return vectorFloat(t, o, key)
}

// vectorFloatPointer reads a float input that may be null (nil).
func vectorFloatPointer(t *testing.T, o *RawObject, key string) *float64 {
	t.Helper()
	v, ok := o.Get(key)
	if !ok {
		t.Fatalf("vector field %s is missing", key)
	}
	if v == nil {
		return nil
	}
	f := vectorNumber(t, key, v)
	return &f
}

// vectorNumber converts a vector value to a float64: a JSON number, or the non-finite strings.
func vectorNumber(t *testing.T, what string, v any) float64 {
	t.Helper()
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			t.Fatalf("vector field %s: %v", what, err)
		}
		return f
	case string:
		switch n {
		case "NaN":
			return math.NaN()
		case "Infinity":
			return math.Inf(1)
		case "-Infinity":
			return math.Inf(-1)
		}
	}
	t.Fatalf("vector field %s is %T (%v), want a number", what, v, v)
	return 0
}
