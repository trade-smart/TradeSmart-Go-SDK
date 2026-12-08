package tradesmart

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// vectorArgs reads a vector's arguments as the Go parameters they map to. An argument Go cannot express is
// a pinned skip, so reaching one here fails the test.
type vectorArgs struct {
	t *testing.T
	o *RawObject
}

func newVectorArgs(t *testing.T, v any) vectorArgs {
	t.Helper()
	o, ok := v.(*RawObject)
	if !ok {
		t.Fatalf("arguments are %T, want an object", v)
	}
	return vectorArgs{t: t, o: o}
}

func (a vectorArgs) has(key string) bool {
	v, ok := a.o.Get(key)
	return ok && v != nil
}

// text is a string argument; absent or null is "".
func (a vectorArgs) text(key string) string {
	a.t.Helper()
	v, _ := a.o.Get(key)
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	a.t.Fatalf("argument %s is %T, want a string (should be a pinned skip)", key, v)
	return ""
}

// optText is a string argument given as a pointer; absent or null is nil.
func (a vectorArgs) optText(key string) *string {
	a.t.Helper()
	if !a.has(key) {
		return nil
	}
	s := a.text(key)
	return &s
}

// quantity is an integer argument; absent is 0.
func (a vectorArgs) quantity(key string) int64 {
	a.t.Helper()
	v, _ := a.o.Get(key)
	switch v := v.(type) {
	case nil:
		return 0
	case json.Number:
		n, err := strconv.ParseInt(string(v), 10, 64)
		if err != nil {
			a.t.Fatalf("argument %s is not an integer", key)
		}
		return n
	}
	a.t.Fatalf("argument %s is %T, want an integer (should be a pinned skip)", key, v)
	return 0
}

// optQuantity is an integer argument given as a pointer; absent or null is nil.
func (a vectorArgs) optQuantity(key string) *int64 {
	a.t.Helper()
	if !a.has(key) {
		return nil
	}
	n := a.quantity(key)
	return &n
}

// flag is a boolean argument; absent is false.
func (a vectorArgs) flag(key string) bool {
	a.t.Helper()
	v, _ := a.o.Get(key)
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	}
	a.t.Fatalf("argument %s is %T, want a boolean", key, v)
	return false
}

// price maps a price argument: text through PriceText, an integer through PriceInt, any other number through
// PriceFloat (a JSON number like 2000.05 is what a caller holds as a float); absent or null is the zero
// Price.
func (a vectorArgs) price(key string) Price {
	a.t.Helper()
	v, _ := a.o.Get(key)
	switch v := v.(type) {
	case nil:
		return Price{}
	case string:
		return PriceText(v)
	case json.Number:
		if n, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return PriceInt(n)
		}
		f, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			a.t.Fatalf("argument %s is not a number", key)
		}
		return PriceFloat(f)
	}
	a.t.Fatalf("argument %s is %T, want a price (should be a pinned skip)", key, v)
	return Price{}
}

// object is a nested object argument, or false when absent.
func (a vectorArgs) object(key string) (vectorArgs, bool) {
	a.t.Helper()
	v, ok := a.o.Get(key)
	if !ok || v == nil {
		return vectorArgs{}, false
	}
	return newVectorArgs(a.t, v), true
}

func vectorPlaceOrder(a vectorArgs) PlaceOrderParams {
	return PlaceOrderParams{
		Exchange:          Exchange(a.text("exchange")),
		Tradingsymbol:     a.text("tradingsymbol"),
		Quantity:          a.quantity("quantity"),
		TransactionType:   TransactionType(a.text("transaction_type")),
		Product:           Product(a.text("product")),
		OrderType:         OrderType(a.text("order_type")),
		Price:             a.price("price"),
		TriggerPrice:      a.price("trigger_price"),
		Validity:          Validity(a.text("validity")),
		DisclosedQuantity: a.optQuantity("disclosed_quantity"),
		Amo:               a.flag("amo"),
		Tag:               a.text("tag"),
		BookLossPrice:     a.price("book_loss_price"),
		BookProfitPrice:   a.price("book_profit_price"),
		TrailPrice:        a.price("trail_price"),
		MarketProtection:  a.price("market_protection"),
		AlgoID:            a.optText("algo_id"),
	}
}

func vectorModifyOrder(a vectorArgs) ModifyOrderParams {
	return ModifyOrderParams{
		Exchange:        Exchange(a.text("exchange")),
		Tradingsymbol:   a.text("tradingsymbol"),
		Quantity:        a.quantity("quantity"),
		Price:           a.price("price"),
		OrderType:       OrderType(a.text("order_type")),
		Product:         Product(a.text("product")),
		TriggerPrice:    a.price("trigger_price"),
		Validity:        Validity(a.text("validity")),
		Tag:             a.text("tag"),
		BookLossPrice:   a.price("book_loss_price"),
		BookProfitPrice: a.price("book_profit_price"),
		TrailPrice:      a.price("trail_price"),
		AlgoID:          a.optText("algo_id"),
	}
}

func vectorOrderMargin(a vectorArgs) OrderMarginParams {
	return OrderMarginParams{
		Exchange:        Exchange(a.text("exchange")),
		Tradingsymbol:   a.text("tradingsymbol"),
		Quantity:        a.quantity("quantity"),
		Price:           a.price("price"),
		Product:         Product(a.text("product")),
		TransactionType: TransactionType(a.text("transaction_type")),
		OrderType:       OrderType(a.text("order_type")),
		TriggerPrice:    a.price("trigger_price"),
		BookLossPrice:   a.price("book_loss_price"),
		OrderID:         a.text("order_id"),
		SnoNumber:       a.text("sno_number"),
	}
}

func vectorPlaceGtt(a vectorArgs) PlaceGttParams {
	return PlaceGttParams{
		Exchange:          Exchange(a.text("exchange")),
		Tradingsymbol:     a.text("tradingsymbol"),
		AlertType:         GttAlertType(a.text("alert_type")),
		TriggerValue:      a.price("trigger_value"),
		Quantity:          a.quantity("quantity"),
		TransactionType:   TransactionType(a.text("transaction_type")),
		Product:           Product(a.text("product")),
		OrderType:         OrderType(a.text("order_type")),
		Tag:               a.text("tag"),
		Price:             a.price("price"),
		TriggerPrice:      a.price("trigger_price"),
		Validity:          Validity(a.text("validity")),
		AlertValidity:     GttValidity(a.text("alert_validity")),
		DisclosedQuantity: a.optQuantity("disclosed_quantity"),
	}
}

func vectorModifyGtt(a vectorArgs) ModifyGttParams {
	return ModifyGttParams(vectorPlaceGtt(a))
}

// orderVectorCall is one order_validation.json call: the success reply its endpoint answers, and the call.
type orderVectorCall struct {
	reply string
	run   func(ctx context.Context, c *TradeSmart, a vectorArgs) error
}

func orderVectorCalls(t *testing.T) map[string]orderVectorCall {
	return map[string]orderVectorCall{
		"place_order": {fixture(t, "place_order_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.PlaceOrder(ctx, vectorPlaceOrder(a))
			return err
		}},
		"modify_order": {fixture(t, "place_order_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.ModifyOrder(ctx, a.text("order_id"), vectorModifyOrder(a))
			return err
		}},
		"cancel_order": {fixture(t, "cancel_order_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.CancelOrder(ctx, a.text("order_id"))
			return err
		}},
		"exit_order": {fixture(t, "cancel_order_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.ExitOrder(ctx, a.text("order_id"), Product(a.text("product")))
			return err
		}},
		"order_margin": {fixture(t, "order_margin_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.OrderMargin(ctx, vectorOrderMargin(a))
			return err
		}},
		"place_gtt": {fixture(t, "place_gtt_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.PlaceGtt(ctx, vectorPlaceGtt(a))
			return err
		}},
		"modify_gtt": {fixture(t, "modify_gtt_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.ModifyGtt(ctx, a.text("alert_id"), vectorModifyGtt(a))
			return err
		}},
		"cancel_gtt": {fixture(t, "cancel_gtt_success.json"), func(ctx context.Context, c *TradeSmart, a vectorArgs) error {
			_, err := c.CancelGtt(ctx, a.text("alert_id"))
			return err
		}},
	}
}

// refusedFields is the vector's "fields" of a validation error: every Loc part of every entry, sorted (an
// entry of a rule that spans several fields has none).
func refusedFields(rve *RequestValidationError) []string {
	fields := []string{}
	for _, fe := range rve.Errors {
		fields = append(fields, fe.Loc...)
	}
	slices.Sort(fields)
	return fields
}

// vectorStrings reads a list of strings (or numbers, as their text) of a vector.
func vectorStrings(t *testing.T, v any) []string {
	t.Helper()
	items, ok := v.([]any)
	if !ok {
		t.Fatalf("expected a list, got %T", v)
	}
	out := []string{}
	for _, item := range items {
		switch item := item.(type) {
		case string:
			out = append(out, item)
		case json.Number:
			out = append(out, string(item))
		default:
			t.Fatalf("list item is %T", item)
		}
	}
	return out
}

// checkRefused checks a validation failure: a *RequestValidationError with the wanted fields, nothing sent
// and no outcome line, and no argument value in any rendering of the error.
func checkRefused(t *testing.T, err error, want []string, mem *memTransport, rec *logRecorder, values ...string) {
	t.Helper()
	var rve *RequestValidationError
	if !errors.As(err, &rve) {
		t.Fatalf("err = %v (%T), want *RequestValidationError", err, err)
	}
	if got := refusedFields(rve); !slices.Equal(got, want) {
		t.Errorf("fields = %q, want %q (errors %+v)", got, want, rve.Errors)
	}
	if n := mem.count(); n != 0 {
		t.Errorf("%d request(s) sent, want none", n)
	}
	if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
		t.Errorf("outcome lines %q, want none for invalid parameters", lines)
	}
	assertNoValueInError(t, err, values...)
}

// argumentValues are the values of a vector's arguments that an error must never show: symbols, prices,
// trigger values, tags, ids (at any depth; the long enough ones, as a short code would match ordinary words).
// Enum words (exchange, product, order type, side, validities, alert type) may be named by a rule's message.
func argumentValues(a vectorArgs) []string {
	enumKeys := []string{"exchange", "product", "order_type", "transaction_type", "validity", "alert_validity", "alert_type"}
	var out []string
	for _, key := range a.o.Keys() {
		if slices.Contains(enumKeys, key) {
			continue
		}
		v, _ := a.o.Get(key)
		var text string
		switch v := v.(type) {
		case string:
			text = v
		case json.Number:
			text = string(v)
		case *RawObject:
			out = append(out, argumentValues(vectorArgs{t: a.t, o: v})...)
		}
		if len(strings.TrimSpace(text)) >= 4 {
			out = append(out, text)
		}
	}
	return out
}

// TestConformanceOrderValidation runs every order_validation.json case through its typed method: the
// endpoint and the exact body bytes sent, or the *RequestValidationError with the vector's fields, nothing
// sent and no outcome line.
func TestConformanceOrderValidation(t *testing.T) {
	vectors := loadVectors(t, "order_validation.json")
	if len(vectors.Cases) != 103 {
		t.Fatalf("order_validation.json has %d cases, want 103 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	calls := orderVectorCalls(t)
	for _, tc := range vectors.Cases {
		runVector(t, "order_validation.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			callName := vectorString(t, input, "call")
			rawArgs, _ := input.Get("arguments")
			args := newVectorArgs(t, rawArgs)
			vc, ok := calls[callName]
			if !ok {
				t.Fatalf("no Go call for %q", callName)
			}
			c, mem, rec := memClient(t, nil, okReply(vc.reply))
			err := vc.run(context.Background(), c, args)

			if wantErr, isErr := expected.Get("error"); isErr {
				if wantErr != "RequestValidationError" {
					t.Fatalf("unexpected error kind %v in the vector", wantErr)
				}
				fields, _ := expected.Get("fields")
				checkRefused(t, err, vectorStrings(t, fields), mem, rec, argumentValues(args)...)
				return
			}
			if err != nil {
				t.Fatalf("call: %v", err)
			}
			sent := mem.sent()
			if len(sent) != 1 {
				t.Fatalf("%d request(s) sent, want 1", len(sent))
			}
			wantEndpoint := vectorString(t, expected, "endpoint")
			if got := sent[0].URL[strings.LastIndex(sent[0].URL, "/")+1:]; got != wantEndpoint {
				t.Errorf("endpoint = %q, want %q", got, wantEndpoint)
			}
			if got, want := string(sent[0].Body), vectorString(t, expected, "body"); got != want {
				t.Errorf("body\n got %s\nwant %s", got, want)
			}
		})
	}
}

// TestOrderValidationBeyondTheVectors covers rules the vector files do not reach: each refusal names its
// wire keys (sorted, once each, in the message too), sends nothing and logs no outcome line.
func TestOrderValidationBeyondTheVectors(t *testing.T) {
	ctx := context.Background()
	one := int64(1)
	minus := int64(-1)
	order := func(change func(*PlaceOrderParams)) PlaceOrderParams {
		p := PlaceOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 1,
			TransactionType: TransactionTypeBuy, Product: ProductCNC, OrderType: OrderTypeLimit, Price: PriceText("2000.05")}
		change(&p)
		return p
	}
	oco := func(change func(*PlaceOcoParams)) PlaceOcoParams {
		p := PlaceOcoParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", TransactionType: TransactionTypeSell,
			Quantity: 1, Product: ProductCNC,
			StopLoss: OcoLeg{TriggerValue: PriceText("1170"), Price: PriceText("1160")},
			Target:   OcoLeg{TriggerValue: PriceText("1430"), Price: PriceText("1440")}}
		change(&p)
		return p
	}
	tests := []struct {
		name   string
		call   func(c *TradeSmart) error
		fields []string
	}{
		{"several fields at once", func(c *TradeSmart) error {
			_, err := c.PlaceOrder(ctx, order(func(p *PlaceOrderParams) {
				p.Exchange, p.Quantity, p.TriggerPrice, p.DisclosedQuantity = "", 0, PriceText("-1"), &minus
			}))
			return err
		}, []string{"dscqty", "exch", "qty", "trgprc"}},
		{"an empty side, product and order type", func(c *TradeSmart) error {
			_, err := c.PlaceOrder(ctx, order(func(p *PlaceOrderParams) { p.TransactionType, p.Product, p.OrderType = "", "", "" }))
			return err
		}, []string{"prctyp", "prd", "trantype"}},
		{"a NaN float price", func(c *TradeSmart) error {
			_, err := c.PlaceOrder(ctx, order(func(p *PlaceOrderParams) { p.Price = PriceFloat(math.NaN()) }))
			return err
		}, []string{"prc"}},
		{"a negative book price", func(c *TradeSmart) error {
			_, err := c.PlaceOrder(ctx, order(func(p *PlaceOrderParams) { p.Product, p.BookLossPrice = ProductCO, PriceText("-5") }))
			return err
		}, []string{"blprc"}},
		{"a disclosed quantity equal to the quantity is kept", func(c *TradeSmart) error {
			_, err := c.PlaceOrder(ctx, order(func(p *PlaceOrderParams) { p.DisclosedQuantity = &one }))
			return err
		}, nil},
		{"modify with an unknown validity", func(c *TradeSmart) error {
			_, err := c.ModifyOrder(ctx, "26111000000001", ModifyOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ",
				Quantity: 1, Price: PriceText("1"), OrderType: OrderTypeLimit, Product: ProductCNC, Validity: "GTC"})
			return err
		}, []string{"ret"}},
		{"exit with an unknown product", func(c *TradeSmart) error {
			_, err := c.ExitOrder(ctx, "26111000000001", "XYZ")
			return err
		}, []string{"prd"}},
		{"margin without a price", func(c *TradeSmart) error {
			_, err := c.OrderMargin(ctx, OrderMarginParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ", Quantity: 1,
				Product: ProductCNC, TransactionType: TransactionTypeBuy, OrderType: OrderTypeMarket})
			return err
		}, []string{"prc"}},
		{"oco blank tag", func(c *TradeSmart) error {
			_, err := c.PlaceOco(ctx, oco(func(p *PlaceOcoParams) { p.Tag = "  " }))
			return err
		}, []string{"remarks"}},
		{"oco negative leg trigger price", func(c *TradeSmart) error {
			_, err := c.PlaceOco(ctx, oco(func(p *PlaceOcoParams) {
				p.StopLoss.OrderType, p.StopLoss.TriggerPrice = OrderTypeSL, PriceText("-1")
			}))
			return err
		}, []string{"place_order_params", "trgprc"}},
		{"oco zero leg trigger price on SL", func(c *TradeSmart) error {
			_, err := c.PlaceOco(ctx, oco(func(p *PlaceOcoParams) {
				p.StopLoss.OrderType, p.StopLoss.TriggerPrice = OrderTypeSL, PriceText("0")
			}))
			return err
		}, []string{"place_order_params", "trgprc"}},
		{"oco zero price on a LIMIT leg", func(c *TradeSmart) error {
			_, err := c.PlaceOco(ctx, oco(func(p *PlaceOcoParams) { p.Target.Price = PriceText("0") }))
			return err
		}, []string{"place_order_params_leg2", "prc"}},
		{"oco unknown side: no side check", func(c *TradeSmart) error {
			_, err := c.PlaceOco(ctx, oco(func(p *PlaceOcoParams) { p.TransactionType = "HOLD" }))
			return err
		}, []string{"trantype"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, mem, rec := memClient(t, nil, okReply(`{"stat":"Ok","norenordno":"26110700000001"}`),
				okReply(fixture(t, "place_oco_success.json")))
			err := tt.call(c)
			if tt.fields == nil {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			checkRefused(t, err, tt.fields, mem, rec, "TESTCO-EQ", "2000.05", "1170", "1430")
			var rve *RequestValidationError
			errors.As(err, &rve)
			names := map[string]bool{}
			for _, fe := range rve.Errors {
				names[strings.Join(fe.Loc, ".")] = true
			}
			for name := range names {
				if !strings.Contains(rve.Error(), name) {
					t.Errorf("message %q does not name %s", rve.Error(), name)
				}
			}
		})
	}
}

// An Ok acknowledgement that does not parse is an unknown outcome on every order write, never a success or
// a failure the caller could answer by sending again.
func TestUnparseableOrderAckIsUnknown(t *testing.T) {
	ctx := context.Background()
	body := `{"stat":"Ok","norenordno":{"nested":true}}`
	calls := map[string]func(c *TradeSmart) error{
		"ModifyOrder": func(c *TradeSmart) error {
			_, err := c.ModifyOrder(ctx, "26111000000001", ModifyOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "TESTCO-EQ",
				Quantity: 1, Price: PriceText("1"), OrderType: OrderTypeLimit, Product: ProductCNC})
			return err
		},
		"CancelOrder": func(c *TradeSmart) error { _, err := c.CancelOrder(ctx, "26111000000001"); return err },
		"ExitOrder":   func(c *TradeSmart) error { _, err := c.ExitOrder(ctx, "26111000000001", ProductBO); return err },
	}
	for name, call := range calls {
		c, mem, _ := memClient(t, nil, okReply(body))
		err := call(c)
		var unknown *OrderStatusUnknownError
		if !errors.As(err, &unknown) {
			t.Errorf("%s: err = %v (%T), want *OrderStatusUnknownError", name, err, err)
		}
		if mem.count() != 1 {
			t.Errorf("%s: %d requests, want 1", name, mem.count())
		}
	}
	if _, ok := ackText(json.Number("1.5")); ok {
		t.Error("a fractional number is not an order id")
	}
}
