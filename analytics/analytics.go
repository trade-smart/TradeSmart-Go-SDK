package analytics

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// ErrInvalidInput is wrapped by every error of this package: an argument outside what a function accepts.
var ErrInvalidInput = errors.New("analytics: invalid input")

// quotientPlaces is the number of decimal places a put-call ratio is rounded to, after the 28 digits of
// the Python SDK's default decimal context (a ratio below 0.1 keeps fewer significant digits than there).
const quotientPlaces = 28

// snapshotBasis is the Basis of a reading made by BuildupFromSnapshot.
const snapshotBasis = "previous_close_and_previous_oi"

// maxExponent bounds the exponent of a snapshot number (the written exponent minus the fraction digits):
// beyond it the text is no price or open interest, and its difference would be huge.
const maxExponent = 1000

// PCR returns the put-call ratio of a snapshot: the sum over its PE rows divided by the sum over its CE
// rows of the open interest (by "oi", or "" for the default) or the volume (by "volume"). A missing value
// counts as zero, and only the option types CE and PE, exactly in upper case, count. The quotient is
// rounded to 28 decimal places. It is nil when the CE sum is zero (no calls, or a nil snapshot). Any
// other by is an error wrapping ErrInvalidInput.
func PCR(s *OptionChainSnapshot, by string) (*decimal.Decimal, error) {
	if by == "" {
		by = "oi"
	}
	if by != "oi" && by != "volume" {
		return nil, fmt.Errorf("%w: by must be 'oi' or 'volume', not %q", ErrInvalidInput, by)
	}
	if s == nil {
		return nil, nil
	}
	puts, calls := decimal.Zero, decimal.Zero
	for i := range s.Rows {
		row := &s.Rows[i]
		value := row.OpenInterest
		if by == "volume" {
			value = row.Volume
		}
		if value == nil {
			continue
		}
		switch row.OptionType {
		case "PE":
			puts = puts.Add(*value)
		case "CE":
			calls = calls.Add(*value)
		}
	}
	if calls.IsZero() {
		return nil, nil
	}
	ratio := puts.DivRound(calls, quotientPlaces)
	return &ratio, nil
}

// MaxPainOf returns the max pain of a snapshot: of the distinct strikes of its rows (numerically equal
// strikes are one candidate, kept as first seen), the one with the least total payout to option buyers,
// the sum over CE rows of oi * max(0, s - K) plus the sum over PE rows of oi * max(0, K - s), a missing open
// interest counting as zero; a row of another option type adds nothing, but its strike is a candidate.
// Ties go to the lowest strike. Payouts lists every candidate in ascending strike order. It is nil when
// no row has an open interest (open interest present but zero everywhere gives the lowest strike) or the
// snapshot is nil.
func MaxPainOf(s *OptionChainSnapshot) *MaxPain {
	if s == nil || !slices.ContainsFunc(s.Rows, func(r ChainRow) bool { return r.OpenInterest != nil }) {
		return nil
	}
	var strikes []decimal.Decimal
	for i := range s.Rows {
		strike := s.Rows[i].Strike
		if !slices.ContainsFunc(strikes, strike.Equal) {
			strikes = append(strikes, strike)
		}
	}
	slices.SortStableFunc(strikes, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	result := &MaxPain{Payouts: make([]Payout, 0, len(strikes))}
	var least decimal.Decimal
	for i, candidate := range strikes {
		total := payoutAt(s.Rows, candidate)
		result.Payouts = append(result.Payouts, Payout{Strike: candidate, Amount: total})
		// Ascending strikes, so a strictly smaller payout is needed to move off the lowest one.
		if i == 0 || total.LessThan(least) {
			result.Strike, least = candidate, total
		}
	}
	return result
}

// payoutAt is the total payout to option buyers if the underlying settles at candidate.
func payoutAt(rows []ChainRow, candidate decimal.Decimal) decimal.Decimal {
	total := decimal.Zero
	for i := range rows {
		row := &rows[i]
		if row.OpenInterest == nil {
			continue
		}
		var intrinsic decimal.Decimal
		switch row.OptionType {
		case "CE":
			intrinsic = decimal.Max(decimal.Zero, candidate.Sub(row.Strike))
		case "PE":
			intrinsic = decimal.Max(decimal.Zero, row.Strike.Sub(candidate))
		default:
			continue
		}
		total = total.Add(row.OpenInterest.Mul(intrinsic))
	}
	return total
}

// PCR returns the put-call ratio of s; see the function PCR.
func (s *OptionChainSnapshot) PCR(by string) (*decimal.Decimal, error) {
	return PCR(s, by)
}

// MaxPain returns the max pain of s; see MaxPainOf.
func (s *OptionChainSnapshot) MaxPain() *MaxPain {
	return MaxPainOf(s)
}

// ClassifyBuildup classifies a price and open-interest move: price up with OI up is BuildupLongBuildup,
// price up with OI down BuildupShortCovering, price down with OI up BuildupShortBuildup, price down with
// OI down BuildupLongUnwinding; a zero or nil change in either is BuildupNeutral.
func ClassifyBuildup(priceChange, oiChange *decimal.Decimal) Buildup {
	if priceChange == nil || oiChange == nil {
		return BuildupNeutral
	}
	price, oi := priceChange.Sign(), oiChange.Sign()
	switch {
	case price == 0 || oi == 0:
		return BuildupNeutral
	case price > 0 && oi > 0:
		return BuildupLongBuildup
	case price > 0:
		return BuildupShortCovering
	case oi > 0:
		return BuildupShortBuildup
	default:
		return BuildupLongUnwinding
	}
}

// ClassifyBuildupFloat is ClassifyBuildup for changes held as float64 (computed from Greeks or from
// PriceFloat inputs): the same classification by sign, and a nil, NaN or infinite change in either is
// BuildupNeutral, as the contract says. It never panics, unlike converting a non-finite float to a decimal.
func ClassifyBuildupFloat(priceChange, oiChange *float64) Buildup { //nolint:forbidigo // contract 11.3; signs only
	if !finite(priceChange) || !finite(oiChange) {
		return BuildupNeutral
	}
	price, oi := *priceChange, *oiChange
	switch {
	case price == 0 || oi == 0:
		return BuildupNeutral
	case price > 0 && oi > 0:
		return BuildupLongBuildup
	case price > 0:
		return BuildupShortCovering
	case oi > 0:
		return BuildupShortBuildup
	default:
		return BuildupLongUnwinding
	}
}

// finite reports whether f is set and neither NaN nor an infinity.
func finite(f *float64) bool { //nolint:forbidigo // the check of ClassifyBuildupFloat's float input
	return f != nil && !math.IsNaN(*f) && !math.IsInf(*f, 0)
}

// BuildupFromSnapshot classifies a stream snapshot (TradeSmartStream.Snapshot, text by wire key): price
// change lp - c, open-interest change oi - poi, basis "previous_close_and_previous_oi". A value that is
// absent, blank or not a number counts as missing, and a change with a missing side is nil. A number is
// the SDK's decimal grammar after trimming surrounding white space: an optional sign, ASCII digits with
// an optional fraction and an optional exponent, within 10^±1000; NaN and Infinity are not numbers. Other
// keys are ignored; a nil map is all missing.
func BuildupFromSnapshot(snapshot map[string]string) BuildupReading {
	priceChange := difference(snapshotNumber(snapshot, "lp"), snapshotNumber(snapshot, "c"))
	oiChange := difference(snapshotNumber(snapshot, "oi"), snapshotNumber(snapshot, "poi"))
	return BuildupReading{
		State:       ClassifyBuildup(priceChange, oiChange),
		PriceChange: priceChange,
		OIChange:    oiChange,
		Basis:       snapshotBasis,
	}
}

// snapshotNumber reads one snapshot value, or nil when it is absent or not a number.
func snapshotNumber(snapshot map[string]string, key string) *decimal.Decimal {
	text, ok := snapshot[key]
	if !ok {
		return nil
	}
	d, ok := parseNumber(strings.TrimSpace(text))
	if !ok {
		return nil
	}
	return &d
}

// difference returns a - b, or nil when either is nil.
func difference(a, b *decimal.Decimal) *decimal.Decimal {
	if a == nil || b == nil {
		return nil
	}
	d := a.Sub(*b)
	return &d
}

// parseNumber reads s in the SDK's decimal grammar: an optional sign, ASCII digits with an optional
// fraction (either side of the point may be empty, not both) and an optional exponent of 1 to 9 digits,
// the value's exponent within ±maxExponent. No white space, '_', non-ASCII digits, NaN or Infinity.
func parseNumber(s string) (decimal.Decimal, bool) {
	pos := 0
	negative := false
	if pos < len(s) && (s[pos] == '+' || s[pos] == '-') {
		negative = s[pos] == '-'
		pos++
	}
	intStart := pos
	pos = skipDigits(s, pos)
	intDigits := s[intStart:pos]
	fracDigits := ""
	if pos < len(s) && s[pos] == '.' {
		pos++
		fracStart := pos
		pos = skipDigits(s, pos)
		fracDigits = s[fracStart:pos]
	}
	if intDigits == "" && fracDigits == "" {
		return decimal.Decimal{}, false
	}
	var exponent int64
	if pos < len(s) && (s[pos] == 'e' || s[pos] == 'E') {
		pos++
		expStart := pos
		if pos < len(s) && (s[pos] == '+' || s[pos] == '-') {
			pos++
		}
		digitsStart := pos
		pos = skipDigits(s, pos)
		if n := pos - digitsStart; n == 0 || n > 9 {
			return decimal.Decimal{}, false
		}
		e, err := strconv.ParseInt(s[expStart:pos], 10, 64)
		if err != nil {
			return decimal.Decimal{}, false
		}
		exponent = e
	}
	if pos != len(s) {
		return decimal.Decimal{}, false
	}
	exponent -= int64(len(fracDigits))
	if exponent > maxExponent || exponent < -maxExponent {
		return decimal.Decimal{}, false
	}
	coefficient, ok := new(big.Int).SetString(intDigits+fracDigits, 10)
	if !ok {
		return decimal.Decimal{}, false
	}
	if negative {
		coefficient.Neg(coefficient)
	}
	return decimal.NewFromBigInt(coefficient, int32(exponent)), true //nolint:gosec // within ±maxExponent
}

// skipDigits returns the position after the ASCII digits of s starting at pos.
func skipDigits(s string, pos int) int {
	for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
		pos++
	}
	return pos
}
