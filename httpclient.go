package tradesmart

// How state-changing calls are sent: decided by loopback tests (hiddenresend_test.go), not by preference.
//
// The rule: a state-changing call (an order, GTT, OCO or iceberg write, a session request) reaches the server
// at most once. net/http's Transport re-sends a POST on its own in one case only: the pooled connection it
// took failed before a single byte of the request was written, and the request can be rewound (it has a
// GetBody function, which http.NewRequestWithContext sets for a bytes.Reader body, or its body is empty).
// Every other replay needs an idempotent method or an Idempotency-Key header, which the SDK never sends.
// newStateChangingRequest clears GetBody and refuses an empty body, so the Transport cannot replay a write.
//
// Measured on 2026-12-03 over loopback (HTTP/1.1, a scripted raw-socket server; POST 1 answered on a
// kept-alive connection, then POST 2 on that pooled connection), on Go 1.27.4 and Go 1.26.11 with -race (the
// same result on both, and every time in 20 runs). Counts are how often the server read POST 2, for a plain
// request (baseline, GetBody set) and for newStateChangingRequest:
//   reset after POST 2's whole body on the reused connection:   baseline 1, state-changing 1, client error
//   closed right after POST 2's request line (idle race):        baseline 1, state-changing 1, client error
//   reset before any byte of POST 2 was written:                 baseline 1 on a second connection (replayed,
//                                                                 status 200), state-changing 0, client error
//   idle connection closed after 1 s, POST 2 three seconds later: baseline 1, state-changing 1, success on a
//                                                                 new connection
// Only the nothing-written case replays, and only with GetBody set; with GetBody cleared the client gets the
// write error and nothing reached the server. No case sent POST 2 twice.
//
// Decision: writesUseFreshConnections = false. Writes share the pooled connections; a fresh connection per
// write (a second Transport with keep-alives disabled, newHTTPClient(s, true)) remains the fallback if a
// future Go version ever re-sends.

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"time"
)

// writesUseFreshConnections tells whether state-changing calls go through a client that opens a new
// connection for every request (true) or through the pooled client (false).
const writesUseFreshConnections = false

// transportSettings are the connection-pool settings of one client.
type transportSettings struct {
	// MaxConns is the most connections to the API host at once (max_connections).
	MaxConns int
	// MaxIdleConns is the most idle connections kept for reuse (max_keepalive_connections).
	MaxIdleConns int
	// IdleTimeout is how long an idle connection is kept (keepalive_expiry).
	IdleTimeout time.Duration
	// ConnectTimeout bounds the TCP connect and the TLS handshake (connect_timeout).
	ConnectTimeout time.Duration
}

// transportSettingsFrom returns the pool settings of a configuration.
func transportSettingsFrom(cfg ClientConfig) transportSettings {
	return transportSettings{
		MaxConns:       cfg.MaxConnections,
		MaxIdleConns:   cfg.MaxKeepaliveConnections,
		IdleTimeout:    cfg.KeepaliveExpiry,
		ConnectTimeout: cfg.ConnectTimeout,
	}
}

// newHTTPClient builds the HTTP client of one SDK client: HTTP/1.1 only, redirects never followed, no
// cookie jar, no decompression, proxies from the environment, and no overall timeout (each attempt gets
// its own context). With freshConnections every request opens a new connection that is never reused.
func newHTTPClient(s transportSettings, freshConnections bool) *http.Client {
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	dialer := &net.Dialer{Timeout: s.ConnectTimeout}
	transport := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         dialer.DialContext,
		Protocols:           protocols,
		ForceAttemptHTTP2:   false,
		TLSHandshakeTimeout: s.ConnectTimeout,
		DisableKeepAlives:   freshConnections,
		DisableCompression:  true,
		MaxIdleConns:        s.MaxIdleConns,
		MaxIdleConnsPerHost: s.MaxIdleConns,
		MaxConnsPerHost:     s.MaxConns,
		IdleConnTimeout:     s.IdleTimeout,
	}
	return &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// newStateChangingRequest builds the POST of a state-changing call. GetBody is cleared, so the transport
// can never send the body a second time on its own; ContentLength is the body's length.
func newStateChangingRequest(ctx context.Context, url string, body []byte) (*http.Request, error) {
	if len(body) == 0 {
		// The transport may re-send a request with an empty body even without a GetBody function.
		return nil, errors.New("tradesmart: a state-changing request needs a body")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.GetBody = nil
	req.ContentLength = int64(len(body))
	return req, nil
}
