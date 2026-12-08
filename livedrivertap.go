//go:build livedriver

package tradesmart

import (
	"bytes"
	"context"
	"strings"
	"sync"
)

// This file exists only in builds with the livedriver tag (the live-order driver of the shared test harness),
// so the public API and its documentation never show it. The driver must reply the wire body of every write
// it makes, and a successful write returns only its id: the tap is how the driver sees the bodies. It adds
// no request and changes no request or response.

// WireEntry is one response the client received: the endpoint (the last part of the URL path), the HTTP
// status and the body bytes (the tap's own copy).
type WireEntry struct {
	Endpoint string
	Status   int
	Body     []byte
}

// WireTap is told about the client's REST requests. OnSend runs once for each request handed to the network
// (when net/http reports the request head written; never for a request that was not sent), with its endpoint
// and whether it is state-changing. OnResponse runs on the calling goroutine with every response received,
// before the SDK reads it, whatever its status. Either may be nil. A panic in OnResponse reaches the caller
// of the SDK method; a panic in OnSend (which runs on a net/http goroutine) is held and raised on the caller's
// goroutine once the send returns, so it never ends the process from a goroutine the caller cannot reach.
type WireTap struct {
	OnSend     func(endpoint string, stateChanging bool)
	OnResponse func(WireEntry)
}

// TapResponses puts tap on c's transport. Call it once, before c's first call: a nil, closed or already
// tapped client is a *ConfigurationError. The tap sends nothing itself.
func TapResponses(c *TradeSmart, tap WireTap) error {
	if c == nil {
		return newConfigurationError("TapResponses needs a client")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return newConfigurationError(closedMessage)
	}
	if _, tapped := c.transport.(*tappedTransport); tapped {
		return newConfigurationError("the client is already tapped")
	}
	c.transport = &tappedTransport{inner: c.transport, tap: tap}
	return nil
}

// tappedTransport is a transport that tells its tap about every request handed over and every response.
type tappedTransport struct {
	inner transport
	tap   WireTap
}

func (t *tappedTransport) send(ctx context.Context, r preparedRequest, o sendOptions) (rawResponse, error) {
	endpoint := r.URL[strings.LastIndex(r.URL, "/")+1:]
	var mu sync.Mutex
	var sendPanic any
	given := o.OnSent
	o.OnSent = func() {
		if given != nil {
			given()
		}
		if t.tap.OnSend == nil {
			return
		}
		defer func() {
			if p := recover(); p != nil {
				mu.Lock()
				sendPanic = p
				mu.Unlock()
			}
		}()
		t.tap.OnSend(endpoint, o.StateChanging)
	}
	resp, err := t.inner.send(ctx, r, o)
	mu.Lock()
	held := sendPanic
	mu.Unlock()
	if held != nil {
		panic(held) //nolint:forbidigo // the tap's own panic, moved to the caller's goroutine
	}
	if err == nil && t.tap.OnResponse != nil {
		t.tap.OnResponse(WireEntry{Endpoint: endpoint, Status: resp.Status, Body: bytes.Clone(resp.Body)})
	}
	return resp, err
}

func (t *tappedTransport) close() { t.inner.close() }
