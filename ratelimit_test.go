package tradesmart

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// Every timing test runs inside synctest.Test: time.Now and the limiter's timers use the bubble's fake
// clock, which moves only while every goroutine in the bubble is blocked, so the waits are exact.

// acquireTimed acquires a slot and returns the error and how long the call took.
func acquireTimed(ctx context.Context, r *rateLimiter, group, endpoint string) (time.Duration, error) {
	start := time.Now()
	err := r.acquire(ctx, group, endpoint)
	return time.Since(start), err
}

// acquireAtOnce acquires n slots, each of which must be granted without waiting.
func acquireAtOnce(t *testing.T, r *rateLimiter, group, endpoint string, n int) {
	t.Helper()
	for i := range n {
		took, err := acquireTimed(context.Background(), r, group, endpoint)
		if err != nil || took != 0 {
			t.Fatalf("call %d of %s: took %v, err %v; want at once", i+1, group, took, err)
		}
	}
}

// configWith returns the default configuration changed by edit.
func configWith(edit func(*ClientConfig)) ClientConfig {
	cfg := DefaultConfig()
	if edit != nil {
		edit(&cfg)
	}
	return cfg
}

// wantClientRateLimit checks err is the client-side *RateLimitError for PlaceOrder naming window, with
// RetryAfter set and no HTTP status.
func wantClientRateLimit(t *testing.T, err error, endpoint, message string, retryAfter time.Duration) {
	t.Helper()
	var rl *RateLimitError
	if !errors.As(err, &rl) {
		t.Fatalf("err = %v (%T), want a *RateLimitError", err, err)
	}
	if rl.Error() != message {
		t.Errorf("message = %q, want %q", rl.Error(), message)
	}
	if rl.Endpoint != endpoint {
		t.Errorf("Endpoint = %q, want %q", rl.Endpoint, endpoint)
	}
	if rl.HTTPStatus != nil {
		t.Errorf("HTTPStatus = %d, want nil (client-side)", *rl.HTTPStatus)
	}
	if rl.RetryAfter == nil || *rl.RetryAfter != retryAfter {
		t.Errorf("RetryAfter = %v, want %v", rl.RetryAfter, retryAfter)
	}
	var api *APIError
	if !errors.As(err, &api) {
		t.Errorf("a client-side RateLimitError is not an *APIError")
	}
}

func TestRateLimitTenOrdersInASecondThenTheEleventhWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
		took, err := acquireTimed(context.Background(), r, rateGroupOrders, "PlaceMultiOrder")
		if err != nil || took != time.Second {
			t.Fatalf("11th order: took %v, err %v; want a wait of exactly 1s", took, err)
		}
	})
}

func TestRateLimitConfiguredOrdersPerSecond(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) {
			c.OrderRateLimitPerSecond = 30
			c.AlgoID = "ALGO1"
		}), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 30)
		took, err := acquireTimed(context.Background(), r, rateGroupOrders, "PlaceOrder")
		if err != nil || took != time.Second {
			t.Fatalf("31st order: took %v, err %v; want a wait of exactly 1s", took, err)
		}
	})
}

func TestRateLimitSixHundredOrdersPerMinuteHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.OrderRateLimitMaxWait = time.Hour }), sdkLog{})
		start := time.Now()
		var stamps []time.Duration
		for range 630 {
			if err := r.acquire(context.Background(), rateGroupOrders, "PlaceOrder"); err != nil {
				t.Fatalf("acquire: %v", err)
			}
			stamps = append(stamps, time.Since(start))
		}
		// 10 per second for 60 seconds fill the minute; the 601st waits for the first to leave it.
		if stamps[599] != 59*time.Second || stamps[600] != 60*time.Second {
			t.Errorf("600th at %v, 601st at %v; want 59s and 60s", stamps[599], stamps[600])
		}
		checkWindows(t, stamps, []rateWindow{{10, time.Second, "second"}, {600, time.Minute, "minute"}})
	})
}

func TestRateLimitOrderWaitAboveTheMaximumFailsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.OrderRateLimitMaxWait = 500 * time.Millisecond }), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
		took, err := acquireTimed(context.Background(), r, rateGroupOrders, "PlaceOrder")
		if took != 0 {
			t.Errorf("the refusal took %v, want at once", took)
		}
		wantClientRateLimit(t, err, "PlaceOrder", "client-side rate limit for orders (10 per second)", time.Second)
		// The refusal recorded nothing: a second later ten orders pass again.
		time.Sleep(time.Second)
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
	})
}

func TestRateLimitOrderBothWindowsTieNamesThePerSecondWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		start := time.Now()
		for i := range 600 {
			if err := r.acquire(context.Background(), rateGroupOrders, "PlaceOrder"); err != nil {
				t.Fatalf("order %d: %v", i+1, err)
			}
		}
		if took := time.Since(start); took != 59*time.Second {
			t.Fatalf("600 orders took %v, want 59s", took)
		}
		// Both windows free in 1 s: a tie names the per-second window (raise mode shows the refusal; a wait
		// of 1 s is within the default cap).
		r.raise = true
		took, err := acquireTimed(context.Background(), r, rateGroupOrders, "PlaceOrder")
		if took != 0 {
			t.Errorf("the refusal took %v, want at once", took)
		}
		wantClientRateLimit(t, err, "PlaceOrder", "client-side rate limit for orders (10 per second)", time.Second)
	})
}

func TestRateLimitOrderMinuteWindowNamedWhenItIsTheOnlyOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 30 per second and a call every 100 ms: only the minute window fills.
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.OrderRateLimitPerSecond = 30; c.RateLimitMode = RateLimitRaise }), sdkLog{})
		for i := range 600 {
			if i > 0 {
				time.Sleep(100 * time.Millisecond)
			}
			if err := r.acquire(context.Background(), rateGroupOrders, "PlaceOrder"); err != nil {
				t.Fatalf("order %d: %v", i+1, err)
			}
		}
		time.Sleep(50 * time.Millisecond)
		err := r.acquire(context.Background(), rateGroupOrders, "PlaceOrder")
		wantClientRateLimit(t, err, "PlaceOrder", "client-side rate limit for orders (600 per minute)",
			50*time.Millisecond)
	})
}

func TestRateLimitOrderTotalWaitIsCapped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Two orders per second, and a cap of 1.5 s: the third order waits 1 s, the fifth would need 2 s.
		r := newRateLimiter(configWith(func(c *ClientConfig) {
			c.OrderRateLimitPerSecond = 2
			c.OrderRateLimitMaxWait = 1500 * time.Millisecond
		}), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 2)
		var wg sync.WaitGroup
		results := make([]error, 3)
		took := make([]time.Duration, 3)
		for i := range 3 {
			wg.Go(func() { took[i], results[i] = acquireTimed(context.Background(), r, rateGroupOrders, "PlaceOrder") })
			synctest.Wait()
		}
		wg.Wait()
		failed := 0
		for i := range 3 {
			if results[i] != nil {
				failed++
				if took[i] > 1500*time.Millisecond {
					t.Errorf("a refused order waited %v, more than the 1.5s cap", took[i])
				}
				continue
			}
			if took[i] != time.Second {
				t.Errorf("a granted order waited %v, want 1s", took[i])
			}
		}
		if failed != 1 {
			t.Errorf("%d of three waiting orders were refused, want 1", failed)
		}
	})
}

func TestRateLimitRaiseModeFailsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.RateLimitMode = RateLimitRaise }), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
		took, err := acquireTimed(context.Background(), r, rateGroupOrders, "PlaceOrder")
		if took != 0 {
			t.Errorf("the refusal took %v, want at once", took)
		}
		wantClientRateLimit(t, err, "PlaceOrder", "client-side rate limit for orders (10 per second)", time.Second)

		acquireAtOnce(t, r, rateGroupQuotes, "GetQuotes", 100)
		took, err = acquireTimed(context.Background(), r, rateGroupQuotes, "GetQuotesMultiple")
		if took != 0 {
			t.Errorf("the quotes refusal took %v, want at once", took)
		}
		wantClientRateLimit(t, err, "GetQuotesMultiple", "client-side rate limit for quotes (100 per second)", time.Second)

		acquireAtOnce(t, r, rateGroupOptionChain, "GetOptionChain", 5)
		_, err = acquireTimed(context.Background(), r, rateGroupOptionChain, "GetOptionChain")
		wantClientRateLimit(t, err, "GetOptionChain", "client-side rate limit for option_chain (5 per second)", time.Second)
	})
}

func TestRateLimitCancelDuringTheWaitConsumesNoSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
		ctx, cancel := context.WithCancel(context.Background())
		var took time.Duration
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			took, err = acquireTimed(ctx, r, rateGroupOrders, "PlaceOrder")
		}()
		time.Sleep(300 * time.Millisecond)
		cancel()
		<-done
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if took != 300*time.Millisecond {
			t.Errorf("the cancelled wait took %v, want 300ms", took)
		}
		// Had the cancelled call taken a slot at 300 ms, only nine orders would pass at 1 s.
		time.Sleep(700 * time.Millisecond)
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
	})
}

func TestRateLimitCancelledContextReturnsAtOnceAndConsumesNoSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		for _, group := range []string{rateGroupOrders, rateGroupQuotes, ""} {
			if err := r.acquire(ctx, group, "PlaceOrder"); !errors.Is(err, context.Canceled) {
				t.Errorf("group %q: err = %v, want context.Canceled", group, err)
			}
		}
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
	})
}

func TestRateLimitDeadlineShorterThanTheWaitEndsAtTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		acquireAtOnce(t, r, rateGroupQuotes, "GetQuotes", 100)
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		took, err := acquireTimed(ctx, r, rateGroupQuotes, "GetQuotes")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		if took != 300*time.Millisecond {
			t.Errorf("the call took %v, want to end at the 300ms deadline", took)
		}
		time.Sleep(700 * time.Millisecond)
		acquireAtOnce(t, r, rateGroupQuotes, "GetQuotes", 100)
	})
}

func TestRateLimitEightGoroutinesNeverExceedTheRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.OrderRateLimitMaxWait = time.Hour }), sdkLog{})
		start := time.Now()
		var mu sync.Mutex
		var stamps []time.Duration
		var wg sync.WaitGroup
		for range 8 {
			wg.Go(func() {
				for range 80 {
					if err := r.acquire(context.Background(), rateGroupOrders, "PlaceOrder"); err != nil {
						t.Errorf("acquire: %v", err)
						return
					}
					mu.Lock()
					stamps = append(stamps, time.Since(start))
					mu.Unlock()
				}
			})
		}
		wg.Wait()
		if len(stamps) != 640 {
			t.Fatalf("%d orders passed, want 640", len(stamps))
		}
		slices.Sort(stamps)
		checkWindows(t, stamps, []rateWindow{{10, time.Second, "second"}, {600, time.Minute, "minute"}})
		// The limiter wastes no slot: 600 in the first 60 s, the last 40 from 60 s to 63 s.
		if last := stamps[len(stamps)-1]; last != 63*time.Second {
			t.Errorf("the last order passed at %v, want 63s", last)
		}
	})
}

func TestRateLimitOptionChainSixthCallInASecondWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		acquireAtOnce(t, r, rateGroupOptionChain, "GetOptionChain", 5)
		took, err := acquireTimed(context.Background(), r, rateGroupOptionChain, "GetOptionChain")
		if err != nil || took != time.Second {
			t.Fatalf("6th call: took %v, err %v; want a wait of exactly 1s", took, err)
		}
	})
}

func TestRateLimitOptionChainMinuteWindowWaitsWithoutACap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// The orders' 1 s cap does not apply: the 61st chain call waits for the minute window to move.
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		start := time.Now()
		var stamps []time.Duration
		for range 61 {
			if err := r.acquire(context.Background(), rateGroupOptionChain, "GetOptionChain"); err != nil {
				t.Fatalf("acquire: %v", err)
			}
			stamps = append(stamps, time.Since(start))
		}
		if stamps[59] != 11*time.Second || stamps[60] != 60*time.Second {
			t.Errorf("60th at %v, 61st at %v; want 11s and 60s", stamps[59], stamps[60])
		}
	})
}

func TestRateLimitQuotesAndTPSeriesGroups(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		for _, group := range []string{rateGroupQuotes, rateGroupTPSeries} {
			acquireAtOnce(t, r, group, "X", 100)
			took, err := acquireTimed(context.Background(), r, group, "X")
			if err != nil || took != time.Second {
				t.Fatalf("101st %s call: took %v, err %v; want a wait of exactly 1s", group, took, err)
			}
		}
	})
}

// takeSpread acquires n slots of group at 50 a second (never the per-second window), each at once.
func takeSpread(t *testing.T, r *rateLimiter, group, endpoint string, n int) {
	t.Helper()
	for i := range n {
		if i > 0 {
			time.Sleep(20 * time.Millisecond)
		}
		if err := r.acquire(context.Background(), group, endpoint); err != nil {
			t.Fatalf("call %d of %s: %v", i+1, group, err)
		}
	}
}

func TestRateLimitTPSeriesAllows500PerMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.RateLimitMode = RateLimitRaise }), sdkLog{})
		takeSpread(t, r, rateGroupTPSeries, "TPSeries", 500)
		time.Sleep(time.Second)
		err := r.acquire(context.Background(), rateGroupTPSeries, "TPSeries")
		wantClientRateLimit(t, err, "TPSeries", "client-side rate limit for tpseries (500 per minute)",
			49020*time.Millisecond) // the first call (t=0) leaves the window at 60 s; now is 10.98 s
	})
}

func TestRateLimitQuotesStillAllow1000PerMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.RateLimitMode = RateLimitRaise }), sdkLog{})
		takeSpread(t, r, rateGroupQuotes, "GetQuotes", 1000)
		time.Sleep(time.Second)
		err := r.acquire(context.Background(), rateGroupQuotes, "GetQuotes")
		wantClientRateLimit(t, err, "GetQuotes", "client-side rate limit for quotes (1000 per minute)",
			39020*time.Millisecond) // now is 20.98 s
	})
}

func TestRateLimitGroupsAreIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(DefaultConfig(), sdkLog{})
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10)
		acquireAtOnce(t, r, rateGroupQuotes, "GetQuotes", 100)
		acquireAtOnce(t, r, rateGroupTPSeries, "TPSeries", 100)
		acquireAtOnce(t, r, rateGroupOptionChain, "GetOptionChain", 5)
	})
}

func TestRateLimitNoGroupNeverWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.RateLimitMode = RateLimitRaise }), sdkLog{})
		acquireAtOnce(t, r, "", "ModifyOrder", 5000)
	})
}

func TestRateLimitUnknownGroupIsAnError(t *testing.T) {
	r := newRateLimiter(DefaultConfig(), sdkLog{})
	err := r.acquire(context.Background(), "no_such_group", "Limits")
	var cfgErr *ConfigurationError
	if !errors.As(err, &cfgErr) || !strings.Contains(err.Error(), "rate limit group") {
		t.Fatalf("err = %v, want a *ConfigurationError about the rate limit group", err)
	}
}

func TestRateLimitEveryRequestNameGroupIsKnown(t *testing.T) {
	vectors := loadVectors(t, "request_names.json")
	r := newRateLimiter(DefaultConfig(), sdkLog{})
	for _, tc := range vectors.Cases {
		expected := tc.Expected.(*RawObject)
		group, _ := expected.Get("rate_group")
		name, ok := group.(string)
		if !ok {
			continue
		}
		if err := r.acquire(context.Background(), name, "X"); err != nil {
			t.Errorf("%s: rate group %q: %v", tc.Name, name, err)
		}
	}
}

// Several accounts in one process: each client has its own limiter, so one account's saturated window
// never delays another's orders.
func TestRateLimitTwoLimitersAreIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := newRateLimiter(DefaultConfig(), sdkLog{})
		second := newRateLimiter(DefaultConfig(), sdkLog{})
		acquireAtOnce(t, first, rateGroupOrders, "PlaceOrder", 10)

		var firstTook time.Duration
		var firstErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			firstTook, firstErr = acquireTimed(context.Background(), first, rateGroupOrders, "PlaceOrder")
		}()
		synctest.Wait() // the first account's 11th order is now waiting
		took, err := acquireTimed(context.Background(), second, rateGroupOrders, "PlaceOrder")
		if err != nil || took != 0 {
			t.Errorf("the second account's first order: took %v, err %v; want at once", took, err)
		}
		acquireAtOnce(t, second, rateGroupOrders, "PlaceOrder", 9)
		<-done
		if firstErr != nil || firstTook != time.Second {
			t.Errorf("the first account's 11th order: took %v, err %v; want a wait of 1s", firstTook, firstErr)
		}
	})
}

// checkWindows fails when sorted stamps ever put more calls into a window than it allows.
func checkWindows(t *testing.T, stamps []time.Duration, windows []rateWindow) {
	t.Helper()
	for _, w := range windows {
		for i := w.count; i < len(stamps); i++ {
			if stamps[i]-stamps[i-w.count] < w.length {
				t.Fatalf("%d calls within %v (from %v to %v), the limit is %d",
					w.count+1, w.length, stamps[i-w.count], stamps[i], w.count)
			}
		}
	}
}

// waitFor looks ahead without recording: how long until n more calls fit one window of a group.
func TestRateLimitWaitForLooksAheadWithoutRecording(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRateLimiter(configWith(func(c *ClientConfig) { c.OrderRateLimitPerMinute = 12 }), sdkLog{})
		if wait, ok := r.waitFor(rateGroupOrders, 12, time.Minute); !ok || wait != 0 {
			t.Fatalf("empty limiter: waitFor = %v, %v; want 0, true", wait, ok)
		}
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 10) // waitFor recorded nothing
		if wait, ok := r.waitFor(rateGroupOrders, 2, time.Minute); !ok || wait != 0 {
			t.Fatalf("2 of 2 free: waitFor = %v, %v; want 0, true", wait, ok)
		}
		if wait, ok := r.waitFor(rateGroupOrders, 3, time.Minute); !ok || wait != time.Minute {
			t.Fatalf("3 with 2 free: waitFor = %v, %v; want 1m, true", wait, ok)
		}
		time.Sleep(20 * time.Second)
		if wait, ok := r.waitFor(rateGroupOrders, 12, time.Minute); !ok || wait != 40*time.Second {
			t.Fatalf("12 with 2 free: waitFor = %v, %v; want 40s, true", wait, ok)
		}
		// Still nothing recorded: two more fit the minute at once.
		acquireAtOnce(t, r, rateGroupOrders, "PlaceOrder", 2)
		if wait, ok := r.waitFor(rateGroupOrders, 13, time.Minute); ok {
			t.Fatalf("13 in a window of 12: waitFor = %v, true; want false", wait)
		}
		if _, ok := r.waitFor(rateGroupOrders, 1, time.Hour); ok {
			t.Fatal("a window the group does not have: want false")
		}
		if _, ok := r.waitFor("no_such_group", 1, time.Minute); ok {
			t.Fatal("an unknown group: want false")
		}
		if _, ok := r.waitFor(rateGroupOrders, 0, time.Minute); ok {
			t.Fatal("n below 1: want false")
		}
	})
}
