package tradesmart

// OptionGreeksOptions are the optional inputs of OptionGreeks (nil = every default). Nothing is read or
// requested before they are checked (contract section 10.7 step 0).
type OptionGreeksOptions struct {
	// Rate is the risk-free rate (annual, continuously compounded); nil is greeks.DefaultRate. NaN or an
	// infinity is refused.
	Rate *float64 //nolint:forbidigo // contract section 10.8 types the rate as a float: an input of the Greeks
	// DividendYield is the continuous annual dividend yield (for a currency option, the foreign interest
	// rate); nil is greeks.DefaultDividendYield. Black-Scholes-Merton uses it on the spot, and Black-76 to carry
	// a future of another expiry to the option's expiry. NaN or an infinity is refused.
	DividendYield *float64 //nolint:forbidigo // contract section 10.8 types the yield as a float: an input of the Greeks

	// OptionPrice is the option's price; the zero Price quotes the option (unless it has expired).
	OptionPrice Price
	// UnderlyingPrice is the future's price for Black-76; the zero Price selects the underlying future from the
	// script master and quotes it.
	UnderlyingPrice Price
	// SpotPrice is the spot price: given, the model is Black-Scholes-Merton and no future is quoted. Setting
	// both SpotPrice and UnderlyingPrice is refused.
	SpotPrice Price
	// A price is used as the float64 of its plain decimal text. Text outside the decimal grammar is refused,
	// naming the parameter (option_price, underlying_price, spot_price); a NaN or infinite PriceFloat, or a
	// decimal beyond float64's range, counts as no price (status "no_price").

	// ExpiryTime is the expiry's time of day in IST, "HH:MM" or "HH:MM:SS" (24-hour, two digits each); "" is
	// the exchange's close (NFO and BFO 15:30, CDS and BCD 12:30, MCX 23:30).
	ExpiryTime string
}
