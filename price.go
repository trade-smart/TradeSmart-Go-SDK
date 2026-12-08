package tradesmart

import (
	"math"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
)

// priceForm says which constructor built a Price.
type priceForm uint8

const (
	priceUnset priceForm = iota
	priceDecimal
	priceText
	pricePlain // the wire text was made at construction (PriceInt, a finite PriceFloat)
	priceNotFinite
)

// Price is a price passed to a request, such as an order's price or trigger price. Build one with PriceOf
// (a decimal, sent with its scale: 101.10 is "101.10"), PriceText (decimal text), PriceInt (an integer) or
// PriceFloat (a float64, sent as its shortest round-trip text). The zero value means "not set".
//
// The wire text is always plain decimal text: never an exponent, never a binary expansion. A float is
// binary: PriceFloat(0.1 + 0.2) is sent as "0.30000000000000004"; use PriceOf, or RoundToTick first. An
// invalid price (text outside the grammar, NaN, an infinity, the zero Price where a price is required) is
// refused with a *RequestValidationError on the field when the request is made, and nothing is sent.
type Price struct {
	form   priceForm
	number decimal.Decimal
	text   string
}

// PriceOf returns the decimal d as a price, sent as plain text with its scale kept: a price read from a
// reply ("101.10") goes back as "101.10", never "101.1".
func PriceOf(d decimal.Decimal) Price {
	return Price{form: priceDecimal, number: d}
}

// PriceText returns decimal text as a price, checked when the request is made against the contract's
// grammar: surrounding whitespace ignored, an optional sign, ASCII digits with an optional point and
// fraction, an optional exponent; no "_" separators, other digits, NaN or Infinity. It is sent with its own
// digits as plain text: trailing zeros and the sign of a negative zero kept ("-0.00"), an exponent written
// out ("1e2" is "100"), a "+" sign and leading zeros dropped ("+007.50" is "7.50").
func PriceText(s string) Price {
	return Price{form: priceText, text: s}
}

// PriceInt returns an integer price, sent as its digits (2000 is "2000").
func PriceInt(n int64) Price {
	return Price{form: pricePlain, text: strconv.FormatInt(n, 10)}
}

// PriceFloat returns a float64 price, sent as its shortest round-trip text without an exponent (101.1 is
// "101.1", 1e-7 is "0.0000001"); NaN and the infinities are refused when the request is made. The float is
// converted here, so no binary value travels further.
func PriceFloat(f float64) Price { //nolint:forbidigo // the documented float conversion at the API edge
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return Price{form: priceNotFinite}
	}
	// The shortest text that reads back as f ("1e-07", "101.1"), rewritten without its exponent.
	d, ok := parseDecimalText(strconv.FormatFloat(f, 'g', -1, 64))
	if !ok { // not reached: every finite float's text is in the grammar and range
		return Price{form: priceNotFinite}
	}
	return Price{form: pricePlain, text: plainDecimal(d)}
}

// IsZero reports whether p is the zero value (not set).
func (p Price) IsZero() bool {
	return p.form == priceUnset
}

// wireText returns p's wire text, or the error type and reason of a price that cannot be sent (the reason
// never holds the value).
func (p Price) wireText() (text, problemType, problem string) {
	switch p.form {
	case priceDecimal:
		if e := p.number.Exponent(); e > maxDecimalExponent || e < -maxDecimalExponent {
			return "", "value_error", "the decimal exponent is out of range"
		}
		return plainDecimal(p.number), "", ""
	case priceText:
		s := pyStrip(p.text)
		d, ok := parseDecimalText(s)
		if !ok {
			return "", "decimal_parsing", "expected decimal text"
		}
		plain := plainDecimal(d)
		if d.IsZero() && strings.HasPrefix(s, "-") {
			plain = "-" + plain // a decimal has no negative zero; the text keeps its sign
		}
		return plain, "", ""
	case pricePlain:
		return p.text, "", ""
	case priceNotFinite:
		return "", "finite_number", "expected a finite number"
	default:
		return "", "decimal_type", "no price given: use PriceOf, PriceText, PriceInt or PriceFloat"
	}
}

// priceWireText returns the wire text of p, or a *RequestValidationError on field (the wire key, such as
// "prc") that never holds the value.
func priceWireText(p Price, field string) (string, error) {
	text, problemType, problem := p.wireText()
	if problemType != "" {
		return "", validationError(field, problemType, problem)
	}
	return text, nil
}
