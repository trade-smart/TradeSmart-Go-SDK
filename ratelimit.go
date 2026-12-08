package tradesmart

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"
)

// The client-side rate limits of contract section 3.4: a sliding window per client instance and per group,
// and a call is recorded only when it is allowed.
//
//	group          endpoints                       limits
//	orders         PlaceOrder, PlaceMultiOrder,    OrderRateLimitPerSecond / 1 s and OrderRateLimitPerMinute / 60 s
//	               ModifyOrder, CancelOrder,       (GTT, OCO and iceberg calls are not counted)
//	               ExitSNOOrder
//	quotes         GetQuotes, GetQuotesMultiple    100 / 1 s and 1000 / 60 s
//	tpseries       TPSeries                        100 / 1 s and 1000 / 60 s
//	option_chain   GetOptionChain                  5 / 1 s and 60 / 60 s (fixed: not a setting)
//
// In RateLimitWait mode a call waits until its group's windows allow it; an order call's total wait (place,
// modify, cancel or exit) is capped at OrderRateLimitMaxWait, beyond which it fails with a *RateLimitError
// (RetryAfter the needed wait, no HTTP status) and nothing is recorded; the other groups wait without a
// cap. When both windows refuse, the message names the one with the longer wait, the per-second window on a
// tie, and RetryAfter is that wait. In RateLimitRaise mode the
// *RateLimitError comes at once. Each wait is logged at DEBUG on tradesmart.transport ("rate limit wait",
// attributes endpoint and wait; never a refusal). Waiting calls are not served in
// arrival order: each sleeps its own computed wait and they race for the freed slot. The limiter starts no
// goroutine and holds a lock only while it checks a window, never while it waits.

// rateWindow allows at most count calls in any length-long window; unit names it in a refusal message.
type rateWindow struct {
	count  int
	length time.Duration
	unit   string
}

// describe is the message suffix naming the window, for example " (10 per second)".
func (w rateWindow) describe() string {
	return " (" + strconv.Itoa(w.count) + " per " + w.unit + ")"
}

// rateGroup is one group's windows and the instants of its most recent calls.
type rateGroup struct {
	name    string
	capped  bool // the total wait of one call is capped at OrderRateLimitMaxWait (the orders group)
	windows []rateWindow

	mu     sync.Mutex
	stamps []time.Time // a ring of the most recent calls, as long as the largest window count
	next   int         // where the next call is recorded
	size   int         // how many stamps are recorded
}

func newRateGroup(name string, capped bool, windows ...rateWindow) *rateGroup {
	longest := 1
	for i := range windows {
		windows[i].count = max(windows[i].count, 1) // a validated configuration has at least 1
		longest = max(longest, windows[i].count)
	}
	return &rateGroup{name: name, capped: capped, windows: windows, stamps: make([]time.Time, longest)}
}

// tryAcquire records a call now and returns ok, or returns how long to wait, the window that refused and
// the instant of the check, recording nothing.
func (g *rateGroup) tryAcquire() (wait time.Duration, refusing rateWindow, now time.Time, ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now = time.Now()
	for _, w := range g.windows {
		if g.size < w.count {
			continue
		}
		oldest := g.stamps[(g.next-w.count+len(g.stamps))%len(g.stamps)]
		if needed := w.length - now.Sub(oldest); needed > wait {
			wait, refusing = needed, w
		}
	}
	if wait > 0 {
		return wait, refusing, now, false
	}
	g.stamps[g.next] = now
	g.next = (g.next + 1) % len(g.stamps)
	g.size = min(g.size+1, len(g.stamps))
	return 0, rateWindow{}, now, true
}

// rateLimiter holds the rate windows of one client. Its group table is built once and only read after;
// each group's state has its own lock. Safe for concurrent use.
type rateLimiter struct {
	raise   bool
	log     sdkLog
	maxWait time.Duration
	groups  map[string]*rateGroup
}

// newRateLimiter is the limiter of one client with a validated configuration: the order limits, the mode
// and the orders' maximum wait.
func newRateLimiter(cfg ClientConfig, log sdkLog) *rateLimiter {
	second := func(n int) rateWindow { return rateWindow{n, time.Second, "second"} }
	minute := func(n int) rateWindow { return rateWindow{n, time.Minute, "minute"} }
	return &rateLimiter{
		log:     log,
		raise:   cfg.RateLimitMode == RateLimitRaise,
		maxWait: cfg.OrderRateLimitMaxWait,
		groups: map[string]*rateGroup{
			rateGroupOrders: newRateGroup(rateGroupOrders, true,
				second(cfg.OrderRateLimitPerSecond), minute(cfg.OrderRateLimitPerMinute)),
			rateGroupQuotes:      newRateGroup(rateGroupQuotes, false, second(100), minute(1000)),
			rateGroupTPSeries:    newRateGroup(rateGroupTPSeries, false, second(100), minute(1000)),
			rateGroupOptionChain: newRateGroup(rateGroupOptionChain, false, second(5), minute(60)),
		},
	}
}

// acquire takes a slot of group for one attempt of endpoint (retries included), waiting as the mode says.
// group "" (an endpoint without a limit) never waits. It returns ctx.Err() when ctx is done before a slot
// is taken, at once or during the wait (a deadline shorter than the wait ends the call at the deadline);
// a *RateLimitError when the mode or an order's maximum wait refuses; a *ConfigurationError for a group the
// limiter does not know. Only a nil return records the call.
func (r *rateLimiter) acquire(ctx context.Context, group, endpoint string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if group == "" {
		return nil
	}
	g, ok := r.groups[group]
	if !ok {
		return newConfigurationError("unknown client-side rate limit group")
	}
	var deadline time.Time
	refused := false
	for {
		wait, window, now, ok := g.tryAcquire()
		if ok {
			return nil
		}
		if !refused {
			deadline, refused = now.Add(r.maxWait), true
		}
		if r.raise || (g.capped && wait > deadline.Sub(now)) {
			return clientRateLimitError("client-side rate limit for "+g.name+window.describe(), endpoint, wait)
		}
		r.log.log(ctx, logTransport, slog.LevelDebug, safe("rate limit wait"),
			safeString("endpoint", safe(endpoint)), safeDuration("wait", wait))
		if err := sleepContext(ctx, wait); err != nil {
			return err
		}
	}
}

// sleepContext waits for d, or returns ctx.Err() as soon as ctx is done; its timer is always stopped.
func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// waitFor looks ahead without recording anything: how long from now until n more calls of group fit its
// window of the given length (0 when they fit now). ok is false when they never can: n below 1 or above
// the window's count, an unknown group, or a group without such a window. The sliced orders use it to
// refuse an order the current minute has no room for before its first slice.
func (r *rateLimiter) waitFor(group string, n int, length time.Duration) (wait time.Duration, ok bool) {
	g, known := r.groups[group]
	if !known || n < 1 {
		return 0, false
	}
	for _, w := range g.windows {
		if w.length == length {
			if n > w.count {
				return 0, false
			}
			return g.waitFor(n, w), true
		}
	}
	return 0, false
}

// waitFor is how long until n more calls fit window w (n at most w.count), recording nothing: the calls
// still inside the window, oldest first, must leave room for n, so the first ones beyond that room must
// have left it.
func (g *rateGroup) waitFor(n int, w rateWindow) time.Duration {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	active := make([]time.Time, 0, g.size)
	for i := range g.size {
		stamp := g.stamps[(g.next-g.size+i+len(g.stamps))%len(g.stamps)]
		if now.Sub(stamp) < w.length {
			active = append(active, stamp)
		}
	}
	mustLeave := len(active) - (w.count - n)
	if mustLeave <= 0 {
		return 0
	}
	return max(0, active[mustLeave-1].Add(w.length).Sub(now))
}
