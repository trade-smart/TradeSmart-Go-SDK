package tradesmart

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Loopback tests of the HTTP transport: one prepared request is sent at most once, redirects come back as
// responses, connection permits bound the pool wait, and every failure has its kind and phase.

// transportTestConfig is the configuration of the transport tests; each test shortens what it needs.
func transportTestConfig() ClientConfig {
	cfg := DefaultConfig()
	cfg.ConnectTimeout = 2 * time.Second
	cfg.ReadTimeout = 5 * time.Second
	cfg.MaxConnections = 4
	cfg.MaxKeepaliveConnections = 4
	return cfg
}

func newTestTransport(t *testing.T, cfg ClientConfig) *httpTransport {
	t.Helper()
	tr := newHTTPTransport(cfg)
	t.Cleanup(tr.close)
	return tr
}

// transportBody is a synthetic order body.
var transportBody = []byte(`jData={"uid":"SYNTH01","prc":"101.10"}`)

func orderRequest(url string) preparedRequest {
	return preparedRequest{
		URL:    url,
		Header: http.Header{"Authorization": {"Bearer synthetic-token"}},
		Body:   transportBody,
	}
}

// sendOutcome is what one send returned, how often OnSent ran and how long it took.
type sendOutcome struct {
	resp    rawResponse
	err     error
	onSent  int
	elapsed time.Duration
}

func sendOnce(ctx context.Context, tr transport, r preparedRequest, stateChanging bool) sendOutcome {
	var sent atomic.Int32
	start := time.Now()
	resp, err := tr.send(ctx, r, sendOptions{StateChanging: stateChanging, OnSent: func() { sent.Add(1) }})
	return sendOutcome{resp: resp, err: err, onSent: int(sent.Load()), elapsed: time.Since(start)}
}

// failureOf returns err as a send failure, or fails the test.
func failureOf(t *testing.T, err error) *sendError {
	t.Helper()
	var failure *sendError
	if !errors.As(err, &failure) {
		t.Fatalf("error %v (%T) is not a send failure", err, err)
	}
	return failure
}

// trackedServer is an httptest server that counts requests and knows its open connections.
type trackedServer struct {
	*httptest.Server
	url      string
	requests atomic.Int32
	mu       sync.Mutex
	open     map[net.Conn]bool
	// release ends every handler that waits; closed when the test ends, before the server closes.
	release chan struct{}
}

func startTrackedServer(t *testing.T, handler func(s *trackedServer, w http.ResponseWriter, r *http.Request)) *trackedServer {
	t.Helper()
	s := &trackedServer{open: map[net.Conn]bool{}, release: make(chan struct{})}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		handler(s, w, r)
	}))
	s.Config.ConnState = func(c net.Conn, state http.ConnState) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch state {
		case http.StateNew:
			s.open[c] = true
		case http.StateClosed, http.StateHijacked:
			delete(s.open, c)
		}
	}
	s.Start()
	s.url = loopbackURL(t, s.URL)
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(s.release) })
	return s
}

// wait blocks until the request ends or the test releases the handler.
func (s *trackedServer) wait(r *http.Request) {
	select {
	case <-r.Context().Done():
	case <-s.release:
	}
}

func (s *trackedServer) openConns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.open)
}

// waitForNoOpenConns fails the test if the server still has an open connection after a while.
func (s *trackedServer) waitForNoOpenConns(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for s.openConns() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d connection(s) still open", s.openConns())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func okHandler(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	_, _ = io.WriteString(w, `{"stat":"Ok"}`)
}

func TestTransportSendsThePreparedRequest(t *testing.T) {
	checkNoLeaks(t)
	var got struct {
		method, path, auth, agent string
		body                      []byte
		length                    int64
	}
	srv := startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
		got.method, got.path, got.auth, got.agent = r.Method, r.URL.Path, r.Header.Get("Authorization"), r.UserAgent()
		got.body, _ = io.ReadAll(r.Body)
		got.length = r.ContentLength
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write(bytes.Repeat([]byte("x"), 100_000))
	})
	tr := newTestTransport(t, transportTestConfig())
	for _, stateChanging := range []bool{false, true} {
		out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), stateChanging)
		if out.err != nil {
			t.Fatalf("state-changing %v: %v", stateChanging, out.err)
		}
		if got.method != http.MethodPost || got.path != "/PlaceOrder" || got.auth != "Bearer synthetic-token" ||
			!bytes.Equal(got.body, transportBody) || got.length != int64(len(transportBody)) {
			t.Fatalf("server saw %+v", got)
		}
		if got.agent != "tradesmart-go/"+Version {
			t.Fatalf("User-Agent %q", got.agent)
		}
		if out.resp.Status != http.StatusTooManyRequests || out.resp.Header.Get("Retry-After") != "3" ||
			len(out.resp.Body) != 100_000 {
			t.Fatalf("response status %d, Retry-After %q, %d body bytes", out.resp.Status,
				out.resp.Header.Get("Retry-After"), len(out.resp.Body))
		}
		if out.onSent != 1 {
			t.Fatalf("OnSent ran %d times, want once", out.onSent)
		}
	}
	// Both requests used one pooled connection: the body was read to the end and closed.
	if srv.openConns() != 1 {
		t.Fatalf("%d server connections, want 1 (reused)", srv.openConns())
	}
}

func TestUserAgentHeader(t *testing.T) {
	token := "tradesmart-go/" + Version
	tests := map[string]string{
		token:                         token,
		"MyApp/1.0":                   "MyApp/1.0 " + token,
		"MyApp/1.0 " + token:          "MyApp/1.0 " + token,
		"":                            token,
		"  MyApp/1.0  ":               "MyApp/1.0   " + token,
		token + " extra":              token + " extra",
		"tradesmart-go/1.0.0 MyApp/1": "tradesmart-go/1.0.0 MyApp/1 " + token,
	}
	for configured, want := range tests {
		if got := userAgentHeader(configured); got != want {
			t.Errorf("userAgentHeader(%q) = %q, want %q", configured, got, want)
		}
	}
}

func TestTransportConfiguredUserAgentIsPrefixed(t *testing.T) {
	checkNoLeaks(t)
	var agent atomic.Value
	srv := startTrackedServer(t, func(s *trackedServer, w http.ResponseWriter, r *http.Request) {
		agent.Store(r.UserAgent())
		okHandler(s, w, r)
	})
	cfg := transportTestConfig()
	cfg.UserAgent = "MyApp/1.0"
	tr := newTestTransport(t, cfg)
	if out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/Limits"), false); out.err != nil {
		t.Fatal(out.err)
	}
	if got := agent.Load(); got != "MyApp/1.0 tradesmart-go/"+Version {
		t.Fatalf("User-Agent %q", got)
	}
}

// A 307 to another host comes back as the response; the other host is never called.
func TestTransportRedirectToAnotherHostNotFollowed(t *testing.T) {
	checkNoLeaks(t)
	other := startTrackedServer(t, okHandler)
	srv := startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Location", other.url+"/PlaceOrder")
		w.WriteHeader(http.StatusTemporaryRedirect)
	})
	tr := newTestTransport(t, transportTestConfig())
	for _, stateChanging := range []bool{false, true} {
		out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), stateChanging)
		if out.err != nil || out.resp.Status != http.StatusTemporaryRedirect {
			t.Fatalf("state-changing %v: status %d, error %v; want 307", stateChanging, out.resp.Status, out.err)
		}
		if out.resp.Header.Get("Location") != other.url+"/PlaceOrder" {
			t.Fatalf("Location %q", out.resp.Header.Get("Location"))
		}
	}
	if n := other.requests.Load(); n != 0 {
		t.Fatalf("the redirect target was called %d time(s)", n)
	}
	if n := srv.requests.Load(); n != 2 {
		t.Fatalf("the server saw %d requests, want 2", n)
	}
}

// With one connection allowed and one request held open, a state-changing request waits the connect
// timeout for a permit, fails with the pool-timeout kind and sends nothing.
func TestTransportPoolTimeoutOnAWrite(t *testing.T) {
	checkNoLeaks(t)
	entered := make(chan struct{}, 1)
	srv := startTrackedServer(t, func(s *trackedServer, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		s.wait(r)
		_, _ = io.WriteString(w, `{"stat":"Ok"}`)
	})
	cfg := transportTestConfig()
	cfg.MaxConnections, cfg.MaxKeepaliveConnections = 1, 1
	cfg.ConnectTimeout = 200 * time.Millisecond
	tr := newTestTransport(t, cfg)

	held := make(chan sendOutcome, 1)
	go func() { held <- sendOnce(context.Background(), tr, orderRequest(srv.url+"/Limits"), false) }()
	<-entered

	out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), true)
	failure := failureOf(t, out.err)
	if failure.kind != failurePoolTimeout || failure.sent || out.onSent != 0 {
		t.Fatalf("kind %v, sent %v, OnSent %d; want pool_timeout, nothing sent", failure.kind, failure.sent, out.onSent)
	}
	if out.elapsed < cfg.ConnectTimeout || out.elapsed > cfg.ConnectTimeout+2*time.Second {
		t.Fatalf("failed after %v, want about the connect timeout %v", out.elapsed, cfg.ConnectTimeout)
	}
	if _, ok := failure.toError(true, "PlaceOrder").(*RequestTimeoutError); !ok {
		t.Fatalf("the pool timeout of a write is not *RequestTimeoutError")
	}
	if n := srv.requests.Load(); n != 1 {
		t.Fatalf("the server saw %d requests, want 1", n)
	}
	srv.release <- struct{}{} // not closed: the cleanup closes it
	if first := <-held; first.err != nil {
		t.Fatalf("the held request: %v", first.err)
	}
	if n := srv.requests.Load(); n != 1 {
		t.Fatalf("the server saw %d requests after the held one ended, want 1", n)
	}
}

// The pool wait is the connect timeout for a state-changing call and the read timeout for a read.
func TestTransportPoolWait(t *testing.T) {
	cfg := transportTestConfig()
	cfg.ConnectTimeout, cfg.ReadTimeout = 3*time.Second, 7*time.Second
	tr := newTestTransport(t, cfg)
	if got := tr.poolWait(true); got != cfg.ConnectTimeout {
		t.Errorf("pool wait of a write %v, want %v", got, cfg.ConnectTimeout)
	}
	if got := tr.poolWait(false); got != cfg.ReadTimeout {
		t.Errorf("pool wait of a read %v, want %v", got, cfg.ReadTimeout)
	}
}

// The caller cancels while the call waits for a permit: nothing is sent and the cancellation passes through.
func TestTransportCancelWhileWaitingForAPermit(t *testing.T) {
	checkNoLeaks(t)
	entered := make(chan struct{}, 1)
	srv := startTrackedServer(t, func(s *trackedServer, _ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		s.wait(r)
	})
	cfg := transportTestConfig()
	cfg.MaxConnections, cfg.MaxKeepaliveConnections = 1, 1
	tr := newTestTransport(t, cfg)
	held := make(chan sendOutcome, 1)
	go func() { held <- sendOnce(context.Background(), tr, orderRequest(srv.url+"/Limits"), false) }()
	<-entered

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	out := sendOnce(ctx, tr, orderRequest(srv.url+"/PlaceOrder"), true)
	failure := failureOf(t, out.err)
	if failure.kind != failureCancelled || failure.sent || out.onSent != 0 {
		t.Fatalf("kind %v, sent %v, OnSent %d; want cancelled, nothing sent", failure.kind, failure.sent, out.onSent)
	}
	if err := failure.toError(true, "PlaceOrder"); err != context.Canceled { //nolint:errorlint // the context error itself
		t.Fatalf("toError = %v, want context.Canceled", err)
	}
	srv.release <- struct{}{}
	<-held
	if n := srv.requests.Load(); n != 1 {
		t.Fatalf("the server saw %d requests, want 1", n)
	}
}

// A refused port fails before the request head is written: connect_error, nothing sent.
func TestTransportRefusedPortIsPhaseConnect(t *testing.T) {
	checkNoLeaks(t)
	url := refusedURL(t)
	tr := newTestTransport(t, transportTestConfig())
	for _, stateChanging := range []bool{false, true} {
		out := sendOnce(context.Background(), tr, orderRequest(url+"/PlaceOrder"), stateChanging)
		failure := failureOf(t, out.err)
		if failure.kind != failureConnectError || failure.sent || out.onSent != 0 {
			t.Fatalf("kind %v, sent %v, OnSent %d; want connect_error, nothing sent", failure.kind, failure.sent, out.onSent)
		}
		if _, ok := failure.toError(stateChanging, "PlaceOrder").(*NetworkError); !ok {
			t.Fatalf("a refused connect is not *NetworkError")
		}
	}
}

// refusedURL is a loopback address nobody listens on.
func refusedURL(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return loopbackURL(t, "http://"+addr)
}

// The server reads the whole request and resets the connection: connection_reset, sent; a write is unknown.
func TestTransportResetAfterBodyIsPhaseSent(t *testing.T) {
	checkNoLeaks(t)
	srv := startScriptServer(t, 0, func(string, bool) scriptAction { return actResetAfterBody })
	tr := newTestTransport(t, transportTestConfig())
	out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), true)
	failure := failureOf(t, out.err)
	if failure.kind != failureConnectionReset || !failure.sent || out.onSent != 1 {
		t.Fatalf("kind %v, sent %v, OnSent %d; want connection_reset, sent", failure.kind, failure.sent, out.onSent)
	}
	if _, ok := failure.toError(true, "PlaceOrder").(*OrderStatusUnknownError); !ok {
		t.Fatalf("a reset after sending is not *OrderStatusUnknownError on a write")
	}
	if got := srv.receivedOf("/PlaceOrder"); len(got) != 1 {
		t.Fatalf("the server received the order %d times, want once", len(got))
	}
}

// A server that never answers: the read timeout, as read_timeout; a read is *RequestTimeoutError, a write
// unknown.
func TestTransportServerNeverAnswers(t *testing.T) {
	checkNoLeaks(t)
	srv := startTrackedServer(t, func(s *trackedServer, _ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.wait(r)
	})
	cfg := transportTestConfig()
	cfg.ReadTimeout = 300 * time.Millisecond
	tr := newTestTransport(t, cfg)
	for _, stateChanging := range []bool{false, true} {
		out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), stateChanging)
		failure := failureOf(t, out.err)
		if failure.kind != failureReadTimeout || !failure.sent || out.onSent != 1 {
			t.Fatalf("kind %v, sent %v, OnSent %d; want read_timeout, sent", failure.kind, failure.sent, out.onSent)
		}
		if out.elapsed < cfg.ReadTimeout || out.elapsed > cfg.ReadTimeout+2*time.Second {
			t.Fatalf("failed after %v, want about the read timeout %v", out.elapsed, cfg.ReadTimeout)
		}
		err := failure.toError(stateChanging, "PlaceOrder")
		if _, ok := err.(*RequestTimeoutError); !stateChanging && !ok {
			t.Fatalf("a read's timeout is %T, want *RequestTimeoutError", err)
		}
		if _, ok := err.(*OrderStatusUnknownError); stateChanging && !ok {
			t.Fatalf("a write's timeout is %T, want *OrderStatusUnknownError", err)
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			t.Fatalf("the SDK's own timeout passes a context error through: %v", err)
		}
	}
}

// The read timeout covers the body: headers arrive, the body stalls.
func TestTransportBodyStallIsReadTimeout(t *testing.T) {
	checkNoLeaks(t)
	srv := startTrackedServer(t, func(s *trackedServer, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"stat":`)
		w.(http.Flusher).Flush()
		s.wait(r)
	})
	cfg := transportTestConfig()
	cfg.ReadTimeout = 300 * time.Millisecond
	tr := newTestTransport(t, cfg)
	out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/Limits"), false)
	failure := failureOf(t, out.err)
	if failure.kind != failureReadTimeout || !failure.sent {
		t.Fatalf("kind %v, sent %v; want read_timeout, sent", failure.kind, failure.sent)
	}
	if out.elapsed < cfg.ReadTimeout || out.elapsed > cfg.ReadTimeout+2*time.Second {
		t.Fatalf("failed after %v, want about the read timeout %v", out.elapsed, cfg.ReadTimeout)
	}
}

// The caller's own cancellation after sending is told apart from the SDK's timeout: a write is
// *OrderStatusUnknownError that unwraps to the cancellation, a read the cancellation itself.
func TestTransportCallerCancelAfterSending(t *testing.T) {
	checkNoLeaks(t)
	entered := make(chan struct{}, 1)
	srv := startTrackedServer(t, func(s *trackedServer, _ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		s.wait(r)
	})
	tr := newTestTransport(t, transportTestConfig())
	for _, stateChanging := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			<-entered
			cancel()
		}()
		out := sendOnce(ctx, tr, orderRequest(srv.url+"/PlaceOrder"), stateChanging)
		cancel()
		failure := failureOf(t, out.err)
		if failure.kind != failureCancelled || !failure.sent || out.onSent != 1 {
			t.Fatalf("kind %v, sent %v, OnSent %d; want cancelled, sent", failure.kind, failure.sent, out.onSent)
		}
		if out.elapsed > 2*time.Second {
			t.Fatalf("the cancellation took %v", out.elapsed)
		}
		err := failure.toError(stateChanging, "PlaceOrder")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("%v does not pass the cancellation through", err)
		}
		var unknown *OrderStatusUnknownError
		if errors.As(err, &unknown) != stateChanging {
			t.Fatalf("state-changing %v: %v (%T)", stateChanging, err, err)
		}
	}
}

// A caller's deadline shorter than the read timeout ends the call at that deadline, as the caller's.
func TestTransportCallerDeadlineShorterThanReadTimeout(t *testing.T) {
	checkNoLeaks(t)
	srv := startTrackedServer(t, func(s *trackedServer, _ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.wait(r)
	})
	tr := newTestTransport(t, transportTestConfig())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	out := sendOnce(ctx, tr, orderRequest(srv.url+"/Limits"), false)
	failure := failureOf(t, out.err)
	if failure.kind != failureCancelled {
		t.Fatalf("kind %v, want cancelled (the caller's deadline)", failure.kind)
	}
	if out.elapsed > 2*time.Second {
		t.Fatalf("the call ended after %v, want at the caller's deadline", out.elapsed)
	}
	if err := failure.toError(false, "Limits"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%v, want context.DeadlineExceeded", err)
	}
}

// hijackServer answers every request with raw bytes and closes the connection.
func hijackServer(t *testing.T, raw string) *trackedServer {
	t.Helper()
	return startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		_, _ = buf.WriteString(raw)
		_ = buf.Flush()
		_ = conn.Close()
	})
}

func TestTransportShortBodyIsConnectionReset(t *testing.T) {
	checkNoLeaks(t)
	srv := hijackServer(t, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"stat\":")
	tr := newTestTransport(t, transportTestConfig())
	out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), true)
	failure := failureOf(t, out.err)
	if failure.kind != failureConnectionReset || !failure.sent {
		t.Fatalf("kind %v, sent %v; want connection_reset, sent", failure.kind, failure.sent)
	}
}

func TestTransportMalformedResponseIsProtocolError(t *testing.T) {
	checkNoLeaks(t)
	srv := hijackServer(t, "NOT-HTTP synthetic\r\n\r\n")
	tr := newTestTransport(t, transportTestConfig())
	out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), true)
	failure := failureOf(t, out.err)
	if failure.kind != failureRemoteProtocolError || !failure.sent {
		t.Fatalf("kind %v, sent %v; want remote_protocol_error, sent", failure.kind, failure.sent)
	}
	if _, ok := failure.toError(true, "PlaceOrder").(*OrderStatusUnknownError); !ok {
		t.Fatalf("a protocol error on a write is not *OrderStatusUnknownError")
	}
}

// A state-changing request without a body is refused before anything is sent (net/http may re-send a
// request with an empty body on its own).
func TestTransportStateChangingNeedsABody(t *testing.T) {
	checkNoLeaks(t)
	srv := startTrackedServer(t, okHandler)
	tr := newTestTransport(t, transportTestConfig())
	r := orderRequest(srv.url + "/PlaceOrder")
	r.Body = nil
	out := sendOnce(context.Background(), tr, r, true)
	var config *ConfigurationError
	if !errors.As(out.err, &config) || out.onSent != 0 {
		t.Fatalf("%v (%T), OnSent %d; want *ConfigurationError, nothing sent", out.err, out.err, out.onSent)
	}
	if n := srv.requests.Load(); n != 0 {
		t.Fatalf("the server saw %d requests", n)
	}
}

// A header that cannot be sent is a build error: *ConfigurationError naming no value, nothing sent.
func TestTransportBadHeaderIsABuildError(t *testing.T) {
	checkNoLeaks(t)
	srv := startTrackedServer(t, okHandler)
	tr := newTestTransport(t, transportTestConfig())
	for name, header := range map[string]http.Header{
		"control character": {"Authorization": {"Bearer synthetic\ntoken"}},
		"non-ASCII value":   {"X-Synthetic": {"synthetic-é"}},
		"bad name":          {"Bad Name": {"synthetic"}},
	} {
		r := orderRequest(srv.url + "/PlaceOrder")
		r.Header = header
		out := sendOnce(context.Background(), tr, r, true)
		var config *ConfigurationError
		if !errors.As(out.err, &config) || out.onSent != 0 {
			t.Fatalf("%s: %v (%T), OnSent %d; want *ConfigurationError, nothing sent", name, out.err, out.err, out.onSent)
		}
		if text := out.err.Error(); strings.Contains(text, "synthetic") || !strings.HasPrefix(text, "PlaceOrder: the request could not be built") {
			t.Fatalf("%s: message %q", name, text)
		}
	}
	if n := srv.requests.Load(); n != 0 {
		t.Fatalf("the server saw %d requests", n)
	}
}

// close refuses later sends, closes idle connections, and a call in flight closes its connection when it
// ends; a call waiting for a permit sends nothing.
func TestTransportClose(t *testing.T) {
	checkNoLeaks(t)
	entered := make(chan struct{}, 1)
	srv := startTrackedServer(t, func(s *trackedServer, w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/hold" {
			entered <- struct{}{}
			s.wait(r)
		}
		_, _ = io.WriteString(w, `{"stat":"Ok"}`)
	})
	cfg := transportTestConfig()
	cfg.MaxConnections, cfg.MaxKeepaliveConnections = 1, 1
	tr := newTestTransport(t, cfg)
	if out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/first"), false); out.err != nil {
		t.Fatal(out.err)
	}
	held := make(chan sendOutcome, 1)
	go func() { held <- sendOnce(context.Background(), tr, orderRequest(srv.url+"/hold"), false) }()
	<-entered
	waiting := make(chan sendOutcome, 1)
	inWait := make(chan struct{}, 1)
	tr.permits.onWait = func() { inWait <- struct{}{} }
	go func() { waiting <- sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), true) }()
	<-inWait // the second call is past the first closed check and waits for the permit
	tr.close()
	tr.close() // idempotent
	srv.release <- struct{}{}
	if out := <-held; out.err != nil {
		t.Fatalf("the call in flight: %v", out.err)
	}
	var config *ConfigurationError
	if out := <-waiting; !errors.As(out.err, &config) || out.onSent != 0 {
		t.Fatalf("the waiting call: %v (%T), OnSent %d; want *ConfigurationError, nothing sent", out.err, out.err, out.onSent)
	}
	if out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/PlaceOrder"), true); !errors.As(out.err, &config) {
		t.Fatalf("a send after close: %v (%T), want *ConfigurationError", out.err, out.err)
	} else if out.err.Error() != "client is closed; create a new client" {
		t.Fatalf("message %q", out.err.Error())
	}
	if n := srv.requests.Load(); n != 2 {
		t.Fatalf("the server saw %d requests, want 2", n)
	}
	srv.waitForNoOpenConns(t)
}

// ---- downloadOnce ----

func TestDownloadOnce(t *testing.T) {
	checkNoLeaks(t)
	var mu sync.Mutex
	var seen []string
	srv := startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.UserAgent()+" "+r.RemoteAddr)
		mu.Unlock()
		w.Header().Set("Last-Modified", "Wed, 02 Dec 2026 07:00:00 GMT")
		_, _ = w.Write(bytes.Repeat([]byte("z"), 300_000))
	})
	cfg := transportTestConfig()
	for range 2 {
		resp, err := downloadOnce(context.Background(), cfg, srv.url+"/NSE_symbols.txt.zip", nil, maxScriptMasterDownloadBytes)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Status != http.StatusOK || len(resp.Body) != 300_000 || resp.Header.Get("Last-Modified") == "" {
			t.Fatalf("status %d, %d bytes, Last-Modified %q", resp.Status, len(resp.Body), resp.Header.Get("Last-Modified"))
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("requests %q", seen)
	}
	for _, line := range seen {
		if !strings.HasPrefix(line, "GET /NSE_symbols.txt.zip tradesmart-go/"+Version+" ") {
			t.Fatalf("request %q", line)
		}
	}
	if addr := func(s string) string { return s[strings.LastIndex(s, " ")+1:] }; addr(seen[0]) == addr(seen[1]) {
		t.Fatalf("both downloads used the connection %s, want a fresh connection each", addr(seen[0]))
	}
	srv.waitForNoOpenConns(t)
}

func TestDownloadOnceRedirectNotFollowed(t *testing.T) {
	checkNoLeaks(t)
	other := startTrackedServer(t, okHandler)
	srv := startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other.url+"/NSE_symbols.txt.zip")
		w.WriteHeader(http.StatusFound)
	})
	resp, err := downloadOnce(context.Background(), transportTestConfig(), srv.url+"/NSE_symbols.txt.zip", nil, maxScriptMasterDownloadBytes)
	if err != nil || resp.Status != http.StatusFound {
		t.Fatalf("status %d, error %v; want 302", resp.Status, err)
	}
	if n := other.requests.Load(); n != 0 {
		t.Fatalf("the redirect target was called %d time(s)", n)
	}
}

func TestDownloadOnceFailures(t *testing.T) {
	checkNoLeaks(t)
	_, err := downloadOnce(context.Background(), transportTestConfig(), refusedURL(t)+"/NSE_symbols.txt.zip", nil,
		maxScriptMasterDownloadBytes)
	if failure := failureOf(t, err); failure.kind != failureConnectError || failure.sent {
		t.Fatalf("refused: kind %v, sent %v", failure.kind, failure.sent)
	}
	if _, err := downloadOnce(context.Background(), transportTestConfig(), "::not a url", nil, maxScriptMasterDownloadBytes); err == nil {
		t.Fatal("a bad URL was accepted")
	} else if _, ok := err.(*ConfigurationError); !ok {
		t.Fatalf("a bad URL: %T, want *ConfigurationError", err)
	}
}

// The download's read timeout bounds each wait for more of the body, not the whole download: a slow but
// steady body arrives, a stalled one fails as read_timeout.
func TestDownloadOnceReadTimeoutIsPerRead(t *testing.T) {
	checkNoLeaks(t)
	srv := startTrackedServer(t, func(s *trackedServer, w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "6")
		w.WriteHeader(http.StatusOK)
		for range 6 {
			_, _ = io.WriteString(w, "z")
			w.(http.Flusher).Flush()
			if r.URL.Path == "/stall" {
				s.wait(r)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	})
	cfg := transportTestConfig()
	cfg.ReadTimeout = 400 * time.Millisecond
	resp, err := downloadOnce(context.Background(), cfg, srv.url+"/steady", nil, maxScriptMasterDownloadBytes)
	if err != nil || string(resp.Body) != "zzzzzz" {
		t.Fatalf("steady: %q, %v", resp.Body, err)
	}
	start := time.Now()
	_, err = downloadOnce(context.Background(), cfg, srv.url+"/stall", nil, maxScriptMasterDownloadBytes)
	if failure := failureOf(t, err); failure.kind != failureReadTimeout {
		t.Fatalf("stall: kind %v, want read_timeout", failure.kind)
	}
	if elapsed := time.Since(start); elapsed < cfg.ReadTimeout || elapsed > cfg.ReadTimeout+2*time.Second {
		t.Fatalf("stall failed after %v", elapsed)
	}
}

// ---- the at-most-once scenarios, through the transport ----

// runTransportResend sends POST 1 and POST 2 as state-changing requests through one httpTransport over a
// scripted server (see hiddenresend_test.go) and returns POST 2's outcome, the POST 2 request lines the
// server read and, per connection the transport used for POST 2, whether it came from the pool.
func runTransportResend(t *testing.T, sc resendScenario) (sendOutcome, []receivedRequest, []bool) {
	t.Helper()
	checkNoLeaks(t)
	srv := startScriptServer(t, sc.idleClose, sc.decide)
	cfg := transportTestConfig()
	cfg.ConnectTimeout, cfg.ReadTimeout = 5*time.Second, 10*time.Second
	tr := newTestTransport(t, cfg)
	if sc.holdReadErrors {
		holdReadErrors(t, tr.client)
	}
	post1 := sendOnce(context.Background(), tr, orderRequest(srv.url+"/post1"), true)
	if post1.err != nil || post1.resp.Status != http.StatusOK {
		t.Fatalf("POST 1: status %d, error %v", post1.resp.Status, post1.err)
	}
	if sc.between != nil {
		sc.between(t, srv)
	}
	var mu sync.Mutex
	var reused []bool
	ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		mu.Lock()
		reused = append(reused, info.Reused)
		mu.Unlock()
	}})
	post2 := sendOnce(ctx, tr, orderRequest(srv.url+"/post2"), true)
	mu.Lock()
	defer mu.Unlock()
	return post2, srv.receivedOf("/post2"), append([]bool(nil), reused...)
}

// checkTransportSentAtMostOnce asserts a scenario in which POST 2's pooled connection fails: the server
// read POST 2 at most once, on the pooled connection, and the outcome is unknown (the head was written).
func checkTransportSentAtMostOnce(t *testing.T, post2 sendOutcome, received []receivedRequest, reused []bool) {
	t.Helper()
	if len(received) > 1 {
		t.Errorf("the server received POST 2 %d times, want at most once", len(received))
	}
	if len(reused) != 1 || !reused[0] {
		t.Errorf("connections for POST 2 %v, want exactly the pooled one", reused)
	}
	failure := failureOf(t, post2.err)
	if !failure.sent || failure.kind.provesNotSent() || post2.onSent != 1 {
		t.Errorf("kind %v, sent %v, OnSent %d; want a maybe-sent failure", failure.kind, failure.sent, post2.onSent)
	}
	if _, ok := failure.toError(true, "PlaceOrder").(*OrderStatusUnknownError); !ok {
		t.Errorf("POST 2's failure is not *OrderStatusUnknownError")
	}
}

func TestTransportResendResetAfterBody(t *testing.T) {
	post2, received, reused := runTransportResend(t, resendScenario{decide: failOnReusedConnection(actResetAfterBody)})
	checkTransportSentAtMostOnce(t, post2, received, reused)
}

func TestTransportResendIdleCloseRace(t *testing.T) {
	post2, received, reused := runTransportResend(t, resendScenario{decide: failOnReusedConnection(actCloseAfterRequestLine)})
	checkTransportSentAtMostOnce(t, post2, received, reused)
}

// No byte of POST 2 leaves the client, yet the outcome is unknown: net/http reports WroteHeaders once the
// head is in its write buffer, before the flush that fails, so the transport cannot tell this case from a
// failure after the head went out and takes the safe side.
func TestTransportResendNothingWritten(t *testing.T) {
	post2, received, reused := runTransportResend(t, resendScenario{
		decide:         failOnReusedConnection(actAnswer),
		holdReadErrors: true,
		between: func(_ *testing.T, srv *scriptServer) {
			srv.resetAll()
			time.Sleep(200 * time.Millisecond)
		},
	})
	checkTransportSentAtMostOnce(t, post2, received, reused)
	if len(received) != 0 {
		t.Errorf("the server received POST 2 %d times, want never", len(received))
	}
}

func TestTransportResendIdleExpiry(t *testing.T) {
	post2, received, reused := runTransportResend(t, resendScenario{
		idleClose: time.Second,
		decide:    failOnReusedConnection(actAnswer),
		between:   func(*testing.T, *scriptServer) { time.Sleep(3 * time.Second) },
	})
	if post2.err != nil || post2.resp.Status != http.StatusOK {
		t.Fatalf("POST 2: status %d, error %v, want 200", post2.resp.Status, post2.err)
	}
	if len(received) != 1 || len(reused) != 1 || reused[0] {
		t.Fatalf("POST 2 received %d times, connections %v; want once on one new connection", len(received), reused)
	}
}

func TestTransportResendRedirectNotFollowed(t *testing.T) {
	checkNoLeaks(t)
	srv := startScriptServer(t, 0, func(path string, _ bool) scriptAction {
		if path == "/post1" {
			return actRedirect
		}
		return actAnswer
	})
	tr := newTestTransport(t, transportTestConfig())
	for _, stateChanging := range []bool{false, true} {
		out := sendOnce(context.Background(), tr, orderRequest(srv.url+"/post1"), stateChanging)
		if out.err != nil || out.resp.Status != http.StatusTemporaryRedirect {
			t.Fatalf("status %d, error %v, want 307", out.resp.Status, out.err)
		}
	}
	if got := srv.receivedOf("/redirect-target"); len(got) != 0 {
		t.Fatalf("the redirect target was called: %v", got)
	}
}

// The transport's HTTP client is the one newHTTPClient builds from the configuration.
func TestHTTPTransportSettingsFromConfig(t *testing.T) {
	cfg := transportTestConfig()
	cfg.MaxConnections, cfg.MaxKeepaliveConnections = 7, 3
	cfg.KeepaliveExpiry, cfg.ConnectTimeout = 40*time.Second, 4*time.Second
	tr := newTestTransport(t, cfg)
	ht, ok := tr.client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("Transport is %T", tr.client.Transport)
	}
	if ht.MaxConnsPerHost != 7 || ht.MaxIdleConnsPerHost != 3 || ht.IdleConnTimeout != 40*time.Second ||
		ht.TLSHandshakeTimeout != 4*time.Second || ht.DisableKeepAlives {
		t.Fatalf("MaxConnsPerHost %d, MaxIdleConnsPerHost %d, IdleConnTimeout %v, TLSHandshakeTimeout %v, DisableKeepAlives %v",
			ht.MaxConnsPerHost, ht.MaxIdleConnsPerHost, ht.IdleConnTimeout, ht.TLSHandshakeTimeout, ht.DisableKeepAlives)
	}
	if tr.writes != tr.client {
		t.Fatal("writes do not share the pooled client although writesUseFreshConnections is false")
	}
	if cap(tr.permits.slots) != 7 {
		t.Fatalf("%d permits, want MaxConnections", cap(tr.permits.slots))
	}
	var _ transport = tr
}
