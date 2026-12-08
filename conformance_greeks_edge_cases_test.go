package tradesmart

import (
	"testing"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// TestConformanceGreeksEdgeCases runs every case of greeks_edge_cases.json through GreeksFromPrice: the
// status precedence (expired, near expiry, at or below intrinsic with the half-tick rule, no price), the
// one-minute floor and the absurd inputs, within abs 1e-6 and rel 1e-6.
func TestConformanceGreeksEdgeCases(t *testing.T) {
	const file = "greeks_edge_cases.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 64 {
		t.Fatalf("%s has %d cases, want 64 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			opts := &greeks.FromPriceOptions{
				Model:         vectorString(t, input, "model"),
				DividendYield: vectorOptionalFloat(t, input, "dividend_yield", greeks.DefaultDividendYield),
				TickSize:      vectorOptionalFloat(t, input, "tick_size", 0),
			}
			got, err := greeks.GreeksFromPrice(
				vectorFloatPointer(t, input, "option_price"),
				vectorFloatPointer(t, input, "underlying"),
				vectorFloat(t, input, "strike"),
				vectorFloat(t, input, "years"),
				vectorFloat(t, input, "rate"),
				vectorString(t, input, "option_type"),
				opts,
			)
			checkGreeksResult(t, got, err, expected, 1e-6, 1e-6)
		})
	}
}
