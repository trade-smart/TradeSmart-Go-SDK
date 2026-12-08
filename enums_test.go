package tradesmart

import "testing"

func TestEnumsParseByNameWireCodeAndAlias(t *testing.T) {
	cases := []struct {
		got, want string
	}{
		{string(ParseExchange("nse")), string(ExchangeNSE)},
		{string(ParseExchange(" NFO\t")), string(ExchangeNFO)},
		{string(ParseProduct("MIS")), string(ParseProduct("I"))},
		{string(ParseProduct("mis")), string(ProductMIS)},
		{string(ProductMIS), "I"},
		{string(ParseTransactionType("buy")), "B"},
		{string(ParseTransactionType("s")), string(TransactionTypeSell)},
		{string(ParseOrderType("SL-M")), string(OrderTypeSLM)},
		{string(ParseOrderType("slm")), "SL-MKT"},
		{string(ParseOrderType("sl-lmt")), string(OrderTypeSL)},
		{string(ParseOrderType("limit")), string(OrderTypeLimit)},
		{string(ParseGttAlertType("oco_buy")), string(GttAlertTypeOCOBuy)},
		{string(ParseGttAlertType("LTP_A_52HIGH_O")), string(GttAlertTypeHigh52WAbove)},
		{string(ParseOrderStatus("trigger_pending")), string(OrderStatusTriggerPending)},
		{string(ParseValidity("day")), string(ValidityDay)},
		{string(ParseGttValidity("gtt")), string(GttValidityGTT)},
	}
	for i, c := range cases {
		if c.got != c.want {
			t.Errorf("case %d: got %q, want %q", i, c.got, c.want)
		}
	}
}

func TestEnumsUnknownValueIsKept(t *testing.T) {
	x := ParseExchange("XYZ")
	if x != "XYZ" || x.IsKnown() {
		t.Fatalf("got %q, known %v", x, x.IsKnown())
	}
	if !ExchangeNSE.IsKnown() || !ParseProduct("cnc").IsKnown() {
		t.Fatal("a member is not known")
	}
	// A member name that is not an accepted word is unknown (OrderType SL_M accepts SL-M and SLM only).
	if ParseOrderType("SL_M").IsKnown() {
		t.Fatal("SL_M is not an accepted word")
	}
	// Product.BO's wire code B is a Product member, not a TransactionType alias mix-up.
	if ParseProduct("b") != ProductBO {
		t.Fatal("product B")
	}
}
