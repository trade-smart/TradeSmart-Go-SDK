package tradesmart

import (
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
)

// retryPolicy is the read-retry schedule of one client (contract section 5.1): which failures are retried,
// how often, and the delay before each retry. It holds only settings and is safe for concurrent use.
type retryPolicy struct {
	// maxRetries is how many times a read is retried (ClientConfig.MaxRetries).
	maxRetries int
	// base and cap are ClientConfig.BackoffBase and BackoffCap.
	base, cap time.Duration
	// jitter returns a uniform integer in [0, n) for n > 0; it is called from any goroutine.
	jitter func(n int64) int64
}

// newRetryPolicy is the retry schedule of a validated configuration, with a concurrency-safe random
// source for the jitter.
func newRetryPolicy(cfg ClientConfig) retryPolicy {
	return retryPolicy{
		maxRetries: cfg.MaxRetries,
		base:       cfg.BackoffBase,
		cap:        cfg.BackoffCap,
		jitter:     rand.Int64N, //nolint:gosec // back-off jitter, not security
	}
}

// retryDelay decides whether a call whose attempt (0-based: the first call is attempt 0) failed with kind
// is tried again, and after how long. A state-changing call is never retried (contract section 5.2):
// the answer is always false for it, so the caller cannot retry one by mistake. A read is retried while
// attempt < maxRetries and kind is retried.
//
// The delay is retryAfter clamped to [0, cap] with no jitter when retryAfter is set (a negative value
// means "now"); else min(cap, base * 2^attempt) * (0.5 + U/2) with U uniform in [0, 1), that is at least
// half of min(cap, base * 2^attempt) and below it.
func (p retryPolicy) retryDelay(attempt int, retryAfter *time.Duration, kind failureKind,
	stateChanging bool) (time.Duration, bool) {
	attempt = max(attempt, 0)
	if stateChanging || attempt >= p.maxRetries || !kind.retried() {
		return 0, false
	}
	if retryAfter != nil {
		return min(max(*retryAfter, 0), p.cap), true
	}
	ceiling := p.cap
	if attempt < 62 && p.base <= p.cap>>attempt {
		ceiling = p.base << attempt
	}
	low := ceiling - ceiling/2 // at least half of ceiling, rounded up
	span := int64(ceiling - low)
	if span <= 0 {
		return low, true
	}
	return low + time.Duration(p.jitter(span)), true
}

// errorKind is the failureKind of an SDK error that is not a send-time failure, such as the error of a
// classified response: a *NetworkError, a *RequestTimeoutError, a server HTTP 429 *RateLimitError and a
// *ServerError are retried kinds; every other error (the client-side rate limiter's *RateLimitError, which
// has no HTTP status, included) is failureOther. A send-time failure has its own transport kind, which
// decides on its own: an SDK error raised by the caller's own hook is failureHookSDKError, never retried,
// whatever its class.
func errorKind(err error) failureKind {
	var rateLimit *RateLimitError
	var server *ServerError
	var network *NetworkError
	var timeout *RequestTimeoutError
	switch {
	case errors.As(err, &rateLimit):
		if rateLimit.HTTPStatus != nil {
			return failureRateLimit
		}
		return failureOther
	case errors.As(err, &server):
		return failureServer
	case errors.As(err, &network):
		return failureNetwork
	case errors.As(err, &timeout):
		return failureRequestTimeout
	default:
		return failureOther
	}
}

// retryAfterHeader reads the Retry-After header of a response: only on an HTTP 429, and only as a number of
// seconds (an optional sign, ASCII digits with an optional point, an optional exponent; surrounding
// whitespace ignored; the sign kept). An HTTP date, nan, inf, a number too large for a double (which the
// contract's reference reads as infinity) or any other text gives nil, as does a missing header ("").
// A value beyond the time.Duration range saturates; the retry delay caps it anyway.
func retryAfterHeader(httpStatus int, header string) *time.Duration {
	if httpStatus != http.StatusTooManyRequests {
		return nil
	}
	text := pyStrip(header)
	seconds, ok := parseDecimalText(text)
	if !ok {
		return nil
	}
	if _, err := strconv.ParseFloat(text, 64); err != nil {
		return nil // beyond the double range: infinite for the reference, so ignored
	}
	d := saturatedDuration(seconds)
	return &d
}

// saturatedDuration converts seconds to a duration rounded to the nanosecond, saturating at the ends of
// the time.Duration range.
func saturatedDuration(seconds decimal.Decimal) time.Duration {
	if d, ok := durationFromSeconds(seconds); ok {
		return d
	}
	if seconds.IsNegative() {
		return time.Duration(math.MinInt64)
	}
	return time.Duration(math.MaxInt64)
}
