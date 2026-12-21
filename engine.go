package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// The one call path of every client method (contract sections 2.5, 3.4, 4.2, 5.1 to 5.6 and 6.3; design
// section 7.8). Per attempt: the token check, the rate limit (taken before every attempt, retries
// included; its own refusal is never retried), a check of ctx, the body built once (before anything counts
// as sent), the send (the transport waits for a connection permit, hands the request to net/http and
// reports the written head through OnSent), the classification with the canonical endpoint name and flag,
// and the decoding. A read is retried as contract section 5.1 says, decided on the failure kind (a send
// failure's own kind, never the class of the error it becomes); a state-changing call is sent at most once.
// An order endpoint gets one outcome line (outcomelog.go).
//
// Cancellation of ctx: before the request was handed over (the rate-limit wait, the permit wait, a retry's
// back-off) nothing is sent, no outcome line is logged and the call returns ctx's error; after the head was
// written a state-changing call returns an *OrderStatusUnknownError that unwraps to ctx's error (logged
// unknown with the "outcome unknown" WARNING) and a read returns ctx's error. Close cancels every call in
// flight the same way, with the closed-client error instead of ctx's.

// callSpec describes one call in full before anything is sent. The engine normalises it (normalized), so
// the safety rules cannot be bypassed by a spec: the endpoint takes its documented spelling, a name the
// rules know is state-changing and keeps its rate group, an endpoint with success words of its own is
// state-changing, and a state-changing call never takes the empty signal.
type callSpec[T any] struct {
	// endpoint is the endpoint name.
	endpoint string
	// payload is the wire payload, an object (toOrdered).
	payload orderedValue
	// stateChanging marks a call that is sent at most once and never retried.
	stateChanging bool
	// rateGroup is the client-side rate group, "" for none.
	rateGroup string
	// expect is the success shape.
	expect expectShape
	// allowEmpty makes a Not_Ok "no data" reply the empty signal (reads only).
	allowEmpty bool
	// unauthenticated sends no Authorization header (GenAcsTok through GenerateSession only).
	unauthenticated bool
	// decode turns a success (a *RawObject or []any; an empty []any for the empty signal) into the result.
	// An SDK error it returns passes through; any other error becomes a *ResponseParseError on a read and an
	// *OrderStatusUnknownError on a state-changing call.
	decode func(body any, resp rawResponse) (T, error)
	// ackID returns the acknowledged order or alert id of a result, for the outcome line; nil for none.
	ackID func(T) string
}

// normalized returns the spec with the safety rules applied, or a *ConfigurationError for an endpoint name
// that is not ASCII letters.
func (s callSpec[T]) normalized() (callSpec[T], error) {
	name, err := canonicalRequestName(s.endpoint)
	if err != nil {
		return s, err
	}
	s.endpoint = name.Endpoint
	s.stateChanging = s.stateChanging || name.StateChanging || successRuleOf(name.Endpoint).ownWords()
	if name.RateGroup != "" {
		s.rateGroup = name.RateGroup
	}
	s.allowEmpty = s.allowEmpty && !s.stateChanging
	if s.payload.kind != orderedObject {
		return s, validationError("", "type_error", "the payload must be an object")
	}
	if s.decode == nil {
		return s, newConfigurationError(s.endpoint + ": the call has no decoder")
	}
	return s, nil
}

// call runs spec on c: the one path every client method takes.
func call[T any](ctx context.Context, c *TradeSmart, spec callSpec[T]) (T, error) {
	var zero T
	spec, err := spec.normalized()
	if err != nil {
		return zero, err
	}
	progress := newCallProgress()
	var result T
	callCtx, end, err := c.begin(ctx)
	if err == nil {
		// The call stays registered until its outcome line below is written, so Close (which waits for
		// every registered call) never returns before that line.
		defer end()
		result, err = run(ctx, callCtx, c, &spec, progress)
	}
	if isOrderEndpoint(spec.endpoint) {
		ack := ""
		if err == nil && spec.ackID != nil {
			ack = spec.ackID(result)
		}
		c.logOutcome(ctx, spec.endpoint, spec.payload, progress, ack, err)
	}
	if err != nil {
		return zero, err
	}
	return result, nil
}

// run is the attempts of one call registered on c (callCtx: ctx, also cancelled by Close).
func run[T any](ctx, callCtx context.Context, c *TradeSmart, spec *callSpec[T], progress *callProgress) (T, error) {
	var zero T
	url := c.cfg.BaseURL + "/" + spec.endpoint
	var body []byte
	for attempt := 0; ; attempt++ {
		header := http.Header{}
		if !spec.unauthenticated {
			token, err := c.bearer(spec.endpoint)
			if err != nil {
				return zero, err
			}
			header.Set("Authorization", "Bearer "+token)
		}
		if err := c.limiter.acquire(callCtx, spec.rateGroup, spec.endpoint); err != nil {
			if isContextError(err) {
				return zero, c.stopped(ctx, callCtx)
			}
			return zero, err
		}
		if callCtx.Err() != nil {
			// The ctx ended as a rate-limit slot came free: nothing is sent.
			return zero, c.stopped(ctx, callCtx)
		}
		if body == nil {
			// Built before anything counts as sent: a failure here is definitive (contract section 5.2).
			var err error
			if body, err = encodeJData(spec.payload); err != nil {
				return zero, err
			}
			c.logPayload(ctx, spec.endpoint, body)
		}
		started := time.Now()
		resp, err := c.transport.send(callCtx, preparedRequest{URL: url, Header: header, Body: body},
			sendOptions{StateChanging: spec.stateChanging, OnSent: progress.markSent})
		var failure attemptFailure
		if err != nil {
			failure = c.sendFailure(ctx, callCtx, err, spec.endpoint, spec.stateChanging, progress)
		} else {
			progress.setSent(true)
			c.logResponse(ctx, spec.endpoint, resp, time.Since(started))
			result, err := finish(spec, resp)
			if err == nil {
				return result, nil
			}
			var refused *AuthenticationError
			if errors.As(err, &refused) {
				// A refusal the server sent names the client's environment and host (contract section 4.2).
				refused.Message += authNote(c.cfg, false)
			}
			failure = attemptFailure{err: err, kind: errorKind(err), retryable: true}
			var limited *RateLimitError
			if errors.As(err, &limited) && limited.HTTPStatus != nil {
				failure.retryAfter = limited.RetryAfter
			}
		}
		if !failure.retryable {
			return zero, failure.err
		}
		delay, again := c.retry.retryDelay(attempt, failure.retryAfter, failure.kind, spec.stateChanging)
		if !again {
			return zero, failure.err
		}
		c.logRetry(ctx, spec.endpoint, attempt, failure.kind, delay)
		if err := sleepContext(callCtx, delay); err != nil {
			return zero, c.stopped(ctx, callCtx)
		}
	}
}

// attemptFailure is a failed attempt: the error for the caller, the failure kind that decides a read's
// retry, whether a retry is allowed at all, and a server 429's Retry-After.
type attemptFailure struct {
	err        error
	kind       failureKind
	retryable  bool
	retryAfter *time.Duration
}

// sendFailure maps a failed send (contract sections 5.1 and 5.2; design section 7.8). Every send-time
// failure is mapped by sendError.toError, and a read's retry is decided on the failure's own kind.
func (c *TradeSmart) sendFailure(ctx, callCtx context.Context, err error, endpoint string, stateChanging bool,
	progress *callProgress) attemptFailure {
	var failure *sendError
	if !errors.As(err, &failure) {
		var base *TradeSmartError
		if errors.As(err, &base) {
			// A request that could not be built, or a closed transport: nothing was sent.
			progress.setSent(false)
			return attemptFailure{err: err}
		}
		// Not a failure the transport describes: the safer side, the request may have been sent.
		failure = &sendError{kind: failureNetwork, sent: true}
	}
	progress.setSent(failure.sent)
	if failure.kind == failureCancelled && ctx.Err() == nil && errors.Is(context.Cause(callCtx), errClientClosed) {
		if failure.sent && stateChanging {
			return attemptFailure{err: unknownError(endpoint, "the client was closed while the request may have "+
				"been sent; check "+checkHint(endpoint)+" before retrying", nil, "")}
		}
		return attemptFailure{err: newConfigurationError(closedMessage)}
	}
	return attemptFailure{err: failure.toError(stateChanging, endpoint), kind: failure.kind, retryable: failure.retryable()}
}

// stopped is the error of a call whose ctx ended before anything was sent: the caller's own context error,
// or the closed-client error when Close ended it.
func (c *TradeSmart) stopped(ctx, callCtx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if errors.Is(context.Cause(callCtx), errClientClosed) {
		return newConfigurationError(closedMessage)
	}
	return callCtx.Err()
}

// isContextError reports a context cancellation or deadline.
func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// finish classifies a response and decodes a success.
func finish[T any](spec *callSpec[T], resp rawResponse) (T, error) {
	var zero T
	result := classify(spec.endpoint, resp.Status, resp.Body, spec.stateChanging, spec.expect, spec.allowEmpty)
	if result.kind == classFailed {
		var limited *RateLimitError
		if errors.As(result.err, &limited) && limited.HTTPStatus != nil {
			limited.RetryAfter = retryAfterHeader(resp.Status, resp.Header.Get("Retry-After"))
		}
		return zero, result.err
	}
	value, err := spec.decode(result.body, resp)
	if err != nil {
		return zero, decodeError(spec.endpoint, spec.stateChanging, resp, err)
	}
	return value, nil
}

// decodeError is the error of a success that could not be decoded: an SDK error passes through; any other
// (a model that failed, named by its fields only) is a *ResponseParseError on a read and an
// *OrderStatusUnknownError on a state-changing call, never wrapping the cause.
func decodeError(endpoint string, stateChanging bool, resp rawResponse, err error) error {
	var base *TradeSmartError
	if errors.As(err, &base) {
		return err
	}
	what := endpoint + ": the response could not be read"
	var model *modelParseError
	if errors.As(err, &model) {
		what = model.Error()
	}
	if stateChanging {
		status := resp.Status
		return unknownError(endpoint, what+"; the request may have been executed, check "+checkHint(endpoint)+
			" before retrying", &status, string(resp.Body))
	}
	return parseError(what, string(resp.Body))
}

// callProgress is one call's progress: when it started, and whether (and when) its request may have
// reached the server. OnSent marks it from a net/http goroutine, so it has its own lock.
type callProgress struct {
	started time.Time

	mu     sync.Mutex
	sent   bool
	sentAt time.Time
}

func newCallProgress() *callProgress { return &callProgress{started: time.Now()} }

// markSent records that the request head was written (sendOptions.OnSent).
func (p *callProgress) markSent() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent, p.sentAt = true, time.Now()
}

// setSent records whether the request may have reached the server, as the send's outcome says.
func (p *callProgress) setSent(sent bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sent = sent
	if sent && p.sentAt.IsZero() {
		p.sentAt = time.Now()
	}
}

// state returns whether the request may have reached the server and when it was handed over.
func (p *callProgress) state() (bool, time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent, p.sentAt
}

// milliseconds is d in whole milliseconds, rounded.
func milliseconds(d time.Duration) string {
	return strconv.FormatInt(int64((max(d, 0)+time.Millisecond/2)/time.Millisecond), 10)
}

// logPayload logs the request body at DEBUG, redacted, when ClientConfig.LogPayloads is on (off by
// default: contract sections 12 and 13).
func (c *TradeSmart) logPayload(ctx context.Context, endpoint string, body []byte) {
	if !c.cfg.LogPayloads || !c.log.enabled(ctx, logTransport, slog.LevelDebug) {
		return
	}
	c.log.log(ctx, logTransport, slog.LevelDebug, safe("POST /"+endpoint+" payload="+string(body)))
}

// logResponse logs one response at DEBUG: the endpoint, the HTTP status, the stat word and the time; never
// the body.
func (c *TradeSmart) logResponse(ctx context.Context, endpoint string, resp rawResponse, elapsed time.Duration) {
	if !c.log.enabled(ctx, logTransport, slog.LevelDebug) {
		return
	}
	stat := "None"
	if tree, err := parseJSON(resp.Body); err == nil {
		if obj, ok := tree.(*RawObject); ok {
			if value, ok := obj.Get("stat"); ok {
				if text, ok := value.(string); ok {
					stat = strconv.Quote(truncateText(text, 40))
				}
			}
		}
	}
	c.log.log(ctx, logTransport, slog.LevelDebug, safe("POST /"+endpoint+" -> HTTP "+strconv.Itoa(resp.Status)+
		" stat="+stat+" in "+milliseconds(elapsed)+" ms"))
}

// logRetry logs a read's retry at DEBUG: the failed attempt (1-based), its failure kind and the delay.
func (c *TradeSmart) logRetry(ctx context.Context, endpoint string, attempt int, kind failureKind, delay time.Duration) {
	c.log.log(ctx, logTransport, slog.LevelDebug, safe("POST /"+endpoint+" attempt "+strconv.Itoa(attempt+1)+
		" failed ("+kind.String()+"); retrying in "+milliseconds(delay)+" ms"))
}

// truncateText cuts text to at most n characters.
func truncateText(text string, n int) string {
	count := 0
	for i := range text {
		if count == n {
			return text[:i]
		}
		count++
	}
	return text
}
