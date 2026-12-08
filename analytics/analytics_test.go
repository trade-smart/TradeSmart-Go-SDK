package analytics

import (
	"errors"
	"math"
	"testing"

	"github.com/shopspring/decimal"
)

func dec(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func row(strike, optionType string, oi *decimal.Decimal) ChainRow {
	return ChainRow{Strike: decimal.RequireFromString(strike), OptionType: optionType, OpenInterest: oi}
}

func TestPCRRefusesAnotherBy(t *testing.T) {
	s := &OptionChainSnapshot{Rows: []ChainRow{row("100", "CE", dec("1"))}}
	got, err := PCR(s, "x")
	if !errors.Is(err, ErrInvalidInput) || got != nil {
		t.Fatalf("PCR(s, \"x\") = %v, %v; want nil and ErrInvalidInput", got, err)
	}
	if want := `analytics: invalid input: by must be 'oi' or 'volume', not "x"`; err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
	if _, err := PCR(s, "OI"); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("PCR(s, \"OI\"): error %v, want ErrInvalidInput (by is exact)", err)
	}
}

func TestPCRMethodDefaultsToOpenInterest(t *testing.T) {
	s := &OptionChainSnapshot{Rows: []ChainRow{
		{Strike: decimal.RequireFromString("100"), OptionType: "CE", OpenInterest: dec("3"), Volume: dec("1")},
		{Strike: decimal.RequireFromString("100"), OptionType: "PE", OpenInterest: dec("1"), Volume: dec("4")},
	}}
	byDefault, err := s.PCR("")
	if err != nil {
		t.Fatal(err)
	}
	byOI, err := PCR(s, "oi")
	if err != nil || byDefault == nil || byOI == nil || !byDefault.Equal(*byOI) {
		t.Fatalf("s.PCR(\"\") = %v, PCR(s, \"oi\") = %v (%v); want equal", byDefault, byOI, err)
	}
	byVolume, err := s.PCR("volume")
	if err != nil || byVolume == nil || !byVolume.Equal(decimal.NewFromInt(4)) {
		t.Errorf("s.PCR(\"volume\") = %v, %v; want 4", byVolume, err)
	}
}

func TestPCRWithoutCallsIsNil(t *testing.T) {
	s := &OptionChainSnapshot{Rows: []ChainRow{row("100", "CE", dec("0")), row("100", "PE", dec("5"))}}
	if got, err := PCR(s, "oi"); got != nil || err != nil {
		t.Errorf("PCR with a call sum of 0 = %v, %v; want nil, nil", got, err)
	}
	if got, err := PCR(nil, "oi"); got != nil || err != nil {
		t.Errorf("PCR(nil) = %v, %v; want nil, nil", got, err)
	}
}

func TestPCRRoundsTheQuotientTo28Places(t *testing.T) {
	s := &OptionChainSnapshot{Rows: []ChainRow{row("100", "CE", dec("3")), row("100", "PE", dec("2"))}}
	got, err := PCR(s, "oi")
	if err != nil || got == nil || got.String() != "0.6666666666666666666666666667" {
		t.Errorf("PCR = %v, %v; want 0.6666666666666666666666666667", got, err)
	}
}

func TestMaxPainWithoutOpenInterestIsNil(t *testing.T) {
	s := &OptionChainSnapshot{Rows: []ChainRow{row("100", "CE", nil), row("110", "PE", nil)}}
	if got := MaxPainOf(s); got != nil {
		t.Errorf("MaxPainOf = %+v, want nil", got)
	}
	if got := MaxPainOf(nil); got != nil {
		t.Errorf("MaxPainOf(nil) = %+v, want nil", got)
	}
	if got := s.MaxPain(); got != nil {
		t.Errorf("s.MaxPain() = %+v, want nil", got)
	}
}

func TestMaxPainTiesGoToTheLowestStrike(t *testing.T) {
	// Rows out of order; 120 and 110 tie with 100 at zero payout.
	s := &OptionChainSnapshot{Rows: []ChainRow{row("120", "PE", dec("0")), row("110", "CE", dec("0")), row("100", "CE", dec("0"))}}
	got := s.MaxPain()
	if got == nil || !got.Strike.Equal(decimal.NewFromInt(100)) {
		t.Fatalf("MaxPain = %+v, want strike 100", got)
	}
	if len(got.Payouts) != 3 || !got.Payouts[0].Strike.Equal(decimal.NewFromInt(100)) || !got.Payouts[2].Strike.Equal(decimal.NewFromInt(120)) {
		t.Errorf("payouts = %+v, want strikes 100, 110, 120", got.Payouts)
	}
}

func TestMaxPainNumericallyEqualStrikesAreOneCandidate(t *testing.T) {
	s := &OptionChainSnapshot{Rows: []ChainRow{row("100.00", "CE", dec("1")), row("100", "PE", dec("1")), row("90", "OTHER", dec("7"))}}
	got := MaxPainOf(s)
	if got == nil || len(got.Payouts) != 2 {
		t.Fatalf("MaxPainOf = %+v, want two candidates (90 and 100)", got)
	}
	if got.Payouts[1].Strike.String() != "100" || got.Payouts[1].Strike.Exponent() != -2 {
		t.Errorf("candidate %v (exponent %d), want the first seen text 100.00", got.Payouts[1].Strike, got.Payouts[1].Strike.Exponent())
	}
	// At 90 the put at 100 pays 1 * 10; at 100 nothing pays.
	if !got.Payouts[0].Amount.Equal(decimal.NewFromInt(10)) || !got.Payouts[1].Amount.IsZero() || !got.Strike.Equal(decimal.NewFromInt(100)) {
		t.Errorf("MaxPainOf = %+v, want payouts 10 and 0, strike 100", got)
	}
}

func TestClassifyBuildupSignTable(t *testing.T) {
	cases := []struct {
		price, oi *decimal.Decimal
		want      Buildup
	}{
		{dec("1"), dec("1"), BuildupLongBuildup},
		{dec("1"), dec("-1"), BuildupShortCovering},
		{dec("-1"), dec("1"), BuildupShortBuildup},
		{dec("-1"), dec("-1"), BuildupLongUnwinding},
		{dec("0"), dec("1"), BuildupNeutral},
		{dec("1"), dec("0.00"), BuildupNeutral},
		{nil, dec("1"), BuildupNeutral},
		{dec("1"), nil, BuildupNeutral},
	}
	for _, c := range cases {
		if got := ClassifyBuildup(c.price, c.oi); got != c.want {
			t.Errorf("ClassifyBuildup(%v, %v) = %s, want %s", c.price, c.oi, got, c.want)
		}
	}
}

func flt(v float64) *float64 { return &v }

func TestClassifyBuildupFloatNonFiniteIsNeutral(t *testing.T) {
	for _, bad := range []*float64{nil, flt(math.NaN()), flt(math.Inf(1)), flt(math.Inf(-1))} {
		for _, good := range []*float64{flt(1.5), flt(-1.5)} {
			if got := ClassifyBuildupFloat(bad, good); got != BuildupNeutral {
				t.Errorf("ClassifyBuildupFloat(%v, %v) = %s, want neutral", deref(bad), *good, got)
			}
			if got := ClassifyBuildupFloat(good, bad); got != BuildupNeutral {
				t.Errorf("ClassifyBuildupFloat(%v, %v) = %s, want neutral", *good, deref(bad), got)
			}
		}
	}
	if got := ClassifyBuildupFloat(flt(math.NaN()), flt(math.Inf(1))); got != BuildupNeutral {
		t.Errorf("both non-finite = %s, want neutral", got)
	}
}

func deref(v *float64) any {
	if v == nil {
		return "nil"
	}
	return *v
}

func TestClassifyBuildupFloatSignTable(t *testing.T) {
	cases := []struct {
		price, oi float64
		want      Buildup
	}{
		{1.5, 100, BuildupLongBuildup},
		{1.5, -100, BuildupShortCovering},
		{-1.5, 100, BuildupShortBuildup},
		{-1.5, -100, BuildupLongUnwinding},
		{1e-12, 1e-12, BuildupLongBuildup},
		{math.SmallestNonzeroFloat64, -math.MaxFloat64, BuildupShortCovering},
		{0, 100, BuildupNeutral},
		{1.5, 0, BuildupNeutral},
		{math.Copysign(0, -1), 5, BuildupNeutral},
	}
	for _, c := range cases {
		if got := ClassifyBuildupFloat(&c.price, &c.oi); got != c.want {
			t.Errorf("ClassifyBuildupFloat(%v, %v) = %s, want %s", c.price, c.oi, got, c.want)
		}
	}
}

func TestBuildupFromSnapshotNaNIsMissing(t *testing.T) {
	got := BuildupFromSnapshot(map[string]string{"lp": "NaN"})
	if got.State != BuildupNeutral || got.PriceChange != nil || got.OIChange != nil || got.Basis != "previous_close_and_previous_oi" {
		t.Errorf("BuildupFromSnapshot = %+v, want neutral with nil changes and basis previous_close_and_previous_oi", got)
	}
	if got := BuildupFromSnapshot(nil); got.State != BuildupNeutral || got.Basis != "previous_close_and_previous_oi" {
		t.Errorf("BuildupFromSnapshot(nil) = %+v, want neutral", got)
	}
}

// TestBuildupFromSnapshotGrammar pins which snapshot texts are numbers: the SDK's decimal grammar after
// trimming white space, the exponent within ±1000; anything else is missing.
func TestBuildupFromSnapshotGrammar(t *testing.T) {
	numbers := map[string]string{
		"105": "105", "+105": "105", "-5": "-5", ".5": "0.5", "5.": "5", "1e2": "100", "1E+2": "100",
		"2.5e-1": "0.25", "\t\n105 ": "105", "1e1000": "1e1000",
	}
	for text, want := range numbers {
		got := BuildupFromSnapshot(map[string]string{"lp": text, "c": "0"})
		if got.PriceChange == nil || !got.PriceChange.Equal(decimal.RequireFromString(want)) {
			t.Errorf("lp %q: price change %v, want %s", text, got.PriceChange, want)
		}
	}
	missing := []string{
		"", " ", "abc", "NaN", "nan", "Infinity", "-Infinity", "inf", "1_000", "١٠", ".", "+", "-", "e5", "1e", "1e+",
		"1.2.3", "1e1001", "1e-1001", "1e1234567890", "5 5", "0x10", "1e2.5",
	}
	for _, text := range missing {
		if got := BuildupFromSnapshot(map[string]string{"lp": text, "c": "0"}); got.PriceChange != nil {
			t.Errorf("lp %q: price change %v, want nil", text, got.PriceChange)
		}
	}
}
