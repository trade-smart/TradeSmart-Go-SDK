package tradesmart

import (
	"math"
	"strconv"
	"time"
)

// The cost-of-carry forward and the year fractions it uses (contract sections 10.2 and 10.3; vectors
// carry_forward.json): pure functions, no I/O and no state. This file uses float64 by design: it feeds the
// Greeks, which take and return float64 (design section 7.13). Expiry instants come from expiryInstant
// (chainwindow.go).

// secondsPerYear is the seconds of a 365-day year.
const secondsPerYear = 365 * 86400

// optionsOnFutures is the exchange whose options are written on the future itself: Black-76 on the future's
// price, no carry.
const optionsOnFutures = "MCX"

// yearsBetween is the year fraction from start to end on a 365-day basis; negative when end is earlier.
func yearsBetween(start, end time.Time) float64 {
	return end.Sub(start).Seconds() / secondsPerYear
}

// adjustedForward brings a future's price to the option's expiry: F * exp(-(r - q) * (Tf - To)), where q
// (dividendYield) is the index's dividend yield, or the foreign interest rate of a currency pair. A carry
// factor too large for a float64 (an absurd but finite rate or yield, or an exponent of +Inf) is refused; one
// that underflows to 0 gives 0; NaN inputs give NaN.
func adjustedForward(futurePrice, rate, futureYears, optionYears, dividendYield float64) (float64, error) {
	factor := math.Exp(-(rate - dividendYield) * (futureYears - optionYears))
	if math.IsInf(factor, 0) {
		return 0, invalidInput("rate - dividend_yield is out of range: " +
			"exp(-(rate - dividend_yield) * (future_years - option_years)) overflows a float (rate=" +
			floatText(rate) + ", dividend_yield=" + floatText(dividendYield) + ", future_years=" +
			floatText(futureYears) + ", option_years=" + floatText(optionYears) + ")")
	}
	return futurePrice * factor, nil
}

// optionForward is the Black-76 forward of an option from the price of a future: carried to the option's
// expiry (adjustedForward, the year fractions from now to each expiry instant) on every exchange except MCX
// (options on the future itself), and used as is for a future of the option's own expiry date, whatever the
// dividend yield. expiryTime (a time of day in IST) overrides the exchange close for both expiries; an
// exchange without a close and no expiryTime is refused (as the option's expiry instant is, whatever the
// future).
func optionForward(exchange string, optionExpiry, futureExpiry time.Time, futurePrice, rate, dividendYield float64,
	now time.Time, expiryTime *time.Duration) (float64, error) {
	optionInstant, err := expiryInstant(exchange, optionExpiry, expiryTime)
	if err != nil {
		return 0, invalidInput(err.Error())
	}
	if sameExpiryDate(optionExpiry, futureExpiry) || normalSymbol(exchange) == optionsOnFutures {
		return futurePrice, nil
	}
	// Cannot fail: the option's instant above took the same exchange and expiry time.
	futureInstant, _ := expiryInstant(exchange, futureExpiry, expiryTime)
	return adjustedForward(futurePrice, rate, yearsBetween(now, futureInstant), yearsBetween(now, optionInstant),
		dividendYield)
}

// floatText is the shortest round-trip text of v (no price: the rates and year counts of a refusal).
func floatText(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
