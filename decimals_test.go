package tradesmart

import (
	"testing"

	"github.com/shopspring/decimal"
)

func TestFieldDecimalTextGrammar(t *testing.T) {
	accepted := map[string]string{ // text -> plain text
		"101.10":               "101.10",
		"+5":                   "5",
		"-5.0":                 "-5.0",
		"1E+2":                 "100",
		"1e2":                  "100",
		"1.5e-3":               "0.0015",
		"12.":                  "12",
		".5":                   "0.5",
		"-.5":                  "-0.5",
		"0":                    "0",
		"-0":                   "0",
		"-0.00":                "0.00",
		"007":                  "7",
		"1e1000":               "1" + zeros(1000),
		"1e-1000":              "0." + zeros(999) + "1",
		"1.5e1000":             "15" + zeros(999),
		"1.0e1001":             "1" + zeros(1001),
		"26111500000123456789": "26111500000123456789",
	}
	for text, plain := range accepted {
		d, ok := parseDecimalText(text)
		if !ok {
			t.Errorf("parseDecimalText(%q) refused", text)
			continue
		}
		if got := plainDecimal(d); got != plain {
			t.Errorf("plainDecimal(parseDecimalText(%q)) = %q, want %q", text, got, plain)
		}
	}
	refused := []string{
		"", " 1", "1 ", "+", "-", ".", "e1", "1e", "1e+", "1.2.3", "1_000", "NaN", "nan", "Infinity", "-inf",
		"0x10", "1e1001", "1e-1001", "10e-1001", "0e999999999", "1e1234567890", "١٢", "１", "1,5", "--1", "+-1", "1e--1",
	}
	for _, text := range refused {
		if d, ok := parseDecimalText(text); ok {
			t.Errorf("parseDecimalText(%q) accepted: %s", text, plainDecimal(d))
		}
	}
}

func TestFieldDecimalKeepsTheExponent(t *testing.T) {
	d, ok := parseDecimalText("101.10")
	if !ok || d.Exponent() != -2 || d.Coefficient().Int64() != 10110 {
		t.Fatalf("101.10 -> coefficient %s exponent %d", d.Coefficient(), d.Exponent())
	}
	other, _ := parseDecimalText("101.1")
	if !d.Equal(other) {
		t.Fatal("101.10 and 101.1 are not Equal")
	}
}

func TestFieldPlainDecimalOfBuiltValues(t *testing.T) {
	cases := map[string]decimal.Decimal{
		"2000":     decimal.New(2, 3),
		"-0.0005":  decimal.New(-5, -4),
		"123.4500": decimal.New(1234500, -4),
		"0":        decimal.New(0, 5),
	}
	for want, d := range cases {
		if got := plainDecimal(d); got != want {
			t.Errorf("plainDecimal = %q, want %q", got, want)
		}
	}
}

func zeros(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = '0'
	}
	return string(b)
}
