package tradesmart

import (
	"math/big"
	"strconv"

	"github.com/shopspring/decimal"
)

// maxDecimalExponent bounds the value's exponent (the written exponent minus the fraction digits): a
// price beyond it is nonsense, and its plain text would be huge.
const maxDecimalExponent = 1000

// parseDecimalText reads s in the contract's price grammar: an optional sign, ASCII digits with an optional
// fraction (either side of the point may be empty, not both) and an optional exponent of 1 to 9 digits,
// the value's exponent within ±maxDecimalExponent. No whitespace (callers strip it), '_', non-ASCII digits,
// NaN or Infinity. The result keeps the exponent of the text: "101.10" is 10110 × 10^-2.
func parseDecimalText(s string) (decimal.Decimal, bool) {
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
	if exponent > maxDecimalExponent || exponent < -maxDecimalExponent {
		return decimal.Decimal{}, false
	}
	coefficient, ok := new(big.Int).SetString(intDigits+fracDigits, 10)
	if !ok {
		return decimal.Decimal{}, false
	}
	if negative {
		coefficient.Neg(coefficient)
	}
	return decimal.NewFromBigInt(coefficient, int32(exponent)), true //nolint:gosec // within ±maxDecimalExponent
}

func skipDigits(s string, pos int) int {
	for pos < len(s) && s[pos] >= '0' && s[pos] <= '9' {
		pos++
	}
	return pos
}

// plainDecimal returns d as plain text: no exponent, the scale kept ("101.10" stays "101.10", 1E+2 is
// "100"), and no sign on zero. Never d.String(), which drops trailing zeros.
func plainDecimal(d decimal.Decimal) string {
	if d.Exponent() >= 0 {
		return d.StringFixed(0)
	}
	return d.StringFixed(-d.Exponent())
}
