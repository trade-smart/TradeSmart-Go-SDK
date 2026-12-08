package tradesmart

import (
	"context"
	"net/http"
	"strconv"

	"github.com/coder/websocket"
)

// dialer opens the stream's WebSocket connections: the seam between the stream engine and the network.
// The SDK's own is netDialer; the stream tests dial an in-memory listener through the same code, so the
// timing tests run in virtual time.
type dialer interface {
	dial(ctx context.Context, url string, header http.Header) (*websocket.Conn, error)
}

// netDialer opens a connection with coder/websocket through an SDK-built *http.Client: redirects never
// followed, proxies from the environment, HTTP/1.1 only, no connection reused, compression off.
type netDialer struct {
	client *http.Client
}

// newNetDialer returns the dialer of a stream with configuration cfg (its connect timeout bounds the TCP
// connect and the TLS handshake).
func newNetDialer(cfg ClientConfig) *netDialer {
	return &netDialer{client: newHTTPClient(transportSettingsFrom(cfg), true)}
}

// dialStatusError is a handshake the server answered with an HTTP status other than 101.
type dialStatusError struct {
	status int
}

func (e *dialStatusError) Error() string { return "HTTP " + strconv.Itoa(e.status) }

// dial opens and upgrades one connection. A handshake answered with another status is a *dialStatusError;
// any other failure is returned as it is (the engine names only its kind, never its text).
func (d *netDialer) dial(ctx context.Context, url string, header http.Header) (*websocket.Conn, error) {
	//nolint:bodyclose // coder/websocket closes the handshake response body itself.
	ws, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient:      d.client,
		HTTPHeader:      header,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			return nil, &dialStatusError{status: resp.StatusCode}
		}
		return nil, err
	}
	return ws, nil
}
