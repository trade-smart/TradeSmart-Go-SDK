package tradesmarttest

import "time"

// drillKind names what an armed drill does.
type drillKind int

const (
	drillNone drillKind = iota
	drillReject
	drillTimeoutAfterSend
	drillConnectError
	drillRateLimit
	drillServerError
	drillBadBody
	drillSessionExpired
)

// Drill is one armed failure: build it with a Drill function (DrillReject, ...) and arm it with
// OfflineBroker.FailNext; it fires once, on the next call of that endpoint. A retried read never waits for a
// back-off; only DrillTimeoutAfterSend makes the test wait, for the client's ReadTimeout (set a short one).
// The zero Drill is not a drill.
type Drill struct {
	kind       drillKind
	message    string
	status     int
	retryAfter *time.Duration
	json       bool
}

// DrillReject answers Not_Ok with message as emsg (an order gets *tradesmart.OrderRejectedError).
func DrillReject(message string) Drill { return Drill{kind: drillReject, message: message} }

// DrillTimeoutAfterSend lets the call take effect (an order IS placed), then never answers: the request waits
// until the client's ClientConfig.ReadTimeout ends it (or the broker closes), so the client sees a real read
// timeout: an order gets *tradesmart.OrderStatusUnknownError, a read *tradesmart.RequestTimeoutError (and is
// retried, so set MaxRetries 0 to see it). Set a short ReadTimeout (for example 200 ms) in the configuration of a
// test that uses it; the default waits 10 s.
func DrillTimeoutAfterSend() Drill { return Drill{kind: drillTimeoutAfterSend} }

// DrillConnectError resets the connection as soon as the request head arrives, before its body is read:
// nothing takes effect and nothing is recorded. Unlike a real connect failure (and the Python reference's
// in-memory one), the SDK has written the request by then, so it cannot know nothing was executed: a read gets
// *tradesmart.NetworkError, and an order *tradesmart.OrderStatusUnknownError, not a definitive error.
func DrillConnectError() Drill { return Drill{kind: drillConnectError} }

// DrillRateLimit answers HTTP 429 with a JSON Not_Ok body (assumed shape) and, when retryAfter is not nil, a
// Retry-After header of that many seconds (*tradesmart.RateLimitError with RetryAfter).
func DrillRateLimit(retryAfter *time.Duration) Drill {
	d := Drill{kind: drillRateLimit}
	if retryAfter != nil {
		wait := *retryAfter
		d.retryAfter = &wait
	}
	return d
}

// DrillServerError answers an HTTP server error with this status (0 means 503; FailNext refuses one outside
// 500-599). With json false the body is an HTML gateway page, as a real gateway 5xx normally is: an order gets
// *tradesmart.OrderStatusUnknownError and a read *tradesmart.ServerError (after its retries). With json true
// the body is a JSON Not_Ok (assumed shape): an order gets *tradesmart.OrderRejectedError.
func DrillServerError(status int, json bool) Drill {
	if status == 0 {
		status = 503
	}
	return Drill{kind: drillServerError, status: status, json: json}
}

// DrillBadBody answers HTTP 200 with a body that is not JSON (a read gets *tradesmart.ResponseParseError).
func DrillBadBody() Drill { return Drill{kind: drillBadBody} }

// DrillSessionExpired answers HTTP 401 Not_Ok "Session Expired" (*tradesmart.AuthenticationError).
func DrillSessionExpired() Drill { return Drill{kind: drillSessionExpired} }
