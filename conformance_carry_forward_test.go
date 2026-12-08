package tradesmart

import (
	"errors"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// TestConformanceCarryForward runs every case of carry_forward.json (contract section 10.3): a future's price
// carried to the option's expiry, F * exp(-(r - q) * (Tf - To)), and the Black-76 forward of an option (carried
// on NFO, BFO, CDS and BCD; as is on MCX or for a same-expiry future). Within abs 1e-9 and rel 1e-12; an absent
// dividend_yield is 0; an option_forward case takes now from the case.
func TestConformanceCarryForward(t *testing.T) {
	const file = "carry_forward.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 30 {
		t.Fatalf("%s has %d cases, want 30 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	const abs, rel = 1e-9, 1e-12
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			futurePrice := vectorFloat(t, input, "future_price")
			rate := vectorFloat(t, input, "rate")
			q := vectorOptionalFloat(t, input, "dividend_yield", 0)
			wantKeys := []string{"forward"}
			var got float64
			var err error
			var same bool
			switch function := vectorString(t, input, "function"); function {
			case "carry_adjusted_forward":
				got, err = adjustedForward(futurePrice, rate, vectorFloat(t, input, "future_years"),
					vectorFloat(t, input, "option_years"), q)
			case "option_forward":
				wantKeys = []string{"forward", "same_expiry_future"}
				optionExpiry := vectorDate(t, input, "option_expiry")
				futureExpiry := vectorDate(t, input, "future_expiry")
				same = sameExpiryDate(optionExpiry, futureExpiry)
				got, err = optionForward(vectorString(t, input, "exchange"), optionExpiry, futureExpiry, futurePrice,
					rate, q, vectorInstant(t, vectorString(t, input, "now")), vectorExpiryClock(t, input))
			default:
				t.Fatalf("unknown function %q", function)
			}
			if checkGreeksError(t, err, expected) {
				return
			}
			if keys := slices.Sorted(slices.Values(expected.Keys())); !slices.Equal(keys, wantKeys) {
				t.Fatalf("expected keys %q, want %q", keys, wantKeys)
			}
			want := vectorFloat(t, expected, "forward")
			if !floatClose(got, want, abs, rel) {
				t.Errorf("forward = %v, want %v (abs %g, rel %g)", got, want, abs, rel)
			}
			if w, ok := expected.Get("same_expiry_future"); ok && same != (w == true) {
				t.Errorf("same_expiry_future = %v, want %v", same, w)
			}
		})
	}
}

// TestAdjustedForwardEdges covers the carry factor's range: an overflowing or +Inf exponent is an error
// naming the inputs (no price), an underflowing one gives 0, and NaN inputs give NaN.
func TestAdjustedForwardEdges(t *testing.T) {
	_, err := adjustedForward(24200, -1e6, 1, 0, 0)
	want := "greeks: invalid input: rate - dividend_yield is out of range: exp(-(rate - dividend_yield) * " +
		"(future_years - option_years)) overflows a float (rate=-1e+06, dividend_yield=0, future_years=1, option_years=0)"
	if !errors.Is(err, greeks.ErrInvalidInput) || err.Error() != want {
		t.Errorf("overflow: error %v, want %q", err, want)
	}
	for _, c := range [][3]float64{{math.Inf(-1), 1, 0}, {0.065, 1, math.Inf(1)}, {-0.5, math.Inf(1), 0}} {
		if _, err := adjustedForward(100, c[0], c[1], 0, c[2]); !errors.Is(err, greeks.ErrInvalidInput) {
			t.Errorf("adjustedForward(rate %v, Tf %v, q %v): error %v, want ErrInvalidInput", c[0], c[1], c[2], err)
		}
	}
	if got, err := adjustedForward(24200, 1e6, 0.2, 0.1, 0); err != nil || got != 0 {
		t.Errorf("underflow = %v, %v; want 0, nil", got, err)
	}
	if got, err := adjustedForward(math.NaN(), 0.065, 1, 0, 0); err != nil || !math.IsNaN(got) {
		t.Errorf("NaN price = %v, %v; want NaN, nil", got, err)
	}
	if got, err := adjustedForward(100, math.Inf(1), 0.25, 0.25, 0); err != nil || !math.IsNaN(got) {
		t.Errorf("infinite rate over no period = %v, %v; want NaN, nil", got, err)
	}
}

// TestOptionForwardExpiryTime checks an expiry time overrides the close for both expiries, and an exchange
// without a close and no expiry time is refused (wrapping greeks.ErrInvalidInput), even for a same-expiry
// future.
func TestOptionForwardExpiryTime(t *testing.T) {
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, IST)
	option := time.Date(2026, 11, 26, 0, 0, 0, 0, IST)
	future := time.Date(2026, 12, 31, 0, 0, 0, 0, IST)
	close1530 := 15*time.Hour + 30*time.Minute
	got, err := optionForward("NSE", option, future, 24200, 0.065, 0, now, &close1530)
	if err != nil {
		t.Fatal(err)
	}
	nfo, err := optionForward("NFO", option, future, 24200, 0.065, 0, now, nil)
	if err != nil || got != nfo {
		t.Errorf("NSE at 15:30 = %v, NFO = %v (%v); want equal", got, nfo, err)
	}
	for _, f := range []time.Time{future, option} {
		if _, err := optionForward("NSE", option, f, 24200, 0.065, 0, now, nil); !errors.Is(err, greeks.ErrInvalidInput) {
			t.Errorf("no close (future %s): error %v, want ErrInvalidInput", f.Format(time.DateOnly), err)
		}
	}
	if !sameExpiryDate(option, option.UTC()) || sameExpiryDate(option, future) {
		t.Error("sameExpiryDate compares the IST calendar day")
	}
	if y := yearsBetween(now, now.Add(365*24*time.Hour)); y != 1 {
		t.Errorf("yearsBetween over 365 days = %v, want 1", y)
	}
	if y := yearsBetween(now, now.Add(-time.Second)); y != -1.0/(365*86400) {
		t.Errorf("yearsBetween backwards = %v", y)
	}
}
