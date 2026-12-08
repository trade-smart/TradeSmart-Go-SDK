package tradesmart

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// TestConformanceMaxPain runs every case of max_pain.json (contract section 11.2), exactly: the strike and
// every candidate's payout compared as numbers (so "24000" and "24000.00" are one strike), the payouts in
// ascending strike order, null when no row has open interest.
func TestConformanceMaxPain(t *testing.T) {
	const file = "max_pain.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 14 {
		t.Fatalf("%s has %d cases, want 14 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			snapshot := vectorChainSnapshot(t, tc.Input.(*RawObject))
			got := analytics.MaxPainOf(snapshot)
			if method := snapshot.MaxPain(); (method == nil) != (got == nil) || (got != nil && !method.Strike.Equal(got.Strike)) {
				t.Errorf("snapshot.MaxPain() = %+v, MaxPainOf = %+v; want the same", method, got)
			}
			want, _ := tc.Expected.(*RawObject).Get("max_pain")
			if want == nil {
				if got != nil {
					t.Errorf("max_pain = %+v, want null", got)
				}
				return
			}
			if got == nil {
				t.Fatal("max_pain = nil, want a result")
			}
			w := want.(*RawObject)
			vectorDecimal(t, "strike", &got.Strike, mustGet(t, w, "strike"))
			payouts := mustGet(t, w, "payouts").(*RawObject)
			if len(got.Payouts) != len(payouts.Keys()) {
				t.Errorf("%d payouts, want %d: %+v", len(got.Payouts), len(payouts.Keys()), got.Payouts)
			}
			for i := 1; i < len(got.Payouts); i++ {
				if !got.Payouts[i-1].Strike.LessThan(got.Payouts[i].Strike) {
					t.Errorf("payouts not in ascending distinct strike order: %v then %v", got.Payouts[i-1].Strike, got.Payouts[i].Strike)
				}
			}
			for _, key := range payouts.Keys() {
				strike := decimal.RequireFromString(key)
				amount, _ := payouts.Get(key)
				found := false
				for _, p := range got.Payouts {
					if p.Strike.Equal(strike) {
						found = true
						vectorDecimal(t, "payout at "+key, &p.Amount, amount)
					}
				}
				if !found {
					t.Errorf("no payout for strike %s", key)
				}
			}
		})
	}
}

// mustGet returns a vector object's field, failing the test when it is absent.
func mustGet(t *testing.T, o *RawObject, key string) any {
	t.Helper()
	v, ok := o.Get(key)
	if !ok {
		t.Fatalf("vector field %s is missing", key)
	}
	return v
}
