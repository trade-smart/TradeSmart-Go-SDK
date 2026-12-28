//go:build live

package live

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// touchlineSymbols are the liquid NSE equities the touchline test watches at once; a feed from either one
// is enough.
var touchlineSymbols = []string{"INFY", "RELIANCE"}

// tickWait is how long a stream test waits for live ticks before it skips (market closed or quiet).
const tickWait = 45 * time.Second

// noContractPrefix starts the live chain's refusal for a symbol and expiry without option contracts.
const noContractPrefix = "no option contracts for symbol "

// nseEquity returns the NSE equity of symbol among search results: the match on NSE whose trading symbol is
// exactly <symbol>-EQ and that has a token.
func nseEquity(matches []tradesmart.ScripMatch, symbol string) (tradesmart.ScripMatch, bool) {
	for _, m := range matches {
		if text(m.Exchange) == "NSE" && text(m.Tradingsymbol) == symbol+"-EQ" && text(m.Token) != "" {
			return m, true
		}
	}
	return tradesmart.ScripMatch{}, false
}

// text is the trimmed string behind p, or "".
func text(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// scriptRow is a script-master row with its parsed expiry and strike.
type scriptRow struct {
	row    map[string]string
	expiry time.Time
	strike decimal.Decimal
}

// futurePrefix and optionPrefix start the Instrument of a future (FUTIDX, FUTSTK, FUTCOM) and of an option
// (OPTIDX, OPTSTK, OPTFUT), as the contract's script-master selection reads them.
const (
	futurePrefix = "FUT"
	optionPrefix = "OPT"
)

// ist is India Standard Time, the exchange's clock.
var ist = time.FixedZone("IST", 5*3600+1800)

// expiryCloses is each exchange's close on an expiry day (IST), as the Python suite's selection uses it:
// a contract counts until its expiry day's close (sdk-python/tests/live/_helpers.py, contract section 10.2).
var expiryCloses = map[tradesmart.Exchange]time.Duration{
	tradesmart.ExchangeNFO: 15*time.Hour + 30*time.Minute,
	tradesmart.ExchangeBFO: 15*time.Hour + 30*time.Minute,
	tradesmart.ExchangeCDS: 12*time.Hour + 30*time.Minute,
	tradesmart.ExchangeBCD: 12*time.Hour + 30*time.Minute,
	tradesmart.ExchangeMCX: 23*time.Hour + 30*time.Minute,
}

// trading reports whether a contract of exchange expiring on expiry (a date) is still trading at now: its
// expiry instant (the expiry day at the exchange's close, IST) is after now. An exchange without a known
// close has no contract that counts.
func trading(exchange tradesmart.Exchange, expiry, now time.Time) bool {
	closeAt, ok := expiryCloses[exchange]
	if !ok {
		return false
	}
	return time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, ist).Add(closeAt).After(now)
}

// nearestRows returns the rows of symbol (any case) whose Instrument starts with prefix (any case), with a
// token and a readable Expiry (DD-MON-YYYY, any case) whose expiry instant on exchange is after now, and for
// an option a readable StrikePrice and the OptionType CE (any case), as the Python suite takes calls: those
// of the nearest such expiry only.
func nearestRows(rows []map[string]string, exchange tradesmart.Exchange, prefix, symbol string,
	now time.Time) []scriptRow {
	var nearest []scriptRow
	for _, row := range rows {
		if !strings.HasPrefix(strings.ToUpper(cell(row, "Instrument")), prefix) ||
			!strings.EqualFold(cell(row, "Symbol"), symbol) || cell(row, "Token") == "" {
			continue
		}
		if prefix == optionPrefix && !strings.EqualFold(cell(row, "OptionType"), "CE") {
			continue
		}
		expiry, err := time.Parse("02-Jan-2006", cell(row, "Expiry"))
		if err != nil || !trading(exchange, expiry, now) {
			continue
		}
		strike, err := decimal.NewFromString(cell(row, "StrikePrice"))
		if err != nil && prefix == optionPrefix {
			continue
		}
		item := scriptRow{row: row, expiry: expiry, strike: strike}
		switch {
		case len(nearest) == 0 || expiry.Before(nearest[0].expiry):
			nearest = []scriptRow{item}
		case expiry.Equal(nearest[0].expiry):
			nearest = append(nearest, item)
		}
	}
	return nearest
}

// niftyFuture returns the nearest NIFTY index future of the NFO rows.
func niftyFuture(rows []map[string]string, now time.Time) (scriptRow, bool) {
	return nearestFuture(rows, tradesmart.ExchangeNFO, "NIFTY", now)
}

// niftyOption returns a NIFTY index call of the nearest expiry with the middle strike (nearestOption with no
// reference price).
func niftyOption(rows []map[string]string, now time.Time) (scriptRow, bool) {
	return nearestOption(rows, tradesmart.ExchangeNFO, "NIFTY", now, nil)
}

// firstFuture returns the nearest future of the first of symbols that has one.
func firstFuture(rows []map[string]string, exchange tradesmart.Exchange, symbols []string,
	now time.Time) (scriptRow, bool) {
	for _, symbol := range symbols {
		if future, ok := nearestFuture(rows, exchange, symbol, now); ok {
			return future, true
		}
	}
	return scriptRow{}, false
}

// firstOption returns a call of the first of symbols that has one, as the Python suite resolves an option:
// for each symbol, price gives the last price of its nearest future (nil without one), and nearestOption
// takes the call at the strike nearest it.
func firstOption(rows []map[string]string, exchange tradesmart.Exchange, symbols []string, now time.Time,
	price func(future scriptRow) *decimal.Decimal) (scriptRow, bool) {
	for _, symbol := range symbols {
		var reference *decimal.Decimal
		if future, ok := nearestFuture(rows, exchange, symbol, now); ok {
			reference = price(future)
		}
		if option, ok := nearestOption(rows, exchange, symbol, now, reference); ok {
			return option, true
		}
	}
	return scriptRow{}, false
}

// nearestFuture returns the future of symbol of the nearest expiry (the first trading symbol on a tie).
func nearestFuture(rows []map[string]string, exchange tradesmart.Exchange, symbol string,
	now time.Time) (scriptRow, bool) {
	nearest := nearestRows(rows, exchange, futurePrefix, symbol, now)
	if len(nearest) == 0 {
		return scriptRow{}, false
	}
	slices.SortFunc(nearest, func(a, b scriptRow) int {
		return strings.Compare(cell(a.row, "TradingSymbol"), cell(b.row, "TradingSymbol"))
	})
	return nearest[0], true
}

// nearestOption returns a call of symbol of the nearest expiry: with a reference price, the strike nearest it
// (the lower one on a tie); without one, the middle strike (the upper middle of an even count), as the Python
// suite's nearest_option chooses. Equal strikes go by trading symbol.
func nearestOption(rows []map[string]string, exchange tradesmart.Exchange, symbol string, now time.Time,
	reference *decimal.Decimal) (scriptRow, bool) {
	calls := nearestRows(rows, exchange, optionPrefix, symbol, now)
	if len(calls) == 0 {
		return scriptRow{}, false
	}
	slices.SortFunc(calls, func(a, b scriptRow) int {
		if reference != nil {
			if c := a.strike.Sub(*reference).Abs().Cmp(b.strike.Sub(*reference).Abs()); c != 0 {
				return c
			}
		}
		if c := a.strike.Cmp(b.strike); c != 0 {
			return c
		}
		return strings.Compare(cell(a.row, "TradingSymbol"), cell(b.row, "TradingSymbol"))
	})
	if reference != nil {
		return calls[0], true
	}
	return calls[len(calls)/2], true
}

// capacityKeys returns up to n unique EXCH|TOKEN keys: the NSE equities (-EQ), then the NFO futures and
// options still trading at now, nearest expiry first, since those trade most. They come in one fixed mixed
// order, so that every part of the list holds the same share of busy instruments.
func capacityKeys(nse, nfo []map[string]string, now time.Time, n int) []string {
	type contract struct {
		key    string
		option bool
		expiry time.Time
	}
	var keys []string
	for _, row := range nse {
		if strings.HasSuffix(cell(row, "TradingSymbol"), "-EQ") && cell(row, "Token") != "" {
			keys = append(keys, "NSE|"+cell(row, "Token"))
		}
	}
	var contracts []contract
	for _, row := range nfo {
		expiry, err := time.Parse("02-Jan-2006", cell(row, "Expiry"))
		if err != nil || cell(row, "Token") == "" || !trading(tradesmart.ExchangeNFO, expiry, now) {
			continue
		}
		option := strings.HasPrefix(strings.ToUpper(cell(row, "Instrument")), optionPrefix)
		contracts = append(contracts, contract{"NFO|" + cell(row, "Token"), option, expiry})
	}
	slices.SortStableFunc(contracts, func(a, b contract) int {
		if a.option != b.option {
			if b.option {
				return -1
			}
			return 1
		}
		return a.expiry.Compare(b.expiry)
	})
	for _, c := range contracts {
		keys = append(keys, c.key)
	}
	seen := map[string]bool{}
	keys = slices.DeleteFunc(keys, func(k string) bool {
		dup := seen[k]
		seen[k] = true
		return dup
	})
	keys = keys[:min(n, len(keys))]
	order := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // a fixed order, not a secret
	order.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
	return keys
}

const (
	// priceBlock is how many instruments priceProblems judges together, as sent.
	priceBlock = 250
	// busyPrices is how many prices make an instrument busy: it can be expected to send one again.
	busyPrices = 3
	// busyGroup is how many busy instruments replayProblems judges together, in the order of the replay.
	busyGroup = 100
	// enoughPrices is how many instruments must have sent a price, or be busy, before anything is judged.
	enoughPrices = 500
)

// ackProblem says that 1% or more of order, as sent, was never acknowledged ("" when it was): a few replies
// get lost, and one refused message of 100 is more than that.
func ackProblem(order []string, acked map[string]bool) string {
	missing, first := 0, 0
	for i, key := range order {
		if !acked[key] {
			missing++
			if first == 0 {
				first = i + 1
			}
		}
	}
	if missing*100 < len(order) {
		return ""
	}
	return fmt.Sprintf("%d of %d not acknowledged, first at position %d", missing, len(order), first)
}

// priceProblems names the blocks of order in which fewer than half as many instruments sent a price as in
// the average block. order is mixed (capacityKeys), so every block should be about equally busy; a single
// quiet instrument proves nothing.
func priceProblems(order []string, prices map[string]int) []string {
	if len(prices) < enoughPrices {
		return []string{fmt.Sprintf("only %d of %d sent a price: too few to judge", len(prices), len(order))}
	}
	var problems []string
	for from := 0; from < len(order); from += priceBlock {
		block := order[from:min(from+priceBlock, len(order))]
		sent := 0
		for _, key := range block {
			if prices[key] > 0 {
				sent++
			}
		}
		if average := len(prices) * len(block) / len(order); sent*2 < average {
			problems = append(problems, fmt.Sprintf("instruments %d-%d: %d sent a price, %d in the average block",
				from+1, from+len(block), sent, average))
		}
	}
	return problems
}

// replayProblems names the parts of the replay in which fewer than half of the instruments that were busy
// before the reconnect sent a price after it. order is the order of the replay, which is sorted and so not
// evenly busy: each part is judged against what the same instruments did before.
func replayProblems(order []string, before, after map[string]int) []string {
	type instrument struct {
		position int
		key      string
	}
	var busy []instrument
	for i, key := range order {
		if before[key] >= busyPrices {
			busy = append(busy, instrument{i + 1, key})
		}
	}
	if len(busy) < enoughPrices {
		return []string{fmt.Sprintf("only %d instruments were busy before the reconnect: too few to judge", len(busy))}
	}
	var problems []string
	groups := len(busy) / busyGroup
	for g := range groups {
		group := busy[g*len(busy)/groups : (g+1)*len(busy)/groups] // even parts, no small rest at the end
		again := 0
		for _, item := range group {
			if after[item.key] > 0 {
				again++
			}
		}
		if again*2 < len(group) {
			problems = append(problems, fmt.Sprintf("replayed instruments %d-%d: %d of %d busy instruments sent a price again",
				group[0].position, group[len(group)-1].position, again, len(group)))
		}
	}
	return problems
}

// cell is the trimmed value of column in row.
func cell(row map[string]string, column string) string {
	return strings.TrimSpace(row[column])
}

// isNoContract reports whether err is the live chain's refusal for a symbol and expiry without option
// contracts (a skip); any other error fails the test.
func isNoContract(err error) bool {
	var sdkErr *tradesmart.TradeSmartError
	return err != nil && !errors.As(err, &sdkErr) && strings.HasPrefix(err.Error(), noContractPrefix)
}

// isNoLogin reports whether a client or stream could not be built for want of a usable token for a known
// client id: the saved login has expired (*AuthenticationError) or there is no token for
// TRADESMART_CLIENT_ID (the *ConfigurationError "No access token ..."). The suite skips then. Any other
// error fails it, the *ConfigurationError of a run with neither TRADESMART_CLIENT_ID nor a saved login
// included: an opted-in run is attended, so a run with no login at all fails clearly instead of skipping.
func isNoLogin(err error) bool {
	var auth *tradesmart.AuthenticationError
	if errors.As(err, &auth) {
		return true
	}
	var config *tradesmart.ConfigurationError
	return errors.As(err, &config) && strings.Contains(err.Error(), "No access token")
}

// touchlineTicks counts the touchline feeds (tf) of the watched keys; an acknowledgement (tk) is not a tick.
// Safe for concurrent use.
type touchlineTicks struct {
	mu    sync.Mutex
	keys  []string
	count int
}

// observe takes one message and reports whether it was a feed of a watched key.
func (t *touchlineTicks) observe(m tradesmart.StreamMessage) bool {
	feed, ok := m.(*tradesmart.TouchlineFeed)
	if !ok || feed.Exchange == nil || feed.Token == nil {
		return false
	}
	if !slices.Contains(t.keys, *feed.Exchange+"|"+*feed.Token) {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count++
	return true
}

// ticks is the number of feeds counted so far.
func (t *touchlineTicks) ticks() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.count
}

// chainTicks counts the live ticks among a chain's updated rows. A contract's first priced value is its
// subscription acknowledgement, which carries the last price even when the market is closed, so it is not a
// tick; a later update of that contract with a new UpdatedAt is. Safe for concurrent use.
type chainTicks struct {
	mu    sync.Mutex
	seen  map[string]*time.Time
	count int
}

// observe takes one updated row and reports whether it was a live tick.
func (c *chainTicks) observe(row *analytics.ChainRow) bool {
	if row == nil || row.LastPrice == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[string]*time.Time{}
	}
	previous, known := c.seen[row.Token]
	c.seen[row.Token] = row.UpdatedAt
	if !known || sameTime(previous, row.UpdatedAt) {
		return false
	}
	c.count++
	return true
}

// ticks is the number of live ticks counted so far.
func (c *chainTicks) ticks() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count
}

func sameTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}
