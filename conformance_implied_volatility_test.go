package tradesmart

import (
	"math"
	"testing"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// TestConformanceImpliedVolatility runs every case of implied_volatility.json: the solved volatility
// within abs 1e-6 (null when none exists), and re-pricing at that volatility gives the input price within
// 1e-8. volatility_used is informational and not read.
func TestConformanceImpliedVolatility(t *testing.T) {
	const file = "implied_volatility.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 80 {
		t.Fatalf("%s has %d cases, want 80 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			optionPrice := vectorFloat(t, input, "option_price")
			underlying := vectorFloat(t, input, "underlying")
			strike := vectorFloat(t, input, "strike")
			years := vectorFloat(t, input, "years")
			rate := vectorFloat(t, input, "rate")
			optionType := vectorString(t, input, "option_type")
			opts := &greeks.IVOptions{
				Model:         vectorString(t, input, "model"),
				DividendYield: vectorOptionalFloat(t, input, "dividend_yield", greeks.DefaultDividendYield),
			}
			iv, err := greeks.ImpliedVolatility(optionPrice, underlying, strike, years, rate, optionType, opts)
			if checkGreeksError(t, err, expected) {
				return
			}
			want, ok := expected.Get("iv")
			if !ok {
				t.Fatal("expected has no iv")
			}
			checkFloatPointer(t, "iv", iv, want, 1e-6, 0)
			if iv == nil {
				return
			}
			var repriced greeks.Greeks
			if opts.Model == "bsm" {
				repriced, err = greeks.BlackScholes(underlying, strike, years, rate, *iv, optionType, opts.DividendYield)
			} else {
				repriced, err = greeks.Black76(underlying, strike, years, rate, *iv, optionType)
			}
			if err != nil {
				t.Fatalf("re-pricing at the solved volatility: %v", err)
			}
			if repriced.Price == nil || math.Abs(*repriced.Price-optionPrice) > 1e-8 {
				t.Errorf("re-priced at iv %v: price %v, want %v within 1e-8", *iv, repriced.Price, optionPrice)
			}
		})
	}
}
