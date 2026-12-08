package tradesmarttest

import (
	"context"
	"errors"
	"testing"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// TestDrillOutcomesTheGuideStates checks every row of the drill table of docs/guide/testing.md: what an order
// gets, what a read gets with the default (retrying) client, and what a read gets with MaxRetries 0.
func TestDrillOutcomesTheGuideStates(t *testing.T) {
	ctx := context.Background()
	wait := time.Second
	isA := func(target any) func(error) bool {
		return func(err error) bool { return errors.As(err, target) }
	}
	var (
		rejected *tradesmart.OrderRejectedError
		unknown  *tradesmart.OrderStatusUnknownError
		apiErr   *tradesmart.APIError
		timeout  *tradesmart.RequestTimeoutError
		network  *tradesmart.NetworkError
		limited  *tradesmart.RateLimitError
		server   *tradesmart.ServerError
		parse    *tradesmart.ResponseParseError
		auth     *tradesmart.AuthenticationError
	)
	rows := []struct {
		name      string
		drill     func() Drill
		order     func(error) bool
		retried   bool // the default client's read retries and succeeds
		readError func(error) bool
	}{
		{"reject", func() Drill { return DrillReject("RMS: test") }, isA(&rejected), false, isA(&apiErr)},
		{"timeout after send", DrillTimeoutAfterSend, isA(&unknown), true, isA(&timeout)},
		{"connect error", DrillConnectError, isA(&unknown), true, isA(&network)},
		{"rate limit", func() Drill { return DrillRateLimit(&wait) }, isA(&limited), true, isA(&limited)},
		{"server error", func() Drill { return DrillServerError(0, false) }, isA(&unknown), true, isA(&server)},
		{"server error json", func() Drill { return DrillServerError(0, true) }, isA(&rejected), true, isA(&server)},
		{"bad body", DrillBadBody, isA(&unknown), false, isA(&parse)},
		{"session expired", DrillSessionExpired, isA(&auth), false, isA(&auth)},
	}
	short := func(cfg *tradesmart.ClientConfig) { cfg.ReadTimeout = 200 * time.Millisecond }
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			b := newBroker(t)
			c := newClient(t, b, short)
			if err := b.FailNext("PlaceOrder", row.drill()); err != nil {
				t.Fatal(err)
			}
			if _, err := c.PlaceOrder(ctx, buy(1, "100")); !row.order(err) {
				t.Errorf("order err = %v (%T)", err, err)
			}

			if err := b.FailNext("Limits", row.drill()); err != nil {
				t.Fatal(err)
			}
			_, err := c.Margins(ctx)
			if row.retried && err != nil {
				t.Errorf("default client read err = %v, want success after a retry", err)
			}
			if !row.retried && !row.readError(err) {
				t.Errorf("default client read err = %v (%T)", err, err)
			}

			once := newClient(t, b, func(cfg *tradesmart.ClientConfig) { short(cfg); cfg.MaxRetries = 0 })
			if err := b.FailNext("Limits", row.drill()); err != nil {
				t.Fatal(err)
			}
			if _, err := once.Margins(ctx); !row.readError(err) {
				t.Errorf("MaxRetries 0 read err = %v (%T)", err, err)
			}
		})
	}
}
