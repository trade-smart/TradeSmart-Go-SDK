package tradesmart

import (
	"errors"
	"testing"
)

func TestRequestNamesNeverRetryNamesAreStateChanging(t *testing.T) {
	for _, name := range []string{
		"PlaceOrder", "PlaceMultiOrder", "ModifyOrder", "CancelOrder", "ExitSNOOrder", "GenAcsTok",
		"PlaceGTTOrder", "ModifyGTTOrder", "CancelGTTOrder", "PlaceOCOOrder", "ModifyOCOOrder", "CancelOCOOrder",
		"PlaceIceBergOrder", "ModifyIceBergOrder", "CancelIceBergOrder",
	} {
		got, err := canonicalRequestName(name)
		if err != nil || got.Endpoint != name || !got.StateChanging {
			t.Errorf("canonicalRequestName(%q) = %+v, %v; want state-changing", name, got, err)
		}
	}
	for _, name := range []string{"GetQuotes", "GetQuotesMultiple", "TPSeries", "GetOptionChain", "Limits", "OrderBook"} {
		got, err := canonicalRequestName(name)
		if err != nil || got.StateChanging {
			t.Errorf("canonicalRequestName(%q) = %+v, %v; want a read", name, got, err)
		}
	}
}

func TestRequestNamesStripPythonWhitespaceThenSlashes(t *testing.T) {
	got, err := canonicalRequestName("\xc2\xa0\t/placeorder//\n")
	if err != nil || got.Endpoint != "PlaceOrder" || got.RateGroup != rateGroupOrders {
		t.Errorf("got %+v, %v; want PlaceOrder in the orders group", got, err)
	}
	// Whitespace inside the slashes is not trimmed again.
	if _, err := canonicalRequestName("/ PlaceOrder/"); err == nil {
		t.Error("a space after the slash was accepted")
	}
}

func TestRequestNamesRefusalNamesNoInput(t *testing.T) {
	for _, name := range []string{"Place.Order", "secret-token-123", "", "Pl\xc3\xa4ce", "bad\xff"} {
		_, err := canonicalRequestName(name)
		var ce *ConfigurationError
		if !errors.As(err, &ce) {
			t.Errorf("%q: err = %v, want *ConfigurationError", name, err)
			continue
		}
		if name != "" {
			assertNoValueInError(t, err, name)
		}
	}
}
