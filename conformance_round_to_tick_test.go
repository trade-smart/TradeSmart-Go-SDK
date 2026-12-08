package tradesmart

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"
)

// roundToTickInput maps a vector input to the decimal a Go caller passes: text through the contract's
// grammar (surrounding whitespace ignored), a JSON number through its exact text. Text outside the grammar
// ("abc", "", "NaN", "Infinity") has no decimal: in Go the caller cannot even build the argument, which is
// the vector's ValueError.
func roundToTickInput(v any) (decimal.Decimal, bool) {
	switch v := v.(type) {
	case string:
		return parseDecimalText(pyStrip(v))
	case json.Number:
		return parseDecimalText(string(v))
	default:
		return decimal.Decimal{}, false
	}
}

func TestConformanceRoundToTick(t *testing.T) {
	vectors := loadVectors(t, "round_to_tick.json")
	if len(vectors.Cases) != 20 {
		t.Fatalf("round_to_tick.json has %d cases, want 20 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "round_to_tick.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			rawPrice, _ := input.Get("price")
			rawTick, _ := input.Get("tick_size")
			price, priceOK := roundToTickInput(rawPrice)
			tick, tickOK := roundToTickInput(rawTick)
			_, wantErr := expected.Get("error")
			if !priceOK || !tickOK {
				if !wantErr {
					t.Fatalf("the vector's input is not decimal text")
				}
				return
			}
			got, err := RoundToTick(price, tick)
			if wantErr {
				if err == nil {
					t.Fatalf("RoundToTick = %s, want an error", plainDecimal(got))
				}
				return
			}
			if err != nil {
				t.Fatalf("RoundToTick: %v", err)
			}
			want, _ := expected.Get("result")
			if text := plainDecimal(got); text != want {
				t.Errorf("RoundToTick = %q, want %q", text, want)
			}
		})
	}
}
