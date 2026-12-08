package tradesmart

import (
	"strconv"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// defaultChainCount is the contract default of listed strikes on each side of the centre: a live chain's
// Count 0 and OptionChainSnapshot's count 0.
const defaultChainCount = 25

// maxChainCount is the longest window: Count listed strikes on each side (the REST GetOptionChain cap).
const maxChainCount = 50

// OptionChainOptions are the optional settings of TradeSmartStream.OptionChain. Strike or Underlying (or both)
// must be given; the zero value of every other field is its default.
type OptionChainOptions struct {
	// Expiry is the series' expiry date (Date, or an instant whose IST date is used); the zero value takes
	// the nearest listed expiry that has not passed its exchange close (NFO and BFO 15:30 IST, CDS and BCD
	// 12:30, MCX 23:30).
	Expiry TimeInput
	// Strike is the centre of the window; the zero value takes the underlying's price once it is known
	// (needs Underlying).
	Strike Price
	// Count is the listed strikes on each side of the centre, 1 to 50; 0 means 25.
	Count int
	// Underlying is the underlying's instrument key, such as "NSE|26000". A chain holds it for its whole life.
	Underlying string
	// AutoRecenter moves the window when the underlying's price is at least 2 listed strikes from the centre,
	// at most once per 5 seconds (needs Underlying).
	AutoRecenter bool
	// OnUpdate runs on the stream's dispatch goroutine, one call at a time with the stream's other handlers,
	// after a contract's row changed: after the client's own OnTouchline when the client also holds that
	// contract. A panic is recovered and passed to OnError, like any handler's.
	OnUpdate func(chain *LiveOptionChain, row *analytics.ChainRow)
}

// chainArgs are the checked arguments of a chain.
type chainArgs struct {
	exchange     Exchange
	code         string
	symbol       string
	expiry       *time.Time
	strike       *decimal.Decimal
	count        int
	underlying   string
	autoRecenter bool
	onUpdate     func(*LiveOptionChain, *analytics.ChainRow)
}

// checkChainArgs makes the factory's checks (contract section 9.9), before anything is downloaded or
// subscribed: an exchange with options in the script master (NFO, BFO, CDS, BCD, MCX), a non-blank symbol, a
// count from 1 to 50, an underlying for an automatic recentre, a strike or an underlying, a strike that is a
// decimal, an underlying that is one instrument key, an expiry that is a date. Each refusal is a
// *RequestValidationError naming its field.
func checkChainArgs(exchange Exchange, symbol string, opts *OptionChainOptions) (chainArgs, error) {
	o := OptionChainOptions{}
	if opts != nil {
		o = *opts
	}
	code := string(ParseExchange(string(exchange)))
	if _, ok := expiryCloses[code]; !ok || !ParseExchange(string(exchange)).IsKnown() {
		return chainArgs{}, validationError("exchange", "value_error",
			"the exchange has no options in the script master; use one of BCD, BFO, CDS, MCX, NFO")
	}
	name := pyStrip(symbol)
	if name == "" {
		return chainArgs{}, validationError("symbol", "value_error", "the symbol must not be blank")
	}
	count := o.Count
	if count == 0 {
		count = defaultChainCount
	}
	if count < 1 || count > maxChainCount {
		return chainArgs{}, validationError("count", "value_error", "count must be from 1 to "+strconv.Itoa(maxChainCount))
	}
	if o.AutoRecenter && o.Underlying == "" {
		return chainArgs{}, validationError("auto_recenter", "value_error", "auto_recenter needs underlying")
	}
	if o.Strike.IsZero() && o.Underlying == "" {
		return chainArgs{}, validationError("strike", "value_error", "give strike, underlying or both")
	}
	args := chainArgs{exchange: ParseExchange(string(exchange)), code: code, symbol: name, count: count,
		autoRecenter: o.AutoRecenter, onUpdate: o.OnUpdate}
	if !o.Strike.IsZero() {
		strike, err := chainDecimal(o.Strike, "strike")
		if err != nil {
			return chainArgs{}, err
		}
		args.strike = &strike
	}
	if o.Underlying != "" {
		key, err := ParseScripKey(o.Underlying)
		if err != nil {
			return chainArgs{}, validationError("underlying", "value_error",
				"underlying must be one instrument key, such as NSE|26000")
		}
		args.underlying = key.String()
	}
	if !o.Expiry.IsZero() {
		day, err := expiryDate(o.Expiry)
		if err != nil {
			return chainArgs{}, err
		}
		args.expiry = &day
	}
	return args, nil
}

// chainDecimal is a strike or price as a decimal, else a *RequestValidationError on field.
func chainDecimal(p Price, field string) (decimal.Decimal, error) {
	text, err := priceWireText(p, field)
	if err != nil {
		return decimal.Decimal{}, err
	}
	d, ok := parseDecimalText(text)
	if !ok {
		return decimal.Decimal{}, validationError(field, "decimal_parsing", "expected decimal text")
	}
	return d, nil
}

// expiryDate is the date of an expiry input at 00:00 IST: a Date as it is, an instant (or epoch seconds) by
// its IST date. A refused input or a day that does not exist is a *RequestValidationError on field expiry.
func expiryDate(t TimeInput) (time.Time, error) {
	refused := validationError("expiry", "value_error", "expiry must be a date, such as Date(2026, 12, 3)")
	switch t.form {
	case timeDate:
		day := time.Date(t.year, t.month, t.day, 0, 0, 0, 0, IST)
		if t.year < 1 || t.year > 9999 || day.Year() != t.year || day.Month() != t.month || day.Day() != t.day {
			return time.Time{}, refused
		}
		return day, nil
	case timeInstant, timeEpoch:
		sec, err := epochSeconds(t)
		if err != nil {
			return time.Time{}, refused
		}
		local := time.Unix(sec, 0).In(IST)
		if t.form == timeInstant {
			local = t.instant.In(IST)
		}
		return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, IST), nil
	default:
		return time.Time{}, refused
	}
}
