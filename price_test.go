package tradesmart

import (
	"errors"
	"math"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/shopspring/decimal"
)

// wireOf returns the wire text of p on field prc, failing the test on an error.
func wireOf(t *testing.T, p Price) string {
	t.Helper()
	text, err := priceWireText(p, "prc")
	if err != nil {
		t.Fatalf("priceWireText: %v", err)
	}
	return text
}

// assertPriceRefused checks that p is refused with one *RequestValidationError entry on field prc of type
// typ, and that no rendering of the error holds the price.
func assertPriceRefused(t *testing.T, p Price, typ string, values ...string) {
	t.Helper()
	text, err := priceWireText(p, "prc")
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("priceWireText = %q, %v; want *RequestValidationError", text, err)
	}
	if len(rve.Errors) != 1 || len(rve.Errors[0].Loc) != 1 || rve.Errors[0].Loc[0] != "prc" || rve.Errors[0].Type != typ {
		t.Errorf("errors = %+v, want one %s entry on prc", rve.Errors, typ)
	}
	if text != "" {
		t.Errorf("text = %q, want empty", text)
	}
	assertNoValueInError(t, err, values...)
}

func TestPriceFloatWireText(t *testing.T) {
	a, b := 0.1, 0.2 // variables: a constant 0.1 + 0.2 is folded exactly to 0.3 at compile time
	cases := []struct {
		in   float64
		want string
	}{
		{101.1, "101.1"},
		{a + b, "0.30000000000000004"},
		{1e-7, "0.0000001"},
		{1e23, "100000000000000000000000"},
		{2000, "2000"},
		{-12.5, "-12.5"},
		{0, "0"},
		{math.Copysign(0, -1), "0"},
		{5e-324, "0." + zeros(323) + "5"},
	}
	for _, tc := range cases {
		if got := wireOf(t, PriceFloat(tc.in)); got != tc.want {
			t.Errorf("PriceFloat(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPriceFloatRefusesNaNAndInfinities(t *testing.T) {
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		assertPriceRefused(t, PriceFloat(f), "finite_number", "NaN", "Inf")
	}
}

func TestPriceFloatRoundTrips(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 2026)) //nolint:gosec // reproducible test data, not security
	for i := 0; i < 10000; i++ {
		var f float64
		switch i % 3 {
		case 0: // any bit pattern: every magnitude, subnormals included
			f = math.Float64frombits(rng.Uint64())
		case 1: // a price-like value
			f = math.Round(rng.Float64()*1e7) / 100
		default: // a small or large power-of-ten scale
			f = rng.Float64() * math.Pow(10, float64(rng.IntN(40)-20))
		}
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		text := wireOf(t, PriceFloat(f))
		back, err := strconv.ParseFloat(text, 64)
		if err != nil || back != f {
			t.Fatalf("PriceFloat(%v) = %q, which reads back as %v (%v)", f, text, back, err)
		}
		for _, c := range text {
			if c == 'e' || c == 'E' || c == '+' {
				t.Fatalf("PriceFloat(%v) = %q has an exponent", f, text)
			}
		}
	}
}

func TestPriceOfKeepsTheScale(t *testing.T) {
	cases := []struct {
		in   decimal.Decimal
		want string
	}{
		{decimal.RequireFromString("101.10"), "101.10"},
		{decimal.RequireFromString("1.011E+2"), "101.1"},
		{decimal.RequireFromString("1E+2"), "100"},
		{decimal.RequireFromString("-0.050"), "-0.050"},
		{decimal.Decimal{}, "0"},
	}
	for _, tc := range cases {
		if got := wireOf(t, PriceOf(tc.in)); got != tc.want {
			t.Errorf("PriceOf(%s) = %q, want %q", tc.in.String(), got, tc.want)
		}
	}
}

func TestPriceOfAModelPriceTravelsBackUnchanged(t *testing.T) {
	// A price read from a reply keeps its wire text when it goes back into a call: "101.10", never "101.1".
	read, err := fieldPrice("101.10")
	if err != nil || read == nil {
		t.Fatalf("fieldPrice: %v", err)
	}
	if got := wireOf(t, PriceOf(*read)); got != "101.10" {
		t.Errorf("wire text = %q, want 101.10", got)
	}
	again, _ := fieldPrice("101.10")
	if !read.Equal(*again) {
		t.Error("two separately parsed equal prices are not Equal")
	}
}

func TestPriceOfRefusesAnExponentOutOfRange(t *testing.T) {
	assertPriceRefused(t, PriceOf(decimal.New(1, 5000)), "value_error")
	assertPriceRefused(t, PriceOf(decimal.New(1, -5000)), "value_error")
}

func TestPriceIntWireText(t *testing.T) {
	for in, want := range map[int64]string{2000: "2000", 0: "0", -5: "-5", math.MaxInt64: "9223372036854775807"} {
		if got := wireOf(t, PriceInt(in)); got != want {
			t.Errorf("PriceInt(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestPriceTextWireText(t *testing.T) {
	cases := map[string]string{
		"101.10":   "101.10",
		" 101.10 ": "101.10",
		"2000":     "2000",
		"1e2":      "100",
		"1.5E-3":   "0.0015",
		"+007.50":  "7.50",
		"-0.00":    "-0.00",
		".5":       "0.5",
		"5.":       "5",
		"-12.345":  "-12.345",
	}
	for in, want := range cases {
		if got := wireOf(t, PriceText(in)); got != want {
			t.Errorf("PriceText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPriceTextRefusesTextOutsideTheGrammar(t *testing.T) {
	for _, in := range []string{"2_000", "\u0661\u0660\u0661", "", "   ", "abc", "NaN", "Infinity", "1,5", "0x10", "1e", "1e2000", "."} {
		t.Run(strconv.Quote(in), func(t *testing.T) {
			values := []string{}
			if len(pyStrip(in)) >= 3 { // shorter texts ("1e", ".") occur in any error's type name

				values = append(values, in)
			}
			assertPriceRefused(t, PriceText(in), "decimal_parsing", values...)
		})
	}
}

func TestPriceZeroValueIsNotSet(t *testing.T) {
	var p Price
	if !p.IsZero() {
		t.Error("the zero Price is not IsZero")
	}
	for _, set := range []Price{PriceOf(decimal.Zero), PriceText(""), PriceInt(0), PriceFloat(0), PriceFloat(math.NaN())} {
		if set.IsZero() {
			t.Errorf("%+v is IsZero, want set", set)
		}
	}
	assertPriceRefused(t, p, "decimal_type")
}

func TestPriceErrorNamesTheField(t *testing.T) {
	_, err := priceWireText(PriceText("abc"), "trgprc")
	var rve *RequestValidationError
	if !errors.As(err, &rve) || rve.Errors[0].Loc[0] != "trgprc" {
		t.Fatalf("err = %v, want a *RequestValidationError on trgprc", err)
	}
}
