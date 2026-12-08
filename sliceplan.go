package tradesmart

import (
	"strconv"
	"time"

	"github.com/shopspring/decimal"
)

// The checks and the plan of a sliced order (contract section 5.7): pure functions, no I/O. Quantities are
// in trade units on every exchange, MCX included (a whole multiple of the lot size); the freeze quantity
// (GetSecurityInfo frzqty) and the lot size are in the same units. A refusal of an argument or of the
// contract data is a *RequestValidationError (the contract's ValueError); its message gives counts and names
// the parameter, never a quantity, symbol or price the caller passed.

// defaultMaxSlices is the most slices an order may need when PlaceSlicedOrderParams.MaxSlices is not given.
const defaultMaxSlices = 25

// sliceRefusal is the *RequestValidationError of a sliced order that cannot be planned; nothing is sent.
func sliceRefusal(msg string) *RequestValidationError {
	return validationError("", "value_error", msg)
}

// maxSliceSize is the largest quantity one slice may carry: floor(frzqty / lot) * lot (a slice may equal
// frzqty). maxSliceQuantity lowers it, never raises it, and must be a whole number of lots. A freeze
// quantity that is nil or at most 0 is unknown: maxSliceQuantity is then required and is the largest slice.
func maxSliceSize(lotSize int64, freeze, maxSliceQuantity *int64) (int64, error) {
	if lotSize < 1 {
		return 0, sliceRefusal("the lot size must be at least 1")
	}
	if maxSliceQuantity != nil {
		if *maxSliceQuantity < 1 {
			return 0, sliceRefusal("MaxSliceQuantity must be at least 1")
		}
		if *maxSliceQuantity%lotSize != 0 {
			return 0, sliceRefusal("MaxSliceQuantity is not a whole number of lots")
		}
	}
	if freeze == nil || *freeze <= 0 {
		if maxSliceQuantity == nil {
			return 0, sliceRefusal("freeze quantity unknown for this contract: pass MaxSliceQuantity")
		}
		return *maxSliceQuantity, nil
	}
	lots := *freeze / lotSize
	if lots < 1 {
		return 0, sliceRefusal("the freeze quantity is below one lot")
	}
	largest := lots * lotSize
	if maxSliceQuantity != nil {
		return min(largest, *maxSliceQuantity), nil
	}
	return largest, nil
}

// planSlices splits quantity into slices: as many full slices as fit, then the remainder; a quantity at or
// below the largest slice is one slice. It refuses an invalid argument, a slice size that cannot be found
// (maxSliceSize), a quantity that is not a whole number of lots and more slices than maxSlices.
func planSlices(quantity, lotSize int64, freeze, maxSliceQuantity *int64, maxSlices int) ([]int64, error) {
	if quantity < 1 {
		return nil, validationError("qty", "greater_than_equal", "quantity must be at least 1")
	}
	if maxSlices < 1 {
		return nil, sliceRefusal("MaxSlices must be at least 1")
	}
	size, err := maxSliceSize(lotSize, freeze, maxSliceQuantity)
	if err != nil {
		return nil, err
	}
	if quantity%lotSize != 0 {
		return nil, validationError("qty", "value_error", "quantity is not a whole number of lots")
	}
	full, remainder := quantity/size, quantity%size
	count := full
	if remainder != 0 {
		count++
	}
	if count > int64(maxSlices) {
		needed := strconv.FormatInt(count, 10)
		return nil, sliceRefusal("the quantity needs " + needed + " slices, more than MaxSlices " +
			strconv.Itoa(maxSlices) + "; pass MaxSlices " + needed + " or more to allow it")
	}
	plan := make([]int64, count)
	for i := range plan {
		plan[i] = size
	}
	if remainder != 0 {
		plan[count-1] = remainder
	}
	return plan, nil
}

// sliceContract is the script-master row's Token (trimmed) and LotSize (a whole number of at least 1); a
// missing row or an unusable token or lot size is refused.
func sliceContract(row map[string]string, found bool, exchange string) (token string, lotSize int64, err error) {
	if !found {
		return "", 0, sliceRefusal("the trading symbol is not in the " + exchange + " script master")
	}
	token = pyStrip(row["Token"])
	lot, parsed := parseDecimalText(pyStrip(row["LotSize"]))
	if token == "" || !parsed || !lot.IsInteger() || lot.LessThan(decimal.NewFromInt(1)) ||
		lot.GreaterThan(decimal.NewFromInt(1<<53)) {
		return "", 0, sliceRefusal("the trading symbol has no usable token or lot size in the " + exchange +
			" script master")
	}
	return token, lot.IntPart(), nil
}

// sliceFreeze is SecurityInfo's freeze quantity (nil when absent; one that is not an integer already
// failed the read). Its lot size, when present, must equal the script master's.
func sliceFreeze(info *SecurityInfo, lotSize int64) (*int64, error) {
	if info.LotSize != nil && *info.LotSize != lotSize {
		return nil, sliceRefusal("the lot size of SecurityInfo differs from the script master's (stale data; " +
			"refresh with DownloadInstruments and Force)")
	}
	return info.Frzqty, nil
}

// checkSliceDisclosed refuses a disclosed quantity larger than the smallest slice.
func checkSliceDisclosed(disclosed *int64, plan []int64) error {
	if disclosed != nil && *disclosed > minSlice(plan) {
		return validationError("dscqty", "value_error", "disclosed quantity is larger than the smallest slice")
	}
	return nil
}

// minSlice is the smallest slice.
func minSlice(plan []int64) int64 {
	smallest := plan[0]
	for _, s := range plan[1:] {
		smallest = min(smallest, s)
	}
	return smallest
}

// checkSliceRateFit refuses (*ConfigurationError, nothing sent) slices the client-side order limiter would
// always stop part-way: more than order_rate_limit_per_minute, or more than order_rate_limit_per_second
// while rate_limit_mode is raise (it never waits for the next second) or order_rate_limit_max_wait is below
// the 1-second window.
func checkSliceRateFit(count int, cfg ClientConfig) error {
	n := strconv.Itoa(count)
	perMinute := strconv.Itoa(cfg.OrderRateLimitPerMinute)
	if count > cfg.OrderRateLimitPerMinute {
		return newConfigurationError("PlaceSlicedOrder: " + n + " slices are more than order_rate_limit_per_minute " +
			perMinute + ", so the client-side rate limit could never send them all within one minute; nothing was " +
			"sent. Raise order_rate_limit_per_minute (at most 600) or send fewer slices")
	}
	perSecond := strconv.Itoa(cfg.OrderRateLimitPerSecond)
	if count <= cfg.OrderRateLimitPerSecond {
		return nil
	}
	var reason string
	switch {
	case cfg.RateLimitMode == RateLimitRaise:
		reason = "rate_limit_mode raise never waits for the next second"
	case cfg.OrderRateLimitMaxWait < time.Second:
		reason = "order_rate_limit_max_wait is below the 1 second window"
	default:
		return nil
	}
	return newConfigurationError("PlaceSlicedOrder: " + n + " slices are more than order_rate_limit_per_second " +
		perSecond + " and " + reason + ", so the client-side rate limit would stop the order after " + perSecond +
		" slices; nothing was sent. Use rate_limit_mode wait with order_rate_limit_max_wait of at least 1 second, " +
		"or send fewer slices")
}

// checkSliceRoom refuses (*RateLimitError for PlaceOrder, no HTTP status, RetryAfter the wait; nothing sent)
// slices the current minute has no room for (the room is shared with the modifies, cancels and exits of the
// orders group): wait is how long until every slice fits the per-minute window
// (fits false: never). Raise mode never waits, and a wait above order_rate_limit_max_wait is longer than the
// limiter would wait, so the order would stop part-way. A wait the limiter accepts lets the order go ahead.
func checkSliceRoom(wait time.Duration, fits bool, cfg ClientConfig) error {
	if fits && wait <= 0 {
		return nil
	}
	if cfg.RateLimitMode == RateLimitRaise || !fits || wait > cfg.OrderRateLimitMaxWait {
		return clientRateLimitError("client-side rate limit for "+rateGroupOrders+
			rateWindow{count: cfg.OrderRateLimitPerMinute, unit: "minute"}.describe(), "PlaceOrder", wait)
	}
	return nil
}
