package tradesmart

import (
	"context"
	"errors"
	"io/fs"
	"testing"
	"time"
)

// The default configuration (wait, 1 s, 10 per second) takes 25 slices: the limiter waits for the next
// second instead of stopping part-way.
func TestSliceRateFitAcceptsTheDefaultConfiguration(t *testing.T) {
	if err := checkSliceRateFit(25, DefaultConfig()); err != nil {
		t.Fatalf("25 slices refused by the default configuration: %v", err)
	}
	if err := checkSliceRateFit(601, DefaultConfig()); err == nil {
		t.Fatal("601 slices accepted with order_rate_limit_per_minute 600")
	}
}

// Room the limiter would wait for (within order_rate_limit_max_wait) lets the order go ahead; raise mode, a
// longer wait, or no room at all refuses it with RetryAfter the wait.
func TestSliceRoom(t *testing.T) {
	wait := DefaultConfig()
	raise := configWith(func(c *ClientConfig) { c.RateLimitMode = RateLimitRaise })
	cases := []struct {
		name    string
		wait    time.Duration
		fits    bool
		cfg     ClientConfig
		refused bool
	}{
		{"room now", 0, true, raise, false},
		{"room within the maximum wait", 900 * time.Millisecond, true, wait, false},
		{"room at exactly the maximum wait", time.Second, true, wait, false},
		{"room beyond the maximum wait", 1001 * time.Millisecond, true, wait, true},
		{"raise mode never waits", time.Millisecond, true, raise, true},
		{"never room", 0, false, wait, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkSliceRoom(tc.wait, tc.fits, tc.cfg)
			if !tc.refused {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				return
			}
			var limited *RateLimitError
			if !errors.As(err, &limited) || limited.RetryAfter == nil || *limited.RetryAfter != tc.wait ||
				limited.Endpoint != "PlaceOrder" || limited.HTTPStatus != nil {
				t.Fatalf("err = %v, want the client-side *RateLimitError with RetryAfter %v", err, tc.wait)
			}
		})
	}
}

// The summary names what interrupted a run: the context error, else the error's type.
func TestSliceInterruptionName(t *testing.T) {
	for err, want := range map[error]string{
		context.Canceled:         "context.Canceled",
		context.DeadlineExceeded: "context.DeadlineExceeded",
		fs.ErrNotExist:           "*errors.errorString",
	} {
		if got := interruptionName(err); got != want {
			t.Errorf("interruptionName(%T) = %q, want %q", err, got, want)
		}
	}
}
