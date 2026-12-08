package tradesmart

import (
	"os"
	"testing"

	"github.com/shopspring/decimal"
)

// The live option chain's window and automatic-recentre distance rule (contract section 9.9), from
// chain_window.json: cases (the window around a centre) and recenter_cases (whether an underlying price moves
// the window, and where to).

// rawVectorFile reads specifications/conformance/<file> as a JSON object with the SDK's own reader, for the
// vector files whose cases are not shaped as name/input/expected.
func rawVectorFile(t *testing.T, file string) *RawObject {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "conformance/"+file))
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	tree, err := parseJSON(data)
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	root, ok := tree.(*RawObject)
	if !ok {
		t.Fatalf("decode %s: the file is not a JSON object", file)
	}
	return root
}

// rawCases returns the objects of the array key of root.
func rawCases(t *testing.T, root *RawObject, key string) []*RawObject {
	t.Helper()
	value, _ := root.Get(key)
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("%s is not an array", key)
	}
	out := make([]*RawObject, 0, len(items))
	for i, item := range items {
		obj, ok := item.(*RawObject)
		if !ok {
			t.Fatalf("%s[%d] is not an object", key, i)
		}
		out = append(out, obj)
	}
	return out
}

// windowDecimal reads decimal text of a vector.
func windowDecimal(t *testing.T, text string) decimal.Decimal {
	t.Helper()
	d, ok := parseDecimalText(text)
	if !ok {
		t.Fatalf("decimal %q", text)
	}
	return d
}

// windowDecimals reads a list of decimal texts of a vector.
func windowDecimals(t *testing.T, obj *RawObject, key string) []decimal.Decimal {
	t.Helper()
	value, _ := obj.Get(key)
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("%s is not an array", key)
	}
	out := make([]decimal.Decimal, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			t.Fatalf("%s holds a non-string %T", key, item)
		}
		out = append(out, windowDecimal(t, text))
	}
	return out
}

// sameDecimals reports whether a and b hold equal values in the same order.
func sameDecimals(a, b []decimal.Decimal) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Equal(b[i]) {
			return false
		}
	}
	return true
}

func TestConformanceChainWindow(t *testing.T) {
	root := rawVectorFile(t, "chain_window.json")
	cases := rawCases(t, root, "cases")
	if len(cases) != 19 {
		t.Fatalf("chain_window.json has %d cases, want 19 (a case was added or removed: check this test)", len(cases))
	}
	for _, tc := range cases {
		runVector(t, "chain_window.json", vectorText(tc, "name"), func(t *testing.T) {
			strikes := windowDecimals(t, tc, "strikes")
			centre := windowDecimal(t, vectorText(tc, "centre"))
			count := vectorInt(t, tc, "count")
			want := windowDecimals(t, tc, "expect")
			got := selectWindow(strikes, centre, count)
			if !sameDecimals(got, want) {
				t.Fatalf("selectWindow = %v, want %v", got, want)
			}
		})
	}
}

func TestConformanceChainRecenter(t *testing.T) {
	root := rawVectorFile(t, "chain_window.json")
	cases := rawCases(t, root, "recenter_cases")
	if len(cases) != 15 {
		t.Fatalf("chain_window.json has %d recenter_cases, want 15 (a case was added or removed: check this test)", len(cases))
	}
	for _, tc := range cases {
		runVector(t, "chain_window.json", vectorText(tc, "name"), func(t *testing.T) {
			strikes := windowDecimals(t, tc, "strikes")
			centre := windowDecimal(t, vectorText(tc, "centre"))
			price := windowDecimal(t, vectorText(tc, "underlying"))
			wantMove, _ := tc.Get("expect_recenter")
			target, moved := recenterTarget(strikes, centre, price)
			if moved != (wantMove == true) {
				t.Fatalf("recenterTarget moved = %v, want %v", moved, wantMove)
			}
			wantCentre, _ := tc.Get("expect_centre")
			if wantCentre == nil {
				return
			}
			if want := windowDecimal(t, wantCentre.(string)); !target.Equal(want) {
				t.Fatalf("recenterTarget = %s, want %s", target, want)
			}
		})
	}
}

func TestSelectWindowRefusesACountBelowOne(t *testing.T) {
	strikes := []decimal.Decimal{decimal.NewFromInt(100), decimal.NewFromInt(110)}
	if got := selectWindow(strikes, decimal.NewFromInt(100), 0); len(got) != 0 {
		t.Fatalf("selectWindow(count 0) = %v, want none", got)
	}
	if got := selectWindow(nil, decimal.NewFromInt(100), 1); len(got) != 0 {
		t.Fatalf("selectWindow(no strikes) = %v, want none", got)
	}
	if _, moved := recenterTarget(nil, decimal.NewFromInt(100), decimal.NewFromInt(500)); moved {
		t.Fatal("recenterTarget with no strikes moved")
	}
}
