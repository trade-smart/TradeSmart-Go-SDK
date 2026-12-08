package tradesmart

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// TestConformanceRetrySchedule runs every case of retry_schedule.json: the delay before a read's retry
// (with the jitter pinned at both ends of its range), the retry decision by error class, and the
// Retry-After header.
func TestConformanceRetrySchedule(t *testing.T) {
	vectors := loadVectors(t, "retry_schedule.json")
	if len(vectors.Cases) != 35 {
		t.Fatalf("retry_schedule.json has %d cases, want 35 (a case was added or removed: check this test)",
			len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "retry_schedule.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			switch fn := vectorString(t, input, "function"); fn {
			case "delay":
				checkRetryDelayCase(t, input, expected)
			case "should_retry":
				checkShouldRetryCase(t, input, expected)
			case "retry_after_header":
				checkRetryAfterHeaderCase(t, input, expected)
			default:
				t.Fatalf("unknown function %q", fn)
			}
		})
	}
}

// checkRetryDelayCase checks one delay case with the jitter at its lowest (the range's minimum, exactly)
// and at its highest (still below the exclusive maximum).
func checkRetryDelayCase(t *testing.T, input, expected *RawObject) {
	t.Helper()
	attempt := vectorInt(t, input, "attempt")
	retryAfter := vectorRetryAfter(t, input)
	low := vectorSeconds(t, expected, "min")
	high := vectorSeconds(t, expected, "max")
	for _, jitter := range []struct {
		name string
		fn   func(n int64) int64
	}{
		{"lowest jitter", func(int64) int64 { return 0 }},
		{"highest jitter", func(n int64) int64 { return n - 1 }},
	} {
		p := vectorPolicy(t, input, attempt+1, jitter.fn) // the delay cases are about the delay, not the count
		got, retry := p.retryDelay(attempt, retryAfter, failureConnectError, false)
		if !retry {
			t.Fatalf("%s: retryDelay says no retry, want a delay", jitter.name)
		}
		if low == high {
			if got != low {
				t.Errorf("%s: delay = %v, want exactly %v", jitter.name, got, low)
			}
			continue
		}
		if got < low || got >= high {
			t.Errorf("%s: delay = %v, want in [%v, %v)", jitter.name, got, low, high)
		}
		if jitter.name == "lowest jitter" && got != low {
			t.Errorf("lowest jitter: delay = %v, want the minimum %v", got, low)
		}
	}
}

// checkShouldRetryCase checks one retry decision: the vector's error class is built as an SDK error (a
// RateLimitError as a server 429) and its kind decides, with the case's attempt, state-changing flag and
// max_retries.
func checkShouldRetryCase(t *testing.T, input, expected *RawObject) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.MaxRetries = vectorInt(t, input, "max_retries")
	p := newRetryPolicy(cfg)
	err := vectorErrorOfClass(t, vectorString(t, input, "error"))
	_, retry := p.retryDelay(vectorInt(t, input, "attempt"), nil, errorKind(err), vectorBool(t, input, "state_changing"))
	if want := vectorBool(t, expected, "retry"); retry != want {
		t.Errorf("retry = %v, want %v", retry, want)
	}
}

// checkRetryAfterHeaderCase checks one Retry-After header (a null header is a missing one).
func checkRetryAfterHeaderCase(t *testing.T, input, expected *RawObject) {
	t.Helper()
	header := ""
	if v, _ := input.Get("header"); v != nil {
		header = vectorString(t, input, "header")
	}
	got := retryAfterHeader(vectorInt(t, input, "http_status"), header)
	want := vectorRetryAfterValue(t, expected, "retry_after")
	switch {
	case want == nil && got != nil:
		t.Errorf("retry after = %v, want none", *got)
	case want != nil && got == nil:
		t.Errorf("retry after = none, want %v", *want)
	case want != nil && *got != *want:
		t.Errorf("retry after = %v, want %v", *got, *want)
	}
}

// vectorPolicy is a retry policy with the case's base and cap, maxRetries retries and a pinned jitter.
func vectorPolicy(t *testing.T, input *RawObject, maxRetries int, jitter func(n int64) int64) retryPolicy {
	t.Helper()
	cfg := DefaultConfig()
	cfg.BackoffBase = vectorSeconds(t, input, "base")
	cfg.BackoffCap = vectorSeconds(t, input, "cap")
	cfg.MaxRetries = maxRetries
	p := newRetryPolicy(cfg)
	p.jitter = jitter
	return p
}

// vectorRetryAfter reads a delay case's retry_after: null, a number of seconds, or the strings NaN and
// Infinity. A time.Duration cannot hold a non-finite value, and retryAfterHeader never yields one, so a
// non-finite retry_after reaches the policy as no retry_after at all; the vector expects the back-off for it.
func vectorRetryAfter(t *testing.T, input *RawObject) *time.Duration {
	t.Helper()
	v, _ := input.Get("retry_after")
	if s, ok := v.(string); ok {
		if s != "NaN" && s != "Infinity" {
			t.Fatalf("retry_after %q is neither a number nor NaN / Infinity", s)
		}
		return nil
	}
	return vectorRetryAfterValue(t, input, "retry_after")
}

// vectorRetryAfterValue reads a number of seconds that may be null.
func vectorRetryAfterValue(t *testing.T, o *RawObject, key string) *time.Duration {
	t.Helper()
	if v, _ := o.Get(key); v == nil {
		return nil
	}
	d := vectorSeconds(t, o, key)
	return &d
}

// vectorSeconds reads a number of seconds as an exact duration.
func vectorSeconds(t *testing.T, o *RawObject, key string) time.Duration {
	t.Helper()
	v, _ := o.Get(key)
	n, ok := v.(json.Number)
	if !ok {
		t.Fatalf("vector field %s is %T, want a number", key, v)
	}
	dec, ok := parseDecimalText(string(n))
	if !ok {
		t.Fatalf("vector field %s: %q is not a decimal", key, n)
	}
	d, ok := durationFromSeconds(dec)
	if !ok {
		t.Fatalf("vector field %s: %q is outside the duration range", key, n)
	}
	return d
}

// vectorErrorOfClass builds an SDK error of the vector's class name; a RateLimitError is a server 429.
func vectorErrorOfClass(t *testing.T, class string) error {
	t.Helper()
	status := http.StatusTooManyRequests
	switch class {
	case "APIError":
		return &APIError{}
	case "AuthenticationError":
		return &AuthenticationError{}
	case "NetworkError":
		return &NetworkError{}
	case "NotFoundError":
		return &NotFoundError{}
	case "RateLimitError":
		return &RateLimitError{APIError: APIError{HTTPStatus: &status}}
	case "RequestTimeoutError":
		return &RequestTimeoutError{}
	case "ResponseParseError":
		return &ResponseParseError{}
	case "ServerError":
		return &ServerError{}
	default:
		t.Fatalf("unknown error class %q", class)
		return nil
	}
}
