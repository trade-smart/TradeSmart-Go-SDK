package tradesmart

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// TestConformanceContractSelection runs every case of contract_selection.json (contract section 10.4): the
// option row of a trading symbol and the future its Black-76 price is taken from. Exact comparison: strings,
// the strike and tick size as decimal text with their trailing zeros, the lot size, booleans and dates
// (00:00 IST). {"error": "ValueError"} wants an error wrapping greeks.ErrInvalidInput.
func TestConformanceContractSelection(t *testing.T) {
	const file = "contract_selection.json"
	vectors := loadVectors(t, file)
	if len(vectors.Cases) != 66 {
		t.Fatalf("%s has %d cases, want 66 (a case was added or removed: check this test)", file, len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, file, tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			rowsValue, _ := input.Get("rows")
			rows := vectorRows(t, rowsValue)
			switch function := vectorString(t, input, "function"); function {
			case "find_option":
				got, err := findOption(rows, vectorString(t, input, "tradingsymbol"))
				if checkGreeksError(t, err, expected) {
					return
				}
				checkOptionContract(t, got, expected)
			case "select_future":
				option := vectorOptionContract(t, input)
				got, err := selectFuture(rows, option)
				if checkGreeksError(t, err, expected) {
					return
				}
				checkUnderlyingFuture(t, got, expected)
			default:
				t.Fatalf("unknown function %q", function)
			}
		})
	}
}

// vectorDate reads a YYYY-MM-DD date as 00:00 IST that day.
func vectorDate(t *testing.T, o *RawObject, key string) time.Time {
	t.Helper()
	day, err := time.Parse(time.DateOnly, vectorString(t, o, key))
	if err != nil {
		t.Fatalf("vector field %s: %v", key, err)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, IST)
}

// vectorOptionContract reads a select_future case's option {exchange, tradingsymbol, symbol, expiry}.
func vectorOptionContract(t *testing.T, input *RawObject) optionContract {
	t.Helper()
	value, _ := input.Get("option")
	obj, ok := value.(*RawObject)
	if !ok {
		t.Fatalf("option is %T, want an object", value)
	}
	return optionContract{
		Exchange:      vectorString(t, obj, "exchange"),
		Tradingsymbol: vectorString(t, obj, "tradingsymbol"),
		Symbol:        vectorString(t, obj, "symbol"),
		Expiry:        vectorDate(t, obj, "expiry"),
	}
}

// checkDate compares a date with a vector's YYYY-MM-DD: the same day, at 00:00 IST.
func checkDate(t *testing.T, what string, got time.Time, expected *RawObject) {
	t.Helper()
	want := vectorDate(t, expected, "expiry")
	if !got.Equal(want) || got.Location() != IST {
		t.Errorf("%s = %s, want %s", what, got.Format(time.RFC3339), want.Format(time.RFC3339))
	}
}

// checkOptionContract compares a found option with the expected object, key by key.
func checkOptionContract(t *testing.T, got optionContract, expected *RawObject) {
	t.Helper()
	keys := slices.Sorted(slices.Values(expected.Keys()))
	want := []string{"exchange", "expiry", "lot_size", "option_type", "strike", "symbol", "tick_size", "token", "tradingsymbol"}
	if !slices.Equal(keys, want) {
		t.Fatalf("expected keys %q, want %q", keys, want)
	}
	for key, value := range map[string]string{
		"exchange": got.Exchange, "option_type": got.OptionType, "symbol": got.Symbol, "token": got.Token,
		"tradingsymbol": got.Tradingsymbol, "strike": plainDecimal(got.Strike),
	} {
		if w := vectorString(t, expected, key); value != w {
			t.Errorf("%s = %q, want %q", key, value, w)
		}
	}
	checkDate(t, "expiry", got.Expiry, expected)
	tick, _ := expected.Get("tick_size")
	switch {
	case tick == nil && got.TickSize != nil:
		t.Errorf("tick_size = %s, want null", plainDecimal(*got.TickSize))
	case tick != nil && (got.TickSize == nil || plainDecimal(*got.TickSize) != tick):
		t.Errorf("tick_size = %s, want %v", decimalText(got.TickSize), tick)
	}
	lot, _ := expected.Get("lot_size")
	switch {
	case lot == nil && got.LotSize != nil:
		t.Errorf("lot_size = %d, want null", *got.LotSize)
	case lot != nil:
		n, ok := lot.(json.Number)
		if !ok {
			t.Fatalf("lot_size is %T, want a number", lot)
		}
		if got.LotSize == nil || strconv.FormatInt(*got.LotSize, 10) != n.String() {
			t.Errorf("lot_size = %v, want %s", got.LotSize, n)
		}
	}
}

// checkUnderlyingFuture compares a selected future with the expected object, key by key.
func checkUnderlyingFuture(t *testing.T, got underlyingFuture, expected *RawObject) {
	t.Helper()
	keys := slices.Sorted(slices.Values(expected.Keys()))
	if want := []string{"expiry", "same_expiry", "token", "tradingsymbol"}; !slices.Equal(keys, want) {
		t.Fatalf("expected keys %q, want %q", keys, want)
	}
	if w := vectorString(t, expected, "tradingsymbol"); got.Tradingsymbol != w {
		t.Errorf("tradingsymbol = %q, want %q", got.Tradingsymbol, w)
	}
	if w := vectorString(t, expected, "token"); got.Token != w {
		t.Errorf("token = %q, want %q", got.Token, w)
	}
	checkDate(t, "expiry", got.Expiry, expected)
	if same, _ := expected.Get("same_expiry"); got.SameExpiry != (same == true) {
		t.Errorf("same_expiry = %v, want %v", got.SameExpiry, same)
	}
}

// TestOptionContractErrorsCarryNoTradingSymbol checks the refusals wrap greeks.ErrInvalidInput and never
// name the trading symbol, a token or a cell value; the not-found future names the Symbols it tried.
func TestOptionContractErrorsCarryNoTradingSymbol(t *testing.T) {
	row := func(edit func(map[string]string)) []map[string]string {
		r := map[string]string{
			"Exchange": "NFO", "Expiry": "26-NOV-2026", "Instrument": "OPTIDX", "LotSize": "65", "OptionType": "CE",
			"StrikePrice": "24000", "Symbol": "SYNTH", "TickSize": "0.05", "Token": "tok-1", "TradingSymbol": "SYNTHOPT1",
		}
		edit(r)
		return []map[string]string{r}
	}
	cases := map[string]struct {
		rows []map[string]string
		want string
	}{
		"not found":    {row(func(r map[string]string) { r["TradingSymbol"] = "OTHER" }), "option contract not found in the script master"},
		"option type":  {row(func(r map[string]string) { r["OptionType"] = "XX" }), "malformed instrument row for the option: OptionType is not CE or PE"},
		"expiry":       {row(func(r map[string]string) { r["Expiry"] = "soon" }), "malformed instrument row for the option: unparseable Expiry"},
		"strike":       {row(func(r map[string]string) { r["StrikePrice"] = "12abc" }), "malformed instrument row for the option: invalid StrikePrice"},
		"lot size":     {row(func(r map[string]string) { r["LotSize"] = "9e30" }), "malformed instrument row for the option: invalid LotSize"},
		"no strike":    {row(func(r map[string]string) { delete(r, "StrikePrice") }), "malformed instrument row for the option: missing StrikePrice (or Strike)"},
		"blank symbol": {row(func(r map[string]string) { r["Symbol"] = " " }), "malformed instrument row for the option: missing Symbol"},
	}
	for name, c := range cases {
		_, err := findOption(c.rows, " synthopt1 ")
		if !errors.Is(err, greeks.ErrInvalidInput) {
			t.Fatalf("%s: error %v, want one wrapping greeks.ErrInvalidInput", name, err)
		}
		if want := "greeks: invalid input: " + c.want; err.Error() != want {
			t.Errorf("%s: error %q, want %q", name, err, want)
		}
	}
	if _, err := findOption(nil, "  "); err == nil || err.Error() != "greeks: invalid input: tradingsymbol is required" {
		t.Errorf("blank symbol: error %v", err)
	}
	option := optionContract{Exchange: "BFO", Tradingsymbol: "SYNTHOPT1", Symbol: " synthopt ", Expiry: time.Date(2026, 11, 26, 0, 0, 0, 0, IST)}
	_, err := selectFuture(nil, option)
	if want := "greeks: invalid input: no underlying future found for symbol SYNTHOPT (tried SYNTHOPT, SYNTHFUT)"; err == nil || err.Error() != want {
		t.Errorf("no future: error %v, want %q", err, want)
	}
	option.Symbol = ""
	_, err = selectFuture(nil, option)
	if want := "greeks: invalid input: the option has a blank Symbol; cannot find its future"; err == nil || err.Error() != want {
		t.Errorf("blank Symbol: error %v, want %q", err, want)
	}
}

// TestFutureSymbols checks the OPT -> FUT fallback needs a non-empty stem.
func TestFutureSymbols(t *testing.T) {
	for symbol, want := range map[string][]string{
		" bsxopt ": {"BSXOPT", "BSXFUT"},
		"OPT":      {"OPT"},
		"NIFTY":    {"NIFTY"},
		"":         {""},
	} {
		if got := futureSymbols(symbol); !slices.Equal(got, want) {
			t.Errorf("futureSymbols(%q) = %q, want %q", symbol, got, want)
		}
	}
}
