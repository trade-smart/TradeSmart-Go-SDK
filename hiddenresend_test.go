package tradesmart

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// These tests prove that net/http never sends a state-changing request (an order) to the server twice.
//
// Each scenario runs over a scripted HTTP/1.1 server on a raw loopback listener, so the test decides exactly
// when a connection is answered, closed or reset. POST 1 is answered on a kept-alive connection; POST 2 then
// goes out on that pooled connection, which fails in the scenario's way. The server fails a request only on a
// reused connection and answers on a new one, so a re-send by the transport would succeed there and be
// counted. Every scenario runs twice: once with a plain http.NewRequestWithContext request (the baseline,
// whose GetBody the transport may use to re-send the body; the counts are logged, not asserted) and once with
// newStateChangingRequest, whose counts are asserted.

// testTransportSettings are the pool settings of the tests.
var testTransportSettings = transportSettings{
	MaxConns:       4,
	MaxIdleConns:   4,
	IdleTimeout:    30 * time.Second,
	ConnectTimeout: 5 * time.Second,
}

// scriptAction is what the scripted server does with one request.
type scriptAction int

const (
	// actAnswer answers 200 with a two-byte body and keeps the connection open.
	actAnswer scriptAction = iota
	// actRedirect answers 307 with a Location header and keeps the connection open.
	actRedirect
	// actResetAfterBody reads the whole request, body included, then resets the connection (no answer).
	actResetAfterBody
	// actCloseAfterRequestLine closes the connection right after reading the request line.
	actCloseAfterRequestLine
)

// receivedRequest is one request line the scripted server read.
type receivedRequest struct {
	conn   int // 1-based connection number, in accept order
	method string
	path   string
}

// scriptServer is a minimal HTTP/1.1 server on a raw loopback listener.
type scriptServer struct {
	ln  net.Listener
	url string
	// decide picks the action for a request; reused is true when the connection served a request before.
	decide func(path string, reused bool) scriptAction
	// idleClose, when set, closes a connection that waits this long for its next request line.
	idleClose time.Duration

	mu       sync.Mutex
	conns    []net.Conn
	received []receivedRequest
	wg       sync.WaitGroup
}

// startScriptServer starts the server; it stops when the test ends.
func startScriptServer(t *testing.T, idleClose time.Duration, decide func(path string, reused bool) scriptAction) *scriptServer {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &scriptServer{ln: ln, url: loopbackURL(t, "http://"+ln.Addr().String()), decide: decide, idleClose: idleClose}
	s.wg.Add(1)
	go s.acceptLoop()
	t.Cleanup(s.close)
	return s
}

func (s *scriptServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		number := len(s.conns)
		s.mu.Unlock()
		s.wg.Add(1)
		go s.serve(conn, number)
	}
}

func (s *scriptServer) serve(conn net.Conn, number int) {
	defer s.wg.Done()
	defer func() { _ = conn.Close() }()
	br := bufio.NewReader(conn)
	for served := 0; ; served++ {
		var idleDeadline time.Time
		if s.idleClose > 0 {
			idleDeadline = time.Now().Add(s.idleClose)
		}
		_ = conn.SetReadDeadline(idleDeadline)
		line, err := br.ReadString('\n')
		if err != nil {
			return // the client closed, the idle time passed, or the test reset the connection
		}
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return
		}
		method, path := fields[0], fields[1]
		s.mu.Lock()
		s.received = append(s.received, receivedRequest{conn: number, method: method, path: path})
		s.mu.Unlock()

		action := s.decide(path, served > 0)
		if action == actCloseAfterRequestLine {
			return
		}
		length := 0
		for {
			header, err := br.ReadString('\n')
			if err != nil {
				return
			}
			header = strings.TrimRight(header, "\r\n")
			if header == "" {
				break
			}
			if name, value, ok := strings.Cut(header, ":"); ok && strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
				length, _ = strconv.Atoi(strings.TrimSpace(value))
			}
		}
		if _, err := io.CopyN(io.Discard, br, int64(length)); err != nil {
			return
		}
		switch action {
		case actResetAfterBody:
			resetConn(conn)
			return
		case actRedirect:
			_, err = io.WriteString(conn, "HTTP/1.1 307 Temporary Redirect\r\nLocation: /redirect-target\r\nContent-Length: 0\r\n\r\n")
		default:
			_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: 2\r\n\r\nok")
		}
		if err != nil {
			return
		}
	}
}

// resetConn closes conn with a TCP reset instead of an orderly close.
func resetConn(conn net.Conn) {
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetLinger(0)
	}
	_ = conn.Close()
}

// resetAll resets every connection the server accepted so far.
func (s *scriptServer) resetAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		resetConn(conn)
	}
}

// receivedOf returns the request lines read for path, in order.
func (s *scriptServer) receivedOf(path string) []receivedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []receivedRequest
	for _, r := range s.received {
		if r.path == path {
			out = append(out, r)
		}
	}
	return out
}

func (s *scriptServer) close() {
	_ = s.ln.Close()
	s.mu.Lock()
	for _, conn := range s.conns {
		_ = conn.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
}

// failOnReusedConnection answers POST 1 and every request on a new connection, and fails POST 2 with action
// when it arrives on a connection that served a request before.
func failOnReusedConnection(action scriptAction) func(string, bool) scriptAction {
	return func(path string, reused bool) scriptAction {
		if path == "/post2" && reused {
			return action
		}
		return actAnswer
	}
}

// postResult is what the client saw for one POST.
type postResult struct {
	status int
	err    error
	// reused has one entry per connection the transport used for the request (a re-send adds one): whether
	// that connection came from the pool.
	reused []bool
}

// post sends one POST with a synthetic body, as a state-changing request or as the plain baseline request.
func post(t *testing.T, client *http.Client, url string, stateChanging bool) postResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	var result postResult
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		mu.Lock()
		result.reused = append(result.reused, info.Reused)
		mu.Unlock()
	}})
	body := []byte(`jData={"n":"synthetic"}`)
	var req *http.Request
	var err error
	if stateChanging {
		req, err = newStateChangingRequest(ctx, url, body)
	} else {
		req, err = http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	}
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	resp, err := client.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		result.status = resp.StatusCode
	}
	mu.Lock()
	defer mu.Unlock()
	result.err = err
	return result
}

// resendScenario describes one failure of the pooled connection POST 2 goes out on.
type resendScenario struct {
	idleClose time.Duration
	decide    func(string, bool) scriptAction
	// between runs after POST 1 and before POST 2.
	between func(t *testing.T, srv *scriptServer)
	// holdReadErrors wraps the client's connections so that a read error reaches the transport only once the
	// connection is closed (see holdReadErrorConn).
	holdReadErrors bool
}

// resendOutcome is what one run of a scenario produced.
type resendOutcome struct {
	post1, post2 postResult
	// post2Received are the request lines of POST 2 the server read.
	post2Received []receivedRequest
}

// runResendScenario sends POST 1 and POST 2 through one client over a new scripted server.
func runResendScenario(t *testing.T, sc resendScenario, stateChanging bool) resendOutcome {
	t.Helper()
	checkNoLeaks(t)
	srv := startScriptServer(t, sc.idleClose, sc.decide)
	fresh := false
	if stateChanging {
		fresh = writesUseFreshConnections
	}
	client := newHTTPClient(testTransportSettings, fresh)
	if sc.holdReadErrors {
		holdReadErrors(t, client)
	}
	t.Cleanup(client.CloseIdleConnections)

	var out resendOutcome
	out.post1 = post(t, client, srv.url+"/post1", stateChanging)
	if out.post1.err != nil || out.post1.status != http.StatusOK {
		t.Fatalf("POST 1: status %d, error %v", out.post1.status, out.post1.err)
	}
	if sc.between != nil {
		sc.between(t, srv)
	}
	out.post2 = post(t, client, srv.url+"/post2", stateChanging)
	out.post2Received = srv.receivedOf("/post2")
	return out
}

// logOutcome writes the counts of one run to the test log.
func logOutcome(t *testing.T, kind string, out resendOutcome) {
	t.Helper()
	t.Logf("%s: POST 2 received %d time(s) %v; client connections %v (true = reused from the pool); status %d; error %v",
		kind, len(out.post2Received), out.post2Received, out.post2.reused, out.post2.status, out.post2.err)
}

// checkSentAtMostOnceWithError asserts the state-changing outcome of a scenario in which POST 2's pooled
// connection fails: the server read POST 2 at most once and the client got an error.
func checkSentAtMostOnceWithError(t *testing.T, out resendOutcome) {
	t.Helper()
	logOutcome(t, "state-changing", out)
	if len(out.post2Received) > 1 {
		t.Errorf("the server received POST 2 %d times, want at most once", len(out.post2Received))
	}
	if len(out.post2.reused) != 1 {
		t.Errorf("the transport used %d connection(s) for POST 2, want exactly 1 (no re-send)", len(out.post2.reused))
	}
	if !writesUseFreshConnections && (len(out.post2.reused) == 0 || !out.post2.reused[0]) {
		t.Errorf("POST 2 did not go out on the pooled connection, so the scenario proves nothing: %v", out.post2.reused)
	}
	if out.post2.err == nil {
		t.Errorf("POST 2 succeeded with status %d, want an error", out.post2.status)
	}
}

func runBothForms(t *testing.T, sc resendScenario, check func(*testing.T, resendOutcome)) {
	t.Run("baseline", func(t *testing.T) {
		logOutcome(t, "baseline (GetBody set)", runResendScenario(t, sc, false))
	})
	t.Run("state-changing", func(t *testing.T) {
		check(t, runResendScenario(t, sc, true))
	})
}

// (a) POST 2's body arrives in full on the reused connection, then the server resets it without answering.
func TestResendResetAfterBody(t *testing.T) {
	runBothForms(t, resendScenario{decide: failOnReusedConnection(actResetAfterBody)}, checkSentAtMostOnceWithError)
}

// (b) The server closes the reused idle connection right after reading POST 2's request line.
func TestResendIdleCloseRace(t *testing.T) {
	runBothForms(t, resendScenario{decide: failOnReusedConnection(actCloseAfterRequestLine)}, checkSentAtMostOnceWithError)
}

// (c) The server resets the idle connection before POST 2 is written, so no byte of POST 2 goes out: the case
// in which the transport re-sends a POST on a new connection when the request has a GetBody function.
//
// The transport's background reader normally sees the reset at once and drops the connection from the pool,
// and POST 2 then simply opens a new one. The scenario needs the race in which POST 2 takes the connection
// before that reader has run, so the client's connections hold a read error back until the connection is
// closed: POST 2 takes the dead pooled connection and its write fails before any byte is written.
func TestResendNothingWritten(t *testing.T) {
	runBothForms(t, resendScenario{
		decide:         failOnReusedConnection(actAnswer),
		holdReadErrors: true,
		between: func(_ *testing.T, srv *scriptServer) {
			srv.resetAll()
			time.Sleep(200 * time.Millisecond) // POST 2 goes out well after the reset reached the client
		},
	}, checkSentAtMostOnceWithError)
}

// (d) The server closes connections idle for 1 s; POST 2, three seconds later, succeeds on a new connection.
func TestResendIdleExpiry(t *testing.T) {
	runBothForms(t, resendScenario{
		idleClose: time.Second,
		decide:    failOnReusedConnection(actAnswer),
		between:   func(*testing.T, *scriptServer) { time.Sleep(3 * time.Second) },
	}, func(t *testing.T, out resendOutcome) {
		t.Helper()
		logOutcome(t, "state-changing", out)
		if out.post2.err != nil || out.post2.status != http.StatusOK {
			t.Fatalf("POST 2: status %d, error %v, want 200", out.post2.status, out.post2.err)
		}
		if len(out.post2Received) != 1 {
			t.Errorf("the server received POST 2 %d times, want once", len(out.post2Received))
		}
		if len(out.post2.reused) != 1 || out.post2.reused[0] {
			t.Errorf("client connections for POST 2 %v, want one new connection", out.post2.reused)
		}
	})
}

// A 307 comes back as the response; the redirect target is never called.
func TestResendRedirectNotFollowed(t *testing.T) {
	for _, stateChanging := range []bool{false, true} {
		t.Run("state-changing="+strconv.FormatBool(stateChanging), func(t *testing.T) {
			checkNoLeaks(t)
			srv := startScriptServer(t, 0, func(path string, _ bool) scriptAction {
				if path == "/post1" {
					return actRedirect
				}
				return actAnswer
			})
			client := newHTTPClient(testTransportSettings, false)
			t.Cleanup(client.CloseIdleConnections)
			res := post(t, client, srv.url+"/post1", stateChanging)
			if res.err != nil || res.status != http.StatusTemporaryRedirect {
				t.Fatalf("status %d, error %v, want 307", res.status, res.err)
			}
			if got := srv.receivedOf("/redirect-target"); len(got) != 0 {
				t.Fatalf("the redirect target was called: %v", got)
			}
			if got := srv.receivedOf("/post1"); len(got) != 1 {
				t.Fatalf("POST 1 received %d times, want once", len(got))
			}
		})
	}
}

// A fresh-connection client opens a new connection for every request and still answers normally.
func TestResendFreshConnectionsNeverReuse(t *testing.T) {
	checkNoLeaks(t)
	srv := startScriptServer(t, 0, failOnReusedConnection(actResetAfterBody))
	client := newHTTPClient(testTransportSettings, true)
	t.Cleanup(client.CloseIdleConnections)
	for _, path := range []string{"/post1", "/post2"} {
		res := post(t, client, srv.url+path, true)
		if res.err != nil || res.status != http.StatusOK {
			t.Fatalf("%s: status %d, error %v", path, res.status, res.err)
		}
		if len(res.reused) != 1 || res.reused[0] {
			t.Fatalf("%s: client connections %v, want one new connection", path, res.reused)
		}
	}
	if got := srv.receivedOf("/post2"); len(got) != 1 || got[0].conn != 2 {
		t.Fatalf("POST 2 received %v, want once on connection 2", got)
	}
}

func TestNewHTTPClientSettings(t *testing.T) {
	for _, fresh := range []bool{false, true} {
		client := newHTTPClient(testTransportSettings, fresh)
		tr, ok := client.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("Transport is %T, want *http.Transport", client.Transport)
		}
		if client.Timeout != 0 || client.Jar != nil {
			t.Errorf("Timeout %v, Jar %v: want no client timeout and no cookie jar", client.Timeout, client.Jar)
		}
		if client.CheckRedirect == nil || !errors.Is(client.CheckRedirect(nil, nil), http.ErrUseLastResponse) {
			t.Errorf("CheckRedirect must return http.ErrUseLastResponse")
		}
		if tr.Protocols == nil || !tr.Protocols.HTTP1() || tr.Protocols.HTTP2() || tr.Protocols.UnencryptedHTTP2() {
			t.Errorf("Protocols %v, want HTTP/1 only", tr.Protocols)
		}
		if tr.ForceAttemptHTTP2 || tr.Proxy == nil || !tr.DisableCompression {
			t.Errorf("ForceAttemptHTTP2 %v, Proxy set %v, DisableCompression %v", tr.ForceAttemptHTTP2, tr.Proxy != nil, tr.DisableCompression)
		}
		if tr.MaxConnsPerHost != 4 || tr.MaxIdleConnsPerHost != 4 || tr.IdleConnTimeout != 30*time.Second ||
			tr.TLSHandshakeTimeout != 5*time.Second || tr.DialContext == nil {
			t.Errorf("pool settings: MaxConnsPerHost %d, MaxIdleConnsPerHost %d, IdleConnTimeout %v, TLSHandshakeTimeout %v",
				tr.MaxConnsPerHost, tr.MaxIdleConnsPerHost, tr.IdleConnTimeout, tr.TLSHandshakeTimeout)
		}
		if tr.DisableKeepAlives != fresh {
			t.Errorf("DisableKeepAlives %v, want %v", tr.DisableKeepAlives, fresh)
		}
	}
}

func TestNewStateChangingRequest(t *testing.T) {
	body := []byte(`jData={"n":"synthetic"}`)
	req, err := newStateChangingRequest(context.Background(), "http://127.0.0.1:1/PlaceOrder", body)
	if err != nil {
		t.Fatal(err)
	}
	if req.Method != http.MethodPost || req.GetBody != nil || req.ContentLength != int64(len(body)) {
		t.Fatalf("method %s, GetBody set %v, ContentLength %d", req.Method, req.GetBody != nil, req.ContentLength)
	}
	got, err := io.ReadAll(req.Body)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("body %q, %v", got, err)
	}
	// A request without a body is one the transport may re-send without GetBody, so it is refused.
	if _, err := newStateChangingRequest(context.Background(), "http://127.0.0.1:1/PlaceOrder", nil); err == nil {
		t.Fatal("an empty body was accepted")
	}
}

// writesUseFreshConnections is decided by the scenarios above; this pins the decision.
func TestWritesUsePooledConnections(t *testing.T) {
	if writesUseFreshConnections {
		t.Fatal("writesUseFreshConnections changed: re-run the TestResend scenarios and update the record at the top of httpclient.go")
	}
}

// holdReadErrors makes every connection the client opens hold a read error back until it is closed.
func holdReadErrors(t *testing.T, client *http.Client) {
	t.Helper()
	tr, ok := client.Transport.(*http.Transport)
	if !ok || tr.DialContext == nil {
		t.Fatalf("Transport %T has no DialContext", client.Transport)
	}
	dial := tr.DialContext
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &holdReadErrorConn{Conn: conn, closed: make(chan struct{})}, nil
	}
}

// holdReadErrorConn delays a failed read until the connection is closed (at most 10 s), as if the
// transport's background reader had not run yet.
type holdReadErrorConn struct {
	net.Conn
	once   sync.Once
	closed chan struct{}
}

func (c *holdReadErrorConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil && n == 0 {
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		select {
		case <-c.closed:
		case <-timer.C:
		}
	}
	return n, err
}

func (c *holdReadErrorConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return c.Conn.Close()
}
