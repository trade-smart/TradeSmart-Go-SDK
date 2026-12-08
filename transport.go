package tradesmart

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// errSDKTimeout is the cause of the SDK's own read deadline, so a timeout is told apart from the caller's
// cancellation (context.Cause).
var errSDKTimeout = errors.New("tradesmart: read timeout")

// sdkUserAgent is the SDK's own User-Agent token, sent on every REST call and script-master download.
const sdkUserAgent = "tradesmart-go/" + Version

// closedMessage is the error text of a call on a closed client.
const closedMessage = "client is closed; create a new client"

// preparedRequest is one REST request, built in full before it is sent: the URL ({base}/{Endpoint}), the
// headers (Authorization, ...; the transport adds User-Agent) and the body bytes (jData=...).
type preparedRequest struct {
	URL    string
	Header http.Header
	Body   []byte
}

// rawResponse is a whole response: the status, the headers as received and the body read to the end.
type rawResponse struct {
	Status int
	Header http.Header
	Body   []byte
}

// sendOptions are the per-call settings of a send.
type sendOptions struct {
	// StateChanging marks a call that is never re-sent: no GetBody, a non-empty body, and the connect
	// timeout as its pool wait.
	StateChanging bool
	// OnSent, when set, runs once, when net/http reports the request head written (httptrace WroteHeaders),
	// on a net/http goroutine and before send returns; it never runs for a request that was not sent. It
	// must be quick and must not call the transport.
	OnSent func()
}

// transport sends one prepared request: the seam between the client's sans-IO core and net/http (tests
// put an in-memory transport here). A failure is a *sendError (see failurekinds.go), a request that cannot
// be built or a closed transport a *ConfigurationError (nothing sent).
type transport interface {
	send(ctx context.Context, r preparedRequest, o sendOptions) (rawResponse, error)
	close()
}

// httpTransport is the transport over net/http: one *http.Client (newHTTPClient: HTTP/1.1 only, redirects
// never followed) and the connection permits in front of it. Each attempt gets the SDK's read deadline over
// sending, the headers and the body. Safe for concurrent use; it starts no goroutine of its own, and after
// close no connection stays open once the calls in flight end.
type httpTransport struct {
	// client sends reads (and writes unless writesUseFreshConnections).
	client *http.Client
	// writes sends state-changing requests.
	writes *http.Client
	// permits bounds the requests in flight (max_connections) and the pool wait.
	permits *connPermits
	// connectTimeout and readTimeout are ClientConfig's.
	connectTimeout, readTimeout time.Duration
	// userAgent is the User-Agent header sent.
	userAgent string
	// maxBody is the longest response body read (maxResponseBytes; tests lower it).
	maxBody int64
	// closed refuses later sends.
	closed atomic.Bool
}

// newHTTPTransport builds the transport of a validated configuration.
func newHTTPTransport(cfg ClientConfig) *httpTransport {
	settings := transportSettingsFrom(cfg)
	client := newHTTPClient(settings, false)
	writes := client
	if writesUseFreshConnections {
		writes = newHTTPClient(settings, true)
	}
	return &httpTransport{
		client:         client,
		writes:         writes,
		permits:        newConnPermits(cfg.MaxConnections),
		connectTimeout: cfg.ConnectTimeout,
		readTimeout:    cfg.ReadTimeout,
		userAgent:      userAgentHeader(cfg.UserAgent),
		maxBody:        maxResponseBytes,
	}
}

// userAgentHeader is the User-Agent sent: the configured text with the SDK token appended after a space
// unless it already holds it (contract section 3.1, as the reference's header_user_agent).
func userAgentHeader(configured string) string {
	if strings.Contains(configured, sdkUserAgent) {
		return configured
	}
	return strings.TrimSpace(configured + " " + sdkUserAgent)
}

// poolWait is the pool-wait timeout (contract section 3.3): the connect timeout for a state-changing call,
// so an order fails fast and definitively, else the read timeout.
func (t *httpTransport) poolWait(stateChanging bool) time.Duration {
	if stateChanging {
		return t.connectTimeout
	}
	return t.readTimeout
}

// send builds the request in full, waits for a connection permit, sends it once under the read deadline and
// reads the whole response. The order of a send: build (a failure is a *ConfigurationError, nothing sent),
// permit (the pool wait), the closed check again, then net/http.
func (t *httpTransport) send(ctx context.Context, r preparedRequest, o sendOptions) (rawResponse, error) {
	if t.closed.Load() {
		return rawResponse{}, newConfigurationError(closedMessage)
	}
	req, err := t.build(ctx, r, o.StateChanging)
	if err != nil {
		return rawResponse{}, err
	}
	release, err := t.permits.acquire(ctx, t.poolWait(o.StateChanging))
	if err != nil {
		return rawResponse{}, poolFailure(err)
	}
	defer release()
	if t.closed.Load() { // closed during the pool wait: nothing is sent
		return rawResponse{}, newConfigurationError(closedMessage)
	}
	client := t.client
	if o.StateChanging {
		client = t.writes
	}
	attempt, cancel := context.WithTimeoutCause(ctx, t.readTimeout, errSDKTimeout)
	defer cancel()
	resp, err := exchange(ctx, attempt, client, req, o.OnSent, nil, t.maxBody)
	if t.closed.Load() {
		// Closed while in flight: the connection went back to the pool after close emptied it.
		client.CloseIdleConnections()
	}
	return resp, err
}

// close refuses later sends and closes the idle connections; a call in flight closes its connection when it
// ends. Idempotent.
func (t *httpTransport) close() {
	if t.closed.Swap(true) {
		return
	}
	t.client.CloseIdleConnections()
	if t.writes != t.client {
		t.writes.CloseIdleConnections()
	}
}

// build is the *http.Request of r: the URL and every header checked, a state-changing request with a body
// and no GetBody (newStateChangingRequest), the User-Agent set. A failure is a *ConfigurationError that
// names no value.
func (t *httpTransport) build(ctx context.Context, r preparedRequest, stateChanging bool) (*http.Request, error) {
	endpoint := endpointOf(r.URL)
	if !isHTTPURL(r.URL) {
		return nil, buildError(endpoint, "invalid URL")
	}
	if reason := checkHeader(r.Header); reason != "" {
		return nil, buildError(endpoint, reason)
	}
	var req *http.Request
	var err error
	if stateChanging {
		if len(r.Body) == 0 {
			return nil, buildError(endpoint, "a state-changing request needs a body")
		}
		req, err = newStateChangingRequest(ctx, r.URL, r.Body)
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(r.Body))
	}
	if err != nil {
		return nil, buildError(endpoint, "invalid URL")
	}
	req.Header = r.Header.Clone()
	if req.Header == nil {
		req.Header = http.Header{}
	}
	req.Header.Set("User-Agent", t.userAgent)
	return req, nil
}

// poolFailure is the *sendError of a failed permit wait.
func poolFailure(err error) *sendError {
	var failure *sendError
	if errors.As(err, &failure) {
		return failure
	}
	kind := classifyFailure(err, phasePool, false)
	if kind == failureCancelled {
		return &sendError{kind: kind, cause: err}
	}
	return &sendError{kind: kind}
}

// downloadOnce sends one GET to rawURL with the extra headers (may be nil) on a new connection that is
// closed afterwards (the script-master download, contract section 8.1: a single attempt, redirects never
// followed) and reads the whole response, at most limit bytes of body (a longer one is abandoned). The read
// timeout bounds each wait (the connection, the headers, every part of the body), not the whole download. A
// failure is a *sendError, a bad URL or header a *ConfigurationError.
func downloadOnce(ctx context.Context, cfg ClientConfig, rawURL string, header http.Header, limit int64) (rawResponse, error) {
	const name = "script master download"
	if !isHTTPURL(rawURL) {
		return rawResponse{}, buildError(name, "invalid URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return rawResponse{}, buildError(name, "invalid URL")
	}
	if reason := checkHeader(header); reason != "" {
		return rawResponse{}, buildError(name, reason)
	}
	for key, values := range header {
		req.Header[key] = append([]string(nil), values...)
	}
	req.Header.Set("User-Agent", userAgentHeader(cfg.UserAgent))
	client := newHTTPClient(transportSettingsFrom(cfg), true)
	defer client.CloseIdleConnections()
	attempt, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(cfg.ReadTimeout, func() { cancel(errSDKTimeout) })
	defer timer.Stop()
	return exchange(ctx, attempt, client, req, nil, func() { timer.Reset(cfg.ReadTimeout) }, limit)
}

// exchange sends req on client under attempt (derived from the caller's ctx) and reads the whole response,
// calling progress (when set) after each part of the body. A failure is classified into a *sendError; a body
// longer than limit bytes is abandoned (a failure that may have been sent and is never retried).
func exchange(ctx, attempt context.Context, client *http.Client, req *http.Request, onSent func(),
	progress func(), limit int64) (rawResponse, error) {
	trace := &sendTrace{onSent: onSent}
	req = req.WithContext(httptrace.WithClientTrace(attempt, &httptrace.ClientTrace{WroteHeaders: trace.wroteHeaders}))
	resp, err := client.Do(req)
	if err != nil {
		return rawResponse{}, trace.failure(ctx, attempt, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := readBody(resp.Body, limit, progress)
	if errors.Is(err, errResponseTooLarge) {
		trace.end()
		return rawResponse{}, &sendError{kind: failureNetwork, sent: true, tooLarge: limit}
	}
	if err != nil {
		return rawResponse{}, trace.failure(ctx, attempt, err)
	}
	trace.end()
	return rawResponse{Status: resp.StatusCode, Header: resp.Header, Body: body}, nil
}

// maxResponseBytes is the longest response body the SDK reads (64 MiB): a longer one is abandoned, so a
// broken or hostile server cannot exhaust the memory (design section 7.6).
const maxResponseBytes = 64 << 20

// errResponseTooLarge is a body longer than the limit of readBody.
var errResponseTooLarge = errors.New("tradesmart: response body too large")

// readBody reads r to the end, calling progress (when set) after each part; a body longer than limit bytes
// is errResponseTooLarge.
func readBody(r io.Reader, limit int64, progress func()) ([]byte, error) {
	limited := &io.LimitedReader{R: r, N: limit + 1}
	if progress == nil {
		out, err := io.ReadAll(limited)
		if err == nil && int64(len(out)) > limit {
			return nil, errResponseTooLarge
		}
		return out, err
	}
	r = limited
	var out []byte
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out = append(out, buf[:n]...)
			if int64(len(out)) > limit {
				return nil, errResponseTooLarge
			}
			progress()
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// sendTrace records whether net/http reported the request head written (WroteHeaders, on a net/http
// goroutine) and runs OnSent then, once. Once the send has decided its outcome (end), a late report is
// ignored: net/http may still call WroteHeaders after the call returned, on a connection it already
// closed, so no byte of it can leave.
type sendTrace struct {
	mu     sync.Mutex
	onSent func()
	sent   bool
	done   bool
}

func (s *sendTrace) wroteHeaders() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.done || s.sent {
		return
	}
	s.sent = true
	if s.onSent != nil {
		s.onSent()
	}
}

// end closes the trace and reports whether the head was written.
func (s *sendTrace) end() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done = true
	return s.sent
}

// failure classifies err of an attempt: the caller's done ctx first (its context error, whatever net/http
// reports), then the table of failurekinds.go with the phase the trace saw.
func (s *sendTrace) failure(ctx, attempt context.Context, err error) *sendError {
	sent := s.end()
	if cause := ctx.Err(); cause != nil {
		return &sendError{kind: failureCancelled, sent: sent, cause: cause}
	}
	phase := phaseConnect
	if sent {
		phase = phaseSent
	}
	kind := classifyFailure(err, phase, errors.Is(context.Cause(attempt), errSDKTimeout))
	switch kind {
	case failureCancelled:
		// A context error although the caller's ctx is live and the SDK's deadline did not pass: unexplained,
		// so a transport failure (nothing written before the head).
		if sent {
			return &sendError{kind: failureNetwork, sent: true}
		}
		return &sendError{kind: failureConnectError}
	case failureHookSDKError:
		return &sendError{kind: kind, sent: sent, cause: sdkErrorIn(err)}
	}
	return &sendError{kind: kind, sent: sent && !kind.provesNotSent()}
}

// endpointOf is the endpoint a REST URL names (its last path segment), for build-error messages.
func endpointOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "request"
	}
	path := strings.TrimRight(u.Path, "/")
	if name := path[strings.LastIndex(path, "/")+1:]; name != "" && checkHeaderToken(name) {
		return name
	}
	return "request"
}

// isHTTPURL reports an absolute http:// or https:// URL with a host.
func isHTTPURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

// buildError is the *ConfigurationError of a request that cannot be built (contract section 5.2, "build
// before send"); reason never holds a value.
func buildError(endpoint, reason string) *ConfigurationError {
	return newConfigurationError(endpoint + ": the request could not be built (" + reason +
		"); check the access token and user_agent; nothing was sent")
}

// checkHeader returns why h cannot be sent, or "": every name an HTTP token, every value printable ASCII
// or tab.
func checkHeader(h http.Header) string {
	for name, values := range h {
		if !checkHeaderToken(name) {
			return "invalid header name"
		}
		for _, value := range values {
			for i := range len(value) {
				if c := value[i]; c != '\t' && (c < ' ' || c > '~') {
					return "invalid header value"
				}
			}
		}
	}
	return ""
}

// checkHeaderToken reports whether s is an HTTP token (RFC 9110 tchar).
func checkHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && strings.IndexByte("!#$%&'*+-.^_`|~", c) < 0 {
			return false
		}
	}
	return true
}
