package tradesmart

import (
	"context"
	"errors"
	"strconv"
	"strings"
)

// The typed read methods (contract sections 2.3 and 4.3). Each builds its payload, refuses invalid
// arguments with a *RequestValidationError before anything is sent, and runs through call: a read is
// retried as contract section 5.1 says, and a list read returns an empty (non-nil) slice for a Not_Ok
// "no data" reply.

// maxOptionChainCount is the largest count (wire cnt) of OptionChain: strikes on either side.
const maxOptionChainCount = 50

// isTPSeriesInterval reports whether s is one of the TPSeries intervals in minutes.
func isTPSeriesInterval(s string) bool {
	switch s {
	case "1", "3", "5", "10", "15", "30", "60", "120", "240":
		return true
	}
	return false
}

// modelDecoder is a generated model decoder (decode<Model>).
type modelDecoder[M any] func(wire any, pc *parseContext, nested bool) (*M, error)

// readSpec is the call of a read of endpoint with the given payload pairs (key, value, key, value, ...).
func readSpec[T any](endpoint string, expect expectShape, allowEmpty bool, decode func(any, rawResponse) (T, error),
	pairs ...string) callSpec[T] {
	payload := orderedValue{kind: orderedObject, keys: make([]string, 0, len(pairs)/2),
		items: make([]orderedValue, 0, len(pairs)/2)}
	for i := 0; i+1 < len(pairs); i += 2 {
		payload.keys = append(payload.keys, pairs[i])
		payload.items = append(payload.items, orderedValue{text: pairs[i+1]})
	}
	return callSpec[T]{endpoint: endpoint, payload: payload, expect: expect, allowEmpty: allowEmpty, decode: decode}
}

// objectRead decodes a success object into one model.
func objectRead[M any](c *TradeSmart, endpoint string, decode modelDecoder[M]) func(any, rawResponse) (*M, error) {
	return func(body any, _ rawResponse) (*M, error) {
		return decode(body, c.parseContext(endpoint), false)
	}
}

// listRead decodes a success list into models: the empty signal is an empty slice; a body that is not a
// list is a *ResponseParseError.
func listRead[M any](c *TradeSmart, endpoint string, decode modelDecoder[M]) func(any, rawResponse) ([]M, error) {
	return func(body any, resp rawResponse) ([]M, error) {
		items, ok := body.([]any)
		if !ok {
			return nil, parseError(endpoint+": expected a JSON list", string(resp.Body))
		}
		return decodeItems(c, endpoint, items, decode)
	}
}

// valuesRead decodes {"stat":"Ok","values":[...]} into models (SearchScrip, GetOptionChain): the empty
// signal and [] are an empty slice; a reply without a values list is a *ResponseParseError.
func valuesRead[M any](c *TradeSmart, endpoint string, decode modelDecoder[M]) func(any, rawResponse) ([]M, error) {
	return func(body any, resp rawResponse) ([]M, error) {
		if items, ok := body.([]any); ok && len(items) == 0 {
			return []M{}, nil
		}
		if obj, ok := body.(*RawObject); ok {
			if values, ok := obj.Get("values"); ok {
				if items, ok := values.([]any); ok {
					return decodeItems(c, endpoint, items, decode)
				}
			}
		}
		return nil, parseError(endpoint+": response has no 'values' list", string(resp.Body))
	}
}

// decodeItems decodes each item, in order; a failing item fails the reply.
func decodeItems[M any](c *TradeSmart, endpoint string, items []any, decode modelDecoder[M]) ([]M, error) {
	pc := c.parseContext(endpoint)
	out := make([]M, 0, len(items))
	for _, item := range items {
		m, err := decode(item, pc, false)
		if err != nil {
			return nil, err
		}
		out = append(out, *m)
	}
	return out, nil
}

// exchangeCode is the wire code of a known exchange (any letter case), else a *RequestValidationError on
// field exch.
func exchangeCode(exchange Exchange) (string, error) {
	code := ParseExchange(string(exchange))
	if !code.IsKnown() {
		return "", validationError("exch", "enum", "unknown exchange")
	}
	return string(code), nil
}

// epochText is the wire text of a request time, else a *RequestValidationError on field time.
func epochText(t TimeInput) (string, error) {
	sec, err := epochSeconds(t)
	if err != nil {
		var fe errFieldInput
		if errors.As(err, &fe) {
			return "", fromFieldInput(fe)
		}
		return "", err
	}
	return strconv.FormatInt(sec, 10), nil
}

// fieldErrors is one *RequestValidationError for several refused fields, in order.
func fieldErrors(errs []FieldError) *RequestValidationError {
	names := make([]string, 0, len(errs))
	for _, e := range errs {
		names = append(names, strings.Join(e.Loc, "."))
	}
	return &RequestValidationError{
		TradeSmartError: TradeSmartError{Message: "Invalid request parameters: " + strings.Join(names, ", ")},
		Errors:          errs,
	}
}

// Profile returns the details of the logged-in client (UserDetails).
func (c *TradeSmart) Profile(ctx context.Context) (*UserDetails, error) {
	return call(ctx, c, readSpec("UserDetails", expectObject, false,
		objectRead(c, "UserDetails", decodeUserDetails), "uid", c.clientID))
}

// Margins returns the funds, limits and margins (Limits).
func (c *TradeSmart) Margins(ctx context.Context) (*Limits, error) {
	return call(ctx, c, readSpec("Limits", expectObject, false,
		objectRead(c, "Limits", decodeLimits), "uid", c.clientID, "actid", c.clientID))
}

// Positions returns the open positions (PositionBook); an empty slice when there are none.
func (c *TradeSmart) Positions(ctx context.Context) ([]Position, error) {
	return call(ctx, c, readSpec("PositionBook", expectList, true,
		listRead(c, "PositionBook", decodePosition), "uid", c.clientID, "actid", c.clientID))
}

// Holdings returns the holdings of a product (default ProductCNC); an empty slice when there are none. An
// unknown product is a *RequestValidationError on field prd and nothing is sent.
func (c *TradeSmart) Holdings(ctx context.Context, opts *HoldingsOptions) ([]Holding, error) {
	product := ProductCNC
	if opts != nil && opts.Product != "" {
		product = ParseProduct(string(opts.Product))
		if !product.IsKnown() {
			return nil, validationError("prd", "enum", "unknown product")
		}
	}
	return call(ctx, c, readSpec("Holdings", expectList, true,
		listRead(c, "Holdings", decodeHolding), "uid", c.clientID, "actid", c.clientID, "prd", string(product)))
}

// Orders returns the orders of the day (OrderBook); an empty slice when there are none.
func (c *TradeSmart) Orders(ctx context.Context) ([]Order, error) {
	return call(ctx, c, readSpec("OrderBook", expectList, true,
		listRead(c, "OrderBook", decodeOrder), "uid", c.clientID))
}

// OrderHistory returns the state transitions of one order (SingleOrdHist); an empty slice when the order
// is unknown.
func (c *TradeSmart) OrderHistory(ctx context.Context, orderID string) ([]OrderHistoryEntry, error) {
	return call(ctx, c, readSpec("SingleOrdHist", expectList, true,
		listRead(c, "SingleOrdHist", decodeOrderHistoryEntry), "uid", c.clientID, "norenordno", orderID))
}

// Trades returns the trades executed today (TradeBook); an empty slice when there are none.
func (c *TradeSmart) Trades(ctx context.Context) ([]Trade, error) {
	return call(ctx, c, readSpec("TradeBook", expectList, true,
		listRead(c, "TradeBook", decodeTrade), "uid", c.clientID, "actid", c.clientID))
}

// PendingGtts returns the GTTs (and OCOs) that have not triggered yet (GetPendingGTTOrder); an empty slice
// when there are none.
func (c *TradeSmart) PendingGtts(ctx context.Context) ([]Gtt, error) {
	return call(ctx, c, readSpec("GetPendingGTTOrder", expectList, true,
		listRead(c, "GetPendingGTTOrder", decodeGtt), "uid", c.clientID))
}

// TriggeredGtts returns the GTTs that triggered or were cancelled (GetTrgOi); an empty slice when there are
// none.
func (c *TradeSmart) TriggeredGtts(ctx context.Context) ([]TriggeredGtt, error) {
	return call(ctx, c, readSpec("GetTrgOi", expectList, true,
		listRead(c, "GetTrgOi", decodeTriggeredGtt), "uid", c.clientID, "actid", c.clientID))
}

// GttAlertTypes returns the GTT alert families enabled for the account (GetEnabledGTTs), such as "ATP"
// and "LTP", in the server's order; an empty slice when there are none.
func (c *TradeSmart) GttAlertTypes(ctx context.Context) ([]string, error) {
	const endpoint = "GetEnabledGTTs"
	decode := func(body any, resp rawResponse) ([]string, error) {
		bad := func() ([]string, error) {
			return nil, parseError(endpoint+": ai_ts must be a list of objects with a text ai_t", string(resp.Body))
		}
		if items, ok := body.([]any); ok && len(items) == 0 {
			return []string{}, nil
		}
		obj, ok := body.(*RawObject)
		if !ok {
			return bad()
		}
		value, present := obj.Get("ai_ts")
		if !present || value == nil {
			return []string{}, nil
		}
		items, ok := value.([]any)
		if !ok {
			return bad()
		}
		families := make([]string, 0, len(items))
		for _, item := range items {
			entry, ok := item.(*RawObject)
			if !ok {
				return bad()
			}
			family, _ := entry.Get("ai_t")
			text, ok := family.(string)
			if !ok {
				return bad()
			}
			families = append(families, text)
		}
		return families, nil
	}
	return call(ctx, c, readSpec(endpoint, expectObject, true, decode, "uid", c.clientID))
}

// SearchInstruments searches instruments by text (SearchScrip); an empty slice when nothing matches.
func (c *TradeSmart) SearchInstruments(ctx context.Context, text string) ([]ScripMatch, error) {
	return call(ctx, c, readSpec("SearchScrip", expectObject, true,
		valuesRead(c, "SearchScrip", decodeScripMatch), "uid", c.clientID, "stext", text))
}

// Quote returns a snapshot quote with market depth (GetQuotes). The exchange is a member or its code in any
// letter case; an unknown one is a *RequestValidationError on field exch and nothing is sent.
func (c *TradeSmart) Quote(ctx context.Context, exchange Exchange, token string) (*Quote, error) {
	exch, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	return call(ctx, c, readSpec("GetQuotes", expectObject, false,
		objectRead(c, "GetQuotes", decodeQuote), "uid", c.clientID, "exch", exch, "token", token))
}

// SecurityInfo returns the properties of a security (GetSecurityInfo). The exchange is checked as in
// Quote.
func (c *TradeSmart) SecurityInfo(ctx context.Context, exchange Exchange, token string) (*SecurityInfo, error) {
	exch, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	return call(ctx, c, readSpec("GetSecurityInfo", expectObject, false,
		objectRead(c, "GetSecurityInfo", decodeSecurityInfo), "uid", c.clientID, "exch", exch, "token", token))
}

// OptionChain returns count (1 to 50) strikes on either side of strikePrice, calls and puts
// (GetOptionChain); an empty slice when there are none. It is limited client-side to 5 calls a second and
// 60 a minute. An unknown exchange is refused on field exch; then a missing or invalid strike (strprc) and
// a count outside 1 to 50 (cnt) are refused together; nothing is sent.
func (c *TradeSmart) OptionChain(ctx context.Context, exchange Exchange, tradingSymbol string, strikePrice Price,
	count int) ([]OptionContract, error) {
	exch, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	var errs []FieldError
	strike := ""
	if strikePrice.IsZero() || (strikePrice.form == priceText && pyStrip(strikePrice.text) == "") {
		errs = append(errs, FieldError{Type: "missing", Loc: []string{"strprc"}, Msg: "Field required"})
	} else if strike, err = priceWireText(strikePrice, "strprc"); err != nil {
		var refused *RequestValidationError
		if errors.As(err, &refused) {
			errs = append(errs, refused.Errors...)
		}
	}
	switch {
	case count < 1:
		errs = append(errs, FieldError{Type: "greater_than_equal", Loc: []string{"cnt"}, Msg: "must be at least 1"})
	case count > maxOptionChainCount:
		errs = append(errs, FieldError{Type: "less_than_equal", Loc: []string{"cnt"},
			Msg: "must be at most " + strconv.Itoa(maxOptionChainCount)})
	}
	if len(errs) > 0 {
		return nil, fieldErrors(errs)
	}
	return call(ctx, c, readSpec("GetOptionChain", expectObject, true,
		valuesRead(c, "GetOptionChain", decodeOptionContract), "uid", c.clientID, "exch", exch,
		"tsym", tradingSymbol, "strprc", strike, "cnt", strconv.Itoa(count)))
}

// HistoricalData returns intraday candles, newest first (TPSeries); an empty slice when there are none.
// The optional From, To and Interval are left out of the request when not set. An unknown exchange is
// refused on field exch, then a time that cannot be converted (a date-time without an offset, a date that
// does not exist) on field time, then an unknown interval on field intrv; nothing is sent.
func (c *TradeSmart) HistoricalData(ctx context.Context, exchange Exchange, token string,
	opts *HistoricalDataOptions) ([]Candle, error) {
	exch, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	if opts == nil {
		opts = &HistoricalDataOptions{}
	}
	pairs := []string{"uid", c.clientID, "exch", exch, "token", token}
	if !opts.From.IsZero() {
		st, err := epochText(opts.From)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, "st", st)
	}
	if !opts.To.IsZero() {
		et, err := epochText(opts.To)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, "et", et)
	}
	if opts.Interval != "" {
		if !isTPSeriesInterval(opts.Interval) {
			return nil, validationError("intrv", "value_error",
				"interval must be one of 1, 3, 5, 10, 15, 30, 60, 120, 240 (minutes)")
		}
		pairs = append(pairs, "intrv", opts.Interval)
	}
	return call(ctx, c, readSpec("TPSeries", expectList, true, listRead(c, "TPSeries", decodeCandle), pairs...))
}

// DailyHistory returns the daily candles of tradingSymbol (such as "SBIN-EQ") on exchange from one day to
// another (EODChartData, sent without uid as documented); an empty slice when there are none. An unknown
// exchange is refused on field exch and a time that cannot be converted (including the zero TimeInput) on
// field time; nothing is sent.
func (c *TradeSmart) DailyHistory(ctx context.Context, exchange Exchange, tradingSymbol string,
	from, to TimeInput) ([]DailyCandle, error) {
	const endpoint = "EODChartData"
	exch, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	fromText, err := epochText(from)
	if err != nil {
		return nil, err
	}
	toText, err := epochText(to)
	if err != nil {
		return nil, err
	}
	// The parse warnings are logged after the reply arrived, whatever happens to ctx, as for every read.
	decode := dailyCandlesRead(c, endpoint) //nolint:contextcheck // parse warnings are not tied to ctx
	return call(ctx, c, readSpec(endpoint, expectList, true, decode,
		"sym", exch+":"+tradingSymbol, "from", fromText, "to", toText))
}

// dailyCandlesRead decodes the EODChartData list: each element is a JSON-encoded object in a string (an
// object as it is is accepted too); the empty signal is an empty slice.
func dailyCandlesRead(c *TradeSmart, endpoint string) func(any, rawResponse) ([]DailyCandle, error) {
	return func(body any, resp rawResponse) ([]DailyCandle, error) {
		items, ok := body.([]any)
		if !ok {
			return nil, parseError(endpoint+": expected a JSON list", string(resp.Body))
		}
		pc := c.parseContext(endpoint)
		rows := make([]DailyCandle, 0, len(items))
		for _, item := range items {
			if text, isText := item.(string); isText {
				parsed, parseErr := parseJSON([]byte(text))
				if parseErr != nil {
					return nil, parseError(endpoint+": element is not valid JSON", string(resp.Body))
				}
				item = parsed
			}
			if _, isObject := item.(*RawObject); !isObject {
				return nil, parseError(endpoint+": element is not a JSON object", string(resp.Body))
			}
			row, rowErr := decodeDailyCandle(item, pc, false)
			if rowErr != nil {
				return nil, rowErr
			}
			rows = append(rows, *row)
		}
		return rows, nil
	}
}
