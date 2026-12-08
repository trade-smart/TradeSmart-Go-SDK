package tradesmart

import (
	"errors"
	"math/big"

	"github.com/shopspring/decimal"
)

// RoundToTick rounds price to the nearest multiple of tick (contract section 2.7). A half-way price rounds
// away from zero (-100.025 at tick 0.05 is -100.05), and the result has the tick's decimal places, the
// tick's trailing zeros ignored (100.04 at tick 0.10 is 100.0; 1234.5 at tick 1 is 1235); a negative price
// that rounds to zero is zero. The arithmetic is exact (no division precision is involved). A tick of zero
// or below, or a value whose decimal exponent is beyond ±1000, is an error that holds no value.
func RoundToTick(price, tick decimal.Decimal) (decimal.Decimal, error) {
	if tick.Sign() <= 0 {
		return decimal.Decimal{}, errors.New("tradesmart: the tick size must be greater than zero")
	}
	pe, te := int64(price.Exponent()), int64(tick.Exponent())
	if pe > maxDecimalExponent || pe < -maxDecimalExponent || te > maxDecimalExponent || te < -maxDecimalExponent {
		return decimal.Decimal{}, errors.New("tradesmart: the price or tick size is beyond the supported range")
	}
	tc := tick.Coefficient()
	places := tickPlaces(tc, te)

	// Both values as integers at their common exponent, then n = price/tick rounded half away from zero.
	e := min(pe, te)
	p := new(big.Int).Mul(price.Coefficient(), pow10(pe-e))
	t := new(big.Int).Mul(tc, pow10(te-e))
	a := new(big.Int).Abs(p)
	num := a.Add(a.Lsh(a, 1), t)              // 2|p| + t
	n := num.Quo(num, new(big.Int).Lsh(t, 1)) // floor((2|p| + t) / 2t)
	if p.Sign() < 0 {
		n.Neg(n)
	}

	// The result n × tick = n·tc × 10^te, written with exactly `places` decimals. The digits dropped by a
	// negative shift are the tick's trailing zeros, so the division is exact.
	coefficient := n.Mul(n, tc)
	if shift := te + int64(places); shift >= 0 {
		coefficient.Mul(coefficient, pow10(shift))
	} else {
		coefficient.Quo(coefficient, pow10(-shift))
	}
	return decimal.NewFromBigInt(coefficient, -places), nil
}

// tickPlaces returns the decimal places of the tick coefficient × 10^exponent with its trailing zeros
// ignored (0.10 has one place, 5 and 1E+1 none).
func tickPlaces(coefficient *big.Int, exponent int64) int32 {
	c := new(big.Int).Set(coefficient)
	ten := big.NewInt(10)
	rest := new(big.Int)
	for exponent < 0 {
		q, r := new(big.Int).QuoRem(c, ten, rest)
		if r.Sign() != 0 {
			break
		}
		c = q
		exponent++
	}
	if exponent >= 0 {
		return 0
	}
	return int32(-exponent) //nolint:gosec // within maxDecimalExponent
}

// pow10 returns 10^n for n ≥ 0.
func pow10(n int64) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(n), nil)
}
