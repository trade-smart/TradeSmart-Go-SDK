package tradesmart

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// The orders rate group (contract 3.4, TradeSmart 2026-12-05: 600 order calls per user per minute,
// modifications and cancellations included): place, modify, cancel and exit share one client-side limit.
// Each test runs the real client over the in-memory transport inside a synctest bubble, so the limiter's
// clock is exact.

const ordersAckBody = `{"stat":"Ok","norenordno":"26120500000001","result":"26120500000001",` +
	`"request_time":"10:00:00 05-12-2026"}`

// ordersClient is a client over the in-memory transport, answering every call with an acknowledgement.
func ordersClient(t *testing.T, edit func(*ClientConfig)) (*TradeSmart, *memTransport) {
	t.Helper()
	cfg := memClientConfig()
	if edit != nil {
		edit(&cfg)
	}
	c, mem, _ := memClient(t, &Options{AccessToken: NewSecret(testToken), Config: &cfg}, okReply(ordersAckBody))
	return c, mem
}

// endpointsSent is the endpoint name of every request that reached the transport, in order.
func endpointsSent(mem *memTransport) []string {
	var names []string
	for _, r := range mem.sent() {
		names = append(names, r.URL[strings.LastIndex(r.URL, "/")+1:])
	}
	return names
}

func countOf(names []string, name string) int {
	n := 0
	for _, s := range names {
		if s == name {
			n++
		}
	}
	return n
}

const ordersID = "26120500000001"

func modifyParams() ModifyOrderParams {
	return ModifyOrderParams{Exchange: ExchangeNSE, Tradingsymbol: "ITC-EQ", Quantity: 1, Price: PriceText("100.10"),
		OrderType: OrderTypeLimit, Product: ProductCNC}
}

func TestDefaultPerMinuteIs600(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.OrderRateLimitPerMinute != 600 || cfg.OrderRateLimitPerSecond != 10 || cfg.OrderRateLimitMaxWait != time.Second {
		t.Fatalf("defaults %d per second, %d per minute, max wait %v; want 10, 600, 1s",
			cfg.OrderRateLimitPerSecond, cfg.OrderRateLimitPerMinute, cfg.OrderRateLimitMaxWait)
	}
}

func TestCountedEndpoints(t *testing.T) {
	if rateGroupOrders != "orders" {
		t.Fatalf("rateGroupOrders = %q, want orders", rateGroupOrders)
	}
	want := map[string]string{
		"PlaceOrder": "orders", "PlaceMultiOrder": "orders", "ModifyOrder": "orders", "CancelOrder": "orders",
		"ExitSNOOrder": "orders", "GetQuotes": "quotes", "GetQuotesMultiple": "quotes", "TPSeries": "tpseries",
		"GetOptionChain": "option_chain",
		// not counted: the GTT, OCO and iceberg calls
		"PlaceGTTOrder": "", "ModifyGTTOrder": "", "CancelGTTOrder": "", "PlaceOCOOrder": "", "ModifyOCOOrder": "",
		"CancelOCOOrder": "", "PlaceIceBergOrder": "", "ModifyIceBergOrder": "", "CancelIceBergOrder": "",
		"GenAcsTok": "", "OrderBook": "",
	}
	for endpoint, group := range want {
		name, err := canonicalRequestName(endpoint)
		if err != nil {
			t.Fatalf("%s: %v", endpoint, err)
		}
		if name.RateGroup != group {
			t.Errorf("%s: rate group %q, want %q", endpoint, name.RateGroup, group)
		}
	}
}

func TestCancelCountsPerSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, mem := ordersClient(t, func(cfg *ClientConfig) { cfg.RateLimitMode = RateLimitRaise })
		for range 10 {
			if _, err := c.CancelOrder(context.Background(), ordersID); err != nil {
				t.Fatal(err)
			}
		}
		_, err := c.CancelOrder(context.Background(), ordersID)
		wantClientRateLimit(t, err, "CancelOrder", "client-side rate limit for orders (10 per second)", time.Second)
		if mem.count() != 10 {
			t.Fatalf("%d requests reached the transport, want 10", mem.count())
		}
	})
}

func TestCancelWaitsThenSends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, mem := ordersClient(t, nil) // wait mode, a 1 s cap
		start := time.Now()
		for range 11 {
			if _, err := c.CancelOrder(context.Background(), ordersID); err != nil {
				t.Fatal(err)
			}
		}
		if took := time.Since(start); took != time.Second {
			t.Errorf("11 cancels took %v, want the 11th to wait 1s", took)
		}
		if got := countOf(endpointsSent(mem), "CancelOrder"); got != 11 {
			t.Fatalf("%d CancelOrder requests, want 11", got)
		}
	})
}

func TestModifyAndExitCountPerMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, mem := ordersClient(t, func(cfg *ClientConfig) {
			cfg.RateLimitMode = RateLimitRaise
			cfg.OrderRateLimitPerSecond = 30
			cfg.AlgoID = "ALGO1"
		})
		ctx := context.Background()
		for i := range 600 { // 10 per second: 300 places, then 200 modifies, then 100 exits
			if i > 0 {
				time.Sleep(100 * time.Millisecond)
			}
			var err error
			switch {
			case i < 300:
				_, err = c.PlaceOrder(ctx, vectorOrder())
			case i < 500:
				_, err = c.ModifyOrder(ctx, ordersID, modifyParams())
			default:
				_, err = c.ExitOrder(ctx, ordersID, ProductBO)
			}
			if err != nil {
				t.Fatalf("call %d: %v", i+1, err)
			}
		}
		sent := endpointsSent(mem)
		if countOf(sent, "PlaceOrder") != 300 || countOf(sent, "ModifyOrder") != 200 || countOf(sent, "ExitSNOOrder") != 100 {
			t.Fatalf("sent %d places, %d modifies, %d exits; want 300, 200, 100", countOf(sent, "PlaceOrder"),
				countOf(sent, "ModifyOrder"), countOf(sent, "ExitSNOOrder"))
		}
		time.Sleep(50 * time.Millisecond) // 59.95 s: the 601st order call of the minute
		_, err := c.CancelOrder(ctx, ordersID)
		wantClientRateLimit(t, err, "CancelOrder", "client-side rate limit for orders (600 per minute)",
			50*time.Millisecond)
		if mem.count() != 600 {
			t.Fatalf("%d requests reached the transport, want 600", mem.count())
		}
	})
}

func TestRequestEscapeHatchCounts(t *testing.T) {
	for _, endpoint := range []string{"cancelorder", " ModifyOrder/ ", "EXITSNOORDER"} {
		t.Run(endpoint, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, mem := ordersClient(t, func(cfg *ClientConfig) { cfg.RateLimitMode = RateLimitRaise })
				ctx := context.Background()
				for range 10 {
					if _, err := c.Request(ctx, endpoint, Payload{{"norenordno", ordersID}}, &RequestOptions{StateChanging: true}); err != nil {
						t.Fatal(err)
					}
				}
				_, err := c.Request(ctx, endpoint, Payload{{"norenordno", ordersID}}, &RequestOptions{StateChanging: true})
				if err == nil || !strings.Contains(err.Error(), "for orders (10 per second)") {
					t.Fatalf("11th Request = %v, want the orders per-second refusal", err)
				}
				// the same window as the typed calls
				if _, err := c.CancelOrder(ctx, ordersID); err == nil {
					t.Fatal("a typed cancel went through the full window")
				}
				if mem.count() != 10 {
					t.Fatalf("%d requests reached the transport, want 10", mem.count())
				}
			})
		})
	}
}

func TestGttAndOcoNotCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, mem := ordersClient(t, func(cfg *ClientConfig) { cfg.RateLimitMode = RateLimitRaise })
		ctx := context.Background()
		for range 10 {
			if _, err := c.CancelOrder(ctx, ordersID); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := c.CancelOrder(ctx, ordersID); err == nil {
			t.Fatal("the 11th cancel went through")
		}
		if mem.count() != 10 {
			t.Fatalf("%d requests reached the transport, want 10", mem.count())
		}
		// With the orders window full, each of these goes out (script forgets the requests seen so far).
		steps := []struct {
			endpoint, reply string
			call            func() error
		}{
			{"CancelGTTOrder", `{"stat":"OI deleted","al_id":"` + vectorGttAlertID + `"}`, func() error {
				_, err := c.CancelGtt(ctx, vectorGttAlertID)
				return err
			}},
			{"ModifyOCOOrder", `{"stat":"OI replaced","al_id":"` + vectorOcoAlertID + `"}`, func() error {
				_, err := c.ModifyOco(ctx, vectorOcoAlertID, ModifyOcoParams(vectorOco()))
				return err
			}},
			{"CancelOCOOrder", `{"stat":"OI deleted","al_id":"` + vectorOcoAlertID + `"}`, func() error {
				_, err := c.CancelOco(ctx, vectorOcoAlertID)
				return err
			}},
			{"PlaceIceBergOrder", `{"stat":"true"}`, func() error {
				_, err := c.Request(ctx, "placeicebergorder", Payload{{"exch", "NSE"}}, nil)
				return err
			}},
		}
		for _, step := range steps {
			mem.script(okReply(step.reply))
			var rl *RateLimitError
			if err := step.call(); errors.As(err, &rl) {
				t.Fatalf("%s was refused by the client-side limit: %v", step.endpoint, err)
			}
			if got := endpointsSent(mem); !slices.Equal(got, []string{step.endpoint}) {
				t.Fatalf("endpoints sent %q, want [%s]", got, step.endpoint)
			}
		}
	})
}

// When both windows refuse, the message names the one with the longer wait.
func TestRateLimitNamesTheLongerWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) {
			c.RateLimitMode = RateLimitRaise
			c.OrderRateLimitPerMinute = 10
		}), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
		// both windows are full: the second would free in 1 s, the minute in 60 s
		err := r.acquire(context.Background(), rateGroupOrders, "CancelOrder")
		wantClientRateLimit(t, err, "CancelOrder", "client-side rate limit for orders (10 per minute)", time.Minute)
		// half a minute later only the minute window is full
		time.Sleep(30 * time.Second)
		err = r.acquire(context.Background(), rateGroupOrders, "CancelOrder")
		wantClientRateLimit(t, err, "CancelOrder", "client-side rate limit for orders (10 per minute)", 30*time.Second)
	})
}

// wantNoRoom checks a sliced order refused for want of room in the minute: a *RateLimitError for PlaceOrder
// naming the orders group, no HTTP status, RetryAfter until the whole order fits.
func wantNoRoom(t *testing.T, r *SlicedOrderResult, err error) {
	t.Helper()
	var limited *RateLimitError
	if r != nil || !errors.As(err, &limited) {
		t.Fatalf("PlaceSlicedOrder = %+v, %v (%T); want a *RateLimitError", r, err, err)
	}
	if limited.Endpoint != "PlaceOrder" || limited.HTTPStatus != nil || limited.RetryAfter == nil ||
		*limited.RetryAfter <= 50*time.Second || *limited.RetryAfter > time.Minute {
		t.Fatalf("Endpoint %q, HTTPStatus %v, RetryAfter %v", limited.Endpoint, limited.HTTPStatus, limited.RetryAfter)
	}
	if err.Error() != "client-side rate limit for orders (12 per minute)" {
		t.Errorf("message %q", err.Error())
	}
}

// Cancels share the orders window: ten of the twelve this minute leave too little room for a three-slice
// order, which is refused before its first slice and names the orders group.
func TestSlicedUpFrontRoomCountsCancels(t *testing.T) {
	c, s, _ := slicedClient(t, slicedSecurityInfo(`"65"`, `"1801"`),
		func(cfg *ClientConfig) { cfg.OrderRateLimitPerMinute = 12 }, nil, placeOK("1"))
	for range 10 {
		if _, err := c.CancelOrder(context.Background(), ordersID); err != nil {
			t.Fatal(err)
		}
	}
	p := slicedBuy(3 * 65)
	p.MaxSliceQuantity = ptr(int64(65))
	r, err := c.PlaceSlicedOrder(context.Background(), p)
	wantNoRoom(t, r, err)
	if got := countOf(s.requests(), "CancelOrder"); got != 10 {
		t.Fatalf("%d CancelOrder requests, want 10", got)
	}
	if n := s.placed(); n != 0 {
		t.Fatalf("%d PlaceOrder requests reached the server, want none", n)
	}
}
