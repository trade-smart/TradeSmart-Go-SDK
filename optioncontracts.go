package tradesmart

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// Option contract and underlying-future selection from script-master rows (contract section 10.4; vectors
// contract_selection.json): pure functions, no I/O and no state. A refusal is the contract's ValueError, an
// error wrapping greeks.ErrInvalidInput; its message never carries a trading symbol, token or cell value, only
// the underlying Symbols a future was looked up by.

// optionContract is an option read from a script-master row.
type optionContract struct {
	// Exchange is the row's Exchange, trimmed and upper-cased.
	Exchange string
	// Tradingsymbol is the row's TradingSymbol, trimmed.
	Tradingsymbol string
	// Token is the row's Token, trimmed ("" when absent).
	Token string
	// Symbol is the underlying Symbol, trimmed (letter case kept).
	Symbol string
	// Expiry is the expiry date, 00:00 IST.
	Expiry time.Time
	// OptionType is "CE" or "PE".
	OptionType string
	// Strike keeps the scale of its text ("24000.00").
	Strike decimal.Decimal
	// TickSize is nil when blank, absent or not a decimal.
	TickSize *decimal.Decimal
	// LotSize is nil when blank or absent; a fraction is truncated toward zero.
	LotSize *int64
}

// underlyingFuture is the future an option's Black-76 price is taken from.
type underlyingFuture struct {
	// Tradingsymbol and Token are the future row's, trimmed.
	Tradingsymbol, Token string
	// Expiry is the future's expiry date, 00:00 IST.
	Expiry time.Time
	// SameExpiry reports whether the future expires on the option's expiry date.
	SameExpiry bool
}

// invalidInput is the contract's ValueError: an error wrapping greeks.ErrInvalidInput with message.
func invalidInput(message string) error {
	return fmt.Errorf("%w: %s", greeks.ErrInvalidInput, message)
}

// malformedRow is the refusal of a matching but malformed option row.
func malformedRow(why string) error {
	return invalidInput("malformed instrument row for the option: " + why)
}

// findOption returns the option row of tradingsymbol: the first row whose TradingSymbol equals it (both
// trimmed, any case) and whose Instrument starts with OPT (any case). The strike is StrikePrice when the row
// has that column (NFO, MCX), else Strike (BFO). A blank tradingsymbol, no matching row, or a matching row with
// a blank Symbol, an OptionType other than CE or PE, a missing or unparsable Expiry or strike, or a LotSize
// that is not a decimal (or beyond int64) is refused; a later valid row does not rescue a malformed first one.
func findOption(rows []map[string]string, tradingsymbol string) (optionContract, error) {
	wanted := normalSymbol(tradingsymbol)
	if wanted == "" {
		return optionContract{}, invalidInput("tradingsymbol is required")
	}
	for _, row := range rows {
		if normalSymbol(row["TradingSymbol"]) == wanted && strings.HasPrefix(strings.ToUpper(row["Instrument"]), "OPT") {
			return parseOptionRow(row)
		}
	}
	return optionContract{}, invalidInput("option contract not found in the script master")
}

// parseOptionRow reads a matching option row.
func parseOptionRow(row map[string]string) (optionContract, error) {
	symbol := pyStrip(row["Symbol"])
	if symbol == "" {
		return optionContract{}, malformedRow("missing Symbol")
	}
	optionTypeText, ok := row["OptionType"]
	if !ok {
		return optionContract{}, malformedRow("missing OptionType")
	}
	optionType := normalSymbol(optionTypeText)
	if optionType != "CE" && optionType != "PE" {
		return optionContract{}, malformedRow("OptionType is not CE or PE")
	}
	expiryText, ok := row["Expiry"]
	if !ok {
		return optionContract{}, malformedRow("missing Expiry")
	}
	expiry, ok := parseScriptExpiry(expiryText)
	if !ok {
		return optionContract{}, malformedRow("unparseable Expiry")
	}
	column := ""
	for _, c := range chainStrikeColumns {
		if _, has := row[c]; has {
			column = c
			break
		}
	}
	if column == "" {
		return optionContract{}, malformedRow("missing StrikePrice (or Strike)")
	}
	strike, ok := parseDecimalText(pyStrip(row[column]))
	if !ok {
		return optionContract{}, malformedRow("invalid " + column)
	}
	lotSize, err := parseLotSize(row["LotSize"])
	if err != nil {
		return optionContract{}, err
	}
	var tickSize *decimal.Decimal
	if tick, ok := parseDecimalText(pyStrip(row["TickSize"])); ok {
		tickSize = &tick
	}
	return optionContract{
		Exchange:      normalSymbol(row["Exchange"]),
		Tradingsymbol: pyStrip(row["TradingSymbol"]),
		Token:         pyStrip(row["Token"]),
		Symbol:        symbol,
		Expiry:        expiry,
		OptionType:    optionType,
		Strike:        strike,
		TickSize:      tickSize,
		LotSize:       lotSize,
	}, nil
}

// parseLotSize reads a LotSize: blank or absent is nil; a fraction is truncated toward zero; text that is not
// a decimal, or a value beyond int64, is refused.
func parseLotSize(text string) (*int64, error) {
	text = pyStrip(text)
	if text == "" {
		return nil, nil // no lot size is not an error
	}
	value, ok := parseDecimalText(text)
	if !ok {
		return nil, malformedRow("invalid LotSize")
	}
	whole := value.Truncate(0).BigInt()
	if !whole.IsInt64() {
		return nil, malformedRow("invalid LotSize")
	}
	n := whole.Int64()
	return &n, nil
}

// futureSymbols returns the Symbols to look the underlying future up by, in order: the option's own (trimmed,
// upper-cased), then, when it ends in OPT after a non-empty stem, the stem plus FUT (BFO files its SENSEX
// options under BSXOPT and their futures under BSXFUT).
func futureSymbols(symbol string) []string {
	own := normalSymbol(symbol)
	if len(own) > 3 && strings.HasSuffix(own, "OPT") {
		return []string{own, own[:len(own)-3] + "FUT"}
	}
	return []string{own}
}

// datedRow is a usable future row and its expiry.
type datedRow struct {
	expiry time.Time
	row    map[string]string
}

// selectFuture returns the underlying future of option: the one expiring on the option's expiry date, else
// the nearest later, else the nearest earlier; equal expiries go to the first row in file order. A usable row
// has an Instrument starting FUT, the option's Symbol and Exchange (trimmed, any case), a non-blank
// TradingSymbol and a parsable Expiry. Only when no row of the option's own Symbol is usable are the rows of
// the OPT -> FUT fallback (futureSymbols) used. A blank Symbol, or no usable future (the message names every
// Symbol tried), is refused.
func selectFuture(rows []map[string]string, option optionContract) (underlyingFuture, error) {
	symbols := futureSymbols(option.Symbol)
	if symbols[0] == "" {
		return underlyingFuture{}, invalidInput("the option has a blank Symbol; cannot find its future")
	}
	exchange := normalSymbol(option.Exchange)
	var futures []datedRow
	for _, symbol := range symbols {
		if futures = usableFutures(rows, symbol, exchange); len(futures) > 0 {
			break
		}
	}
	if len(futures) == 0 {
		tried := ""
		if len(symbols) > 1 {
			tried = " (tried " + strings.Join(symbols, ", ") + ")"
		}
		return underlyingFuture{}, invalidInput("no underlying future found for symbol " + symbols[0] + tried)
	}
	wanted := expiryDay(option.Expiry)
	var same, later, earlier *datedRow
	for i := range futures {
		f := &futures[i]
		// Strict comparisons keep the first of the rows that share an expiry.
		switch {
		case f.expiry.Equal(wanted):
			if same == nil {
				same = f
			}
		case f.expiry.After(wanted):
			if later == nil || f.expiry.Before(later.expiry) {
				later = f
			}
		default:
			if earlier == nil || f.expiry.After(earlier.expiry) {
				earlier = f
			}
		}
	}
	chosen := same
	if chosen == nil {
		chosen = later
	}
	if chosen == nil {
		chosen = earlier
	}
	return underlyingFuture{
		Tradingsymbol: pyStrip(chosen.row["TradingSymbol"]),
		Token:         pyStrip(chosen.row["Token"]),
		Expiry:        chosen.expiry,
		SameExpiry:    chosen.expiry.Equal(wanted),
	}, nil
}

// usableFutures are the usable future rows of symbol on exchange (both already trimmed and upper-cased), in
// file order.
func usableFutures(rows []map[string]string, symbol, exchange string) []datedRow {
	var futures []datedRow
	for _, row := range rows {
		if normalSymbol(row["Symbol"]) != symbol || normalSymbol(row["Exchange"]) != exchange ||
			!strings.HasPrefix(strings.ToUpper(row["Instrument"]), "FUT") || pyStrip(row["TradingSymbol"]) == "" {
			continue
		}
		// A missing Expiry reads as "", which does not parse.
		if expiry, ok := parseScriptExpiry(row["Expiry"]); ok {
			futures = append(futures, datedRow{expiry, row})
		}
	}
	return futures
}

// expiryDay is 00:00 IST on the IST calendar day of t.
func expiryDay(t time.Time) time.Time {
	y, m, d := t.In(IST).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, IST)
}

// sameExpiryDate reports whether a and b fall on the same calendar day in IST.
func sameExpiryDate(a, b time.Time) bool { return expiryDay(a).Equal(expiryDay(b)) }
