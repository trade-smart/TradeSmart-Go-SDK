package tradesmart

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestRoundToTickResultHasTheTickPlaces(t *testing.T) {
	cases := []struct{ price, tick, want string }{
		{"100.04", "0.10", "100.0"},
		{"100.04", "0.100000", "100.0"},
		{"1234", "1E+1", "1230"},
		{"1235", "1E+1", "1240"},
		{"-1235", "1E+1", "-1240"},
		{"-0.01", "0.05", "0.00"},
		{"0.024", "0.05", "0.00"},
		{"0.025", "0.05", "0.05"},
		{"-0.025", "0.05", "-0.05"},
		{"1.5E+3", "0.05", "1500.00"},
		{"123456789012345678901234567890.125", "0.25", "123456789012345678901234567890.25"},
		{"7", "3", "6"},
		{"7.5", "3", "9"},
	}
	for _, tc := range cases {
		got, err := RoundToTick(decimal.RequireFromString(tc.price), decimal.RequireFromString(tc.tick))
		if err != nil {
			t.Errorf("RoundToTick(%s, %s): %v", tc.price, tc.tick, err)
			continue
		}
		if text := plainDecimal(got); text != tc.want {
			t.Errorf("RoundToTick(%s, %s) = %q, want %q", tc.price, tc.tick, text, tc.want)
		}
	}
}

func TestRoundToTickRefusesABadTick(t *testing.T) {
	for _, tick := range []decimal.Decimal{decimal.Zero, decimal.RequireFromString("-0.05"), {}} {
		_, err := RoundToTick(decimal.RequireFromString("101.37"), tick)
		if err == nil {
			t.Errorf("tick %s accepted", tick.String())
			continue
		}
		if strings.Contains(err.Error(), "101.37") || strings.Contains(err.Error(), "0.05") {
			t.Errorf("error holds a value: %v", err)
		}
	}
}

func TestRoundToTickRefusesAnExponentOutOfRange(t *testing.T) {
	if _, err := RoundToTick(decimal.New(1, 5000), decimal.RequireFromString("0.05")); err == nil {
		t.Error("a price of 1E+5000 was accepted")
	}
	if _, err := RoundToTick(decimal.RequireFromString("100"), decimal.New(1, -5000)); err == nil {
		t.Error("a tick of 1E-5000 was accepted")
	}
}
