package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"testing"
	"testing/synctest"
	"time"
)

// The vector calls of outcome_words.json and transport_failures.json: the order, GTT and OCO calls are the
// typed methods with valid synthetic parameters; the Request calls go through the real Request.

// vectorRunner runs one vector call on c.
type vectorRunner func(ctx context.Context, c *TradeSmart) error

// The ids the vector calls carry.
const (
	vectorOrderID       = "26111000000001"
	vectorGttAlertID    = "26111200000010"
	vectorOcoAlertID    = "26111800000001"
	vectorReqGttAlertID = "26111200000099"
	vectorReqOcoAlertID = "26111800000099"
)

// vectorOrder is a synthetic valid PlaceOrder.
func vectorOrder() PlaceOrderParams {
	return PlaceOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "RELIANCE-EQ", Quantity: 1, TransactionType: TransactionTypeBuy,
		Product: ProductCNC, OrderType: OrderTypeLimit, Price: PriceText("1440")}
}

// vectorGtt is a synthetic valid GTT (validities given, so it serves the modify too).
func vectorGtt() PlaceGttParams {
	return PlaceGttParams{Exchange: ExchangeNSE, Tradingsymbol: "RELIANCE-EQ", AlertType: GttAlertTypeLTPAbove,
		TriggerValue: PriceText("1500"), Quantity: 1, TransactionType: TransactionTypeBuy, Product: ProductCNC,
		OrderType: OrderTypeLimit, Tag: "vector-gtt", Price: PriceText("1500"), Validity: ValidityDay,
		AlertValidity: GttValidityGTT}
}

// vectorOco is a synthetic valid BUY OCO (validities given, so it serves the modify too).
func vectorOco() PlaceOcoParams {
	return PlaceOcoParams{Exchange: ExchangeNSE, Tradingsymbol: "RELIANCE-EQ", TransactionType: TransactionTypeBuy,
		Quantity: 1, Product: ProductCNC,
		StopLoss: OcoLeg{TriggerValue: PriceText("1430"), Price: PriceText("1440")},
		Target:   OcoLeg{TriggerValue: PriceText("1170"), Price: PriceText("1160")},
		Validity: ValidityDay, AlertValidity: GttValidityGTT}
}

// requestRunner runs c.Request.
func requestRunner(endpoint string, payload any, opts *RequestOptions) vectorRunner {
	return func(ctx context.Context, c *TradeSmart) error {
		_, err := c.Request(ctx, endpoint, payload, opts)
		return err
	}
}

var vectorRunners = map[string]vectorRunner{
	"place_order": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.PlaceOrder(ctx, vectorOrder())
		return err
	},
	"modify_order": func(ctx context.Context, c *TradeSmart) error {
		o := vectorOrder()
		_, err := c.ModifyOrder(ctx, vectorOrderID, ModifyOrderParams{Exchange: o.Exchange, Tradingsymbol: o.Tradingsymbol,
			Quantity: o.Quantity, Price: o.Price, OrderType: o.OrderType, Product: o.Product})
		return err
	},
	"cancel_order": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.CancelOrder(ctx, vectorOrderID)
		return err
	},
	"exit_order": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.ExitOrder(ctx, vectorOrderID, ProductCO)
		return err
	},
	"place_gtt": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.PlaceGtt(ctx, vectorGtt())
		return err
	},
	"modify_gtt": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.ModifyGtt(ctx, vectorGttAlertID, ModifyGttParams(vectorGtt()))
		return err
	},
	"cancel_gtt": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.CancelGtt(ctx, vectorGttAlertID)
		return err
	},
	"place_oco": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.PlaceOco(ctx, vectorOco())
		return err
	},
	"modify_oco": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.ModifyOco(ctx, vectorOcoAlertID, ModifyOcoParams(vectorOco()))
		return err
	},
	"cancel_oco": func(ctx context.Context, c *TradeSmart) error {
		_, err := c.CancelOco(ctx, vectorOcoAlertID)
		return err
	},
	"request_place_order":   requestRunner("placeorder", Payload{{"exch", "NSE"}}, &RequestOptions{StateChanging: true}),
	"request_place_gtt":     requestRunner("placegttorder", Payload{{"exch", "NSE"}}, nil),
	"request_cancel_gtt":    requestRunner("CANCELGTTORDER", Payload{{"al_id", vectorReqGttAlertID}}, nil),
	"request_cancel_oco":    requestRunner("CANCELOCOORDER", Payload{{"al_id", vectorReqOcoAlertID}}, nil),
	"request_place_iceberg": requestRunner("placeicebergorder", Payload{{"exch", "NSE"}}, nil),
	"request_order_book_state_changing": requestRunner("OrderBook", nil,
		&RequestOptions{StateChanging: true, ExpectList: true}),
	"limits": requestRunner("Limits", Payload{{"actid", testClientID}}, nil),
}

// invalidPlaceOrder is a PlaceOrder whose parameters fail before the call: a quantity of 0.
func invalidPlaceOrder(ctx context.Context, c *TradeSmart) error {
	p := vectorOrder()
	p.Quantity = 0
	_, err := c.PlaceOrder(ctx, p)
	return err
}

// errorClassName is the contract class name of an SDK error's own class, "" for nil.
func errorClassName(err error) string {
	switch err.(type) {
	case nil:
		return ""
	case *OrderStatusUnknownError:
		return "OrderStatusUnknownError"
	case *OrderRejectedError:
		return "OrderRejectedError"
	case *RateLimitError:
		return "RateLimitError"
	case *AuthenticationError:
		return "AuthenticationError"
	case *NotFoundError:
		return "NotFoundError"
	case *ServerError:
		return "ServerError"
	case *APIError:
		return "APIError"
	case *NetworkError:
		return "NetworkError"
	case *RequestTimeoutError:
		return "RequestTimeoutError"
	case *ConfigurationError:
		return "ConfigurationError"
	case *RequestValidationError:
		return "RequestValidationError"
	case *ResponseParseError:
		return "ResponseParseError"
	default:
		return fmt.Sprintf("%T", err)
	}
}

// checkVectorError checks err against a vector's expected error class; KeyboardInterrupt is Go's
// cancellation: the caller's context error passes through, inside an *OrderStatusUnknownError when a
// state-changing request may have been sent.
func checkVectorError(t *testing.T, err error, want any, stateChangingSent bool) {
	t.Helper()
	switch want {
	case nil:
		if err != nil {
			t.Fatalf("error %v (%T), want none", err, err)
		}
	case "KeyboardInterrupt":
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v (%T) does not pass the cancellation through", err, err)
		}
		var unknown *OrderStatusUnknownError
		if errors.As(err, &unknown) != stateChangingSent {
			t.Fatalf("error %v (%T): errors.As(*OrderStatusUnknownError) = %v, want %v", err, err,
				!stateChangingSent, stateChangingSent)
		}
	default:
		if got := errorClassName(err); got != want {
			t.Fatalf("error %v: class %s, want %v", err, got, want)
		}
	}
}

// vectorReplies reads a case's replies: {status, body} or {failure: kind}.
func vectorReplies(t *testing.T, input *RawObject) []memReply {
	t.Helper()
	raw, _ := input.Get("replies")
	items, ok := raw.([]any)
	if !ok {
		t.Fatalf("replies is %T", raw)
	}
	var replies []memReply
	for _, item := range items {
		o := item.(*RawObject)
		if failure, ok := o.Get("failure"); ok {
			replies = append(replies, memReply{failure: failureKindNamed(t, failure.(string))})
			continue
		}
		reply := okReply(vectorString(t, o, "body"))
		if _, ok := o.Get("status"); ok {
			reply.status = vectorInt(t, o, "status")
		}
		replies = append(replies, reply)
	}
	return replies
}

// withoutTime removes the " in <ms> ms" ending of an outcome line, or fails.
var outcomeTime = regexp.MustCompile(`^(.*) in \d+ ms$`)

func withoutTime(t *testing.T, line string) string {
	t.Helper()
	m := outcomeTime.FindStringSubmatch(line)
	if m == nil {
		t.Fatalf("outcome line %q does not end with its time", line)
	}
	return m[1]
}

// checkOneLine checks that lines holds want (nil: no line) once.
func checkOneLine(t *testing.T, what string, lines []string, want any, strip bool) {
	t.Helper()
	if want == nil {
		if len(lines) != 0 {
			t.Fatalf("%s lines %q, want none", what, lines)
		}
		return
	}
	if len(lines) != 1 {
		t.Fatalf("%s lines %q, want exactly one", what, lines)
	}
	got := lines[0]
	if strip {
		got = withoutTime(t, got)
	}
	if got != want {
		t.Fatalf("%s line %q, want %q", what, got, want)
	}
}

func TestConformanceOutcomeWords(t *testing.T) {
	vectors := loadVectors(t, "outcome_words.json")
	if len(vectors.Cases) != 77 {
		t.Fatalf("outcome_words.json has %d cases, want 77 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "outcome_words.json", tc.Name, func(t *testing.T) {
			// The limiter's clock is frozen: inside the bubble time moves only when the case moves it (call_at).
			synctest.Test(t, func(t *testing.T) { runOutcomeWordsCase(t, tc) })
		})
	}
}

// runOutcomeWordsCase runs one case of outcome_words.json: the prior orders at limiter time 0, then the
// call at limiter time call_at. It runs inside a synctest bubble.
func runOutcomeWordsCase(t *testing.T, tc vectorCase) {
	input := tc.Input.(*RawObject)
	expected := tc.Expected.(*RawObject)
	callName := vectorString(t, input, "call")
	run, ok := vectorRunners[callName]
	if !ok {
		t.Fatalf("no runner for call %q", callName)
	}
	if vectorBool(t, input, "invalid_parameters") {
		run = invalidPlaceOrder
	}

	cfg := memClientConfig()
	cfg.RateLimitMode = RateLimitMode(vectorString(t, input, "rate_limit_mode"))
	cfg.OrderRateLimitMaxWait = vectorSeconds(t, input, "order_rate_limit_max_wait")
	cfg.OrderRateLimitPerMinute = vectorInt(t, input, "order_rate_limit_per_minute")
	callAt := vectorSeconds(t, input, "call_at")
	opts := &Options{Config: &cfg}
	switch token := vectorString(t, input, "token"); token {
	case "valid":
		opts.AccessToken = NewSecret(testToken)
	case "none":
	case "expired":
		expired, err := NewAccessToken(testToken, time.Now().Add(-72*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		opts.Token = &expired
	default:
		t.Fatalf("unknown token kind %q", token)
	}
	c, mem, rec := memClient(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mem.setInterrupt(cancel)

	if prior := vectorInt(t, input, "prior_orders"); prior > 0 {
		mem.script(okReply(`{"stat":"Ok","norenordno":"26111000000000"}`))
		for range prior {
			if err := vectorRunners["place_order"](context.Background(), c); err != nil {
				t.Fatalf("prior order: %v", err)
			}
		}
	}
	time.Sleep(callAt) // the frozen limiter clock moves to call_at, and only there
	mem.script(vectorReplies(t, input)...)
	rec.reset()
	if vectorBool(t, input, "closed") {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}

	err := run(ctx, c)

	wantErr, _ := expected.Get("error")
	checkVectorError(t, err, wantErr, true)
	if message, ok := expected.Get("message"); ok {
		var limited *RateLimitError
		if !errors.As(err, &limited) || limited.HTTPStatus != nil || err.Error() != message {
			t.Fatalf("error %q (%T), want the client-side RateLimitError %q", err, err, message)
		}
	}
	info, _ := expected.Get("info")
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), info, true)
	warning, _ := expected.Get("warning")
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn), warning, false)
	if got, want := mem.count(), vectorInt(t, expected, "requests"); got != want {
		t.Fatalf("%d request(s) reached the transport, want %d", got, want)
	}
}

// The cancellation after sending, as design section 7.8 spells it out: the caller's ctx is cancelled once
// the request head was written; the call returns an error that is both an *OrderStatusUnknownError and
// context.Canceled, logs unknown with the "outcome unknown" WARNING, and the request went out once.
func TestKeyboardInterruptAfterSendIsUnknown(t *testing.T) {
	c, mem, rec := memClient(t, nil, memReply{failure: failureCancelled})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mem.setInterrupt(cancel)

	err := vectorRunners["place_order"](ctx, c)

	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || !errors.Is(err, context.Canceled) {
		t.Fatalf("error %v (%T): want an *OrderStatusUnknownError that is context.Canceled", err, err)
	}
	if unknown.Endpoint != "PlaceOrder" {
		t.Errorf("Endpoint = %q", unknown.Endpoint)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder unknown order_id=-", true)
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn), "PlaceOrder: outcome unknown - check orders()", false)
	if mem.count() != 1 {
		t.Fatalf("%d requests, want 1", mem.count())
	}
}

// A ctx deadline that passes after the request was sent is the same interruption: an unknown outcome that
// is context.DeadlineExceeded (a mapping through the plain failure table would lose both the deadline and
// whether the request was sent).
func TestDeadlineAfterSendIsUnknown(t *testing.T) {
	c, mem, rec := memClient(t, nil, memReply{failure: failureCancelled})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	mem.setInterrupt(func() { <-ctx.Done() })

	err := vectorRunners["cancel_gtt"](ctx, c)

	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error %v (%T): want an *OrderStatusUnknownError that is context.DeadlineExceeded", err, err)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "CancelGTTOrder unknown al_id="+vectorGttAlertID, true)
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn), "CancelGTTOrder: outcome unknown - check pending_gtts()", false)
	if mem.count() != 1 {
		t.Fatalf("%d requests, want 1", mem.count())
	}
}
