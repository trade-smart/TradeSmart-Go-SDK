package tradesmart

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// The live option chain's pure rules (contract section 9.9 "Contracts", "Window", "Recentre"; vectors
// chain_window.json) and the expiry instant of contract section 10.2 (vectors expiry_instants.json): the series
// from the script master, the listed strikes, the window around a pivot and the automatic-recentre target. No
// I/O and no state.

// chainSimilarLimit is how many similar symbols the no-match message lists.
const chainSimilarLimit = 5

// chainStrikeColumns are the strike columns, in order: NFO and MCX write StrikePrice, BFO writes Strike.
var chainStrikeColumns = [...]string{"StrikePrice", "Strike"}

// expiryCloses are the exchange closes (IST, as the time of day) of the exchanges with options: NFO and BFO
// 15:30, CDS and BCD 12:30, MCX 23:30.
var expiryCloses = map[string]time.Duration{
	"NFO": 15*time.Hour + 30*time.Minute,
	"BFO": 15*time.Hour + 30*time.Minute,
	"CDS": 12*time.Hour + 30*time.Minute,
	"BCD": 12*time.Hour + 30*time.Minute,
	"MCX": 23*time.Hour + 30*time.Minute,
}

// expiryInstant is the expiry instant of contract section 10.2: the day of date (its year, month and day) at
// the exchange's close in IST, or at override (a time of day in IST) when it is not nil. An exchange without
// a known close and no override is an error (the contract's ValueError).
func expiryInstant(exchange string, date time.Time, override *time.Duration) (time.Time, error) {
	var at time.Duration
	if override != nil {
		at = *override
	} else {
		closeAt, ok := expiryCloses[normalSymbol(exchange)]
		if !ok {
			return time.Time{}, errors.New("unknown exchange for an expiry close: pass an expiry time explicitly")
		}
		at = closeAt
	}
	day := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, IST)
	return day.Add(at), nil
}

// optionHasExpired reports whether the option of date has expired at now: its expiry instant is at or before
// now.
func optionHasExpired(exchange string, date time.Time, override *time.Duration, now time.Time) (bool, error) {
	instant, err := expiryInstant(exchange, date, override)
	if err != nil {
		return false, err
	}
	return !instant.After(now), nil
}

// chainContract is one option contract of a live chain's series: a CE or a PE at one strike.
type chainContract struct {
	exchange      string
	token         string
	tradingSymbol string
	strike        decimal.Decimal
	optionType    string
}

// key is the stream instrument key, EXCH|TOKEN.
func (c chainContract) key() string { return c.exchange + "|" + c.token }

// chainSeries is a series: its expiry (00:00 IST that day) and its contracts, sorted by strike, then CE before
// PE.
type chainSeries struct {
	expiry    time.Time
	contracts []chainContract
}

// listedStrikes returns the distinct strikes, ascending (equal values such as 100 and 100.0 are one).
func listedStrikes(strikes []decimal.Decimal) []decimal.Decimal {
	listed := slices.Clone(strikes)
	slices.SortFunc(listed, func(a, b decimal.Decimal) int { return a.Cmp(b) })
	return slices.CompactFunc(listed, func(a, b decimal.Decimal) bool { return a.Equal(b) })
}

// nearestIndex returns the index of the listed strike nearest to price; equally near: the lower one. listed
// is distinct, ascending and not empty.
func nearestIndex(listed []decimal.Decimal, price decimal.Decimal) int {
	best := 0
	for i := 1; i < len(listed); i++ {
		// Ascending: a later strike wins only when strictly nearer, so a tie keeps the lower one.
		if listed[i].Sub(price).Abs().LessThan(listed[best].Sub(price).Abs()) {
			best = i
		}
	}
	return best
}

// selectWindow returns the window: the count listed strikes at or below the pivot (the pivot included) and
// the count listed strikes above it, fewer at the edges, ascending. The pivot is the listed strike nearest to
// centre (equally near: the lower). Strikes are counted in listed steps. strikes may be unsorted and repeated;
// nothing is listed, or a count below 1, gives an empty window.
func selectWindow(strikes []decimal.Decimal, centre decimal.Decimal, count int) []decimal.Decimal {
	listed := listedStrikes(strikes)
	if len(listed) == 0 || count < 1 {
		return []decimal.Decimal{}
	}
	return windowAround(listed, nearestIndex(listed, centre), count)
}

// windowAround is the window of listed (distinct, ascending) around the pivot index.
func windowAround(listed []decimal.Decimal, pivot, count int) []decimal.Decimal {
	from := max(0, pivot-count+1)
	to := min(len(listed), pivot+count+1)
	return slices.Clone(listed[from:to])
}

// recenterTarget returns the new pivot for price when it is at least 2 listed strikes from centre (the
// current pivot, or else its nearest listed strike), and whether there is one. The target is the listed strike
// nearest to price (equally near: the lower one).
func recenterTarget(strikes []decimal.Decimal, centre, price decimal.Decimal) (decimal.Decimal, bool) {
	listed := listedStrikes(strikes)
	if len(listed) == 0 {
		return decimal.Decimal{}, false
	}
	target := nearestIndex(listed, price)
	distance := target - nearestIndex(listed, centre)
	if distance < 2 && distance > -2 {
		return decimal.Decimal{}, false
	}
	return listed[target], true
}

// parseScriptExpiry reads a script master's Expiry (d-MMM-yyyy, any letter case, such as 03-DEC-2026) as
// 00:00 IST that day.
func parseScriptExpiry(text string) (time.Time, bool) {
	parsed, err := time.Parse("2-Jan-2006", pyStrip(text))
	if err != nil {
		return time.Time{}, false
	}
	return time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, IST), true
}

// seriesContracts returns the contracts of one series: the option rows of exchange whose Symbol equals symbol
// (trimmed, any case) and whose Expiry is expiry; with a nil expiry, the nearest listed one whose instant
// (contract section 10.2) is after now. Rows with an unparsable Expiry or strike, an OptionType other than CE
// or PE, or a blank Token are skipped. No matching contract is an error (the contract's ValueError) naming the
// symbol, exchange and expiry and listing up to five option symbols of the exchange that start with the same
// letter (on BFO, a pointer to BSXOPT).
func seriesContracts(index *rowIndex, exchange, symbol string, expiry *time.Time, now time.Time) (chainSeries, error) {
	exchangeKey := normalSymbol(exchange)
	symbolKey := normalSymbol(symbol)
	type parsedRow struct {
		expiry   time.Time
		contract chainContract
	}
	var parsed []parsedRow
	for _, row := range index.optionSeries(symbolKey, exchangeKey) {
		if day, contract, ok := chainContractOf(exchangeKey, row); ok {
			parsed = append(parsed, parsedRow{day, contract})
		}
	}
	var chosen *time.Time
	if expiry != nil {
		day := time.Date(expiry.Year(), expiry.Month(), expiry.Day(), 0, 0, 0, 0, IST)
		chosen = &day
	} else {
		for _, p := range parsed {
			instant, err := expiryInstant(exchangeKey, p.expiry, nil)
			if err != nil || !instant.After(now) {
				continue
			}
			if chosen == nil || p.expiry.Before(*chosen) {
				day := p.expiry
				chosen = &day
			}
		}
	}
	var contracts []chainContract
	if chosen != nil {
		for _, p := range parsed {
			if p.expiry.Equal(*chosen) {
				contracts = append(contracts, p.contract)
			}
		}
	}
	if len(contracts) == 0 {
		wanted := "the nearest unexpired expiry"
		if chosen != nil {
			wanted = chosen.Format(time.DateOnly)
		}
		return chainSeries{}, errors.New(chainNoMatchMessage(index, exchangeKey, symbolKey, wanted))
	}
	slices.SortStableFunc(contracts, func(a, b chainContract) int {
		if c := a.strike.Cmp(b.strike); c != 0 {
			return c
		}
		return strings.Compare(a.optionType, b.optionType)
	})
	return chainSeries{expiry: *chosen, contracts: contracts}, nil
}

// chainContractOf returns the row's expiry and contract, or false when the row is unusable (skipped).
func chainContractOf(exchange string, row map[string]string) (time.Time, chainContract, bool) {
	optionType := normalSymbol(row["OptionType"])
	if optionType != "CE" && optionType != "PE" {
		return time.Time{}, chainContract{}, false
	}
	token := pyStrip(row["Token"])
	if token == "" {
		return time.Time{}, chainContract{}, false
	}
	expiryText, ok := row["Expiry"]
	if !ok {
		return time.Time{}, chainContract{}, false
	}
	day, ok := parseScriptExpiry(expiryText)
	if !ok {
		return time.Time{}, chainContract{}, false
	}
	var strike decimal.Decimal
	found := false
	for _, column := range chainStrikeColumns {
		if text, has := row[column]; has {
			strike, found = parseDecimalText(pyStrip(text))
			break
		}
	}
	if !found {
		return time.Time{}, chainContract{}, false
	}
	return day, chainContract{exchange: exchange, token: token, tradingSymbol: pyStrip(row["TradingSymbol"]),
		strike: strike, optionType: optionType}, true
}

// chainNoMatchMessage is the no-match error text, the same as the other SDKs'.
func chainNoMatchMessage(index *rowIndex, exchange, symbol, expiry string) string {
	_, size := utf8.DecodeRuneInString(symbol)
	first := symbol[:size]
	var similar []string
	for _, name := range index.optionSymbols(exchange) {
		if first != "" && strings.HasPrefix(name, first) {
			similar = append(similar, name)
		}
	}
	slices.Sort(similar)
	quoted := jsonText(first)
	hint := "; no option symbol of " + exchange + " starts with " + quoted
	if len(similar) > 0 {
		hint = "; option symbols of " + exchange + " starting with " + quoted + ": " +
			strings.Join(similar[:min(len(similar), chainSimilarLimit)], ", ")
	}
	if exchange == "BFO" && symbol != "BSXOPT" {
		hint += "; on BFO the SENSEX options are filed under Symbol BSXOPT"
	}
	return "no option contracts for symbol " + jsonText(symbol) + " on " + exchange + " expiring " + expiry + hint
}

// jsonText is s as a JSON string.
func jsonText(s string) string {
	var b strings.Builder
	writeJSONValue(&b, s)
	return b.String()
}
