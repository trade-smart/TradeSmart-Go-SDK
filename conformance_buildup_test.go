package tradesmart

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// TestConformanceBuildup runs every case of buildup.json (contract section 11.3), exactly. The
// classify_buildup form goes through ClassifyBuildupFloat with the vector's values unconverted (a JSON number
// as a float64, "NaN", "Infinity" and "-Infinity" as those floats, a null as nil), and its finite and null
// cases also through ClassifyBuildup (a JSON number read as a decimal). The
// buildup_from_snapshot form goes through BuildupFromSnapshot with the snapshot as the stream gives it,
// text by wire key: a string as it is, a JSON number or a boolean as its text, a null as an absent key.
func TestConformanceBuildup(t *testing.T) {
	const file = "buildup.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 37 {
		t.Fatalf("%s has %d cases, want 37 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			switch function := vectorString(t, input, "function"); function {
			case "classify_buildup":
				if keys := expected.Keys(); !slices.Equal(keys, []string{"state"}) {
					t.Fatalf("expected keys %q, want [state]", keys)
				}
				want := vectorString(t, expected, "state")
				price, oi := vectorFloatPointer(t, input, "price_change"), vectorFloatPointer(t, input, "oi_change")
				if got := analytics.ClassifyBuildupFloat(price, oi); string(got) != want {
					t.Errorf("ClassifyBuildupFloat state = %s, want %s", got, want)
				}
				if !finiteOrNil(price) || !finiteOrNil(oi) {
					return // a decimal cannot hold NaN or an infinity
				}
				got := analytics.ClassifyBuildup(vectorChange(t, input, "price_change"), vectorChange(t, input, "oi_change"))
				if string(got) != want {
					t.Errorf("ClassifyBuildup state = %s, want %s", got, want)
				}
			case "buildup_from_snapshot":
				got := analytics.BuildupFromSnapshot(vectorSnapshot(t, mustGet(t, input, "snapshot")))
				if want := vectorString(t, expected, "state"); string(got.State) != want {
					t.Errorf("state = %s, want %s", got.State, want)
				}
				if want := vectorString(t, expected, "basis"); got.Basis != want {
					t.Errorf("basis = %q, want %q", got.Basis, want)
				}
				vectorDecimal(t, "price_change", got.PriceChange, mustGet(t, expected, "price_change"))
				vectorDecimal(t, "oi_change", got.OIChange, mustGet(t, expected, "oi_change"))
			default:
				t.Fatalf("unknown function %q", function)
			}
		})
	}
}

// vectorChange reads a finite classify_buildup change: a JSON number as a decimal, null as nil.
func vectorChange(t *testing.T, o *RawObject, key string) *decimal.Decimal {
	t.Helper()
	switch v := mustGet(t, o, key).(type) {
	case nil:
		return nil
	case json.Number:
		d := decimal.RequireFromString(string(v))
		return &d
	default:
		t.Fatalf("vector field %s is %T, want a number or null", key, v)
		return nil
	}
}

// finiteOrNil reports whether f is nil or a finite value.
func finiteOrNil(f *float64) bool { return f == nil || (!math.IsNaN(*f) && !math.IsInf(*f, 0)) }

// vectorSnapshot converts a vector snapshot object to the stream's text-by-wire-key form.
func vectorSnapshot(t *testing.T, v any) map[string]string {
	t.Helper()
	o, ok := v.(*RawObject)
	if !ok {
		t.Fatalf("snapshot is %T, want an object", v)
	}
	out := map[string]string{}
	for _, key := range o.Keys() {
		value, _ := o.Get(key)
		switch value := value.(type) {
		case nil:
		case string:
			out[key] = value
		case json.Number:
			out[key] = string(value)
		case bool:
			out[key] = strconv.FormatBool(value)
		default:
			t.Fatalf("snapshot value %s is %T", key, value)
		}
	}
	return out
}
