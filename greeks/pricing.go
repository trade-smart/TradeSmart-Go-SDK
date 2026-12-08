package greeks

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

const (
	// DefaultRate is the default risk-free rate: 6.5 % a year, continuously compounded.
	DefaultRate = 0.065
	// DefaultDividendYield is the default dividend yield (annual, continuous), used by Black-Scholes-Merton;
	// the Black-76 formulas ignore it.
	DefaultDividendYield = 0.0
	// MinYears is one minute in years: the floor applied to time to expiry inside the formulas.
	MinYears = 1.0 / (365 * 24 * 60)
	// NearExpiryYears is thirty minutes in years: below it a live result has status "near_expiry".
	NearExpiryYears = 30.0 / (365 * 24 * 60)
)

// ErrInvalidInput is wrapped by every error of this package: an invalid option type or model, a
// non-positive or non-finite price, strike or volatility, a non-finite time, rate, dividend yield or tick
// size, or a rate or yield so large that its discount factor overflows.
var ErrInvalidInput = errors.New("greeks: invalid input")

const (
	statusOK         = "ok"
	statusNearExpiry = "near_expiry"
	statusExpired    = "expired"
	statusNoPrice    = "no_price"
	statusIntrinsic  = "price_at_or_below_intrinsic"

	modelBlack76 = "black76"
	modelBSM     = "bsm"

	daysPerYear = 365.0
	dClamp      = 40.0
	ivLow       = 1e-4
	ivHigh      = 5.0
	ivPriceTol  = 1e-8
	ivMaxIter   = 200
	ivStart     = 0.3
)

var sqrt2Pi = math.Sqrt(2 * math.Pi)

// IVOptions are the optional parameters of ImpliedVolatility (nil = the defaults).
type IVOptions struct {
	// Model is "black76" (the default when empty) or "bsm", trimmed, any case.
	Model string
	// DividendYield is the continuous annual yield used by "bsm" (default 0).
	DividendYield float64
}

// FromPriceOptions are the optional parameters of GreeksFromPrice (nil = the defaults).
type FromPriceOptions struct {
	// Model is "black76" (the default when empty) or "bsm", trimmed, any case.
	Model string
	// DividendYield is the continuous annual yield used by "bsm" (default 0).
	DividendYield float64
	// TickSize is the option's tick size (0 when unknown; a negative one counts as 0): a price within half
	// a tick of the discounted intrinsic value has no implied volatility.
	TickSize float64
}

// Black76 returns the Black-76 price and Greeks of a European option on a future (forward = the future's
// price). Delta and gamma are with respect to the future's price; rho holds it fixed. years <= 0 returns
// the at-expiry result (status "expired"). optionType is CE, CALL, PE or PUT (trimmed, any case).
func Black76(forward, strike, years, rate, volatility float64, optionType string) (Greeks, error) {
	isCall, err := parseOptionType(optionType)
	if err != nil {
		return Greeks{}, err
	}
	if err := validate(forward, strike, years, rate, 0); err != nil {
		return Greeks{}, err
	}
	if err := requirePositive("volatility", volatility); err != nil {
		return Greeks{}, err
	}
	return modelGreeks(forward, strike, years, rate, volatility, isCall, 0, false)
}

// BlackScholes returns the Black-Scholes-Merton price and Greeks on spot with a continuous dividendYield.
// years <= 0 returns the at-expiry result (status "expired"). optionType is CE, CALL, PE or PUT (trimmed,
// any case).
func BlackScholes(spot, strike, years, rate, volatility float64, optionType string, dividendYield float64) (Greeks, error) {
	isCall, err := parseOptionType(optionType)
	if err != nil {
		return Greeks{}, err
	}
	if err := validate(spot, strike, years, rate, dividendYield); err != nil {
		return Greeks{}, err
	}
	if err := requirePositive("volatility", volatility); err != nil {
		return Greeks{}, err
	}
	return modelGreeks(spot, strike, years, rate, volatility, isCall, dividendYield, true)
}

// ImpliedVolatility returns the volatility (0.01 % to 500 %) that reproduces optionPrice within 1e-8, or
// nil: for a non-positive or non-finite price, an expired option (years <= 0) or a price no volatility in
// range reproduces (at or below the intrinsic value, or above what any volatility up to 500 % gives,
// typically a stale last price on expiry day). underlying is the future's price for "black76" and spot for
// "bsm".
func ImpliedVolatility(optionPrice, underlying, strike, years, rate float64, optionType string, opts *IVOptions) (*float64, error) {
	if opts == nil {
		opts = &IVOptions{}
	}
	isCall, err := parseOptionType(optionType)
	if err != nil {
		return nil, err
	}
	bsm, err := parseModel(opts.Model)
	if err != nil {
		return nil, err
	}
	q := opts.DividendYield
	if err := validate(underlying, strike, years, rate, q); err != nil {
		return nil, err
	}
	if !(isFinite(optionPrice) && optionPrice > 0) || years <= 0 {
		return nil, nil
	}
	t := pyMax(years, MinYears)
	// The discount factors do not depend on the volatility: an overflowing one fails here, before solving.
	if _, err := value(underlying, strike, t, rate, ivStart, isCall, q, bsm); err != nil {
		return nil, err
	}
	priceVega := func(vol float64) (float64, float64) {
		v, _ := value(underlying, strike, t, rate, vol, isCall, q, bsm)
		return v.price, v.vega
	}
	sigma, found := solveIV(optionPrice, priceVega)
	if !found {
		return nil, nil
	}
	return finite(sigma), nil
}

// GreeksFromPrice returns the implied volatility and Greeks of a traded option price, with the expiry-day
// rules, in this order:
//
//   - no (or a non-positive or non-finite) underlying price: status "no_price", every value nil;
//   - years <= 0: status "expired", Price the intrinsic value, the at-expiry Greeks;
//   - no (or a non-positive or non-finite) option price: status "no_price";
//   - a price at or below the model's discounted intrinsic value plus half a tick, or one no volatility
//     reproduces (also a price above what any volatility up to 500 % gives): status
//     "price_at_or_below_intrinsic", IV nil and the at-expiry Greeks for the option's moneyness;
//   - otherwise "ok" ("near_expiry" under 30 minutes) with the Greeks at the solved volatility.
//
// underlying is the future's price for "black76" and spot for "bsm" (the dividend yield applies to "bsm"
// only).
func GreeksFromPrice(optionPrice, underlying *float64, strike, years, rate float64, optionType string, opts *FromPriceOptions) (Greeks, error) {
	if opts == nil {
		opts = &FromPriceOptions{}
	}
	isCall, err := parseOptionType(optionType)
	if err != nil {
		return Greeks{}, err
	}
	bsm, err := parseModel(opts.Model)
	if err != nil {
		return Greeks{}, err
	}
	q := opts.DividendYield
	if err := requirePositive("strike", strike); err != nil {
		return Greeks{}, err
	}
	for _, c := range []struct {
		name  string
		value float64
	}{{"years", years}, {"rate", rate}, {"dividend_yield", q}, {"tick_size", opts.TickSize}} {
		if err := requireFinite(c.name, c.value); err != nil {
			return Greeks{}, err
		}
	}
	noPrice := Greeks{Status: statusNoPrice, YearsToExpiry: years}
	if underlying == nil || !(isFinite(*underlying) && *underlying > 0) {
		return noPrice, nil
	}
	u := *underlying
	if years <= 0 {
		return expired(u, strike, isCall, years), nil
	}
	if optionPrice == nil || !(isFinite(*optionPrice) && *optionPrice > 0) {
		return noPrice, nil
	}
	price := *optionPrice
	t := pyMax(years, MinYears)
	discK, err := discount("rate", rate, t)
	if err != nil {
		return Greeks{}, err
	}
	discU := discK
	if bsm {
		if discU, err = discount("dividend_yield", q, t); err != nil {
			return Greeks{}, err
		}
	}
	// The explicit float64 conversions round each product on its own, as Python does (the Rounding note
	// above value): never remove them as redundant.
	forwardValue := float64(u*discU) - float64(strike*discK)
	intrinsic := pyMax(-forwardValue, 0)
	if isCall {
		intrinsic = pyMax(forwardValue, 0)
	}
	var iv *float64
	if price > intrinsic+float64(pyMax(opts.TickSize, 0)/2) { // x/2 compiles to x*0.5: kept unfused too
		iv, err = ImpliedVolatility(price, u, strike, years, rate, optionType, &IVOptions{Model: opts.Model, DividendYield: q})
		if err != nil {
			return Greeks{}, err
		}
	}
	if iv == nil {
		return atExpiry(u, strike, isCall, years, price, statusIntrinsic), nil
	}
	result, err := modelGreeks(u, strike, years, rate, *iv, isCall, q, bsm)
	if err != nil {
		return Greeks{}, err
	}
	result.Price = finite(price)
	return result, nil
}

// ---- checks ----

// pyStrip trims what Python's str.strip trims: Unicode white space and the separators U+001C to U+001F.
func pyStrip(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || (r >= 0x1C && r <= 0x1F) })
}

// parseOptionType reports whether optionType is a call. The message never carries the value.
func parseOptionType(optionType string) (bool, error) {
	switch strings.ToUpper(pyStrip(optionType)) {
	case "CE", "CALL":
		return true, nil
	case "PE", "PUT":
		return false, nil
	}
	return false, fmt.Errorf("%w: option_type must be 'CE'/'CALL' or 'PE'/'PUT'", ErrInvalidInput)
}

// parseModel reports whether model is Black-Scholes-Merton ("" is Black-76).
func parseModel(model string) (bool, error) {
	if model == "" {
		return false, nil
	}
	switch strings.ToLower(pyStrip(model)) {
	case modelBlack76:
		return false, nil
	case modelBSM:
		return true, nil
	}
	return false, fmt.Errorf("%w: model must be 'black76' or 'bsm'", ErrInvalidInput)
}

// requirePositive refuses a non-positive or non-finite price-like value; the message names it but never
// carries the value.
func requirePositive(name string, v float64) error {
	if isFinite(v) && v > 0 {
		return nil
	}
	return fmt.Errorf("%w: %s must be a positive finite number", ErrInvalidInput, name)
}

// requireFinite refuses a non-finite value (the message carries it: NaN or an infinity).
func requireFinite(name string, v float64) error {
	if isFinite(v) {
		return nil
	}
	return fmt.Errorf("%w: %s must be a finite number, got %s", ErrInvalidInput, name, text(v))
}

func validate(underlying, strike, years, rate, q float64) error {
	if err := requirePositive("underlying price", underlying); err != nil {
		return err
	}
	if err := requirePositive("strike", strike); err != nil {
		return err
	}
	if err := requireFinite("years", years); err != nil {
		return err
	}
	if err := requireFinite("rate", rate); err != nil {
		return err
	}
	return requireFinite("dividend_yield", q)
}

// discount returns exp(-v * years); a factor too large for a float64 (an absurd but finite rate or yield)
// is an error. One that underflows to 0 is kept.
func discount(name string, v, years float64) (float64, error) {
	factor := math.Exp(-v * years)
	if math.IsInf(factor, 0) {
		return 0, fmt.Errorf("%w: %s is out of range: exp(-%s * years) overflows a float (%s=%s, years=%s)",
			ErrInvalidInput, name, name, name, text(v), text(years))
	}
	return factor, nil
}

// text is the shortest round-trip text of v.
func text(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }

// ---- helpers ----

func isFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// finite returns a pointer to v, or nil when v is NaN or an infinity.
func finite(v float64) *float64 {
	if !isFinite(v) {
		return nil
	}
	return &v
}

// pyMax is Python's max(a, b): a unless b > a (so a NaN first argument is kept).
func pyMax(a, b float64) float64 {
	if b > a {
		return b
	}
	return a
}

// clamp is Python's max(-40, min(40, d)): a NaN d gives 40.
func clamp(d float64) float64 {
	m := dClamp
	if d < m {
		m = d
	}
	return pyMax(-dClamp, m)
}

func cdf(x float64) float64 { return 0.5 * math.Erfc(-x/math.Sqrt2) }

func pdf(x float64) float64 { return math.Exp(-x*x/2) / sqrt2Pi }

func liveStatus(years float64) string {
	if years < NearExpiryYears {
		return statusNearExpiry
	}
	return statusOK
}

// atExpiry returns the at-expiry values: delta 1/0 (call) or 0/-1 (put) by moneyness, 0.5/-0.5 at the
// money; gamma, theta, vega and rho 0.
func atExpiry(underlying, strike float64, isCall bool, years, price float64, status string) Greeks {
	var delta float64
	switch {
	case underlying > strike:
		if isCall {
			delta = 1
		}
	case underlying < strike:
		if !isCall {
			delta = -1
		}
	default:
		delta = 0.5
		if !isCall {
			delta = -0.5
		}
	}
	zero := func() *float64 { z := 0.0; return &z }
	return Greeks{
		Price:         finite(price),
		Delta:         &delta,
		Gamma:         zero(),
		Theta:         zero(),
		Vega:          zero(),
		Rho:           zero(),
		Status:        status,
		YearsToExpiry: years,
	}
}

func expired(underlying, strike float64, isCall bool, years float64) Greeks {
	intrinsic := pyMax(strike-underlying, 0)
	if isCall {
		intrinsic = pyMax(underlying-strike, 0)
	}
	return atExpiry(underlying, strike, isCall, years, intrinsic, statusExpired)
}

// ---- core maths ----

// Rounding: Python rounds every product to a float before adding it, but the Go spec lets the compiler
// fuse x*y + z into one fused multiply-add with a single rounding, and on arm64 (Apple silicon, Linux
// arm64) it does. The Greeks' boundary decisions (a price at the discounted intrinsic value, the 1e-8
// price tolerance at large magnitudes) depend on those last bits, so every product that is added to or
// subtracted from something, directly or through a variable (sigT in d2), is wrapped in an explicit
// float64 conversion, which the spec says rounds and
// so forbids the fusion. Removing one breaks conformance vectors on arm64 only (scripts/arm64greeks.sh).

// valuation holds the price, delta, gamma, annual theta, raw vega and raw rho at one volatility.
type valuation struct {
	price, delta, gamma, theta, vega, rho float64
}

// value prices the option for t > 0 (already floored). Black-76 is BSM with a carry of zero: the
// underlying is discounted at rate and rho holds the future fixed. Should σ√t or U·σ√t underflow to 0, d1
// takes its limit (±40, or 0) and gamma becomes NaN (reported as nil): never a division by zero.
func value(underlying, strike, t, rate, vol float64, isCall bool, q float64, bsm bool) (valuation, error) {
	sqrtT := math.Sqrt(t)
	sigT := float64(vol * sqrtT)
	discK, err := discount("rate", rate, t)
	if err != nil {
		return valuation{}, err
	}
	yield, discU := rate, discK
	if bsm {
		yield = q
		if discU, err = discount("dividend_yield", q, t); err != nil {
			return valuation{}, err
		}
	}
	drift := math.Log(underlying/strike) + float64((rate-yield+float64(0.5*vol*vol))*t)
	var d1 float64
	switch {
	case sigT > 0:
		d1 = clamp(drift / sigT)
	case drift != 0: // NaN included, as Python's truth test
		d1 = math.Copysign(dClamp, drift)
	}
	d2 := clamp(d1 - sigT)
	pdfD1 := pdf(d1)
	uDisc := underlying * discU
	kDisc := strike * discK
	decay := -uDisc * pdfD1 * vol / (2 * sqrtT)
	var v valuation
	if isCall {
		nd1, nd2 := cdf(d1), cdf(d2)
		v.price = float64(uDisc*nd1) - float64(kDisc*nd2)
		v.delta = discU * nd1
		v.theta = decay - float64(rate*kDisc*nd2) + float64(yield*uDisc*nd1)
		v.rho = kDisc * t * nd2
	} else {
		nmd1, nmd2 := cdf(-d1), cdf(-d2)
		v.price = float64(kDisc*nmd2) - float64(uDisc*nmd1)
		v.delta = -discU * nmd1
		v.theta = decay + float64(rate*kDisc*nmd2) - float64(yield*uDisc*nmd1)
		v.rho = -kDisc * t * nmd2
	}
	if !bsm {
		v.rho = -t * v.price
	}
	v.price = pyMax(v.price, 0)
	if gammaDenominator := underlying * sigT; gammaDenominator > 0 {
		v.gamma = discU * pdfD1 / gammaDenominator
	} else {
		v.gamma = math.NaN()
	}
	v.vega = uDisc * pdfD1 * sqrtT
	return v, nil
}

func modelGreeks(underlying, strike, years, rate, vol float64, isCall bool, q float64, bsm bool) (Greeks, error) {
	if years <= 0 {
		return expired(underlying, strike, isCall, years), nil
	}
	v, err := value(underlying, strike, pyMax(years, MinYears), rate, vol, isCall, q, bsm)
	if err != nil {
		return Greeks{}, err
	}
	return Greeks{
		Price:         finite(v.price),
		IV:            finite(vol),
		Delta:         finite(v.delta),
		Gamma:         finite(v.gamma),
		Theta:         finite(v.theta / daysPerYear),
		Vega:          finite(v.vega * 0.01),
		Rho:           finite(v.rho * 0.01),
		Status:        liveStatus(years),
		YearsToExpiry: years,
	}, nil
}

// solveIV is the bracketed Newton/bisection solver on [ivLow, ivHigh] (the price rises with volatility).
// It reports false when no volatility in range reproduces target within ivPriceTol.
func solveIV(target float64, priceVega func(vol float64) (float64, float64)) (float64, bool) {
	lo, hi := ivLow, ivHigh
	pLo, _ := priceVega(lo)
	fLo := pLo - target
	if fLo > ivPriceTol {
		return 0, false // below the cheapest price any volatility in range gives
	}
	if math.Abs(fLo) <= ivPriceTol {
		return lo, true
	}
	pHi, _ := priceVega(hi)
	fHi := pHi - target
	if fHi < -ivPriceTol {
		return 0, false // above the dearest price any volatility in range gives
	}
	if math.Abs(fHi) <= ivPriceTol {
		return hi, true
	}
	sigma := ivStart
	for range ivMaxIter {
		price, vega := priceVega(sigma)
		diff := price - target
		if diff > 0 {
			hi = sigma
		} else {
			lo = sigma
		}
		newton := math.NaN()
		if vega > 0 {
			newton = sigma - diff/vega
		}
		converged := math.Abs(diff) <= ivPriceTol
		inside := lo < newton && newton < hi
		if converged && !inside {
			return sigma, true
		}
		if inside {
			if converged {
				// One polishing Newton step, kept only if it still re-prices within tolerance.
				polished, _ := priceVega(newton)
				if math.Abs(polished-target) <= ivPriceTol {
					return newton, true
				}
				return sigma, true
			}
			sigma = newton
		} else {
			sigma = 0.5 * (lo + hi)
		}
		if hi-lo <= 1e-15*hi {
			break
		}
	}
	final, _ := priceVega(sigma)
	return sigma, math.Abs(final-target) <= ivPriceTol
}
