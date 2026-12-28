//go:build live

package live

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

// These tests need no server and run with or without the opt-in.

func TestOptInRefusesUnlessExactlyOne(t *testing.T) {
	for _, value := range []string{"", "0", "true", "yes", " 1", "1 "} {
		env := func(string) string { return value }
		if reason := optInRefusal(env); !strings.Contains(reason, optInVariable) {
			t.Errorf("%s=%q: refusal %q, want one naming the variable", optInVariable, value, reason)
		}
	}
	if reason := optInRefusal(func(name string) string {
		if name == optInVariable {
			return "1"
		}
		return ""
	}); reason != "" {
		t.Errorf("opted in: refusal %q, want none", reason)
	}
}

func TestLockRefusesASecondRunUntilReleased(t *testing.T) {
	dir := t.TempDir()
	release, err := takeLock(dir)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	if _, err := takeLock(dir); err == nil || !strings.Contains(err.Error(), "another live run") {
		t.Fatalf("second lock while held: %v, want the refusal", err)
	}
	release()
	if _, err := os.Stat(filepath.Join(dir, lockFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock file after release: %v, want gone", err)
	}
	again, err := takeLock(dir)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	again()
}

func TestLockReportsAFolderThatCannotHoldIt(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent")
	if _, err := takeLock(missing); err == nil || strings.Contains(err.Error(), "another live run") {
		t.Fatalf("lock in a missing folder: %v, want a plain failure", err)
	}
}

func TestShapeKeepsTypesAndReducesAccountIDs(t *testing.T) {
	uid, actid, other := "SYNTH01", "synth01", "SYNTH99"
	price := decimal.RequireFromString("101.10")
	details := tradesmart.UserDetails{UserID: &uid, AccountID: &actid, Uname: &other}
	shape, ok := shapeOf(details, []string{"SYNTH01"}).(map[string]any)
	if !ok {
		t.Fatalf("shape of a struct: %T", shapeOf(details, nil))
	}
	if shape["UserID_matches"] != true || shape["AccountID_matches"] != true {
		t.Errorf("own ids: %v", shape)
	}
	if _, present := shape["UserID"]; present {
		t.Errorf("the id field itself is in the shape: %v", shape)
	}
	if shape["Uname"] != "string" || shape["Email"] != "null" {
		t.Errorf("field shapes: %v", shape)
	}
	if _, present := shape["Raw"]; present {
		t.Errorf("Raw is in the shape: %v", shape)
	}
	row := map[string]any{"client_id": "SYNTH99", "uid": "SYNTH01", "lp": price, "at": time.Unix(0, 0),
		"n": 3, "ok": true, "list": []int{1, 2}, "none": []string{}}
	got := shapeOf(row, []string{"SYNTH01"}).(map[string]any)
	want := map[string]any{"client_id_matches": false, "uid_matches": true, "lp": "decimal", "at": "time",
		"n": "number", "ok": "boolean"}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s: %v, want %v", key, got[key], value)
		}
	}
	if list := got["list"].([]any); list[0] != "length 2" || list[1] != "number" {
		t.Errorf("list shape: %v", list)
	}
	if none := got["none"].([]any); none[0] != "empty" {
		t.Errorf("empty list shape: %v", none)
	}
	text, _ := json.Marshal(got)
	for _, value := range []string{"SYNTH01", "SYNTH99", "101.1"} {
		if strings.Contains(string(text), value) {
			t.Errorf("a value reached the shape: %s", text)
		}
	}
}

func TestRecordReducesIDsAndWritesOneLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), resultsFolderName)
	line := recordLine(time.Unix(0, 0), "TestX", map[string]any{"actid": "SYNTH01", "count": 2, "test": "spoof"},
		[]string{"synth01"})
	if line["actid_matches"] != true || line["test"] != "TestX" {
		t.Fatalf("record: %v", line)
	}
	if _, present := line["actid"]; present {
		t.Fatalf("the id itself is in the record: %v", line)
	}
	for range 2 {
		if err := appendRecord(dir, line); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	f, err := os.Open(filepath.Join(dir, resultsFileName))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = f.Close() }()
	lines := 0
	for scanner := bufio.NewScanner(f); scanner.Scan(); lines++ {
		if strings.Contains(scanner.Text(), "SYNTH01") {
			t.Errorf("the id reached the file: %s", scanner.Text())
		}
	}
	if lines != 2 {
		t.Errorf("lines: %d, want 2", lines)
	}
}

func TestResultsFolderIsBesideGoMod(t *testing.T) {
	folder, err := resultsFolder()
	if err != nil {
		t.Fatalf("results folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(folder), "go.mod")); err != nil ||
		filepath.Base(folder) != ".live-results" {
		t.Fatalf("results folder %s: not .live-results beside go.mod (%v)", folder, err)
	}
}

func TestNseEquityNeedsTheExactSymbolAndAToken(t *testing.T) {
	s := func(v string) *string { return &v }
	matches := []tradesmart.ScripMatch{
		{Exchange: s("BSE"), Tradingsymbol: s("INFY-EQ"), Token: s("1")},
		{Exchange: s("NSE"), Tradingsymbol: s("INFY-BE"), Token: s("2")},
		{Exchange: s("NSE"), Tradingsymbol: s("INFY-EQ")},
		{Exchange: s("NSE"), Tradingsymbol: s("INFY-EQ"), Token: s("4")},
	}
	got, ok := nseEquity(matches, "INFY")
	if !ok || *got.Token != "4" {
		t.Fatalf("nseEquity: %v %v, want token 4", got.Token, ok)
	}
	if _, ok := nseEquity(matches[:3], "INFY"); ok {
		t.Fatal("nseEquity found a match without a token")
	}
}

func TestNiftyLookupsPickTheNearestExpiry(t *testing.T) {
	row := func(instrument, expiry, strike, symbol string) map[string]string {
		optionType := ""
		if instrument == "OPTIDX" {
			optionType = symbol[len(symbol)-1:] + "E" // D24C -> CE, D24P -> PE
		}
		return map[string]string{"Instrument": instrument, "Symbol": "NIFTY", "Expiry": expiry,
			"StrikePrice": strike, "OptionType": optionType, "TradingSymbol": symbol, "Token": "t-" + symbol}
	}
	rows := []map[string]string{
		row("OPTIDX", "26-NOV-2026", "24000", "OLDC"),
		row("OPTIDX", "31-dec-2026", "23000", "D23C"),
		row("OPTIDX", "31-DEC-2026", "24000", "A24P"),
		row("OPTIDX", "31-DEC-2026", "24000", "D24C"),
		row("OPTIDX", "31-DEC-2026", "25000", "D25C"),
		row("OPTIDX", "28-JAN-2027", "24500", "J245C"),
		row("OPTIDX", "bad", "24000", "BADC"),
		row("FUTIDX", "26-NOV-2026", "0", "FUTNOV"),
		row("FUTIDX", "31-DEC-2026", "0", "FUTDEC"),
		row("FUTIDX", "28-JAN-2027", "0", "FUTJAN"),
		{"Instrument": "OPTIDX", "Symbol": "BANKNIFTY", "Expiry": "02-DEC-2026", "StrikePrice": "1",
			"OptionType": "CE", "TradingSymbol": "BN", "Token": "t-BN"},
	}
	today := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	// (no reference price: the middle strike of the nearest expiry's calls; the put A24P is never chosen)
	option, ok := niftyOption(rows, today)
	if !ok || cell(option.row, "TradingSymbol") != "D24C" || !option.strike.Equal(decimal.NewFromInt(24000)) {
		t.Errorf("niftyOption: %v %v, want D24C at 24000", option.row, ok)
	}
	future, ok := niftyFuture(rows, today)
	if !ok || cell(future.row, "TradingSymbol") != "FUTDEC" {
		t.Errorf("niftyFuture: %v %v, want FUTDEC", future.row, ok)
	}
	if _, ok := niftyOption(rows, time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)); ok {
		t.Error("niftyOption found an expired series")
	}
}

func TestNoContractAndNoLoginAreSkipsOnly(t *testing.T) {
	if !isNoContract(errors.New(noContractPrefix + `"NIFTY" on NFO expiring 2026-12-31`)) {
		t.Error("the no-contract refusal is not a skip")
	}
	if isNoContract(errors.New("count must be from 1 to 50")) || isNoContract(nil) {
		t.Error("another error is a skip")
	}
	if !isNoLogin(&tradesmart.AuthenticationError{}) {
		t.Error("an expired login is not a skip")
	}
	if !isNoLogin(&tradesmart.ConfigurationError{TradeSmartError: tradesmart.TradeSmartError{
		Message: "No access token: TRADESMART_ACCESS_TOKEN is not set and ...",
	}}) {
		t.Error("no token for a known client id is not a skip")
	}
	if isNoLogin(errors.New("No access token")) || isNoLogin(&tradesmart.NetworkError{}) {
		t.Error("another error is a skip")
	}
	// No client id and no saved login at all: an opted-in run is attended, so it fails clearly.
	if isNoLogin(&tradesmart.ConfigurationError{TradeSmartError: tradesmart.TradeSmartError{
		Message: "TRADESMART_CLIENT_ID is not set and there is no saved login at ...",
	}}) {
		t.Error("a run with no client id and no saved login is a skip, want a failure")
	}
}

func TestTicksCountOnlyLiveUpdates(t *testing.T) {
	exchange, token, other := "NSE", "11", "12"
	touch := &touchlineTicks{keys: []string{"NSE|11"}}
	touch.observe(&tradesmart.TouchlineAck{Exchange: &exchange, Token: &token})
	touch.observe(&tradesmart.TouchlineFeed{Exchange: &exchange, Token: &other})
	if !touch.observe(&tradesmart.TouchlineFeed{Exchange: &exchange, Token: &token}) || touch.ticks() != 1 {
		t.Errorf("touchline ticks: %d, want 1", touch.ticks())
	}
	price := decimal.NewFromInt(5)
	t1, t2 := time.Unix(1, 0), time.Unix(2, 0)
	chain := &chainTicks{}
	chain.observe(&analytics.ChainRow{Token: "a"})
	chain.observe(&analytics.ChainRow{Token: "a", LastPrice: &price, UpdatedAt: &t1})
	chain.observe(&analytics.ChainRow{Token: "a", LastPrice: &price, UpdatedAt: &t1})
	if !chain.observe(&analytics.ChainRow{Token: "a", LastPrice: &price, UpdatedAt: &t2}) || chain.ticks() != 1 {
		t.Errorf("chain ticks: %d, want 1", chain.ticks())
	}
}

func TestCapacityKeysAreUniqueNearestFirstAndMixed(t *testing.T) {
	now := time.Date(2026, 12, 28, 11, 0, 0, 0, ist)
	nse := []map[string]string{{"Token": "1", "TradingSymbol": "A-EQ"}, {"Token": "2", "TradingSymbol": "B-BE"},
		{"Token": "", "TradingSymbol": "C-EQ"}, {"Token": "1", "TradingSymbol": "A-EQ"}}
	nfo := []map[string]string{
		{"Token": "14", "Instrument": "OPTIDX", "Expiry": "26-JAN-2027"},
		{"Token": "13", "Instrument": "OPTIDX", "Expiry": "29-DEC-2026"},
		{"Token": "12", "Instrument": "FUTIDX", "Expiry": "29-DEC-2026"},
		{"Token": "15", "Instrument": "OPTIDX", "Expiry": "24-DEC-2026"}, // expired
		{"Token": "16", "Instrument": "OPTIDX", "Expiry": "soon"},
	}
	got := capacityKeys(nse, nfo, now, 3)
	if want := []string{"NFO|12", "NFO|13", "NSE|1"}; !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("keys %v, want %v in some order", got, want)
	}
	if again := capacityKeys(nse, nfo, now, 3); !slices.Equal(got, again) {
		t.Errorf("the order changes from run to run: %v and %v", got, again)
	}
	if got := capacityKeys(nse, nfo, now, 10); len(got) != 4 {
		t.Errorf("%d keys, want the 4 there are", len(got))
	}
}

// capacityOrder is 5,000 keys, as the capacity test sends them.
func capacityOrder() []string {
	order := make([]string, 5000)
	for i := range order {
		order[i] = "NSE|" + strconv.Itoa(i)
	}
	return order
}

func TestAckProblem(t *testing.T) {
	order := capacityOrder()
	for name, tc := range map[string]struct {
		acked func(i int) bool
		want  string
	}{
		"everything":         {func(int) bool { return true }, ""},
		"a few lost replies": {func(i int) bool { return i%500 != 0 }, ""},
		"one message of 100": {func(i int) bool { return i < 4900 }, "100 of 5000 not acknowledged, first at position 4901"},
		"a limit of 1,000":   {func(i int) bool { return i < 1000 }, "4000 of 5000 not acknowledged, first at position 1001"},
	} {
		acked := map[string]bool{}
		for i, key := range order {
			if tc.acked(i) {
				acked[key] = true
			}
		}
		if got := ackProblem(order, acked); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func TestPriceProblems(t *testing.T) {
	order := capacityOrder()
	for name, tc := range map[string]struct {
		priced func(i int) bool
		want   string
	}{
		"everything":                {func(int) bool { return true }, ""},
		"half of them quiet":        {func(i int) bool { return i%2 == 0 }, ""},
		"an uneven mix":             {func(i int) bool { return i%2 == 0 || i%250 < 60 && i < 2500 }, ""},
		"only the first 1,000":      {func(i int) bool { return i < 1000 }, "instruments 1001-1250: 0 sent a price"},
		"only the first 4,500":      {func(i int) bool { return i < 4500 }, "instruments 4501-4750: 0 sent a price"},
		"only the first 4,750":      {func(i int) bool { return i < 4750 }, "instruments 4751-5000: 0 sent a price"},
		"4,750, and half are quiet": {func(i int) bool { return i < 4750 && i%2 == 0 }, "instruments 4751-5000: 0 sent a price"},
		"a few stray prices":        {func(i int) bool { return i%500 == 0 }, "only 10 of 5000 sent a price: too few to judge"},
	} {
		prices := map[string]int{}
		for i, key := range order {
			if tc.priced(i) {
				prices[key] = 1
			}
		}
		got := strings.Join(priceProblems(order, prices), "; ")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// The replay is sorted: quiet options come first and busy equities last, so its blocks are judged against
// what the same instruments did before.
func TestReplayProblems(t *testing.T) {
	var order []string
	before := map[string]int{}
	for i := range 5000 {
		key := fmt.Sprintf("NFO|%04d", i)
		switch {
		case i >= 3000:
			key = fmt.Sprintf("NSE|%04d", i)
			before[key] = 20
		case i%10 == 0:
			before[key] = 5
		case i%3 == 0:
			before[key] = 1 // may well stay quiet the next time
		}
		order = append(order, key)
	}
	for name, tc := range map[string]struct {
		again func(i int) bool
		want  string
	}{
		"everything":               {func(int) bool { return true }, ""},
		"quiet ones stay quiet":    {func(i int) bool { return before[order[i]] >= 3 }, ""},
		"some busy ones pause":     {func(i int) bool { return before[order[i]] >= 3 && i%5 != 0 || i < 3000 }, ""},
		"the last 500 are cut":     {func(i int) bool { return i < 4500 }, "0 of 100 busy instruments"},
		"the last 200 are cut":     {func(i int) bool { return i < 4800 }, "0 of 100 busy instruments"},
		"the first 1,000 only":     {func(i int) bool { return i < 1000 }, "0 of 100 busy instruments"},
		"nothing after the replay": {func(int) bool { return false }, "0 of 100 busy instruments"},
	} {
		after := map[string]int{}
		for i, key := range order {
			if tc.again(i) {
				after[key] = 1
			}
		}
		got := strings.Join(replayProblems(order, before, after), "; ")
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if got := replayProblems(order, map[string]int{order[0]: 9}, before); len(got) != 1 ||
		!strings.Contains(got[0], "too few to judge") {
		t.Errorf("one busy instrument: %q", got)
	}
}

func TestDerivativeLookupsTryTheSymbolsInOrder(t *testing.T) {
	row := func(instrument, symbol, expiry, strike, optionType, tradingsymbol string) map[string]string {
		return map[string]string{"Instrument": instrument, "Symbol": symbol, "Expiry": expiry,
			"StrikePrice": strike, "OptionType": optionType, "TradingSymbol": tradingsymbol, "Token": "t-" + tradingsymbol}
	}
	rows := []map[string]string{
		row("FUTCOM", "CRUDEOIL", "18-DEC-2026", "", "", "CRUDEDEC"),
		row("FUTCOM", "CRUDEOIL", "19-JAN-2027", "", "", "CRUDEJAN"),
		row("futcom", "GOLD", "05-FEB-2027", "0", "", "GOLDFEB"),
		row("OPTFUT", "GOLD", "26-JAN-2027", "130000", "CE", "GOLD130C"),
		row("OPTFUT", "GOLD", "26-JAN-2027", "131000", "CE", "GOLD131C"),
		row("OPTFUT", "GOLD", "26-JAN-2027", "131500", "PE", "A1315P"),
		row("OPTFUT", "GOLD", "26-JAN-2027", "132000", "ce", "GOLD132C"),
		row("OPTFUT", "GOLD", "26-JAN-2027", "", "CE", "GOLDNOSTRIKE"),
	}
	now := time.Date(2026, 12, 3, 15, 0, 0, 0, time.UTC)
	mcx := []string{"CRUDEOIL", "GOLD"}
	future, ok := firstFuture(rows, tradesmart.ExchangeMCX, mcx, now)
	if !ok || cell(future.row, "TradingSymbol") != "CRUDEDEC" {
		t.Errorf("firstFuture: %v %v, want CRUDEDEC (a future needs no strike)", future.row, ok)
	}
	if gold, ok := firstFuture(rows, tradesmart.ExchangeMCX, []string{"gold"}, now); !ok ||
		cell(gold.row, "TradingSymbol") != "GOLDFEB" {
		t.Errorf("firstFuture gold: %v %v, want GOLDFEB (Instrument and Symbol in any case)", gold.row, ok)
	}
	// The option is centred on the last price of the same symbol's nearest future, as the Python suite does.
	var quoted []string
	price := func(p string) func(scriptRow) *decimal.Decimal {
		return func(f scriptRow) *decimal.Decimal {
			quoted = append(quoted, cell(f.row, "TradingSymbol"))
			if p == "" {
				return nil
			}
			v := decimal.RequireFromString(p)
			return &v
		}
	}
	option, ok := firstOption(rows, tradesmart.ExchangeMCX, mcx, now, price("131600"))
	if !ok || cell(option.row, "TradingSymbol") != "GOLD132C" {
		t.Errorf("firstOption at 131600: %v %v, want GOLD132C (the call nearest the future's price)", option.row, ok)
	}
	if !slices.Equal(quoted, []string{"CRUDEDEC", "GOLDFEB"}) {
		t.Errorf("futures quoted: %v, want each symbol's nearest future in turn", quoted)
	}
	if option, ok := firstOption(rows, tradesmart.ExchangeMCX, mcx, now, price("131500")); !ok ||
		cell(option.row, "TradingSymbol") != "GOLD131C" {
		t.Errorf("firstOption at 131500: %v %v, want GOLD131C (the lower strike on a tie, never the put)",
			option.row, ok)
	}
	if option, ok := firstOption(rows, tradesmart.ExchangeMCX, mcx, now, price("")); !ok ||
		cell(option.row, "TradingSymbol") != "GOLD131C" {
		t.Errorf("firstOption without a price: %v %v, want GOLD131C (the middle call)", option.row, ok)
	}
	if _, ok := firstOption(rows, tradesmart.ExchangeMCX, []string{"SILVER"}, now, price("1")); ok {
		t.Error("firstOption found an option of a symbol that has none")
	}
}

func TestLookupsDropAContractAtItsExchangesClose(t *testing.T) {
	row := func(instrument, symbol, expiry, optionType, tradingsymbol string) map[string]string {
		return map[string]string{"Instrument": instrument, "Symbol": symbol, "Expiry": expiry,
			"StrikePrice": "100", "OptionType": optionType, "TradingSymbol": tradingsymbol, "Token": "t-" + tradingsymbol}
	}
	rows := []map[string]string{
		row("OPTIDX", "NIFTY", "03-DEC-2026", "CE", "NIFTYTODAY"),
		row("OPTIDX", "NIFTY", "10-DEC-2026", "CE", "NIFTYNEXT"),
		row("FUTIDX", "NIFTY", "03-DEC-2026", "", "NFUTTODAY"),
		row("FUTIDX", "NIFTY", "31-DEC-2026", "", "NFUTNEXT"),
		row("FUTCOM", "CRUDEOIL", "03-DEC-2026", "", "CFUTTODAY"),
		row("FUTCOM", "CRUDEOIL", "18-DEC-2026", "", "CFUTNEXT"),
	}
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 3, hour, minute, 0, 0, ist) }
	for _, tc := range []struct {
		name     string
		exchange tradesmart.Exchange
		symbol   string
		option   bool
		now      time.Time
		want     string
	}{
		{"NFO option before 15:30", tradesmart.ExchangeNFO, "NIFTY", true, at(15, 29), "NIFTYTODAY"},
		{"NFO option after 15:30", tradesmart.ExchangeNFO, "NIFTY", true, at(15, 31), "NIFTYNEXT"},
		{"NFO future at 15:30", tradesmart.ExchangeNFO, "NIFTY", false, at(15, 30), "NFUTNEXT"},
		{"NFO future after 15:30", tradesmart.ExchangeNFO, "NIFTY", false, at(15, 31), "NFUTNEXT"},
		{"MCX future at 23:29", tradesmart.ExchangeMCX, "CRUDEOIL", false, at(23, 29), "CFUTTODAY"},
		{"MCX future after 23:30", tradesmart.ExchangeMCX, "CRUDEOIL", false, at(23, 31), "CFUTNEXT"},
		{"evening in UTC", tradesmart.ExchangeNFO, "NIFTY", false, time.Date(2026, 12, 3, 10, 1, 0, 0, time.UTC),
			"NFUTNEXT"},
	} {
		var got scriptRow
		var ok bool
		if tc.option {
			got, ok = firstOption(rows, tc.exchange, []string{tc.symbol}, tc.now, func(scriptRow) *decimal.Decimal { return nil })
		} else {
			got, ok = firstFuture(rows, tc.exchange, []string{tc.symbol}, tc.now)
		}
		if !ok || cell(got.row, "TradingSymbol") != tc.want {
			t.Errorf("%s: %v %v, want %s", tc.name, got.row, ok, tc.want)
		}
	}
	if _, ok := firstFuture(rows, "XYZ", []string{"NIFTY"}, at(9, 0)); ok {
		t.Error("an exchange without a known close found a contract")
	}
}

func TestGreeksProblems(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	good := &greeks.OptionGreeks{Status: "ok", Model: "black76", YearsToExpiry: 0.05, Price: f(10), IV: f(0.2),
		UnderlyingPrice: f(100), Forward: f(100.00000001)}
	if problems := greeksProblems(good, tradesmart.ExchangeMCX); len(problems) != 0 {
		t.Errorf("a sound MCX result: %q", problems)
	}
	nfo := *good
	nfo.Model, nfo.Forward = "bsm", f(101)
	if problems := greeksProblems(&nfo, tradesmart.ExchangeNFO); len(problems) != 0 {
		t.Errorf("a sound NFO result: %q", problems)
	}
	cases := []struct {
		want  string
		spoil func(g *greeks.OptionGreeks)
	}{
		{"status", func(g *greeks.OptionGreeks) { g.Status = "fine" }},
		{"delta", func(g *greeks.OptionGreeks) { g.Delta = f(math.NaN()) }},
		{"forward is not finite", func(g *greeks.OptionGreeks) { g.Forward = f(math.Inf(1)) }},
		{"years_to_expiry", func(g *greeks.OptionGreeks) { g.YearsToExpiry = math.Inf(-1) }},
		{"model", func(g *greeks.OptionGreeks) { g.Model = "bsm" }},
		{"forward differs", func(g *greeks.OptionGreeks) { g.Forward = f(101) }},
	}
	for _, c := range cases {
		bad := *good
		c.spoil(&bad)
		problems := greeksProblems(&bad, tradesmart.ExchangeMCX)
		if len(problems) != 1 || !strings.Contains(problems[0], c.want) {
			t.Errorf("spoiled %q: problems %q, want one naming it", c.want, problems)
		}
	}
}

func TestSnapshotProblems(t *testing.T) {
	d := func(s string) decimal.Decimal { return decimal.RequireFromString(s) }
	p := func(s string) *decimal.Decimal { v := d(s); return &v }
	rows := []analytics.ChainRow{
		{Strike: d("100"), OptionType: "CE", OpenInterest: p("10"), Volume: p("5")},
		{Strike: d("100"), OptionType: "PE", OpenInterest: p("20"), Volume: p("1")},
		{Strike: d("110"), OptionType: "CE", OpenInterest: p("5")},
		{Strike: d("110"), OptionType: "PE"},
	}
	if problems := snapshotProblems(&analytics.OptionChainSnapshot{Rows: rows}); len(problems) != 0 {
		t.Errorf("a sound snapshot: %q", problems)
	}
	if problems := snapshotProblems(&analytics.OptionChainSnapshot{Missing: []string{"X"}}); len(problems) != 0 {
		t.Errorf("a snapshot of missing contracts only: %q", problems)
	}
	if problems := snapshotProblems(&analytics.OptionChainSnapshot{}); len(problems) != 1 ||
		!strings.Contains(problems[0], "no contract") {
		t.Errorf("an empty snapshot: %q, want the no-contract problem", problems)
	}
	unsorted := []analytics.ChainRow{rows[1], rows[0], rows[2], rows[3]}
	if problems := snapshotProblems(&analytics.OptionChainSnapshot{Rows: unsorted}); len(problems) != 1 ||
		!strings.Contains(problems[0], "not sorted") {
		t.Errorf("PE before CE: %q, want the sort problem", problems)
	}
	negative := []analytics.ChainRow{rows[0], {Strike: d("100"), OptionType: "PE", OpenInterest: p("-20")}}
	if problems := snapshotProblems(&analytics.OptionChainSnapshot{Rows: negative}); len(problems) == 0 ||
		!strings.Contains(problems[0], "pcr") {
		t.Errorf("a negative put-call ratio: %q, want the pcr problem", problems)
	}
}

func TestBuildupProblems(t *testing.T) {
	for _, state := range []analytics.Buildup{analytics.BuildupLongBuildup, analytics.BuildupLongUnwinding,
		analytics.BuildupNeutral, analytics.BuildupShortBuildup, analytics.BuildupShortCovering} {
		if problems := buildupProblems(&analytics.BuildupReading{State: state}); len(problems) != 0 {
			t.Errorf("state %s: %q", state, problems)
		}
	}
	if problems := buildupProblems(&analytics.BuildupReading{State: "sideways"}); len(problems) != 1 {
		t.Errorf("an unknown state: %q, want one problem", problems)
	}
}
