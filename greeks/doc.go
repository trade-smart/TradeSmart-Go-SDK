// Package greeks holds the option Greeks and implied volatility of the TradeSmart SDK, estimated with two
// European models, and their results Greeks and OptionGreeks:
//
//   - Black-76 on the underlying future's price (Black76, and the default model of ImpliedVolatility and
//     GreeksFromPrice; the dividend yield does not enter the model, since a futures price already reflects
//     dividends);
//   - Black-Scholes-Merton on spot with a continuous annual dividend yield (BlackScholes, model "bsm").
//
// years is calendar time in years of 365 days; rate and the dividend yield are annual and continuously
// compounded (0.065 = 6.5 %); theta is per calendar day, vega per volatility point (0.01) and rho per 1 %
// rate (0.01). Black-76 rho holds the future's price fixed (-years * price).
//
// Expiry-day safety: the formulas floor time to expiry at one minute (YearsToExpiry still reports the real
// value), d1 and d2 are clamped to [-40, 40], and every non-finite value is nil: results never hold NaN or
// an infinity. Every result carries a Status: "ok", "near_expiry" (under 30 minutes left), "expired",
// "price_at_or_below_intrinsic" or "no_price". Invalid input is an error wrapping ErrInvalidInput, never a
// panic.
//
// The values are binary floating-point numbers by design (option maths). They are model estimates; they
// may differ from other platforms and must not be the sole basis of risk decisions. The package imports
// nothing from the SDK's root package.
package greeks
