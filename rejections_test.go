package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
)

// The price-band refusals (contract section 4.2.2): RejectionKind names a refusal text, and a Not_Ok answer
// to PlaceOrder, PlaceMultiOrder, ModifyOrder or ExitSNOOrder whose emsg holds a price-band marker is a
// *PriceBandError, which is also an *OrderRejectedError.

const (
	lppNSE = "17070: The Price is out of the current LPP range."
	lppBSE = "SELL ORDER PRICE [0.10000000] IS BEYOND LPP LIMIT: [36.00000000]"
)

// notOkReply is a Not_Ok answer with emsg (a synthetic text without quotes or backslashes).
func notOkReply(emsg string) orderReply {
	return ok(`{"stat":"Not_Ok","emsg":"` + emsg + `"}`)
}

func TestRejectionKindEmpty(t *testing.T) {
	for _, text := range []string{"", " ", "Invalid Oi"} {
		if got := RejectionKind(text); got != "" {
			t.Errorf("RejectionKind(%q) = %q, want the empty string", text, got)
		}
	}
	if got := RejectionKind(lppNSE); got != "price_band" {
		t.Errorf("RejectionKind(NSE LPP text) = %q, want price_band", got)
	}
}

// Letter case folds for ASCII letters only: a non-ASCII look-alike of a marker letter is not that letter.
func TestRejectionKindFoldsAsciiLetterCaseOnly(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"beyond lpp limit", "price_band"},
		{"Beyond Circuit Limits", "price_band"},
		{"bEyOnD LpP LiMiT", "price_band"},
		{"lpp range", "price_band"},
		{"BEYOND LPP LıMıT", ""},                                   // dotless i
		{"CHECK CIRCUIT LİMIT", ""},                                // dotted capital I
		{"BEYOND CIRCUIT LIMITſ", ""},                              // long s in place of the final S
		{string(rune(0x212a)) + " BEYOND LPP LIMIT", "price_band"}, // the marker follows a Kelvin sign: still found
	} {
		if got := RejectionKind(tc.text); got != tc.want {
			t.Errorf("RejectionKind(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestPriceBandErrorAs(t *testing.T) {
	var err error = &PriceBandError{OrderRejectedError{APIError{Endpoint: "PlaceOrder", Emsg: "e"}}}
	for _, wrapped := range []error{err, fmt.Errorf("context: %w", err)} {
		var band *PriceBandError
		if !errors.As(wrapped, &band) || band == nil || band.Emsg != "e" {
			t.Errorf("errors.As(*PriceBandError) failed on %T", wrapped)
		}
		var rejected *OrderRejectedError
		if !errors.As(wrapped, &rejected) || rejected == nil || rejected.Emsg != "e" || rejected.Endpoint != "PlaceOrder" {
			t.Errorf("errors.As(*OrderRejectedError) failed on %T", wrapped)
		}
		var api *APIError
		if !errors.As(wrapped, &api) || api == nil || api.Emsg != "e" {
			t.Errorf("errors.As(*APIError) failed on %T", wrapped)
		}
		var base *TradeSmartError
		if !errors.As(wrapped, &base) || base == nil {
			t.Errorf("errors.As(*TradeSmartError) failed on %T", wrapped)
		}
	}
	// The other way round: a plain rejection is not a price-band refusal.
	var band *PriceBandError
	if errors.As(&OrderRejectedError{}, &band) {
		t.Error("an *OrderRejectedError matched *PriceBandError")
	}
}

func TestPlaceOrderLPPRaisesPriceBand(t *testing.T) {
	for _, text := range []string{lppNSE, lppBSE} {
		c, s, _ := orderClient(t, notOkReply(text))
		_, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("2000.05")))
		var band *PriceBandError
		if !errors.As(err, &band) {
			t.Fatalf("err = %v (%T), want *PriceBandError", err, err)
		}
		var rejected *OrderRejectedError
		if !errors.As(err, &rejected) {
			t.Fatalf("err = %v (%T), want it to match *OrderRejectedError too", err, err)
		}
		if band.Emsg != text || band.Endpoint != "PlaceOrder" || band.HTTPStatus == nil || *band.HTTPStatus != 200 ||
			band.Raw == nil {
			t.Errorf("fields lost: %+v", band.APIError)
		}
		if want := "PlaceOrder failed: " + text; band.Error() != want {
			t.Errorf("Error() = %q, want %q", band.Error(), want)
		}
		sentBody(t, s) // exactly one request, never retried
	}
}

func TestModifyAndExitLPPRaisePriceBand(t *testing.T) {
	ctx := context.Background()
	modify := ModifyOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 1, Price: PriceText("1"),
		OrderType: OrderTypeLimit, Product: ProductCNC}
	calls := map[string]func(c *TradeSmart) error{
		"ModifyOrder": func(c *TradeSmart) error { _, err := c.ModifyOrder(ctx, "26111000000001", modify); return err },
		"ExitSNOOrder": func(c *TradeSmart) error {
			_, err := c.ExitOrder(ctx, "26111000000006", ProductCO)
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			c, s, _ := orderClient(t, notOkReply(lppNSE))
			err := call(c)
			var band *PriceBandError
			if !errors.As(err, &band) || band.Endpoint != name {
				t.Fatalf("err = %v (%T), want *PriceBandError on %s", err, err, name)
			}
			sentBody(t, s)
		})
	}
}

func TestPlaceMultiOrderLPPRaisesPriceBandThroughRequest(t *testing.T) {
	c, s, _ := orderClient(t, notOkReply(lppNSE))
	_, err := c.Request(context.Background(), "placemultiorder", map[string]any{"a": "b"}, nil)
	var band *PriceBandError
	if !errors.As(err, &band) || band.Endpoint != "PlaceMultiOrder" {
		t.Fatalf("err = %v (%T), want *PriceBandError on PlaceMultiOrder", err, err)
	}
	sentBody(t, s)
}

func TestPriceBandOnAnHTTP500NotOkIsStillPriceBand(t *testing.T) {
	c, s, _ := orderClient(t, orderReply{status: http.StatusInternalServerError,
		body: `{"stat":"Not_Ok","emsg":"` + lppNSE + `"}`})
	_, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("2000.05")))
	var band *PriceBandError
	if !errors.As(err, &band) || band.HTTPStatus == nil || *band.HTTPStatus != 500 {
		t.Fatalf("err = %v (%T), want *PriceBandError with status 500", err, err)
	}
	sentBody(t, s)
}

func TestCancelOrderLPPStaysRejected(t *testing.T) {
	c, s, _ := orderClient(t, notOkReply(lppNSE))
	_, err := c.CancelOrder(context.Background(), "26111000000005")
	assertPlainRejection(t, err)
	sentBody(t, s)
}

func TestGttAndOcoLPPStayRejected(t *testing.T) {
	ctx := context.Background()
	c, _, _ := orderClient(t, notOkReply(lppNSE))
	_, err := c.PlaceGtt(ctx, testGtt())
	assertPlainRejection(t, err)
	_, err = c.PlaceOco(ctx, testOco())
	assertPlainRejection(t, err)
}

func TestAnotherRefusalStaysRejected(t *testing.T) {
	c, _, _ := orderClient(t, notOkReply("RMS: margin exceeds"))
	_, err := c.PlaceOrder(context.Background(), limitBuy(PriceText("2000.05")))
	assertPlainRejection(t, err)
}

// assertPlainRejection fails unless err is exactly an *OrderRejectedError (not the price-band subtype).
func assertPlainRejection(t *testing.T, err error) {
	t.Helper()
	if _, exact := err.(*OrderRejectedError); !exact { //nolint:errorlint // the exact dynamic type is the point
		t.Fatalf("err = %v (%T), want exactly *OrderRejectedError", err, err)
	}
	var band *PriceBandError
	if errors.As(err, &band) {
		t.Fatalf("err = %v matches *PriceBandError", err)
	}
}
