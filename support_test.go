package tradesmart

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// ---- shared vectors ----

// specPath returns the path of rel inside the shared specifications folder. It walks up from the package
// folder to the first parent holding specifications/conformance/, so it works in the monorepo
// (../specifications) and in the flattened public repository (./specifications).
func specPath(t *testing.T, rel string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for {
		info, err := os.Stat(filepath.Join(dir, "specifications", "conformance"))
		if err == nil && info.IsDir() {
			return filepath.Join(dir, "specifications", filepath.FromSlash(rel))
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("no specifications/conformance folder above the package folder")
		}
		dir = parent
	}
}

// vectorFile is one specifications/conformance/*.json file.
type vectorFile struct {
	Description, Source string
	Tolerance           map[string]any
	Cases               []vectorCase
}

// vectorCase is one case of a vector file, as parseJSON reads it: objects are *RawObject (key order
// kept), arrays []any, and numbers stay json.Number, so their exact text is kept.
type vectorCase struct {
	Name            string
	Input, Expected any
}

// loadVectors reads specifications/conformance/<file> with the SDK's own JSON reader.
func loadVectors(t *testing.T, file string) vectorFile {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "conformance/"+file))
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	tree, err := parseJSON(data)
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	root, ok := tree.(*RawObject)
	if !ok {
		t.Fatalf("decode %s: the file is not a JSON object", file)
	}
	var vf vectorFile
	for _, key := range root.Keys() {
		value, _ := root.Get(key)
		switch key {
		case "description":
			vf.Description, _ = value.(string)
		case "source":
			vf.Source, _ = value.(string)
		case "tolerance":
			if tolerance, ok := value.(*RawObject); ok {
				vf.Tolerance = map[string]any{}
				for _, name := range tolerance.Keys() {
					vf.Tolerance[name], _ = tolerance.Get(name)
				}
			}
		case "cases":
			cases, ok := value.([]any)
			if !ok {
				t.Fatalf("decode %s: cases is not an array", file)
			}
			for i, item := range cases {
				c, ok := item.(*RawObject)
				if !ok {
					t.Fatalf("decode %s: case %d is not an object", file, i)
				}
				name, _ := c.Get("name")
				vc := vectorCase{}
				vc.Name, _ = name.(string)
				vc.Input, _ = c.Get("input")
				vc.Expected, _ = c.Get("expected")
				vf.Cases = append(vf.Cases, vc)
			}
		}
	}
	return vf
}

// ---- isolated environment ----

// fakeEnvironment is the environment a test client sees: a temp folder holds the token file, home, cache
// and app-data folders, and no other TRADESMART_* variable exists. It implements environment; tests change
// vars, home, cwd and plat directly.
type fakeEnvironment struct {
	dir  string
	vars map[string]string
	home string
	cwd  string
	plat platform
}

// Get returns the variable as set (not trimmed).
func (e *fakeEnvironment) Get(key string) (string, bool) {
	value, ok := e.vars[key]
	return value, ok
}

// HomeDir returns the fake home folder.
func (e *fakeEnvironment) HomeDir() string { return e.home }

// Platform returns the fake platform (the host's unless a test changes it).
func (e *fakeEnvironment) Platform() platform { return e.plat }

// Cwd returns the fake current folder.
func (e *fakeEnvironment) Cwd() string { return e.cwd }

// testEnv returns an environment whose token file and user folders lie in an empty temp folder (the
// folders themselves are not created), so a test never reads or writes the saved login of the machine.
// The current folder is the temp folder and the platform is the host's.
func testEnv(t *testing.T) *fakeEnvironment {
	t.Helper()
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	return &fakeEnvironment{dir: dir, home: home, cwd: dir, plat: hostPlatform(), vars: map[string]string{
		"TRADESMART_TOKEN_FILE": filepath.Join(dir, "token.json"),
		"HOME":                  home,
		"USERPROFILE":           home,
		"APPDATA":               filepath.Join(dir, "appdata"),
		"LOCALAPPDATA":          filepath.Join(dir, "localappdata"),
		"XDG_CONFIG_HOME":       filepath.Join(home, ".config"),
		"XDG_CACHE_HOME":        filepath.Join(home, ".cache"),
	}}
}

// ---- network guard ----

// loopbackURL returns raw when its host is a loopback address and fails the test otherwise: tests reach
// only servers they start themselves.
func loopbackURL(t testing.TB, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("network is blocked in tests: %q is not a URL", raw)
		return ""
	}
	host := u.Hostname()
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		return raw
	}
	t.Fatalf("network is blocked in tests: %s", host)
	return ""
}

// ---- goroutine leaks ----

// leakWait is how long checkNoLeaks waits for goroutines to end.
const leakWait = 2 * time.Second

// checkNoLeaks fails the test if, when it ends, a goroutine started during the test still runs code of
// this module or of coder/websocket (polling for up to leakWait first).
func checkNoLeaks(t testing.TB) {
	t.Helper()
	leakCheck(t, leakWait)
}

func leakCheck(t testing.TB, wait time.Duration) {
	t.Helper()
	before := goroutineStacks()
	t.Cleanup(func() {
		deadline := time.Now().Add(wait)
		for {
			var leaked []string
			for id, stack := range goroutineStacks() {
				if _, old := before[id]; !old && sdkGoroutine(stack) {
					leaked = append(leaked, stack)
				}
			}
			if len(leaked) == 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("%d goroutine(s) of the SDK left behind:\n\n%s", len(leaked), strings.Join(leaked, "\n\n"))
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
}

// goroutineStacks returns the stack of every goroutine, by goroutine id.
func goroutineStacks() map[string]string {
	buf := make([]byte, 1<<16)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	stacks := map[string]string{}
	for _, stack := range strings.Split(string(buf), "\n\n") {
		header, _, _ := strings.Cut(stack, "\n")
		if fields := strings.Fields(header); len(fields) >= 2 && fields[0] == "goroutine" {
			stacks[fields[1]] = stack
		}
	}
	return stacks
}

// sdkGoroutine reports whether a stack runs code of this module or of coder/websocket, ignoring the
// goroutines the testing package starts for (parallel) tests.
func sdkGoroutine(stack string) bool {
	if strings.Contains(stack, "\ncreated by testing.") {
		return false
	}
	return strings.Contains(stack, modulePath+".") || strings.Contains(stack, modulePath+"/") ||
		strings.Contains(stack, "github.com/coder/websocket")
}

// ---- self-tests of the test support ----

// fakeTB records a test failure instead of failing the real test. Fatal calls end the calling goroutine,
// as testing.T does, so run the code under test with runFake.
type fakeTB struct {
	testing.TB
	mu       sync.Mutex
	failures []string
	cleanups []func()
}

func (f *fakeTB) Helper() {}

func (f *fakeTB) record(msg string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures = append(f.failures, msg)
}

func (f *fakeTB) Errorf(format string, args ...any) { f.record(fmt.Sprintf(format, args...)) }

func (f *fakeTB) Fatalf(format string, args ...any) {
	f.record(fmt.Sprintf(format, args...))
	runtime.Goexit()
}

func (f *fakeTB) Cleanup(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, fn)
}

func (f *fakeTB) messages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.failures...)
}

// runFake runs fn with a fake TB on its own goroutine and waits for it, also when fn calls Fatalf.
func runFake(t *testing.T, fn func(tb *fakeTB)) *fakeTB {
	t.Helper()
	tb := &fakeTB{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(tb)
	}()
	<-done
	return tb
}

func TestLoopbackURLRefusesARemoteHost(t *testing.T) {
	tb := runFake(t, func(tb *fakeTB) { loopbackURL(tb, "https://example.com/") })
	got := tb.messages()
	if len(got) != 1 || got[0] != "network is blocked in tests: example.com" {
		t.Fatalf("failures = %q, want the network-blocked message", got)
	}
}

func TestLoopbackURLAcceptsLoopbackHosts(t *testing.T) {
	for _, raw := range []string{"http://127.0.0.1:8080/x", "http://localhost/", "http://[::1]:9000/", "ws://127.0.0.5/ws"} {
		tb := runFake(t, func(tb *fakeTB) {
			if got := loopbackURL(tb, raw); got != raw {
				tb.Errorf("loopbackURL(%q) = %q", raw, got)
			}
		})
		if msgs := tb.messages(); len(msgs) != 0 {
			t.Errorf("%s: %q", raw, msgs)
		}
	}
}

func TestNoNetworkInTheDockerTestServices(t *testing.T) {
	// The Docker test services (dev, go126) set GOPROXY=off and run without a network; elsewhere (a CI
	// runner on Windows or macOS) a network may exist, and the loopbackURL check guards the tests instead.
	if os.Getenv("GOPROXY") != "off" {
		t.Skipf("the no-network check runs only in the Docker test services (dev, go126), which set GOPROXY=off; "+
			"GOPROXY is %q here, so this run is not one of them", os.Getenv("GOPROXY"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("a request to a remote host succeeded; the test service must have no network")
	}
}

func TestLoopbackServerWorks(t *testing.T) {
	checkNoLeaks(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, loopbackURL(t, srv.URL), nil)
	if err != nil {
		t.Fatal(err)
	}
	client := srv.Client()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", srv.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	client.CloseIdleConnections()
}

func TestTestEnvIsolatesTheSavedLogin(t *testing.T) {
	t.Setenv("TRADESMART_ACCESS_TOKEN", "synthetic-host-value")
	env := testEnv(t)
	tokenFile, ok := env.Get("TRADESMART_TOKEN_FILE")
	if !ok || filepath.Dir(tokenFile) != env.dir {
		t.Fatalf("TRADESMART_TOKEN_FILE = %q, want a file in %s", tokenFile, env.dir)
	}
	entries, err := os.ReadDir(env.dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the temp folder is not empty: %v %v", entries, err)
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME", "XDG_CACHE_HOME"} {
		value, ok := env.Get(key)
		if !ok || !strings.HasPrefix(value, env.dir) {
			t.Errorf("%s = %q, want a folder in %s", key, value, env.dir)
		}
	}
	if value, ok := env.Get("TRADESMART_ACCESS_TOKEN"); ok {
		t.Errorf("TRADESMART_ACCESS_TOKEN = %q, want absent", value)
	}
}

func TestSpecPathAndLoadVectors(t *testing.T) {
	path := specPath(t, "conformance/round_to_tick.json")
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("specPath: %v", err)
	}
	vectors := loadVectors(t, "round_to_tick.json")
	if len(vectors.Cases) == 0 || vectors.Cases[0].Name == "" || vectors.Cases[0].Input == nil {
		t.Fatalf("loadVectors read no cases: %+v", vectors)
	}
}

func TestCheckNoLeaksReportsAModuleGoroutine(t *testing.T) {
	release := make(chan struct{})
	tb := runFake(t, func(tb *fakeTB) {
		leakCheck(tb, 100*time.Millisecond)
		go func() { <-release }()
		for _, fn := range tb.cleanups {
			fn()
		}
	})
	close(release)
	if got := tb.messages(); len(got) != 1 || !strings.Contains(got[0], "goroutine") {
		t.Fatalf("failures = %q, want one leaked-goroutine report", got)
	}
}

// ---- in-memory transport ----

// memReply is one scripted answer of memTransport: a response (status, header, body) or, when failure is
// set, a send failure of that kind.
type memReply struct {
	status  int
	header  http.Header
	body    string
	failure failureKind
}

// okReply is an HTTP 200 answer with body.
func okReply(body string) memReply { return memReply{status: http.StatusOK, body: body} }

// memTransport is the in-memory transport of the client tests: it records every request handed to it and
// answers each with the next scripted reply (the last one again once the script is used up). A failure
// behaves as the HTTP transport's: a connect-phase kind reports nothing sent; every other kind runs OnSent
// first; a keyboard_interrupt runs OnSent, then interrupt (the test cancels its ctx there), and returns the
// ctx's error as a cancellation after sending. Safe for concurrent use.
type memTransport struct {
	mu        sync.Mutex
	replies   []memReply
	requests  []preparedRequest
	options   []sendOptions
	interrupt func()
	closed    bool
}

func newMemTransport(replies ...memReply) *memTransport {
	return &memTransport{replies: replies}
}

func (m *memTransport) send(ctx context.Context, r preparedRequest, o sendOptions) (rawResponse, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return rawResponse{}, newConfigurationError(closedMessage)
	}
	m.requests = append(m.requests, preparedRequest{URL: r.URL, Header: r.Header.Clone(), Body: slices.Clone(r.Body)})
	m.options = append(m.options, o)
	reply := memReply{status: http.StatusInternalServerError, body: "no reply scripted"}
	if n := len(m.replies); n > 0 {
		reply = m.replies[0]
		if n > 1 {
			m.replies = m.replies[1:]
		}
	}
	interrupt := m.interrupt
	m.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return rawResponse{}, &sendError{kind: failureCancelled, cause: err}
	}
	onSent := func() {
		if o.OnSent != nil {
			o.OnSent()
		}
	}
	switch reply.failure {
	case failureOther:
		onSent()
		header := reply.header.Clone()
		if header == nil {
			header = http.Header{}
		}
		return rawResponse{Status: reply.status, Header: header, Body: []byte(reply.body)}, nil
	case failureConnectError, failureConnectTimeout, failurePoolTimeout:
		return rawResponse{}, &sendError{kind: reply.failure}
	case failureCancelled:
		onSent()
		if interrupt != nil {
			interrupt()
			// The interrupt usually ends an ancestor of ctx (the test's own ctx), and a context's Done closes
			// before its children are cancelled: wait until the cancellation reached ctx, so its error is the
			// propagated one. The bound keeps an interrupt that cancels nothing from hanging the test.
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
		cause := ctx.Err()
		if cause == nil {
			cause = context.Canceled
		}
		return rawResponse{}, &sendError{kind: failureCancelled, sent: true, cause: cause}
	case failureHookSDKError:
		onSent()
		status := http.StatusInternalServerError
		return rawResponse{}, &sendError{kind: failureHookSDKError, sent: true,
			cause: &ServerError{APIError: apiErrorOf("hook failed: HTTP 500", "hook", &status, "", nil, nil)}}
	default:
		onSent()
		return rawResponse{}, &sendError{kind: reply.failure, sent: true}
	}
}

func (m *memTransport) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
}

// sent returns a copy of the requests handed to the transport so far.
func (m *memTransport) sent() []preparedRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.requests)
}

// count is how many requests were handed to the transport.
func (m *memTransport) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.requests)
}

// script replaces the scripted replies and forgets the requests seen so far.
func (m *memTransport) script(replies ...memReply) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.replies = replies
	m.requests = nil
	m.options = nil
}

// setInterrupt sets the function a keyboard_interrupt reply calls after OnSent.
func (m *memTransport) setInterrupt(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.interrupt = fn
}

// ---- log recorder ----

// logRecord is one record a client logged: level, message and the logger attribute.
type logRecord struct {
	level  slog.Level
	msg    string
	logger string
}

// logRecorder is a slog.Handler that keeps every record (at every level). Safe for concurrent use.
type logRecorder struct {
	mu      *sync.Mutex
	records *[]logRecord
	attrs   []slog.Attr
}

func newLogRecorder() *logRecorder {
	return &logRecorder{mu: &sync.Mutex{}, records: &[]logRecord{}}
}

func (h *logRecorder) Enabled(context.Context, slog.Level) bool { return true }

func (h *logRecorder) Handle(_ context.Context, r slog.Record) error {
	rec := logRecord{level: r.Level, msg: r.Message}
	for _, a := range h.attrs {
		if a.Key == "logger" {
			rec.logger = a.Value.String()
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	*h.records = append(*h.records, rec)
	return nil
}

func (h *logRecorder) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &logRecorder{mu: h.mu, records: h.records, attrs: append(slices.Clip(h.attrs), attrs...)}
}

func (h *logRecorder) WithGroup(string) slog.Handler { return h }

// all returns a copy of the records so far.
func (h *logRecorder) all() []logRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(*h.records)
}

// reset forgets the records so far.
func (h *logRecorder) reset() {
	h.mu.Lock()
	defer h.mu.Unlock()
	*h.records = nil
}

// of returns the messages logged by logger at level.
func (h *logRecorder) of(logger string, level slog.Level) []string {
	var out []string
	for _, r := range h.all() {
		if r.logger == logger && r.level == level {
			out = append(out, r.msg)
		}
	}
	return out
}

// ---- test clients ----

// testClientID is the synthetic client id of the client tests.
const testClientID = "TEST123"

// testToken is the synthetic access token of the client tests.
const testToken = "synthetic-access-token"

// memClientConfig is the configuration of the in-memory client tests: read retries back off for a
// millisecond or two, so the retried vector cases stay fast.
func memClientConfig() ClientConfig {
	cfg := DefaultConfig()
	cfg.BackoffBase = time.Millisecond
	cfg.BackoffCap = 2 * time.Millisecond
	return cfg
}

// memClient builds a client over a new in-memory transport with the given replies, a recording logger, the
// synthetic token and an isolated environment; opts (when not nil) is changed in place first. The client is
// closed when the test ends.
func memClient(t *testing.T, opts *Options, replies ...memReply) (*TradeSmart, *memTransport, *logRecorder) {
	t.Helper()
	if opts == nil {
		opts = &Options{AccessToken: NewSecret(testToken)}
	}
	if opts.Config == nil {
		cfg := memClientConfig()
		opts.Config = &cfg
	}
	rec := newLogRecorder()
	if opts.Logger == nil {
		opts.Logger = slog.New(rec)
	}
	mem := newMemTransport(replies...)
	c, err := newWithDeps(testClientID, opts, mem, testEnv(t))
	if err != nil {
		t.Fatalf("newWithDeps: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, mem, rec
}

func TestMemTransportRepeatsTheLastReply(t *testing.T) {
	m := newMemTransport(okReply("a"), okReply("b"))
	var bodies []string
	for range 3 {
		resp, err := m.send(context.Background(), preparedRequest{URL: "http://127.0.0.1/X"}, sendOptions{})
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(resp.Body))
	}
	if !slices.Equal(bodies, []string{"a", "b", "b"}) || m.count() != 3 {
		t.Fatalf("bodies %q, count %d", bodies, m.count())
	}
}

func TestLogRecorderKeepsTheLoggerName(t *testing.T) {
	rec := newLogRecorder()
	l := newSDKLog(slog.New(rec))
	l.log(context.Background(), logOrders, slog.LevelInfo, safe("x"))
	if got := rec.of(logOrders, slog.LevelInfo); !slices.Equal(got, []string{"x"}) {
		t.Fatalf("records %+v", rec.all())
	}
}

// testBaseURL is the REST base of the in-memory client tests (DefaultConfig's; nothing leaves the process).
const testBaseURL = "https://v2api.tradesmartonline.in/NorenWClientAPIv2"

// ---- scripted WebSocket server ----

// wsServer is a scripted WebSocket server for the stream tests, on coder/websocket's Accept. It serves over
// real loopback TCP (newLoopbackWSServer) or over an in-memory listener of net.Pipe connections
// (newPipeWSServer, for tests inside synctest.Test). It records every handshake (its time and User-Agent)
// and every frame each connection received (with its time); its script answers frames. Safe for concurrent
// use.
type wsServer struct {
	mu       sync.Mutex
	conns    []*wsServerConn
	agents   []string
	attempts []time.Time
	refuse   int
	hang     bool
	script   func(sc *wsServerConn, frame string)
	release  chan struct{}
	changed  chan struct{}
	url      string
	dialer   dialer
}

// wsServerConn is one accepted connection of a wsServer.
type wsServerConn struct {
	ws     *websocket.Conn
	mu     sync.Mutex
	frames []string
	times  []time.Time
	done   chan struct{}
}

// ackScript answers the connect frame with an ak whose s is status, and each heartbeat with an hk.
func ackScript(status string) func(sc *wsServerConn, frame string) {
	return func(sc *wsServerConn, frame string) {
		switch frameType(frame) {
		case "a":
			sc.send(`{"t":"ak","uid":"TEST123","s":"` + status + `"}`)
		case "h":
			sc.send(`{"t":"hk","ft":"1730966400"}`)
		}
	}
}

// frameType returns the t of a JSON frame ("" when it has none).
func frameType(frame string) string {
	tree, err := parseJSON([]byte(frame))
	if err != nil {
		return ""
	}
	obj, ok := tree.(*RawObject)
	if !ok {
		return ""
	}
	t, _ := obj.Get("t")
	s, _ := t.(string)
	return s
}

func newWSServer() *wsServer {
	return &wsServer{script: ackScript("Ok"), release: make(chan struct{}), changed: make(chan struct{}, 1)}
}

// newLoopbackWSServer starts a server on a real loopback port; its dialer is nil (the engine's own).
func newLoopbackWSServer(t testing.TB) *wsServer {
	t.Helper()
	s := newWSServer()
	srv := httptest.NewServer(s)
	s.url = "ws" + strings.TrimPrefix(srv.URL, "http") + "/NorenWSAPI/"
	t.Cleanup(func() {
		s.closeAll()
		srv.Close()
	})
	return s
}

// newPipeWSServer starts a server on an in-memory listener; its dialer connects to it through net.Pipe. Call
// it inside the synctest bubble: the server's goroutines then belong to the bubble and end at cleanup.
func newPipeWSServer(t testing.TB) *wsServer {
	t.Helper()
	s := newWSServer()
	l := newPipeListener()
	hs := &http.Server{Handler: s, ReadHeaderTimeout: time.Minute}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = hs.Serve(l)
	}()
	d := newPipeDialer(l)
	s.url = "ws://127.0.0.1/NorenWSAPI/"
	s.dialer = d
	t.Cleanup(func() {
		s.closeAll()
		_ = hs.Close()
		<-served
		d.client.CloseIdleConnections()
	})
	return s
}

func (s *wsServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.attempts = append(s.attempts, time.Now())
	if s.hang {
		s.mu.Unlock()
		s.stall()
		return
	}
	if s.refuse > 0 {
		s.refuse--
		s.mu.Unlock()
		s.notify()
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	s.agents = append(s.agents, r.Header.Get("User-Agent"))
	s.mu.Unlock()
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(-1)
	sc := &wsServerConn{ws: ws, done: make(chan struct{})}
	s.mu.Lock()
	s.conns = append(s.conns, sc)
	s.mu.Unlock()
	s.notify()
	defer close(sc.done)
	for {
		_, data, err := ws.Read(r.Context())
		if err != nil {
			_ = ws.CloseNow()
			s.notify()
			return
		}
		sc.mu.Lock()
		sc.frames = append(sc.frames, string(data))
		sc.times = append(sc.times, time.Now())
		sc.mu.Unlock()
		s.mu.Lock()
		script := s.script
		s.mu.Unlock()
		if script != nil {
			script(sc, string(data))
		}
		s.notify()
	}
}

func (s *wsServer) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// closeAll releases a stalled script and drops every connection, waiting for each handler to end.
func (s *wsServer) closeAll() {
	s.mu.Lock()
	select {
	case <-s.release:
	default:
		close(s.release)
	}
	conns := slices.Clone(s.conns)
	s.mu.Unlock()
	for _, sc := range conns {
		_ = sc.ws.CloseNow()
		<-sc.done
	}
}

// setScript replaces the script (nil answers nothing).
func (s *wsServer) setScript(fn func(sc *wsServerConn, frame string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.script = fn
}

// stall makes the script block (the connection stops reading) until the server closes.
func (s *wsServer) stall() { <-s.release }

// hangHandshakes makes every later handshake wait, unanswered, until the server closes.
func (s *wsServer) hangHandshakes() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hang = true
}

// refuseNext answers the next n handshakes with HTTP 503.
func (s *wsServer) refuseNext(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = n
}

// count is the number of accepted connections.
func (s *wsServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// conn returns accepted connection i.
func (s *wsServer) conn(i int) *wsServerConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conns[i]
}

// userAgents returns the User-Agent of every accepted handshake.
func (s *wsServer) userAgents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.agents)
}

// handshakeTimes returns the time of every handshake request, refused ones included.
func (s *wsServer) handshakeTimes() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.attempts)
}

// waitFor waits in real time (up to 10 s) until cond holds; for the loopback tests.
func (s *wsServer) waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for !cond() {
		select {
		case <-s.changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// received returns the frames the connection received.
func (c *wsServerConn) received() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.frames)
}

// receivedAt returns the time each frame arrived.
func (c *wsServerConn) receivedAt() []time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.times)
}

// send writes one text frame (an error, a closed connection, is ignored).
func (c *wsServerConn) send(text string) {
	_ = c.ws.Write(context.Background(), websocket.MessageText, []byte(text))
}

// drop closes the connection without a closing handshake.
func (c *wsServerConn) drop() {
	_ = c.ws.CloseNow()
	<-c.done
}

// sendClose closes the connection with a closing handshake carrying code.
func (c *wsServerConn) sendClose(code websocket.StatusCode) {
	_ = c.ws.Close(code, "")
	<-c.done
}

// ---- in-memory listener ----

// pipeListener is a net.Listener whose connections are net.Pipe pairs made by dial.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), closed: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

// dial hands the server end of a new pipe to Accept and returns the client end.
func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	server, client := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-l.closed:
	case <-ctx.Done():
	}
	_ = server.Close()
	_ = client.Close()
	return nil, net.ErrClosed
}

// newPipeDialer is the engine's dialer over the in-memory listener: the SDK's own dial code (netDialer) with an
// HTTP client whose connections are pipes.
func newPipeDialer(l *pipeListener) *netDialer {
	transport := &http.Transport{
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return l.dial(ctx) },
		DisableKeepAlives: true,
	}
	return &netDialer{client: &http.Client{Transport: transport}}
}

// ---- stream engine under test ----

// eventRecorder is a sink that keeps every event the engine reports. Safe for concurrent use.
type eventRecorder struct {
	mu      sync.Mutex
	events  []streamEvent
	changed chan struct{}
}

func newEventRecorder() *eventRecorder { return &eventRecorder{changed: make(chan struct{}, 1)} }

func (r *eventRecorder) sink(ev streamEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

func (r *eventRecorder) all() []streamEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

// states returns the reported states in order.
func (r *eventRecorder) states() []StreamState {
	var out []StreamState
	for _, ev := range r.all() {
		if ev.kind == eventState {
			out = append(out, ev.state)
		}
	}
	return out
}

// messages returns the delivered messages in order.
func (r *eventRecorder) messages() []StreamMessage {
	var out []StreamMessage
	for _, ev := range r.all() {
		if ev.kind == eventMessage {
			out = append(out, ev.msg)
		}
	}
	return out
}

// ended reports whether the end was reported, and its terminal error.
func (r *eventRecorder) ended() (bool, error) {
	for _, ev := range r.all() {
		if ev.kind == eventEnded {
			return true, ev.err
		}
	}
	return false, nil
}

// waitFor waits in real time (up to 10 s) until cond holds; for the loopback tests.
func (r *eventRecorder) waitFor(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for !cond() {
		select {
		case <-r.changed:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// newTestEngine builds a stream engine for srv (its dialer, or the SDK's own for a loopback server) with the
// synthetic client id and token, a recording sink and logger, and a jitter of zero (each reconnect delay is
// half its ceiling); change (when not nil) edits the configuration first. The engine is closed at cleanup.
func newTestEngine(t testing.TB, srv *wsServer, change func(*ClientConfig)) (*streamEngine, *eventRecorder, *logRecorder) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.WsURL = loopbackURL(t, srv.url)
	if change != nil {
		change(&cfg)
	}
	rec, logs := newEventRecorder(), newLogRecorder()
	var d dialer
	if srv.dialer != nil {
		d = srv.dialer
	}
	e, err := newStreamEngine(streamCredentials{clientID: testClientID, token: NewSecret(testToken)}, cfg,
		slog.New(logs), d, rec.sink)
	if err != nil {
		t.Fatalf("newStreamEngine: %v", err)
	}
	e.jitter = func(int64) int64 { return 0 }
	t.Cleanup(func() { _ = e.close(context.Background()) })
	return e, rec, logs
}
