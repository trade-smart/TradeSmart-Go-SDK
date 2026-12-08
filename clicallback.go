package tradesmart

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The local redirect server of the login command (contract section 6.6 step 1): GET /callback?code=... on
// the listener the command opened. net/http serves each connection on its own goroutine. At most 8
// connections are served at once (a ninth waits until one closes), and each is bounded in time: its
// request, body included, must arrive within 10 s, its reply be written within 10 s, and it may stay idle
// for 10 s; a request's headers may hold about 16 KiB (net/http adds 4 KiB of slack). So a connection from
// another local program, idle, stalled or oversized, holds a slot for about 10 s per phase and cannot
// exhaust the process. The first code wins (200); a later one is answered 409 and not used; no code
// is 400; any other path is 404. Nothing is logged: the request line holds the code.

const (
	// callbackConnTimeout bounds each phase of a connection: the request headers, the body, the reply and
	// idleness between requests; a client that keeps sending valid requests keeps its slot.
	callbackConnTimeout = 10 * time.Second
	// callbackShutdownGrace is how long close lets a reply in progress finish before cutting connections.
	callbackShutdownGrace = 500 * time.Millisecond
	// callbackMaxConns is the number of connections served at once.
	callbackMaxConns = 8
	// callbackMaxHeaderBytes bounds the request line and headers of one request.
	callbackMaxHeaderBytes = 16 << 10
)

// callbackServer serves the redirect until close.
type callbackServer struct {
	srv *http.Server
	// codes receives the first code, once its reply was written.
	codes chan string
	mu    sync.Mutex
	// claimed is set by the first request carrying a code.
	claimed bool
	// lis is the listener served, at most callbackMaxConns connections at once.
	lis *limitListener
	// served is closed when Serve has returned.
	served    chan struct{}
	closeOnce sync.Once
}

// startCallbackServer serves the redirect on l (taken over: close closes it).
func startCallbackServer(l net.Listener) *callbackServer {
	return startCallbackServerWith(l, callbackConnTimeout)
}

// startCallbackServerWith is startCallbackServer with the connection timeout (tests shorten it).
func startCallbackServerWith(l net.Listener, connTimeout time.Duration) *callbackServer {
	s := &callbackServer{
		codes: make(chan string, 1), served: make(chan struct{}), lis: newLimitListener(l, callbackMaxConns),
	}
	s.srv = &http.Server{
		Handler:           http.HandlerFunc(s.handle),
		ReadHeaderTimeout: connTimeout,
		// ReadTimeout bounds the whole request, its body included (net/http lifts the header deadline once
		// the headers are in), and WriteTimeout the reply, so no connection keeps its slot for long.
		ReadTimeout:    connTimeout,
		WriteTimeout:   connTimeout,
		IdleTimeout:    connTimeout,
		MaxHeaderBytes: callbackMaxHeaderBytes,
		// No access or error log: a request line holds the code.
		ErrorLog: slog.NewLogLogger(slog.DiscardHandler, slog.LevelError),
	}
	go func() {
		defer close(s.served)
		_ = s.srv.Serve(s.lis)
	}()
	return s
}

// handle answers one request.
func (s *callbackServer) handle(w http.ResponseWriter, req *http.Request) {
	if strings.TrimRight(req.URL.Path, "/") != callbackPath {
		callbackReply(w, http.StatusNotFound, "Not found.")
		return
	}
	code := firstCode(req.URL.Query()["code"])
	if code == "" {
		callbackReply(w, http.StatusBadRequest, "No authorisation code in the redirect.")
		return
	}
	s.mu.Lock()
	first := !s.claimed
	s.claimed = true
	s.mu.Unlock()
	if !first {
		callbackReply(w, http.StatusConflict, "Login already received. You can close this window.")
		return
	}
	callbackReply(w, http.StatusOK, "Login complete. You can close this window and return to the terminal.")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	// Published only after the reply is on its way (the command shuts the server down as soon as it sees the
	// code), also when the browser went away mid-reply.
	s.codes <- code
}

// callbackReply writes a short plain-text reply.
func callbackReply(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(text)))
	w.WriteHeader(status)
	_, _ = w.Write([]byte(text))
}

// wait returns the first code, or "" when none came within d; errCLICancelled when ctx ends first.
func (s *callbackServer) wait(ctx context.Context, d time.Duration) (string, error) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case code := <-s.codes:
		return code, nil
	case <-timer.C:
		return "", nil
	case <-ctx.Done():
		return "", errCLICancelled
	}
}

// received returns a code that came but was not taken by wait (one answered as the wait ended), or "". After
// close no handler is left, so a code whose request was answered "Login complete" is there.
func (s *callbackServer) received() string {
	select {
	case code := <-s.codes:
		return code
	default:
		return ""
	}
}

// close stops the server: a reply in progress may finish for a moment (also when ctx is already cancelled),
// then every connection is closed and the serving goroutine has ended. Safe to call more than once.
func (s *callbackServer) close(ctx context.Context) {
	s.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callbackShutdownGrace)
		_ = s.srv.Shutdown(ctx)
		cancel()
		_ = s.srv.Close()
		<-s.served
	})
}

// firstCode returns the first non-empty code value, trimmed; "" when there is none.
func firstCode(values []string) string {
	for _, v := range values {
		if v != "" {
			return pyStrip(v)
		}
	}
	return ""
}

// extractCode returns the code of a pasted redirect URL (or query), or the pasted text itself when it is a
// bare code; "" when there is none.
func extractCode(text string) string {
	text = pyStrip(text)
	if text == "" {
		return ""
	}
	if !strings.Contains(text, "://") && !strings.HasPrefix(text, "?") && !strings.HasPrefix(text, "/") &&
		!strings.Contains(text, "code=") {
		return text
	}
	query := ""
	if u, err := url.Parse(text); err == nil {
		query = u.RawQuery
	}
	if query == "" {
		query = strings.TrimLeft(text, "?")
	}
	values, _ := url.ParseQuery(query) // the pairs that parse
	return firstCode(values["code"])
}

// limitListener accepts at most cap(slots) connections at once: Accept waits for a slot before taking the
// next connection, and closing a connection frees its slot. Close ends a waiting Accept.
type limitListener struct {
	net.Listener
	slots     chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

// newLimitListener wraps l so that at most n connections are open at once.
func newLimitListener(l net.Listener, n int) *limitListener {
	return &limitListener{Listener: l, slots: make(chan struct{}, max(n, 1)), done: make(chan struct{})}
}

// Accept waits for a free slot, then for the next connection.
func (l *limitListener) Accept() (net.Conn, error) {
	select {
	case <-l.done:
		return nil, net.ErrClosed
	default:
	}
	select {
	case l.slots <- struct{}{}:
	case <-l.done:
		return nil, net.ErrClosed
	}
	conn, err := l.Listener.Accept()
	if err != nil {
		<-l.slots
		return nil, err
	}
	return &limitConn{Conn: conn, release: func() { <-l.slots }}, nil
}

// Close closes the listener and ends a waiting Accept. Safe to call more than once.
func (l *limitListener) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return l.Listener.Close()
}

// limitConn frees its listener slot once, on the first Close.
type limitConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *limitConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

// CloseWrite half-closes a TCP connection as net/http does before refusing a request (embedding net.Conn
// would hide it); a connection without it is left as it is.
func (c *limitConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}
