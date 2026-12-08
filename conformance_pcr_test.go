package tradesmart

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// vectorChainSnapshot builds a snapshot from a vector's "rows": strike, option_type, and open_interest and
// volume as decimal text or null.
func vectorChainSnapshot(t *testing.T, input *RawObject) *analytics.OptionChainSnapshot {
	t.Helper()
	value, _ := input.Get("rows")
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("vector field rows is %T, want an array", value)
	}
	s := &analytics.OptionChainSnapshot{Rows: []analytics.ChainRow{}}
	for _, item := range items {
		row, ok := item.(*RawObject)
		if !ok {
			t.Fatalf("a row is %T, want an object", item)
		}
		s.Rows = append(s.Rows, analytics.ChainRow{
			Strike:       decimal.RequireFromString(vectorString(t, row, "strike")),
			OptionType:   vectorString(t, row, "option_type"),
			OpenInterest: vectorOptionalDecimal(t, row, "open_interest"),
			Volume:       vectorOptionalDecimal(t, row, "volume"),
		})
	}
	return s
}

// vectorOptionalDecimal reads decimal text, a JSON number or null (nil) from a vector field.
func vectorOptionalDecimal(t *testing.T, o *RawObject, key string) *decimal.Decimal {
	t.Helper()
	v, ok := o.Get(key)
	if !ok {
		t.Fatalf("vector field %s is missing", key)
	}
	var text string
	switch v := v.(type) {
	case nil:
		return nil
	case string:
		text = v
	case json.Number:
		text = string(v)
	default:
		t.Fatalf("vector field %s is %T, want decimal text or null", key, v)
	}
	d := decimal.RequireFromString(text)
	return &d
}

// TestConformancePcr runs every case of pcr.json (contract section 11.1): sum(PE) / sum(CE) by open
// interest or volume, null when the call sum is zero, within the file's decimal_abs tolerance; another
// "by" is an error wrapping analytics.ErrInvalidInput.
func TestConformancePcr(t *testing.T) {
	const file = "pcr.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 14 {
		t.Fatalf("%s has %d cases, want 14 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	tolerance := decimal.RequireFromString(vectors.Tolerance["decimal_abs"].(string))
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			got, err := analytics.PCR(vectorChainSnapshot(t, input), vectorString(t, input, "by"))
			if class, ok := expected.Get("error"); ok {
				if class != "ValueError" {
					t.Fatalf("unknown error class %v", class)
				}
				if !errors.Is(err, analytics.ErrInvalidInput) || got != nil {
					t.Errorf("PCR = %v, %v; want nil and an error wrapping analytics.ErrInvalidInput", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			want, _ := expected.Get("pcr")
			if want == nil {
				if got != nil {
					t.Errorf("pcr = %v, want null", got)
				}
				return
			}
			w := decimal.RequireFromString(want.(string))
			if got == nil || got.Sub(w).Abs().GreaterThan(tolerance) {
				t.Errorf("pcr = %v, want %s (abs %s)", got, w, tolerance)
			}
		})
	}
}
