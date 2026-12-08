package tradesmarttest

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Instrument is one instrument the broker knows: SearchScrip, GetSecurityInfo, GetQuotes, GetOptionChain and
// the script master serve it.
type Instrument struct {
	// Exchange is the exchange code (NSE, NFO, ...); Token the exchange token; Symbol the trading symbol.
	// All three are required.
	Exchange, Token, Symbol string
	// LotSize is the lot size; 0 means 1.
	LotSize int64
	// TickSize is the tick size as text; "" means "0.05".
	TickSize string
	// Kind is the wire instrument name (instname: EQ, OPTIDX, FUTSTK, ...); "" means "EQ".
	Kind string
	// Expiry is the expiry date (its own calendar day); the zero time means none.
	Expiry time.Time
	// Strike is the strike price of an option; nil means none.
	Strike *decimal.Decimal
	// OptionType is CE or PE for an option; Underlying the underlying's symbol ("" means the part of Symbol
	// before the first "-").
	OptionType, Underlying string
	// WireExtra sets more wire keys of the instrument, e.g. "frzqty": "1801", the freeze quantity that
	// GetSecurityInfo answers carry and that PlaceSlicedOrder slices by.
	WireExtra map[string]string
}

// segments is the segment (seg) of each exchange.
var segments = map[string]string{
	"NSE": "EQT", "BSE": "EQT", "NFO": "DER", "BFO": "DER", "CDS": "FX", "BCD": "FX", "MCX": "COM",
}

// instrumentRow returns in as a SearchScrip match (also used for chains and the script master), or an error
// wrapping ErrInvalidInput.
func instrumentRow(in Instrument) (map[string]any, error) {
	if strings.TrimSpace(in.Exchange) == "" || strings.TrimSpace(in.Token) == "" || strings.TrimSpace(in.Symbol) == "" {
		return nil, invalid("an instrument needs an exchange, a token and a symbol")
	}
	lot := in.LotSize
	if lot == 0 {
		lot = 1
	}
	if lot < 0 {
		return nil, invalid("lot size must be a positive number")
	}
	tickText := in.TickSize
	if tickText == "" {
		tickText = "0.05"
	}
	tick, err := decimal.NewFromString(strings.TrimSpace(tickText))
	if err != nil || !tick.IsPositive() {
		return nil, invalid("tick size must be a positive number")
	}
	kind := in.Kind
	if kind == "" {
		kind = "EQ"
	}
	underlying := in.Underlying
	if underlying == "" {
		underlying, _, _ = strings.Cut(in.Symbol, "-")
	}
	decimals := 2
	if exp := -int(tick.Exponent()); exp > decimals {
		decimals = exp
	}
	row := map[string]any{
		"exch": in.Exchange, "token": in.Token, "tsym": in.Symbol, "cname": in.Symbol, "dname": in.Symbol,
		"instname": kind, "symname": underlying, "seg": segments[in.Exchange], "pp": strconv.Itoa(decimals),
		"ls": strconv.FormatInt(lot, 10), "ti": decimalText(tick),
	}
	switch {
	case in.OptionType != "":
		row["optt"] = in.OptionType
	case strings.HasPrefix(strings.ToUpper(kind), "FUT"):
		row["optt"] = "XX"
	}
	if in.Strike != nil {
		row["strprc"] = priceText(in.Strike, "")
	}
	if !in.Expiry.IsZero() {
		row["exd"] = strings.ToUpper(in.Expiry.Format("02-Jan-2006"))
	}
	for key, value := range in.WireExtra {
		row[key] = value
	}
	return row, nil
}

// invalid is an error wrapping ErrInvalidInput with a formatted message.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}
