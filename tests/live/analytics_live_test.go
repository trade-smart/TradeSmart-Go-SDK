//go:build live

package live

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// The derived reads (Greeks, the chain snapshot with its put-call ratio and max pain, the buildup) on an
// option and a future of each derivatives segment, found in that segment's script master. Counts are kept
// small (5) for the rate limits: OptionChainSnapshot sends one quote per contract. As in the Python suite, a
// contract counts until its expiry day's close, and the option is the call at the strike nearest the last
// price of the same symbol's nearest future. The suite targets production: on UAT, which lacks MCX data and
// which the Python suite skips for MCX, the mcx subtests would fail rather than skip.

// derivativeCase is one derivatives segment: its exchange and the underlyings tried in order.
type derivativeCase struct {
	name     string
	exchange tradesmart.Exchange
	symbols  []string
}

var derivativeCases = []derivativeCase{
	{name: "nfo", exchange: tradesmart.ExchangeNFO, symbols: []string{"NIFTY"}},
	{name: "mcx", exchange: tradesmart.ExchangeMCX, symbols: []string{"CRUDEOIL", "GOLD"}},
}

// snapshotCount is the strikes on each side of the snapshot's centre.
const snapshotCount = 5

// greeksStatuses are the statuses an OptionGreeks result may carry.
var greeksStatuses = []string{"ok", "near_expiry", "expired", "price_at_or_below_intrinsic", "no_price"}

// buildupStates are the states a BuildupReading may carry.
var buildupStates = []analytics.Buildup{analytics.BuildupLongBuildup, analytics.BuildupLongUnwinding,
	analytics.BuildupNeutral, analytics.BuildupShortBuildup, analytics.BuildupShortCovering}

// namedValue is one optional float of a Greeks result with its contract name.
type namedValue struct {
	name  string
	value *float64
}

// greeksValues are the optional floats of a Greeks result.
func greeksValues(g *greeks.OptionGreeks) []namedValue {
	return []namedValue{{"price", g.Price}, {"iv", g.IV}, {"delta", g.Delta}, {"gamma", g.Gamma},
		{"theta", g.Theta}, {"vega", g.Vega}, {"rho", g.Rho}, {"option_price", g.OptionPrice},
		{"underlying_price", g.UnderlyingPrice}, {"forward", g.Forward}}
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// greeksProblems returns what is wrong with a Greeks result read on exchange: an unknown status, a value or
// the years to expiry that is not finite, and on MCX (options on futures: Black-76 on the future itself, no
// carry) a model other than black76 or a forward that differs from the underlying price.
func greeksProblems(g *greeks.OptionGreeks, exchange tradesmart.Exchange) []string {
	var problems []string
	if !slices.Contains(greeksStatuses, g.Status) {
		problems = append(problems, fmt.Sprintf("status %q is not one of %v", g.Status, greeksStatuses))
	}
	for _, v := range greeksValues(g) {
		if v.value != nil && !finite(*v.value) {
			problems = append(problems, fmt.Sprintf("%s is not finite: %v", v.name, *v.value))
		}
	}
	if !finite(g.YearsToExpiry) {
		problems = append(problems, fmt.Sprintf("years_to_expiry is not finite: %v", g.YearsToExpiry))
	}
	if exchange == tradesmart.ExchangeMCX {
		if g.Model != "black76" {
			problems = append(problems, fmt.Sprintf("model %q on MCX, want black76", g.Model))
		}
		if f, u := g.Forward, g.UnderlyingPrice; f != nil && u != nil && finite(*f) && finite(*u) &&
			math.Abs(*f-*u) > math.Max(1e-6*math.Abs(*u), 1e-12) {
			problems = append(problems, fmt.Sprintf("forward differs from underlying_price on MCX: %v, %v", *f, *u))
		}
	}
	return problems
}

// snapshotProblems returns what is wrong with a chain snapshot: no contract at all (neither a row nor a
// missing one), rows not sorted by strike then CE before PE, a put-call ratio (by open interest or volume)
// that fails or is negative, or a max-pain strike that is not a strike of the rows.
func snapshotProblems(s *analytics.OptionChainSnapshot) []string {
	var problems []string
	if len(s.Rows) == 0 && len(s.Missing) == 0 {
		problems = append(problems, "the chain listed no contract at all")
	}
	typeRank := func(optionType string) int {
		if optionType == "CE" {
			return 0
		}
		return 1
	}
	if !slices.IsSortedFunc(s.Rows, func(a, b analytics.ChainRow) int {
		if c := a.Strike.Cmp(b.Strike); c != 0 {
			return c
		}
		return typeRank(a.OptionType) - typeRank(b.OptionType)
	}) {
		problems = append(problems, "rows not sorted by strike, then CE before PE")
	}
	for _, by := range []string{"oi", "volume"} {
		ratio, err := s.PCR(by)
		switch {
		case err != nil:
			problems = append(problems, fmt.Sprintf("pcr by %s: %v", by, err))
		case ratio != nil && ratio.IsNegative():
			problems = append(problems, fmt.Sprintf("pcr by %s is negative: %s", by, ratio))
		}
	}
	if pain := s.MaxPain(); pain != nil && !slices.ContainsFunc(s.Rows, func(r analytics.ChainRow) bool {
		return r.Strike.Equal(pain.Strike)
	}) {
		problems = append(problems, fmt.Sprintf("max pain strike %s is not a strike of the rows", pain.Strike))
	}
	return problems
}

// buildupProblems returns what is wrong with a buildup reading: a state that is not a known one.
func buildupProblems(r *analytics.BuildupReading) []string {
	if !slices.Contains(buildupStates, r.State) {
		return []string{fmt.Sprintf("state %q is not a known buildup", r.State)}
	}
	return nil
}

// floatText is v as text for the record (a NaN or infinity cannot be written as JSON), or nil.
func floatText(v *float64) any {
	if v == nil {
		return nil
	}
	return strconv.FormatFloat(*v, 'g', -1, 64)
}

// futurePrice quotes a future's last price, the option's centre (nil without one); a quote that fails skips
// the test, as the Python suite's contract resolver does.
func futurePrice(t *testing.T, c *tradesmart.TradeSmart, exchange tradesmart.Exchange) func(scriptRow) *decimal.Decimal {
	return func(future scriptRow) *decimal.Decimal {
		ctx := callContext(t, time.Minute)
		quote, err := c.Quote(ctx, exchange, cell(future.row, "Token"))
		if err != nil {
			t.Skipf("quoting the future %s to centre the option: %T", cell(future.row, "TradingSymbol"), err)
		}
		return quote.LastPrice
	}
}

// eachSegment runs test once per derivatives segment as a subtest named after it; without a live client the
// test itself skips.
func eachSegment(t *testing.T, test func(t *testing.T, c derivativeCase)) {
	t.Helper()
	_ = liveClient(t)
	for _, c := range derivativeCases {
		t.Run(c.name, func(t *testing.T) { test(t, c) })
	}
}

func TestLiveOptionGreeks(t *testing.T) {
	eachSegment(t, func(t *testing.T, seg derivativeCase) {
		c := liveClient(t)
		option, ok := firstOption(scriptRows(t, seg.exchange), seg.exchange, seg.symbols, time.Now(),
			futurePrice(t, c, seg.exchange))
		if !ok {
			t.Skipf("no option of %v of a current expiry in the %s script master", seg.symbols, seg.exchange)
		}
		symbol := cell(option.row, "TradingSymbol")
		ctx := callContext(t, 2*time.Minute)
		result, ms, err := timed(func() (*greeks.OptionGreeks, error) {
			return c.OptionGreeks(ctx, seg.exchange, symbol, nil)
		})
		if err != nil {
			failOrSkip(t, "OptionGreeks", err)
		}
		values := map[string]any{}
		for _, v := range greeksValues(result) {
			values[v.name] = floatText(v.value)
		}
		record(t, map[string]any{"ms": ms, "segment": string(seg.exchange), "tradingsymbol": symbol,
			"status": result.Status, "model": result.Model, "underlying": result.UnderlyingTradingsymbol,
			"same_expiry_future": result.SameExpiryFuture, "values": values,
			"years_to_expiry": floatText(&result.YearsToExpiry)})
		for _, problem := range greeksProblems(result, seg.exchange) {
			t.Error(problem)
		}
	})
}

func TestLiveOptionChainSnapshot(t *testing.T) {
	eachSegment(t, func(t *testing.T, seg derivativeCase) {
		c := liveClient(t)
		option, ok := firstOption(scriptRows(t, seg.exchange), seg.exchange, seg.symbols, time.Now(),
			futurePrice(t, c, seg.exchange))
		if !ok {
			t.Skipf("no option of %v of a current expiry in the %s script master", seg.symbols, seg.exchange)
		}
		symbol := cell(option.row, "TradingSymbol")
		ctx := callContext(t, 3*time.Minute)
		snapshot, ms, err := timed(func() (*analytics.OptionChainSnapshot, error) {
			return c.OptionChainSnapshot(ctx, seg.exchange, symbol, tradesmart.PriceOf(option.strike), snapshotCount)
		})
		if err != nil {
			failOrSkip(t, "OptionChainSnapshot", err)
		}
		data := map[string]any{"ms": ms, "segment": string(seg.exchange), "tradingsymbol": symbol,
			"rows": len(snapshot.Rows), "missing": len(snapshot.Missing)}
		for _, by := range []string{"oi", "volume"} {
			if ratio, err := snapshot.PCR(by); err == nil && ratio != nil {
				data["pcr_"+by] = ratio.String()
			}
		}
		if pain := snapshot.MaxPain(); pain != nil {
			data["max_pain"] = pain.Strike.String()
		}
		record(t, data)
		for _, problem := range snapshotProblems(snapshot) {
			t.Error(problem)
		}
	})
}

func TestLiveBuildup(t *testing.T) {
	eachSegment(t, func(t *testing.T, seg derivativeCase) {
		c := liveClient(t)
		future, ok := firstFuture(scriptRows(t, seg.exchange), seg.exchange, seg.symbols, time.Now())
		if !ok {
			t.Skipf("no future of %v of a current expiry in the %s script master", seg.symbols, seg.exchange)
		}
		ctx := callContext(t, 2*time.Minute)
		reading, ms, err := timed(func() (*analytics.BuildupReading, error) {
			return c.Buildup(ctx, seg.exchange, cell(future.row, "Token"))
		})
		if err != nil {
			failOrSkip(t, "Buildup", err)
		}
		data := map[string]any{"ms": ms, "segment": string(seg.exchange),
			"tradingsymbol": cell(future.row, "TradingSymbol"), "state": string(reading.State), "basis": reading.Basis}
		if reading.PriceChange != nil {
			data["price_change"] = reading.PriceChange.String()
		}
		if reading.OIChange != nil {
			data["oi_change"] = reading.OIChange.String()
		}
		record(t, data)
		for _, problem := range buildupProblems(reading) {
			t.Error(problem)
		}
	})
}
