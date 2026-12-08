package tradesmart

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// allFailureKinds lists every failureKind constant.
var allFailureKinds = []failureKind{
	failureOther, failureConnectError, failureConnectTimeout, failurePoolTimeout, failureReadTimeout,
	failureWriteTimeout, failureConnectionReset, failureRemoteProtocolError, failureDecodingError,
	failureHookException, failureHookSDKError, failureCancelled, failureNetwork, failureRequestTimeout,
	failureRateLimit, failureServer,
}

// failureKindNamed finds the kind whose String is name.
func failureKindNamed(t *testing.T, name string) failureKind {
	t.Helper()
	for _, k := range allFailureKinds {
		if k.String() == name {
			return k
		}
	}
	t.Fatalf("no failureKind is named %q", name)
	return failureOther
}

// TestFailureKindsCoverTheTransportVectors: every failure kind of transport_failures.json has a constant
// (keyboard_interrupt is the caller's cancellation), and a read is retried after exactly the kinds whose
// read case expects three requests (max_retries 2).
func TestFailureKindsCoverTheTransportVectors(t *testing.T) {
	vectors := loadVectors(t, "transport_failures.json")
	reads := 0
	for _, tc := range vectors.Cases {
		input := tc.Input.(*RawObject)
		kind := failureKindNamed(t, vectorString(t, input, "failure"))
		if vectorString(t, input, "call") != "limits" {
			continue
		}
		reads++
		t.Run(tc.Name, func(t *testing.T) {
			p := newRetryPolicy(DefaultConfig())
			attempts := 1
			for attempts < 10 {
				if _, retry := p.retryDelay(attempts-1, nil, kind, false); !retry {
					break
				}
				attempts++
			}
			if want := vectorInt(t, tc.Expected.(*RawObject), "requests"); attempts != want {
				t.Errorf("a read failing with %v makes %d requests, want %d", kind, attempts, want)
			}
		})
	}
	if reads != 11 {
		t.Fatalf("transport_failures.json has %d read cases, want 11", reads)
	}
}

func TestFailureKindNamesAreDistinct(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range allFailureKinds {
		name := k.String()
		if name == "" || seen[name] {
			t.Errorf("kind %d has the empty or repeated name %q", int(k), name)
		}
		seen[name] = true
	}
	if got := failureKind(len(allFailureKinds)).String(); got != "other" {
		t.Errorf("an out-of-range kind is named %q, want other", got)
	}
}

func TestRetryDelayNeverRetriesAStateChangingCall(t *testing.T) {
	p := newRetryPolicy(DefaultConfig())
	for _, k := range allFailureKinds {
		if _, retry := p.retryDelay(0, nil, k, true); retry {
			t.Errorf("a state-changing call failing with %v is retried", k)
		}
	}
}

func TestRetryDelayRetriesOnlyTheRetriedKinds(t *testing.T) {
	p := newRetryPolicy(DefaultConfig())
	retried := map[failureKind]bool{
		failureConnectError: true, failureConnectTimeout: true, failurePoolTimeout: true, failureReadTimeout: true,
		failureWriteTimeout: true, failureConnectionReset: true, failureRemoteProtocolError: true,
		failureDecodingError: true, failureNetwork: true, failureRequestTimeout: true, failureRateLimit: true,
		failureServer: true,
	}
	for _, k := range allFailureKinds {
		if _, retry := p.retryDelay(0, nil, k, false); retry != retried[k] {
			t.Errorf("a read failing with %v: retry = %v, want %v", k, retry, retried[k])
		}
	}
}

func TestErrorKindOfEachClass(t *testing.T) {
	status := http.StatusTooManyRequests
	cases := []struct {
		name string
		err  error
		want failureKind
	}{
		{"network", &NetworkError{}, failureNetwork},
		{"timeout", &RequestTimeoutError{}, failureRequestTimeout},
		{"server 429", &RateLimitError{APIError: APIError{HTTPStatus: &status}}, failureRateLimit},
		{"client-side rate limit", &RateLimitError{}, failureOther},
		{"server error", &ServerError{}, failureServer},
		{"api", &APIError{}, failureOther},
		{"rejected", &OrderRejectedError{}, failureOther},
		{"unknown outcome", &OrderStatusUnknownError{}, failureOther},
		{"configuration", &ConfigurationError{}, failureOther},
		{"cancelled", context.Canceled, failureOther},
		{"plain", errors.New("boom"), failureOther},
		{"nil", nil, failureOther},
	}
	for _, tc := range cases {
		if got := errorKind(tc.err); got != tc.want {
			t.Errorf("%s: errorKind = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRetryDelayBackoffNeverOverflows(t *testing.T) {
	p := newRetryPolicy(DefaultConfig())
	p.maxRetries = 1 << 20
	p.jitter = func(n int64) int64 { return n - 1 }
	for _, attempt := range []int{10, 62, 63, 64, 1000, 1 << 19} {
		got, retry := p.retryDelay(attempt, nil, failureNetwork, false)
		if !retry || got < 4*time.Second || got >= 8*time.Second {
			t.Errorf("attempt %d: delay = %v (retry %v), want in [4s, 8s)", attempt, got, retry)
		}
	}
}

func TestRetryDelayTreatsANegativeAttemptAsTheFirst(t *testing.T) {
	p := newRetryPolicy(DefaultConfig())
	p.jitter = func(int64) int64 { return 0 }
	if got, retry := p.retryDelay(-3, nil, failureNetwork, false); !retry || got != 250*time.Millisecond {
		t.Errorf("delay = %v (retry %v), want 250ms", got, retry)
	}
}

func TestRetryDelayDefaultJitterStaysInRange(t *testing.T) {
	p := newRetryPolicy(DefaultConfig())
	for range 1000 {
		got, _ := p.retryDelay(1, nil, failureNetwork, false)
		if got < 500*time.Millisecond || got >= time.Second {
			t.Fatalf("delay = %v, want in [500ms, 1s)", got)
		}
	}
}

func TestRetryAfterHeaderEdges(t *testing.T) {
	maxDuration := time.Duration(1<<63 - 1)
	cases := []struct {
		header string
		want   *time.Duration
	}{
		{"", nil},
		{"   ", nil},
		{"+2", durationPtr(2 * time.Second)},
		{".5", durationPtr(500 * time.Millisecond)},
		{"2.", durationPtr(2 * time.Second)},
		{"1e1", durationPtr(10 * time.Second)},
		{"\t3\n", durationPtr(3 * time.Second)},
		{"1e300", &maxDuration},
		{"1e400", nil},
		{"1e-400", durationPtr(0)},
		{"-1e300", durationPtr(time.Duration(-1 << 63))},
		{"Infinity", nil},
		{"NaN", nil},
		{"1_000", nil},
		{"3s", nil},
		{"0x10", nil},
	}
	for _, tc := range cases {
		got := retryAfterHeader(http.StatusTooManyRequests, tc.header)
		switch {
		case tc.want == nil && got != nil:
			t.Errorf("%q: retry after = %v, want none", tc.header, *got)
		case tc.want != nil && (got == nil || *got != *tc.want):
			t.Errorf("%q: retry after = %v, want %v", tc.header, got, *tc.want)
		}
	}
}

func TestRetryAfterHugeValueIsCappedInTheDelay(t *testing.T) {
	p := newRetryPolicy(DefaultConfig())
	after := retryAfterHeader(http.StatusTooManyRequests, "1e300")
	if got, retry := p.retryDelay(0, after, failureRateLimit, false); !retry || got != 8*time.Second {
		t.Errorf("delay = %v (retry %v), want the cap 8s", got, retry)
	}
}

func durationPtr(d time.Duration) *time.Duration { return &d }

func TestRetryDelayOfAOneNanosecondCeilingIsThatNanosecond(t *testing.T) {
	p := newRetryPolicy(configWith(func(c *ClientConfig) { c.BackoffBase, c.BackoffCap = 1, 1 }))
	if got, retry := p.retryDelay(0, nil, failureNetwork, false); !retry || got != 1 {
		t.Errorf("delay = %v (retry %v), want 1ns (no whole nanosecond lies in [0.5ns, 1ns))", got, retry)
	}
}
