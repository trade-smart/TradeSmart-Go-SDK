package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"time"
)

// PlaceSlicedOrderParams are the parameters of PlaceSlicedOrder: every PlaceOrderParams field, with the same
// meaning and sent unchanged on every slice except Quantity, plus the slicing limits.
type PlaceSlicedOrderParams struct {
	// Exchange is the exchange (exch).
	Exchange Exchange
	// Tradingsymbol is the trading symbol (tsym), looked up in the exchange's script master (trimmed, any
	// letter case) and sent as given.
	Tradingsymbol string
	// Quantity is the whole order in the exchange's trade units, at least 1 and a whole number of lots on every
	// exchange, MCX included (2 lots of 100 are 200). Each slice carries its own part of it (qty).
	Quantity int64
	// TransactionType is BUY or SELL (trantype).
	TransactionType TransactionType
	// Product is the product (prd).
	Product Product
	// OrderType is the order type (prctyp).
	OrderType OrderType
	// Price is the limit price (prc), as in PlaceOrderParams.
	Price Price
	// TriggerPrice is the stop trigger (trgprc), as in PlaceOrderParams.
	TriggerPrice Price
	// Validity is the retention (ret); empty is DAY.
	Validity Validity
	// DisclosedQuantity is the disclosed quantity of every slice (dscqty), at most the smallest slice; nil is
	// not sent.
	DisclosedQuantity *int64
	// Amo marks an after-market order (amo).
	Amo bool
	// Tag is every slice's text (remarks): the key to find the slices in Orders.
	Tag string
	// BookLossPrice is the stop-loss of a cover or bracket order (blprc).
	BookLossPrice Price
	// BookProfitPrice is the target of a bracket order (bpprc).
	BookProfitPrice Price
	// TrailPrice is the trailing stop of a cover or bracket order (trailprc).
	TrailPrice Price
	// MarketProtection is the market protection (mkt_protection).
	MarketProtection Price
	// AlgoID is the exchange-approved algo ID (algo_id) of every slice; nil sends ClientConfig.AlgoID when
	// that is set.
	AlgoID *string
	// MaxSliceQuantity caps a slice below the exchange freeze limit (it never raises it): at least 1 and a
	// whole number of lots, in trade units; nil is no cap. It is required when the freeze quantity is unknown.
	MaxSliceQuantity *int64
	// MaxSlices is the most slices the order may need, at least 1; 0 means the default of 25.
	MaxSlices int
}

// order is the PlaceOrder of one slice of quantity units.
func (p PlaceSlicedOrderParams) order(quantity int64) PlaceOrderParams {
	return PlaceOrderParams{
		Exchange: p.Exchange, Tradingsymbol: p.Tradingsymbol, Quantity: quantity,
		TransactionType: p.TransactionType, Product: p.Product, OrderType: p.OrderType, Price: p.Price,
		TriggerPrice: p.TriggerPrice, Validity: p.Validity, DisclosedQuantity: p.DisclosedQuantity, Amo: p.Amo,
		Tag: p.Tag, BookLossPrice: p.BookLossPrice, BookProfitPrice: p.BookProfitPrice, TrailPrice: p.TrailPrice,
		MarketProtection: p.MarketProtection, AlgoID: p.AlgoID,
	}
}

// maxSlices is MaxSlices, or the default for 0 (not given).
func (p PlaceSlicedOrderParams) maxSlices() int {
	if p.MaxSlices == 0 {
		return defaultMaxSlices
	}
	return p.MaxSlices
}

// PlaceSlicedOrder places an order larger than the exchange freeze limit as slices that each fit within it,
// one after another, each an ordinary PlaceOrder (its validation, the client-side order rate limit and one
// outcome line per slice; never retried). There is no waiting for fills between slices, and every slice
// carries the same Tag.
//
// The slice size comes from the script master's lot size (the row whose TradingSymbol matches) and
// SecurityInfo's freeze quantity: floor(frzqty / lot) * lot, lowered by MaxSliceQuantity. A quantity within
// one slice goes out as one order. Refused before any order is sent: a *RequestValidationError for an
// invalid argument, no script-master row or lot size, a SecurityInfo lot size that differs, an unknown
// freeze quantity without MaxSliceQuantity, a largest slice below one lot, more slices than MaxSlices, a
// DisclosedQuantity above the smallest slice or anything PlaceOrder itself refuses; a *ConfigurationError
// when the client-side order rate limit would always stop the slices part-way; a *RateLimitError (endpoint
// PlaceOrder, RetryAfter set) when other order calls this minute (places, modifies, cancels, exits) leave
// too little room; or the error of the script-master or SecurityInfo read.
//
// Sending stops at the first failure. A definite one (a rejection, a rate-limit refusal, any SDK error
// whose outcome is known: that slice was not placed) is returned in the result: Complete false, Error set,
// and a nil error. An ambiguous one is an *OrderStatusUnknownError with the partial result in SlicedResult:
// the slice may have been placed and is counted as unsent; check Orders (every slice carries Tag) before
// sending anything again. A cancelled ctx stops further slices: the context error comes back unchanged
// together with the partial result (the orders placed so far); cancelled while a slice was at the server,
// that slice is an *OrderStatusUnknownError as above that also unwraps to the context error. Close waits
// for the run: a slice at the server becomes an *OrderStatusUnknownError as above, and the next slice is
// refused with the closed-client *ConfigurationError, which stops the run.
func (c *TradeSmart) PlaceSlicedOrder(ctx context.Context, p PlaceSlicedOrderParams) (*SlicedOrderResult, error) {
	maxSlices := p.maxSlices()
	if err := checkSliceArguments(p, maxSlices); err != nil {
		return nil, err
	}
	code, err := exchangeCode(p.Exchange)
	if err != nil {
		return nil, err
	}
	// The whole run is registered, so Close waits for it (its summary line included). Close ends the read or
	// slice in flight, each registered on its own and given ctx, so its error stays the closed-client one,
	// and refuses the next slice, which stops the run.
	_, end, err := c.begin(ctx)
	if err != nil {
		return nil, err
	}
	defer end()
	index, err := runScriptCall(ctx, c, func(ctx context.Context) (*rowIndex, error) {
		return c.scripts.index(ctx, Exchange(code))
	})
	if err != nil {
		return nil, err
	}
	row, found := index.instrumentRow(p.Tradingsymbol)
	token, lot, err := sliceContract(row, found, code)
	if err != nil {
		return nil, err
	}
	info, err := c.SecurityInfo(ctx, Exchange(code), token)
	if err != nil {
		return nil, err
	}
	plan, err := c.slicePlan(p, lot, info, maxSlices)
	if err != nil {
		return nil, err
	}
	progress := &sliceProgress{c: c, requested: p.Quantity, plan: plan, ids: []string{}}
	for _, size := range plan {
		id, placeErr := c.PlaceOrder(ctx, p.order(size))
		if placeErr == nil {
			progress.ids = append(progress.ids, id)
			continue
		}
		var unknown *OrderStatusUnknownError
		var base *TradeSmartError
		switch {
		case errors.As(placeErr, &unknown):
			return nil, progress.unknown(ctx, unknown)
		case errors.As(placeErr, &base):
			return progress.stopped(ctx, placeErr), nil
		default:
			return progress.interrupted(ctx, placeErr), placeErr
		}
	}
	return progress.done(ctx), nil
}

// checkSliceArguments refuses bad sizes and a blank trading symbol before any request.
func checkSliceArguments(p PlaceSlicedOrderParams, maxSlices int) error {
	switch {
	case p.Quantity < 1:
		return validationError("qty", "greater_than_equal", "quantity must be at least 1")
	case maxSlices < 1:
		return sliceRefusal("MaxSlices must be at least 1")
	case p.MaxSliceQuantity != nil && *p.MaxSliceQuantity < 1:
		return sliceRefusal("MaxSliceQuantity must be at least 1")
	case pyStrip(p.Tradingsymbol) == "":
		return validationError("tsym", "string_pattern_mismatch", "trading symbol must be a non-blank string")
	}
	return nil
}

// slicePlan is the plan and every refusal after the reads: the slices, the disclosed quantity, the order
// rate limits and PlaceOrder's own checks on the first slice. Nothing is sent when one fails.
func (c *TradeSmart) slicePlan(p PlaceSlicedOrderParams, lot int64, info *SecurityInfo, maxSlices int) ([]int64, error) {
	freeze, err := sliceFreeze(info, lot)
	if err != nil {
		return nil, err
	}
	plan, err := planSlices(p.Quantity, lot, freeze, p.MaxSliceQuantity, maxSlices)
	if err != nil {
		return nil, err
	}
	if err := checkSliceDisclosed(p.DisclosedQuantity, plan); err != nil {
		return nil, err
	}
	if err := checkSliceRateFit(len(plan), c.cfg); err != nil {
		return nil, err
	}
	wait, fits := c.limiter.waitFor(rateGroupOrders, len(plan), time.Minute)
	if err := checkSliceRoom(wait, fits, c.cfg); err != nil {
		return nil, err
	}
	if _, err := placeOrderPayload(c.clientID, c.cfg.AlgoID, p.order(plan[0])); err != nil {
		return nil, err
	}
	return plan, nil
}

// sliceProgress is the slices of one PlaceSlicedOrder call and the ids acknowledged so far; used by that call
// only (the slices follow each other).
type sliceProgress struct {
	c         *TradeSmart
	requested int64
	plan      []int64
	ids       []string
}

// result is the result so far with error.
func (s *sliceProgress) result(err error) *SlicedOrderResult {
	placed := int64(0)
	for i := range s.ids {
		placed += s.plan[i]
	}
	return &SlicedOrderResult{
		RequestedQuantity: s.requested,
		SliceQuantities:   slices.Clone(s.plan),
		OrderIDs:          slices.Clone(s.ids),
		PlacedQuantity:    placed,
		UnsentQuantity:    s.requested - placed,
		Complete:          len(s.ids) == len(s.plan),
		Error:             err,
	}
}

// done is the complete result, logged at INFO.
func (s *sliceProgress) done(ctx context.Context) *SlicedOrderResult {
	return s.logged(ctx, "complete", s.result(nil), false)
}

// stopped is the partial result of a definite failure on the next slice, logged at WARNING.
func (s *sliceProgress) stopped(ctx context.Context, err error) *SlicedOrderResult {
	return s.logged(ctx, "stopped ("+typeName(err)+")", s.result(err), true)
}

// unknown is a copy of the ambiguous slice's error with the partial result and a note added to its message,
// logged at WARNING. A cancellation it unwraps to stays its cause.
func (s *sliceProgress) unknown(ctx context.Context, err *OrderStatusUnknownError) *OrderStatusUnknownError {
	partial := s.logged(ctx, "unknown", s.result(nil), true)
	placed := strconv.Itoa(len(s.ids))
	out := *err
	out.Message = err.Message + "; PlaceSlicedOrder: slice " + strconv.Itoa(len(s.ids)+1) + " of " +
		strconv.Itoa(len(s.plan)) + " has an unknown outcome; " + placed + " slice(s) placed (" +
		strconv.FormatInt(partial.PlacedQuantity, 10) + " of " + strconv.FormatInt(s.requested, 10) +
		"), nothing more was sent; check orders() before sending anything again"
	out.SlicedResult = partial
	return &out
}

// interrupted is the partial result of a run stopped by anything else (the caller's ctx), logged at
// WARNING; the caller returns the error unchanged with it.
func (s *sliceProgress) interrupted(ctx context.Context, err error) *SlicedOrderResult {
	return s.logged(ctx, "interrupted ("+interruptionName(err)+")", s.result(nil), true)
}

// logged writes the summary line on tradesmart.orders (counts and quantities only): INFO for a complete
// run, else WARNING.
func (s *sliceProgress) logged(ctx context.Context, word string, r *SlicedOrderResult, warn bool) *SlicedOrderResult {
	level := slog.LevelInfo
	if warn || !r.Complete {
		level = slog.LevelWarn
	}
	s.c.log.log(ctx, logOrders, level, safe("place_sliced_order "+word+": "+strconv.Itoa(len(r.OrderIDs))+"/"+
		strconv.Itoa(len(r.SliceQuantities))+" slices placed, quantity "+strconv.FormatInt(r.PlacedQuantity, 10)+
		" placed, "+strconv.FormatInt(r.UnsentQuantity, 10)+" unsent"))
	return r
}

// typeName is the name of err's type without its package or pointer, for example "OrderRejectedError".
func typeName(err error) string {
	t := reflect.TypeOf(err)
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Name()
}

// interruptionName names what interrupted a run: the context error, else the error's type.
func interruptionName(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "context.Canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "context.DeadlineExceeded"
	}
	return reflect.TypeOf(err).String()
}
