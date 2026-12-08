package tradesmart

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// The derived reads (contract sections 10.7, 11.3 and 11.4): estimates the SDK computes from the client's own
// Quote, OptionChain and HistoricalData calls (each through the call engine: its checks, rate limits and
// read retries) and the script master, with the greeks and analytics packages. Reads only. This file uses
// float64 by design: the Greeks take and return float64 (design section 7.13); a price reaches them as the
// float64 of its plain decimal text. The clock is the client's (the script master's), read once per call.

// The pricing models of OptionGreeks.
const (
	modelBlack76 = "black76"
	modelBSM     = "bsm"
)

// sinceOpen is the basis of a Buildup reading.
const sinceOpen = "since_open"

// OptionGreeks returns the implied volatility and Greeks of an option (estimates; see package greeks):
// Black-76 on the underlying future (selected from the script master and quoted, or opts.UnderlyingPrice as
// the future's price), or Black-Scholes-Merton with the dividend yield when opts.SpotPrice is given. opts may
// be nil.
//
// The future is the one of the option's own expiry, else the nearest later, else the nearest earlier. One of
// another expiry is brought to the option's expiry (not on MCX, whose options are written on the future) as
// F * exp(-(rate - dividendYield) * (Tf - To)): pass the index's dividend yield, or for a currency option the
// foreign interest rate, as DividendYield (default 0). Prices not given are fetched with Quote: at most two
// GetQuotes, the future's first. A quote without a last price gives status "no_price", not an error.
//
// After the expiry instant (the exchange's close in IST, or opts.ExpiryTime) the option is not quoted: the
// status is "expired" (the intrinsic value on the underlying), and if the future's quote is then refused for
// that contract (an *APIError itself, a *NotFoundError, a *ResponseParseError) the status is "no_price". The
// script master is downloaded or reused as by Instruments and parsed once per file version.
//
// Errors wrapping greeks.ErrInvalidInput, before anything is read or sent: a non-finite Rate or
// DividendYield, a PriceText outside the decimal grammar (naming option_price, underlying_price or
// spot_price), a malformed ExpiryTime, both SpotPrice and UnderlyingPrice; after the script master is read:
// an option not in it or a malformed row, no usable future, an exchange without a known close and no
// ExpiryTime; after the quotes: a rate or yield so large that a discount or carry factor overflows. An
// unknown exchange is a *RequestValidationError on exch; the download and the quotes fail as those calls
// fail.
func (c *TradeSmart) OptionGreeks(ctx context.Context, exchange Exchange, tradingSymbol string,
	opts *OptionGreeksOptions) (*greeks.OptionGreeks, error) {
	in, err := checkGreeksInputs(opts)
	if err != nil {
		return nil, err
	}
	code, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	if in.spotGiven && in.underlyingGiven {
		return nil, invalidInput("pass spot_price (Black-Scholes-Merton) or underlying_price (Black-76), not both")
	}
	index, err := runScriptCall(ctx, c, func(ctx context.Context) (*rowIndex, error) {
		return c.scripts.index(ctx, Exchange(code))
	})
	if err != nil {
		return nil, err
	}
	plan, err := planGreeks(index, code, tradingSymbol, in)
	if err != nil {
		return nil, err
	}
	now := c.scripts.now()
	expiry, err := expiryInstant(code, plan.option.Expiry, in.expiryTime)
	if err != nil {
		return nil, invalidInput(err.Error())
	}
	expired := !expiry.After(now)
	underlying := in.underlyingPrice
	if plan.model == modelBSM {
		underlying = in.spotPrice
	}
	if plan.future != nil {
		quote, err := c.Quote(ctx, Exchange(code), plan.future.Token)
		switch {
		case err == nil:
			underlying = decimalFloat(quote.LastPrice)
		case expired && isContractQuoteFailure(err):
			underlying = nil
		default:
			return nil, err
		}
	}
	optionPrice := in.optionPrice
	if !in.optionGiven && !expired {
		quote, err := c.Quote(ctx, Exchange(code), plan.option.Token)
		if err != nil {
			return nil, err
		}
		optionPrice = decimalFloat(quote.LastPrice)
	}
	return greeksResult(plan, in, optionPrice, underlying, expiry, now)
}

// greeksInputs are OptionGreeksOptions after the checks of contract section 10.7 step 0. A price is given
// when set, even when it counts as no price (nil value).
type greeksInputs struct {
	rate, dividendYield                     float64
	optionGiven, underlyingGiven, spotGiven bool
	optionPrice, underlyingPrice, spotPrice *float64
	expiryTime                              *time.Duration
}

// checkGreeksInputs checks opts (nil: the defaults) in the contract's order: the rate and the dividend
// yield, then the prices, then the expiry time.
func checkGreeksInputs(opts *OptionGreeksOptions) (greeksInputs, error) {
	if opts == nil {
		opts = &OptionGreeksOptions{}
	}
	in := greeksInputs{rate: greeks.DefaultRate, dividendYield: greeks.DefaultDividendYield}
	if opts.Rate != nil {
		in.rate = *opts.Rate
	}
	if opts.DividendYield != nil {
		in.dividendYield = *opts.DividendYield
	}
	for _, r := range []struct {
		name  string
		value float64
	}{{"rate", in.rate}, {"dividend_yield", in.dividendYield}} {
		if math.IsNaN(r.value) || math.IsInf(r.value, 0) {
			return greeksInputs{}, invalidInput(r.name + " must be a finite number, got " + pyFloatText(r.value))
		}
	}
	var err error
	prices := []struct {
		name  string
		price Price
		given *bool
		value **float64
	}{
		{"option_price", opts.OptionPrice, &in.optionGiven, &in.optionPrice},
		{"underlying_price", opts.UnderlyingPrice, &in.underlyingGiven, &in.underlyingPrice},
		{"spot_price", opts.SpotPrice, &in.spotGiven, &in.spotPrice},
	}
	for _, p := range prices {
		if p.price.IsZero() {
			continue
		}
		*p.given = true
		if *p.value, err = priceFloat(p.price, p.name); err != nil {
			return greeksInputs{}, err
		}
	}
	if in.expiryTime, err = parseExpiryTime(opts.ExpiryTime); err != nil {
		return greeksInputs{}, err
	}
	return in, nil
}

// priceFloat is the float64 of a set price's plain decimal text, or nil for a price that counts as none (a
// NaN or infinite PriceFloat, a decimal beyond float64's range). Text outside the decimal grammar is refused,
// naming the parameter but never the text.
func priceFloat(p Price, name string) (*float64, error) {
	text, problem, _ := p.wireText()
	if problem != "" {
		if p.form == priceText {
			return nil, invalidInput(name + " must be a finite number, got text that is not a decimal number")
		}
		return nil, nil // a NaN or infinite float, a decimal exponent out of range: no price
	}
	return floatOfText(text), nil
}

// decimalFloat is the float64 of d's plain decimal text; nil for nil or a value beyond float64's range.
func decimalFloat(d *decimal.Decimal) *float64 {
	if d == nil {
		return nil
	}
	return floatOfText(plainDecimal(*d))
}

// floatOfText is the float64 of plain decimal text (in the grammar), or nil when it is beyond float64's
// range.
func floatOfText(text string) *float64 {
	v, _ := strconv.ParseFloat(text, 64) // the only error is the range one, which gives an infinity
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// pyFloatText is v as Python writes a float ("nan", "inf", "-inf", "0.065").
func pyFloatText(v float64) string {
	switch {
	case math.IsNaN(v):
		return "nan"
	case math.IsInf(v, 1):
		return "inf"
	case math.IsInf(v, -1):
		return "-inf"
	}
	return floatText(v)
}

// parseExpiryTime reads "HH:MM" or "HH:MM:SS" (two ASCII digits each, a 24-hour time) as a time of day; ""
// is nil (the exchange's close).
func parseExpiryTime(text string) (*time.Duration, error) {
	if text == "" {
		return nil, nil // no expiry time: the exchange's close
	}
	digits := func(at int) (int, bool) {
		a, b := text[at], text[at+1]
		if a < '0' || a > '9' || b < '0' || b > '9' {
			return 0, false
		}
		return int(a-'0')*10 + int(b-'0'), true
	}
	if (len(text) == 5 || len(text) == 8) && text[2] == ':' && (len(text) == 5 || text[5] == ':') {
		hour, okH := digits(0)
		minute, okM := digits(3)
		second, okS := 0, true
		if len(text) == 8 {
			second, okS = digits(6)
		}
		if okH && okM && okS && hour <= 23 && minute <= 59 && second <= 59 {
			at := time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute + time.Duration(second)*time.Second
			return &at, nil
		}
	}
	return nil, invalidInput("expiry_time must be HH:MM or HH:MM:SS (a time of day in IST)")
}

// greeksPlan is what OptionGreeks fetches: the future is quoted unless a price was given for it.
type greeksPlan struct {
	exchange string
	option   optionContract
	future   *underlyingFuture
	model    string
}

// planGreeks finds the option and chooses the model: "bsm" on a given spot, else "black76" on a given
// underlying price or on the future selected from the script master.
func planGreeks(index *rowIndex, code, tradingSymbol string, in greeksInputs) (greeksPlan, error) {
	option, err := findOption(index.optionRows(tradingSymbol), tradingSymbol)
	if err != nil {
		return greeksPlan{}, err
	}
	if in.spotGiven {
		return greeksPlan{exchange: code, option: option, model: modelBSM}, nil
	}
	plan := greeksPlan{exchange: code, option: option, model: modelBlack76}
	if !in.underlyingGiven {
		var rows []map[string]string
		for _, symbol := range futureSymbols(option.Symbol) {
			rows = append(rows, index.futureRows(symbol, option.Exchange)...)
		}
		future, err := selectFuture(rows, option)
		if err != nil {
			return greeksPlan{}, err
		}
		plan.future = &future
	}
	return plan, nil
}

// greeksResult applies contract sections 10.3 and 10.5 to the fetched or given prices: underlying is the
// spot for "bsm" and the future's price for "black76", carried to the option's expiry when the future is
// of another expiry (not on MCX).
func greeksResult(plan greeksPlan, in greeksInputs, optionPrice, underlying *float64, expiry, now time.Time) (
	*greeks.OptionGreeks, error) {
	option := plan.option
	years := yearsBetween(now, expiry)
	var forward *float64
	if plan.model == modelBlack76 {
		forward = underlying
		if forward != nil && plan.future != nil {
			carried, err := optionForward(plan.exchange, option.Expiry, plan.future.Expiry, *forward, in.rate,
				in.dividendYield, now, in.expiryTime)
			if err != nil {
				return nil, err
			}
			forward = nil
			if !math.IsNaN(carried) && !math.IsInf(carried, 0) {
				forward = &carried
			}
		}
	}
	price := underlying
	if plan.model == modelBlack76 {
		price = forward
	}
	tick := 0.0
	if t := decimalFloat(option.TickSize); t != nil {
		tick = *t
	}
	strike, _ := strconv.ParseFloat(plainDecimal(option.Strike), 64) // out of range: an infinity, refused below
	g, err := greeks.GreeksFromPrice(optionPrice, price, strike, years, in.rate, option.OptionType,
		&greeks.FromPriceOptions{Model: plan.model, DividendYield: in.dividendYield, TickSize: tick})
	if err != nil {
		return nil, err
	}
	result := &greeks.OptionGreeks{
		Price: g.Price, IV: g.IV, Delta: g.Delta, Gamma: g.Gamma, Theta: g.Theta, Vega: g.Vega, Rho: g.Rho,
		Status: g.Status, YearsToExpiry: g.YearsToExpiry,
		OptionTradingsymbol: option.Tradingsymbol,
		OptionPrice:         optionPrice,
		UnderlyingPrice:     underlying,
		Forward:             forward,
		Model:               plan.model,
		Rate:                in.rate,
		DividendYield:       in.dividendYield,
		Expiry:              expiry,
		CalculatedAt:        now.In(IST),
	}
	if plan.future != nil {
		tradingsymbol, same := plan.future.Tradingsymbol, plan.future.SameExpiry
		result.UnderlyingTradingsymbol, result.SameExpiryFuture = &tradingsymbol, &same
	}
	return result, nil
}

// isContractQuoteFailure reports a quote failure that concerns one contract only (contract section 11.4):
// exactly an *APIError (a Not_Ok for that contract, not one of its subtypes), a *NotFoundError or a
// *ResponseParseError. Every other error (authentication, rate limit, server, configuration, validation,
// transport, cancellation) is not specific to one contract.
func isContractQuoteFailure(err error) bool {
	switch err.(type) {
	case *APIError, *NotFoundError, *ResponseParseError:
		return true
	}
	return false
}

// OptionChainSnapshot is OptionChain plus one Quote per contract, one after another: the chain's last
// prices, open interest, volumes and closes at one moment, with PCR and MaxPain on the result.
//
// A contract whose quote is refused for that contract alone (an *APIError itself, not one of its subtypes; a
// *NotFoundError; a *ResponseParseError), or that has no token, no strike or an option type other than CE or
// PE (trimmed, any case), is listed in Missing by its trading symbol, else its token, else
// "<strike> <type>" ("?" for an unknown part); every other error is returned, and no quote is sent after it.
// Rows are sorted by strike, then CE before PE. The result's Exchange is the upper-case code and FetchedAt is
// in IST.
//
// It sends one GetOptionChain and one GetQuotes per contract (4 * count contracts, 101 requests at count 25),
// with no throttle beyond the client's rate limits. To watch a chain, use the stream's live option chain,
// which sends no REST request. A count of 0 means the contract default 25 (as the live chain's Count); any
// other count is checked as by OptionChain (1 to 50; nothing is sent otherwise).
func (c *TradeSmart) OptionChainSnapshot(ctx context.Context, exchange Exchange, tradingSymbol string,
	strikePrice Price, count int) (*analytics.OptionChainSnapshot, error) {
	if count == 0 {
		count = defaultChainCount
	}
	contracts, err := c.OptionChain(ctx, exchange, tradingSymbol, strikePrice, count)
	if err != nil {
		return nil, err
	}
	code, err := exchangeCode(exchange)
	if err != nil { // not reached: OptionChain checked the exchange
		return nil, err
	}
	quotes := make([]*Quote, len(contracts))
	for i, contract := range contracts {
		if contract.Token == nil || *contract.Token == "" {
			continue
		}
		quote, err := c.Quote(ctx, Exchange(code), *contract.Token)
		switch {
		case err == nil:
			quotes[i] = quote
		case !isContractQuoteFailure(err):
			return nil, err
		}
	}
	return chainSnapshot(code, tradingSymbol, contracts, quotes, c.scripts.now().In(IST)), nil
}

// chainSnapshot builds the snapshot of contract section 11.4 steps 2 and 4 from the contracts and their
// quotes (nil: none).
func chainSnapshot(code, tradingSymbol string, contracts []OptionContract, quotes []*Quote,
	fetchedAt time.Time) *analytics.OptionChainSnapshot {
	rows := []analytics.ChainRow{}
	missing := []string{}
	for i, contract := range contracts {
		kind := ""
		if contract.OptionType != nil {
			kind = normalSymbol(*contract.OptionType)
		}
		quote := quotes[i]
		if quote == nil || contract.StrikePrice == nil || (kind != "CE" && kind != "PE") {
			missing = append(missing, missingName(contract, kind))
			continue
		}
		rows = append(rows, analytics.ChainRow{
			Strike:        *contract.StrikePrice,
			OptionType:    kind,
			Tradingsymbol: stringOrEmpty(contract.Tradingsymbol),
			Token:         stringOrEmpty(contract.Token),
			LastPrice:     quote.LastPrice,
			OpenInterest:  quote.OpenInterest,
			Volume:        quote.Volume,
			Close:         quote.Close,
		})
	}
	slices.SortStableFunc(rows, func(a, b analytics.ChainRow) int {
		if order := a.Strike.Cmp(b.Strike); order != 0 {
			return order
		}
		return strings.Compare(a.OptionType, b.OptionType)
	})
	return &analytics.OptionChainSnapshot{Exchange: code, Tradingsymbol: tradingSymbol, FetchedAt: fetchedAt,
		Rows: rows, Missing: missing}
}

// missingName names a missing contract: its trading symbol, else its token, else "<strike> <type>" ("?" for
// an unknown part).
func missingName(contract OptionContract, kind string) string {
	if name := stringOrEmpty(contract.Tradingsymbol); name != "" {
		return name
	}
	if token := stringOrEmpty(contract.Token); token != "" {
		return token
	}
	strike := "?"
	if contract.StrikePrice != nil {
		strike = plainDecimal(*contract.StrikePrice)
	}
	if kind == "" {
		kind = "?"
	}
	return strike + " " + kind
}

// stringOrEmpty is *s, or "" for nil.
func stringOrEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Buildup returns the open-interest buildup of an instrument since today's open: the price change since the
// previous close (lp - c of one Quote) and the open-interest change since 00:00 IST (the sum of intoi over
// one HistoricalData call at interval 1 from 00:00 IST today to now), basis "since_open".
//
// REST has no previous-day open interest; the stream's snapshot gives the full-day view
// (analytics.BuildupFromSnapshot, basis "previous_close_and_previous_oi"). A change with a missing side (no
// last price or close; no candle with intoi) is nil, and the state is then neutral. The exchange and token
// are checked as by Quote; the two reads fail as those calls fail.
func (c *TradeSmart) Buildup(ctx context.Context, exchange Exchange, token string) (*analytics.BuildupReading, error) {
	quote, err := c.Quote(ctx, exchange, token)
	if err != nil {
		return nil, err
	}
	now := c.scripts.now().In(IST)
	year, month, day := now.Date()
	candles, err := c.HistoricalData(ctx, exchange, token, &HistoricalDataOptions{
		From: At(time.Date(year, month, day, 0, 0, 0, 0, IST)), To: At(now), Interval: "1"})
	if err != nil {
		return nil, err
	}
	var priceChange, oiChange *decimal.Decimal
	if quote.LastPrice != nil && quote.Close != nil {
		change := quote.LastPrice.Sub(*quote.Close)
		priceChange = &change
	}
	for _, candle := range candles {
		if candle.Intoi == nil {
			continue
		}
		sum := *candle.Intoi
		if oiChange != nil {
			sum = oiChange.Add(sum)
		}
		oiChange = &sum
	}
	return &analytics.BuildupReading{State: analytics.ClassifyBuildup(priceChange, oiChange),
		PriceChange: priceChange, OIChange: oiChange, Basis: sinceOpen}, nil
}
