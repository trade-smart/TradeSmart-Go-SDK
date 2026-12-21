package tradesmart

import (
	"testing"
	"time"
)

// optionRow is one option row of a script master.
func optionRow(exchange, token, symbol, expiry, kind, strikeColumn, strike string) map[string]string {
	return map[string]string{"Exchange": exchange, "Token": token, "Symbol": symbol, "TradingSymbol": symbol + token,
		"Expiry": expiry, "Instrument": "OPTIDX", "OptionType": kind, strikeColumn: strike}
}

func TestSeriesContractsTakesTheNearestUnexpiredExpiry(t *testing.T) {
	index := buildRowIndex([]map[string]string{
		optionRow("NFO", "1", "NIFTY", "26-NOV-2026", "CE", "StrikePrice", "100"),
		optionRow("NFO", "2", "NIFTY", "03-dec-2026", "PE", "StrikePrice", "100"),
		optionRow("NFO", "3", "NIFTY", "3-Dec-2026", "CE", "StrikePrice", "100"),
		optionRow("NFO", "4", "NIFTY", "10-DEC-2026", "CE", "StrikePrice", "100"),
	})
	// Exactly at the first expiry's close it has expired.
	now := time.Date(2026, 11, 26, 15, 30, 0, 0, IST)
	series, err := seriesContracts(index, "nfo", " nifty ", nil, now)
	if err != nil {
		t.Fatal(err)
	}
	if !series.expiry.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, IST)) || len(series.contracts) != 2 {
		t.Fatalf("series %+v", series)
	}
	if series.contracts[0].optionType != "CE" || series.contracts[0].key() != "NFO|3" {
		t.Fatalf("CE before PE: %+v", series.contracts)
	}
	// One second earlier the first is still live.
	series, err = seriesContracts(index, "NFO", "NIFTY", nil, now.Add(-time.Second))
	if err != nil || series.contracts[0].token != "1" {
		t.Fatalf("series %+v, %v", series, err)
	}
}

func TestSeriesContractsSkipsUnusableRows(t *testing.T) {
	index := buildRowIndex([]map[string]string{
		optionRow("NFO", "1", "NIFTY", "bad", "CE", "StrikePrice", "100"),
		optionRow("NFO", "2", "NIFTY", "03-DEC-2026", "CE", "StrikePrice", "x"),
		optionRow("NFO", "3", "NIFTY", "03-DEC-2026", "FUT", "StrikePrice", "100"),
		optionRow("NFO", " ", "NIFTY", "03-DEC-2026", "CE", "StrikePrice", "100"),
		optionRow("NFO", "5", "NIFTY", "03-DEC-2026", "CE", "Other", "100"),
		optionRow("NFO", "6", "NIFTY", "03-DEC-2026", "pe", "StrikePrice", " 110 "),
	})
	series, err := seriesContracts(index, "NFO", "NIFTY", nil, time.Date(2026, 11, 1, 0, 0, 0, 0, IST))
	if err != nil {
		t.Fatal(err)
	}
	if len(series.contracts) != 1 || series.contracts[0].token != "6" || series.contracts[0].optionType != "PE" ||
		series.contracts[0].strike.String() != "110" {
		t.Fatalf("contracts %+v", series.contracts)
	}
}

func TestSeriesContractsReadsTheBFOStrikeColumn(t *testing.T) {
	index := buildRowIndex([]map[string]string{
		optionRow("BFO", "1", "BSXOPT", "03-DEC-2026", "CE", "Strike", "80000"),
		optionRow("BFO", "2", "BANKEX", "03-DEC-2026", "CE", "Strike", "60000"),
		optionRow("BFO", "3", "SBIN", "03-DEC-2026", "CE", "Strike", "800"),
	})
	now := time.Date(2026, 11, 1, 0, 0, 0, 0, IST)
	series, err := seriesContracts(index, "BFO", "BSXOPT", nil, now)
	if err != nil || len(series.contracts) != 1 || series.contracts[0].strike.String() != "80000" {
		t.Fatalf("series %+v, %v", series, err)
	}
}

func TestExpiryInstantRefusesAnUnknownExchange(t *testing.T) {
	if _, err := optionHasExpired("NSE", time.Date(2026, 12, 3, 0, 0, 0, 0, IST), nil, time.Now()); err == nil {
		t.Fatal("NSE without an expiry time")
	}
}
