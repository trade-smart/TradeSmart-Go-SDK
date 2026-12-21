package tradesmart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- construction ----

func TestNewRefusesAnEmptyClientID(t *testing.T) {
	c, err := New("", nil)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || c != nil {
		t.Fatalf("New(\"\", nil) = %v, %v; want a *ConfigurationError", c, err)
	}
}

func TestNewWithNilOptionsHasDefaults(t *testing.T) {
	c, err := New(testClientID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.ClientID() != testClientID || c.AccessToken() != nil {
		t.Fatalf("ClientID %q, AccessToken %v", c.ClientID(), c.AccessToken())
	}
	if c.Config().BaseURL != DefaultConfig().BaseURL {
		t.Fatalf("Config().BaseURL = %q", c.Config().BaseURL)
	}
}

func TestNewRefusesBothTokenForms(t *testing.T) {
	token, err := NewAccessToken(testToken, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(testClientID, &Options{AccessToken: NewSecret(testToken), Token: &token})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
	assertNoValueInError(t, err, testToken)
}

func TestNewRefusesAnInvalidConfig(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxConnections = 0
	_, err := New(testClientID, &Options{Config: &cfg})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
}

func TestNewRefusesAnUnsendableToken(t *testing.T) {
	_, err := New(testClientID, &Options{AccessToken: NewSecret("synthetic token")})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
	assertNoValueInError(t, err, "synthetic token")
}

func TestSetAccessTokenKeepsTheOldTokenOnError(t *testing.T) {
	c, mem, _ := memClient(t, nil, okReply(`{"stat":"Ok"}`))
	err := c.SetAccessToken("bad token")
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("SetAccessToken(bad) = %v, want *ConfigurationError", err)
	}
	assertNoValueInError(t, err, "bad token")
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mem.sent()[0].Header.Get("Authorization"); got != "Bearer "+testToken {
		t.Fatalf("Authorization = %q, want the old token", got)
	}
}

func TestSetAccessTokenStripsAndABlankTokenIsNone(t *testing.T) {
	c, mem, _ := memClient(t, nil, okReply(`{"stat":"Ok"}`))
	if err := c.SetAccessToken("  synthetic-new-token\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mem.sent()[0].Header.Get("Authorization"); got != "Bearer synthetic-new-token" {
		t.Fatalf("Authorization = %q", got)
	}
	if err := c.SetAccessToken("   "); err != nil {
		t.Fatal(err)
	}
	_, err := c.Request(context.Background(), "Limits", nil, nil)
	var auth *AuthenticationError
	if !errors.As(err, &auth) || mem.count() != 1 {
		t.Fatalf("no token: %v after %d requests; want *AuthenticationError and nothing more sent", err, mem.count())
	}
}

func TestSetTokenUsesTheAccessToken(t *testing.T) {
	c, mem, _ := memClient(t, &Options{}, okReply(`{"stat":"Ok"}`))
	token, err := NewAccessToken("synthetic-set-token", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetToken(token); err != nil {
		t.Fatal(err)
	}
	if got := c.AccessToken(); got == nil || got.Value().Reveal() != "synthetic-set-token" {
		t.Fatalf("AccessToken() = %v", got)
	}
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mem.sent()[0].Header.Get("Authorization"); got != "Bearer synthetic-set-token" {
		t.Fatalf("Authorization = %q", got)
	}
}

func TestExpiredAccessTokenSendsNothing(t *testing.T) {
	expired, err := NewAccessToken(testToken, time.Now().Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	c, mem, _ := memClient(t, &Options{Token: &expired}, okReply(`{"stat":"Ok"}`))
	_, err = c.Request(context.Background(), "Limits", nil, nil)
	var auth *AuthenticationError
	if !errors.As(err, &auth) || mem.count() != 0 {
		t.Fatalf("%v after %d requests; want *AuthenticationError and none sent", err, mem.count())
	}
	if !strings.Contains(err.Error(), "expired") {
		t.Errorf("message %q does not say the token expired", err.Error())
	}
	assertNoValueInError(t, err, testToken)
}

func TestExpiredAccessTokenIsSentWhenTheCheckIsOff(t *testing.T) {
	expired, err := NewAccessToken(testToken, time.Now().Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	cfg := memClientConfig()
	cfg.CheckTokenExpiry = false
	c, mem, _ := memClient(t, &Options{Token: &expired, Config: &cfg}, okReply(`{"stat":"Ok"}`))
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil || mem.count() != 1 {
		t.Fatalf("%v after %d requests", err, mem.count())
	}
}

func TestClientFormattingShowsOnlyTheClientID(t *testing.T) {
	token, err := NewAccessToken(testToken, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cfg := memClientConfig()
	cfg.AlgoID = "987654"
	c, _, _ := memClient(t, &Options{Token: &token, AppKey: NewSecret("synthetic-app-key"), SecretKey: NewSecret("synthetic-secret"),
		Config: &cfg})
	// Every verb, the non-string ones too (a format string the vet check does not see).
	text := ""
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x", "%t"} {
		text += fmt.Sprintf(format, c) + " "
	}
	if !strings.Contains(text, testClientID) {
		t.Errorf("formatting %q does not show the client id", text)
	}
	for _, secret := range []string{testToken, "synthetic-app-key", "synthetic-secret", "987654", "v2api"} {
		if strings.Contains(text, secret) {
			t.Errorf("formatting %q shows a secret", text)
		}
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("client", "c", c)
	if !strings.Contains(buf.String(), testClientID) || strings.Contains(buf.String(), testToken) ||
		strings.Contains(buf.String(), "synthetic-") {
		t.Errorf("slog record %s", buf.String())
	}
}

func TestConfigIsCopied(t *testing.T) {
	cfg := memClientConfig()
	cfg.BaseURL = "https://api.test.invalid/rest///"
	c, mem, _ := memClient(t, &Options{AccessToken: NewSecret(testToken), Config: &cfg}, okReply(`{"stat":"Ok"}`))
	*cfg.ReconnectMaxAttempts = 3
	cfg.BaseURL = "https://changed.invalid"
	got := c.Config()
	if got.BaseURL != "https://api.test.invalid/rest" || *got.ReconnectMaxAttempts != 20 {
		t.Fatalf("Config() = %v (attempts %d): the caller's later changes or the trailing slash leaked in", got,
			*got.ReconnectMaxAttempts)
	}
	*got.ReconnectMaxAttempts = 7
	if *c.Config().ReconnectMaxAttempts != 20 {
		t.Fatal("changing Config()'s result changed the client")
	}
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil {
		t.Fatal(err)
	}
	if url := mem.sent()[0].URL; url != "https://api.test.invalid/rest/Limits" {
		t.Fatalf("URL %q", url)
	}
}

func TestEachClientHasItsOwnParseState(t *testing.T) {
	a, _, _ := memClient(t, nil)
	b, _, _ := memClient(t, nil)
	if a.shapes == nil || b.shapes == nil || a.shapes == b.shapes {
		t.Fatal("the unknown-shape registry is not one per client")
	}
	pc := a.parseContext("OrderBook")
	if pc.shapes != a.shapes || pc.endpoint != "OrderBook" {
		t.Fatalf("parseContext = %+v", pc)
	}
}

// ---- Close ----

func TestClosedClientSendsNothing(t *testing.T) {
	c, mem, rec := memClient(t, nil, okReply(`{"stat":"Ok","norenordno":"1"}`))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("a second Close: %v", err)
	}
	_, err := c.Request(context.Background(), "Limits", nil, nil)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || err.Error() != "client is closed; create a new client" {
		t.Fatalf("err = %v, want the closed-client error", err)
	}
	_, err = c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	if !errors.As(err, &ce) {
		t.Fatalf("order err = %v", err)
	}
	if mem.count() != 0 {
		t.Fatalf("%d requests after Close", mem.count())
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder not_sent order_id=-", true)
}

// blockingServer is a loopback server whose handler blocks until the test ends (or the client gives up).
func blockingServer(t *testing.T) (*httptest.Server, *atomic.Int32, func()) {
	t.Helper()
	var requests atomic.Int32
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		free()
		srv.Close()
	})
	return srv, &requests, free
}

// loopbackClient is a client over the real HTTP transport to srv.
func loopbackClient(t *testing.T, srv *httptest.Server, change func(*ClientConfig), logger *slog.Logger) *TradeSmart {
	t.Helper()
	cfg := memClientConfig()
	cfg.BaseURL = loopbackURL(t, srv.URL)
	if change != nil {
		change(&cfg)
	}
	c, err := newWithDeps(testClientID, &Options{AccessToken: NewSecret(testToken), Config: &cfg, Logger: logger}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestCloseEndsTheCallsInFlight(t *testing.T) {
	checkNoLeaks(t)
	srv, requests, release := blockingServer(t)
	c := loopbackClient(t, srv, func(cfg *ClientConfig) {
		cfg.MaxConnections, cfg.MaxKeepaliveConnections = 1, 1
		cfg.ReadTimeout = time.Minute
		cfg.ConnectTimeout = time.Minute
	}, nil)

	errs := make(chan error, 2)
	go func() { // in flight: the server holds it
		_, err := c.Request(context.Background(), "Limits", nil, nil)
		errs <- err
	}()
	waitFor(t, func() bool { return requests.Load() == 1 })
	go func() { // waiting for the one connection permit
		_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
		errs <- err
	}()
	time.Sleep(50 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		_ = c.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		release() // let the call end, so the test fails instead of hanging
		<-done
		t.Fatal("Close did not return while calls were in flight")
	}
	for range 2 {
		select {
		case err := <-errs:
			var ce *ConfigurationError
			if !errors.As(err, &ce) || err.Error() != closedMessage {
				t.Errorf("a call in flight ended with %v, want the closed-client error", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("a call in flight did not end after Close")
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("%d requests reached the server, want 1 (the waiting order is never sent)", requests.Load())
	}
}

// inflightCalls is how many calls are registered on c (begun and not yet ended).
func inflightCalls(c *TradeSmart) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.inflight)
}

// registeredWhenLogged is a recorder that also notes, for each orders-logger record whose message starts
// with prefix, how many calls were still registered on the client as it was logged. Close waits only for
// registered calls, so a line logged with none registered can come after Close returned.
type registeredWhenLogged struct {
	*logRecorder
	prefix string
	client *atomic.Pointer[TradeSmart]
	counts *[]int
	mu     *sync.Mutex
}

func newRegisteredWhenLogged(prefix string) registeredWhenLogged {
	return registeredWhenLogged{logRecorder: newLogRecorder(), prefix: prefix, client: &atomic.Pointer[TradeSmart]{},
		counts: &[]int{}, mu: &sync.Mutex{}}
}

func (h registeredWhenLogged) Handle(ctx context.Context, r slog.Record) error {
	if c := h.client.Load(); c != nil && strings.HasPrefix(r.Message, h.prefix) {
		n := inflightCalls(c)
		h.mu.Lock()
		*h.counts = append(*h.counts, n)
		h.mu.Unlock()
	}
	return h.logRecorder.Handle(ctx, r)
}

func (h registeredWhenLogged) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.logRecorder = h.logRecorder.WithAttrs(attrs).(*logRecorder)
	return h
}

// registered returns the registered-call counts noted so far.
func (h registeredWhenLogged) registered() []int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(*h.counts)
}

// Close while an order is at the server (over the real HTTP transport): the order is an
// *OrderStatusUnknownError, not the caller's cancellation; it went out once; and its outcome line and
// WARNING are logged while the call is still registered, so before Close returns.
func TestCloseWhileAnOrderIsAtTheServerLogsUnknownBeforeCloseReturns(t *testing.T) {
	checkNoLeaks(t)
	srv, requests, _ := blockingServer(t)
	handler := newRegisteredWhenLogged("PlaceOrder unknown")
	c := loopbackClient(t, srv, func(cfg *ClientConfig) {
		cfg.ReadTimeout = time.Minute
		cfg.ConnectTimeout = time.Minute
	}, slog.New(handler))
	handler.client.Store(c)

	errs := make(chan error, 1)
	go func() {
		_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
		errs <- err
	}()
	waitFor(t, func() bool { return requests.Load() == 1 })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	// Close has returned: the lines must already be there.
	checkOneLine(t, "INFO", handler.of(logOrders, slog.LevelInfo), "PlaceOrder unknown order_id=-", true)
	checkOneLine(t, "WARNING", handler.of(logOrders, slog.LevelWarn),
		"PlaceOrder: order status unknown; check orders() before acting", false)
	if got := handler.registered(); len(got) != 1 || got[0] < 1 {
		t.Fatalf("registered calls as the outcome line was logged: %v, want [>=1] (logged before the call ended)", got)
	}
	err := <-errs
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v (%T), want an *OrderStatusUnknownError that is not context.Canceled", err, err)
	}
	if requests.Load() != 1 {
		t.Fatalf("%d requests reached the server, want 1", requests.Load())
	}
}

// waitFor polls cond for up to five seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not reached in time")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---- Request ----

func TestRequestCanonicalNameNotRetriedOn503(t *testing.T) {
	c, mem, _ := memClient(t, nil, memReply{status: 503, body: "<html>unavailable</html>"})
	_, err := c.Request(context.Background(), "placeorder", Payload{{"exch", "NSE"}}, nil)
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v, want *OrderStatusUnknownError", err)
	}
	sent := mem.sent()
	if len(sent) != 1 || sent[0].URL != testBaseURL+"/PlaceOrder" {
		t.Fatalf("sent %d request(s), first to %q", len(sent), sent[0].URL)
	}
	if !mem.options[0].StateChanging {
		t.Fatal("the PlaceOrder request was not sent as state-changing")
	}
}

func TestRequestRefusesAFloatBeforeSending(t *testing.T) {
	c, mem, rec := memClient(t, nil, okReply(`{"stat":"Ok","norenordno":"1"}`))
	_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"prc", 101.5}}, nil)
	var rve *RequestValidationError
	if !errors.As(err, &rve) || mem.count() != 0 {
		t.Fatalf("%v after %d requests; want *RequestValidationError, none sent", err, mem.count())
	}
	if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
		t.Fatalf("invalid parameters logged %q", lines)
	}
}

func TestRequestPayloadForms(t *testing.T) {
	c, mem, _ := memClient(t, nil, okReply(`{"stat":"Ok"}`))
	ctx := context.Background()
	for _, tt := range []struct {
		payload any
		body    string
	}{
		{nil, `jData={"uid":"TEST123"}`},
		{Payload{{"b", "1"}, {"a", "2"}}, `jData={"b":"1","a":"2","uid":"TEST123"}`},
		{map[string]any{"b": "1", "a": int64(2)}, `jData={"a":"2","b":"1","uid":"TEST123"}`},
		{[]Field{{"uid", "OTHER1"}}, `jData={"uid":"OTHER1"}`},
	} {
		mem.script(okReply(`{"stat":"Ok"}`))
		if _, err := c.Request(ctx, "Limits", tt.payload, nil); err != nil {
			t.Fatalf("%v: %v", tt.payload, err)
		}
		if got := string(mem.sent()[0].Body); got != tt.body {
			t.Errorf("%v: body %s, want %s", tt.payload, got, tt.body)
		}
	}
	for _, bad := range []any{"text", []any{"a"}, 5} {
		_, err := c.Request(ctx, "Limits", bad, nil)
		var rve *RequestValidationError
		if !errors.As(err, &rve) {
			t.Errorf("payload %v: %v, want *RequestValidationError", bad, err)
		}
	}
}

func TestRequestReturnsTheParsedBody(t *testing.T) {
	c, mem, _ := memClient(t, nil, okReply(`{"stat":"Ok","prc":"101.10","n":5}`))
	got, err := c.Request(context.Background(), "Limits", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	obj, ok := got.(*RawObject)
	if !ok || obj.String() != `{"stat":"Ok","prc":"101.10","n":5}` {
		t.Fatalf("result %v (%T)", got, got)
	}
	mem.script(okReply(`[{"a":"1"}]`))
	got, err = c.Request(context.Background(), "OrderBook", nil, &RequestOptions{ExpectList: true})
	if list, ok := got.([]any); err != nil || !ok || len(list) != 1 {
		t.Fatalf("list result %v (%T), %v", got, got, err)
	}
}

func TestRequestInvalidUTF8IsNotSent(t *testing.T) {
	c, mem, rec := memClient(t, nil, okReply(`{"stat":"Ok","norenordno":"1"}`))
	_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"tsym", "\xff"}}, nil)
	var rve *RequestValidationError
	if !errors.As(err, &rve) || mem.count() != 0 {
		t.Fatalf("%v after %d requests", err, mem.count())
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder not_sent order_id=-", true)
}

func TestServer429SetsRetryAfter(t *testing.T) {
	c, mem, _ := memClient(t, nil, memReply{status: 429, header: http.Header{"Retry-After": {"2"}},
		body: `{"stat":"Not_Ok","emsg":"Too many requests"}`})
	_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	var limited *RateLimitError
	if !errors.As(err, &limited) || limited.RetryAfter == nil || *limited.RetryAfter != 2*time.Second {
		t.Fatalf("err = %v, want a *RateLimitError with RetryAfter 2s", err)
	}
	if mem.count() != 1 {
		t.Fatalf("%d requests, want 1", mem.count())
	}
}

func TestAllowEmptyNeverAppliesToAWrite(t *testing.T) {
	c, mem, _ := memClient(t, nil, okReply(`{"stat":"Not_Ok","emsg":"no data"}`))
	wire, err := toOrdered(Payload{{"exch", "NSE"}})
	if err != nil {
		t.Fatal(err)
	}
	spec := callSpec[any]{endpoint: "PlaceOrder", payload: wire, allowEmpty: true,
		decode: func(body any, _ rawResponse) (any, error) { return body, nil }}
	_, err = call(context.Background(), c, spec)
	var rejected *OrderRejectedError
	if !errors.As(err, &rejected) || mem.count() != 1 {
		t.Fatalf("err = %v, want *OrderRejectedError (a write never takes the empty signal)", err)
	}
}

func TestDecodeFailureIsAParseErrorOnAReadAndUnknownOnAWrite(t *testing.T) {
	for _, tt := range []struct {
		endpoint string
		want     string
	}{{"Limits", "ResponseParseError"}, {"PlaceOrder", "OrderStatusUnknownError"}} {
		c, _, _ := memClient(t, nil, okReply(`{"stat":"Ok"}`))
		wire, _ := toOrdered(Payload{})
		spec := callSpec[any]{endpoint: tt.endpoint, payload: wire,
			decode: func(any, rawResponse) (any, error) {
				return nil, &modelParseError{model: "Limits", subject: tt.endpoint, fields: []string{"cash"}}
			}}
		_, err := call(context.Background(), c, spec)
		if errorClassName(err) != tt.want {
			t.Errorf("%s: %v, want %s", tt.endpoint, err, tt.want)
		}
	}
}

func TestNoIdempotencyKeyIsEverSent(t *testing.T) {
	checkNoLeaks(t)
	var headers []http.Header
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Clone())
		mu.Unlock()
		_, _ = w.Write([]byte(`{"stat":"Ok","norenordno":"1"}`))
	}))
	defer srv.Close()
	c := loopbackClient(t, srv, nil, nil)
	for _, endpoint := range []string{"PlaceOrder", "Limits"} {
		if _, err := c.Request(context.Background(), endpoint, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.Close()
	mu.Lock()
	defer mu.Unlock()
	if len(headers) != 2 {
		t.Fatalf("%d requests", len(headers))
	}
	for _, h := range headers {
		for name := range h {
			if strings.Contains(strings.ToLower(name), "idempotency") {
				t.Errorf("header %s was sent", name)
			}
		}
		if h.Get("User-Agent") != "tradesmart-go/"+Version || h.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("headers %v", h)
		}
	}
}

// ---- cancellation (design section 7.8) ----

func TestCancelDuringTheRateLimitWaitSendsNothing(t *testing.T) {
	c, mem, rec := memClient(t, nil, okReply(`{"stat":"Ok","norenordno":"1"}`))
	for range 10 {
		if _, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	rec.reset()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err := c.Request(ctx, "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	if !errors.Is(err, context.Canceled) || time.Since(start) > 800*time.Millisecond {
		t.Fatalf("err = %v after %v, want context.Canceled at the cancellation", err, time.Since(start))
	}
	if mem.count() != 10 {
		t.Fatalf("%d requests, want the 10 earlier ones only", mem.count())
	}
	if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
		t.Fatalf("outcome lines %q, want none", lines)
	}
}

func TestCancelDuringThePermitWaitSendsNothing(t *testing.T) {
	checkNoLeaks(t)
	srv, requests, _ := blockingServer(t)
	rec := newLogRecorder()
	c := loopbackClient(t, srv, func(cfg *ClientConfig) {
		cfg.MaxConnections, cfg.MaxKeepaliveConnections = 1, 1
		cfg.ConnectTimeout = time.Minute
		cfg.ReadTimeout = time.Minute
	}, slog.New(rec))
	go func() { _, _ = c.Request(context.Background(), "Limits", nil, nil) }()
	waitFor(t, func() bool { return requests.Load() == 1 })

	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := c.Request(ctx, "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	var unknown *OrderStatusUnknownError
	if errors.As(err, &unknown) {
		t.Fatalf("err = %v: an order that never got a connection is not unknown", err)
	}
	if requests.Load() != 1 {
		t.Fatalf("%d requests reached the server, want 1", requests.Load())
	}
	if lines := rec.of(logOrders, slog.LevelInfo); len(lines) != 0 {
		t.Fatalf("outcome lines %q, want none", lines)
	}
	_ = c.Close()
}

func TestDeadlineShorterThanTheReadTimeoutEndsTheRead(t *testing.T) {
	checkNoLeaks(t)
	srv, _, _ := blockingServer(t)
	c := loopbackClient(t, srv, func(cfg *ClientConfig) { cfg.ReadTimeout = 30 * time.Second }, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Request(ctx, "Limits", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("the read ended after %v, not at the 200 ms deadline", elapsed)
	}
	_ = c.Close()
}

// ---- response size ----

func TestOversizedResponseBody(t *testing.T) {
	checkNoLeaks(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(`{"stat":"Ok","pad":"` + strings.Repeat("x", 100) + `"}`))
	}))
	defer srv.Close()
	c := loopbackClient(t, srv, nil, nil)
	c.transport.(*httpTransport).maxBody = 64

	_, err := c.Request(context.Background(), "Limits", nil, nil)
	if errorClassName(err) != "NetworkError" || requests.Load() != 1 {
		t.Fatalf("read: %v after %d requests; want *NetworkError, not retried", err, requests.Load())
	}
	_, err = c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	if errorClassName(err) != "OrderStatusUnknownError" || requests.Load() != 2 {
		t.Fatalf("write: %v after %d requests; want *OrderStatusUnknownError", err, requests.Load())
	}
	_ = c.Close()
}

// ---- login ----

// sessionClient is a client with the synthetic app and secret keys and no token.
func sessionClient(t *testing.T, replies ...memReply) (*TradeSmart, *memTransport) {
	t.Helper()
	c, mem, _ := memClient(t, &Options{AppKey: NewSecret("synthetic-app"), SecretKey: NewSecret("synthetic-secret")}, replies...)
	return c, mem
}

func TestGenerateSession(t *testing.T) {
	c, mem := sessionClient(t, okReply(`{"stat":"Ok","access_token":"synthetic-session-token","susertoken":"synthetic-su",`+
		`"refresh_token":"synthetic-refresh","expires_in":86400,"uid":"TEST123","actid":"TEST123","uname":"SYNTH USER"}`))
	before := time.Now()
	token, err := c.GenerateSession(context.Background(), "synthetic-code")
	if err != nil {
		t.Fatal(err)
	}
	sent := mem.sent()
	if len(sent) != 1 || sent[0].URL != testBaseURL+"/GenAcsTok" || !mem.options[0].StateChanging {
		t.Fatalf("sent %+v", sent)
	}
	if _, ok := sent[0].Header["Authorization"]; ok {
		t.Fatal("GenAcsTok was sent with an Authorization header")
	}
	checksum, _ := ComputeChecksum("synthetic-app", "synthetic-secret", "synthetic-code")
	if want := `jData={"code":"synthetic-code","checksum":"` + checksum + `"}`; string(sent[0].Body) != want {
		t.Fatalf("body %s, want %s", sent[0].Body, want)
	}
	if token.Value().Reveal() != "synthetic-session-token" || token.Susertoken().Reveal() != "synthetic-su" ||
		token.RefreshToken().Reveal() != "synthetic-refresh" {
		t.Fatalf("token secrets wrong")
	}
	if deref(token.ExpiresIn()) != "86400" || deref(token.UserID()) != "TEST123" || deref(token.AccountID()) != "TEST123" ||
		deref(token.Uname()) != "SYNTH USER" {
		t.Fatalf("token fields %v %v %v %v", token.ExpiresIn(), token.UserID(), token.AccountID(), token.Uname())
	}
	if token.IssuedAt().Before(before) || !token.ExpiresAt().Equal(nextExpiry(token.IssuedAt())) {
		t.Fatalf("issued %v, expires %v", token.IssuedAt(), token.ExpiresAt())
	}
	raw := token.Raw().String()
	if strings.Contains(raw, "synthetic-session-token") || strings.Contains(raw, "synthetic-su") ||
		strings.Contains(raw, "synthetic-refresh") || !strings.Contains(raw, "SYNTH USER") {
		t.Fatalf("Raw %s", raw)
	}
	if got := c.AccessToken(); got == nil || got.Value().Reveal() != "synthetic-session-token" {
		t.Fatal("the session token is not stored on the client")
	}
	mem.script(okReply(`{"stat":"Ok"}`))
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mem.sent()[0].Header.Get("Authorization"); got != "Bearer synthetic-session-token" {
		t.Fatalf("Authorization = %q", got)
	}
	text := fmt.Sprintf("%v %+v %#v", token, token, token)
	if strings.Contains(text, "synthetic-") {
		t.Fatalf("token formatting %s", text)
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestGenerateSessionErrors(t *testing.T) {
	for _, tt := range []struct {
		name    string
		reply   memReply
		class   string
		message string
	}{
		{"not_ok", okReply(`{"stat":"Not_Ok","emsg":"Invalid code"}`), "AuthenticationError",
			"GenAcsTok failed: Invalid code (this client: production, v2api.tradesmartonline.in)"},
		{"not_ok_blank", okReply(`{"stat":"Not_Ok","emsg":" "}`), "AuthenticationError",
			"GenAcsTok failed (no error message from the server) (this client: production, v2api.tradesmartonline.in)"},
		{"unknown", memReply{failure: failureReadTimeout}, "AuthenticationError",
			"GenAcsTok outcome unknown: the authorisation code is single-use; restart the login"},
		{"unparseable", okReply(`{"stat":"Ok"}`), "AuthenticationError",
			"GenAcsTok response could not be parsed; the authorisation code is single-use; restart the login"},
		{"connect", memReply{failure: failureConnectError}, "NetworkError", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, mem := sessionClient(t, tt.reply)
			_, err := c.GenerateSession(context.Background(), "synthetic-code")
			if errorClassName(err) != tt.class || (tt.message != "" && err.Error() != tt.message) {
				t.Fatalf("err = %v (%s), want %s %q", err, errorClassName(err), tt.class, tt.message)
			}
			if mem.count() != 1 || c.AccessToken() != nil {
				t.Fatalf("%d requests, token %v", mem.count(), c.AccessToken())
			}
			assertNoValueInError(t, err, "synthetic-code", "synthetic-secret")
		})
	}
}

func TestGenerateSessionNeedsTheKeysAndACode(t *testing.T) {
	c, mem, _ := memClient(t, &Options{AppKey: NewSecret("synthetic-app")}, okReply(`{"stat":"Ok"}`))
	_, err := c.GenerateSession(context.Background(), "synthetic-code")
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("without a secret key: %v", err)
	}
	c2, mem2 := sessionClient(t, okReply(`{"stat":"Ok"}`))
	if _, err := c2.GenerateSession(context.Background(), ""); !errors.As(err, &ce) {
		t.Fatalf("without a code: %v", err)
	}
	if mem.count()+mem2.count() != 0 {
		t.Fatal("a request was sent")
	}
}

func TestGenerateSessionCancellationPassesThrough(t *testing.T) {
	c, mem := sessionClient(t, memReply{failure: failureCancelled})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mem.setInterrupt(cancel)
	_, err := c.GenerateSession(ctx, "synthetic-code")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
}

func TestLoginURL(t *testing.T) {
	c, _, _ := memClient(t, nil)
	var ce *ConfigurationError
	if _, err := c.LoginURL(); !errors.As(err, &ce) {
		t.Fatalf("without an app key: %v", err)
	}
	c2, _ := sessionClient(t)
	got, err := c2.LoginURL()
	if err != nil || got != DefaultConfig().AuthorizeURL+"?client_id=synthetic-app" {
		t.Fatalf("LoginURL() = %q, %v", got, err)
	}
}

// ---- FromEnv ----

func TestFromEnvTakesTheEnvironment(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH01 "
	env.vars["TRADESMART_ACCESS_TOKEN"] = "synthetic-env-token\n"
	mem := newMemTransport(okReply(`{"stat":"Ok"}`))
	c, err := fromEnvWithDeps(nil, mem, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.ClientID() != "SYNTH01" {
		t.Fatalf("ClientID %q", c.ClientID())
	}
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := mem.sent()[0].Header.Get("Authorization"); got != "Bearer synthetic-env-token" {
		t.Fatalf("Authorization %q", got)
	}
}

func TestFromEnvWithTheExpiryCheckOffUsesAnExpiredSavedLogin(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, "SYNTH01", time.Now().Add(-72*time.Hour))
	if _, err := fromEnvWithDeps(nil, newMemTransport(), env); err == nil {
		t.Fatal("an expired saved login was used with the expiry check on")
	}
	cfg := memClientConfig()
	cfg.CheckTokenExpiry = false
	mem := newMemTransport(okReply(`{"stat":"Ok"}`))
	c, err := fromEnvWithDeps(&FromEnvOptions{Config: &cfg}, mem, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil || mem.count() != 1 {
		t.Fatalf("%v after %d requests", err, mem.count())
	}
}

func TestFromEnvWithAnAppKeyAndNoTokenReportsTheReason(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH01"
	env.vars["TRADESMART_APP_KEY"] = "synthetic-app"
	mem := newMemTransport(okReply(`{"stat":"Ok"}`))
	c, err := fromEnvWithDeps(nil, mem, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, err = c.Request(context.Background(), "Limits", nil, nil)
	var auth *AuthenticationError
	if !errors.As(err, &auth) || !strings.Contains(err.Error(), "no saved login") || mem.count() != 0 {
		t.Fatalf("err = %v after %d requests", err, mem.count())
	}
}

func TestFromEnvWithoutCredentials(t *testing.T) {
	_, err := fromEnvWithDeps(nil, newMemTransport(), testEnv(t))
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
}

// ---- more of the call path ----

func TestCloseDuringTheRateLimitWaitSendsNothing(t *testing.T) {
	c, mem, rec := memClient(t, nil, okReply(`{"stat":"Ok","norenordno":"1"}`))
	for range 10 {
		if _, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	rec.reset()
	time.AfterFunc(100*time.Millisecond, func() { _ = c.Close() })
	_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	if err == nil || err.Error() != closedMessage || mem.count() != 10 {
		t.Fatalf("err = %v after %d requests; want the closed-client error and nothing more sent", err, mem.count())
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder not_sent order_id=-", true)
}

// isClosed reports whether Close has started.
func isClosed(c *TradeSmart) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func TestCloseWhileAnOrderIsInFlightIsUnknown(t *testing.T) {
	c, mem, rec := memClient(t, nil, memReply{failure: failureCancelled})
	mem.setInterrupt(func() {
		go func() { _ = c.Close() }()
		waitFor(t, func() bool { return isClosed(c) })
	})
	_, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) || errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want an *OrderStatusUnknownError that is not a caller's cancellation", err)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder unknown order_id=-", true)
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn),
		"PlaceOrder: order status unknown; check orders() before acting", false)
}

// stubTransport answers every send with err.
type stubTransport struct{ err error }

func (s stubTransport) send(context.Context, preparedRequest, sendOptions) (rawResponse, error) {
	return rawResponse{}, s.err
}
func (stubTransport) close() {}

func TestTransportErrorsThatAreNotSendFailures(t *testing.T) {
	for _, tt := range []struct {
		name     string
		err      error
		endpoint string
		class    string
		line     string
	}{
		{"build_error", buildError("PlaceOrder", "invalid header value"), "PlaceOrder", "ConfigurationError",
			"PlaceOrder not_sent order_id=-"},
		{"unexpected_write", errors.New("unexpected"), "PlaceOrder", "OrderStatusUnknownError",
			"PlaceOrder unknown order_id=-"},
		{"unexpected_read", errors.New("unexpected"), "Limits", "NetworkError", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := newLogRecorder()
			cfg := memClientConfig()
			c, err := newWithDeps(testClientID, &Options{AccessToken: NewSecret(testToken), Config: &cfg, Logger: slog.New(rec)},
				stubTransport{err: tt.err}, testEnv(t))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = c.Close() }()
			_, err = c.Request(context.Background(), tt.endpoint, nil, nil)
			if errorClassName(err) != tt.class {
				t.Fatalf("err = %v, want %s", err, tt.class)
			}
			var want any
			if tt.line != "" {
				want = tt.line
			}
			checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), want, true)
		})
	}
}

func TestParseContextLogsUnknownShapesAndLenientFields(t *testing.T) {
	c, _, rec := memClient(t, nil)
	pc := c.parseContext("OrderBook")
	pc.reportShape("99:99")
	pc.reportShape("99:99")
	pc.onLenientFields("OrderBook", []string{"prc", "avgprc"})
	got := rec.of(logRoot, slog.LevelWarn)
	want := []string{`Unrecognised timestamp format "99:99"; value left as nil`,
		"Could not parse field(s) avgprc, prc of a OrderBook record; set to nil (original value kept in Raw)"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("warnings %q, want %q", got, want)
	}
	for i := range maxUnknownShapes {
		pc.reportShape(strings.Repeat("9", i+3))
	}
	if last := rec.of(logRoot, slog.LevelWarn); last[len(last)-1] !=
		"50 unrecognised timestamp formats logged; further ones are not logged" {
		t.Fatalf("last warning %q", last[len(last)-1])
	}
}

func TestPayloadLoggingIsOffByDefaultAndRedacted(t *testing.T) {
	c, _, rec := memClient(t, nil, okReply(`{"stat":"Ok"}`))
	if _, err := c.Request(context.Background(), "GenAcsTok", Payload{{"code", "synthetic-code"}}, nil); err != nil {
		t.Fatal(err)
	}
	for _, line := range rec.of(logTransport, slog.LevelDebug) {
		if strings.Contains(line, "payload=") {
			t.Fatalf("a payload was logged by default: %q", line)
		}
	}
	cfg := memClientConfig()
	cfg.LogPayloads = true
	c2, _, rec2 := memClient(t, &Options{AccessToken: NewSecret(testToken), Config: &cfg}, okReply(`{"stat":"Ok"}`))
	if _, err := c2.Request(context.Background(), "GenAcsTok", Payload{{"code", "synthetic-code"}}, nil); err != nil {
		t.Fatal(err)
	}
	var logged []string
	for _, line := range rec2.of(logTransport, slog.LevelDebug) {
		if strings.Contains(line, "payload=") {
			logged = append(logged, line)
		}
		if strings.Contains(line, "synthetic-code") || strings.Contains(line, testToken) {
			t.Fatalf("a secret was logged: %q", line)
		}
	}
	if len(logged) != 1 || !strings.Contains(logged[0], `"code":"***"`) {
		t.Fatalf("payload lines %q", logged)
	}
}

// envWithToken is an isolated environment holding a client id and an access token.
func envWithToken(t *testing.T) *fakeEnvironment {
	t.Helper()
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH01"
	env.vars["TRADESMART_ACCESS_TOKEN"] = "synthetic-env-token"
	return env
}

func TestFromEnvWithLogsTheOrderOutcomes(t *testing.T) {
	rec := newLogRecorder()
	cfg := memClientConfig()
	mem := newMemTransport(okReply(`{"stat":"Ok","norenordno":"26111000000001"}`))
	c, err := fromEnvWithDeps(&FromEnvOptions{Config: &cfg, Logger: slog.New(rec)}, mem, envWithToken(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil); err != nil {
		t.Fatal(err)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder accepted order_id=26111000000001", true)

	rec.reset()
	mem.script(memReply{failure: failureReadTimeout})
	_, err = c.Request(context.Background(), "PlaceOrder", Payload{{"exch", "NSE"}}, nil)
	var unknown *OrderStatusUnknownError
	if !errors.As(err, &unknown) {
		t.Fatalf("err = %v, want *OrderStatusUnknownError", err)
	}
	checkOneLine(t, "INFO", rec.of(logOrders, slog.LevelInfo), "PlaceOrder unknown order_id=-", true)
	checkOneLine(t, "WARNING", rec.of(logOrders, slog.LevelWarn),
		"PlaceOrder: order status unknown; check orders() before acting", false)
	for _, r := range rec.all() {
		if strings.Contains(r.msg, "synthetic-env-token") {
			t.Fatalf("a logged line holds the token: %q", r.msg)
		}
	}
	text := fmt.Sprintf("%v %+v %#v", c, c, c)
	if text != "TradeSmart(client_id=SYNTH01, environment=production) TradeSmart(client_id=SYNTH01, environment=production) TradeSmart(client_id=SYNTH01, environment=production)" {
		t.Fatalf("formatting %q", text)
	}
}

func TestFromEnvWithNilIsFromEnvNil(t *testing.T) {
	for name, opts := range map[string]*FromEnvOptions{"nil": nil, "empty": {}} {
		mem := newMemTransport(okReply(`{"stat":"Ok"}`))
		c, err := fromEnvWithDeps(opts, mem, envWithToken(t))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.ClientID() != "SYNTH01" || c.Config().BaseURL != DefaultConfig().BaseURL {
			t.Errorf("%s: client %v, config %v", name, c, c.Config())
		}
		if _, err := c.Request(context.Background(), "Limits", nil, nil); err != nil || mem.count() != 1 {
			t.Errorf("%s: %v after %d requests", name, err, mem.count())
		}
		_ = c.Close()
	}
	// The exported entry points take the same path: FromEnvWith(nil) and FromEnv(nil) agree on the outcome
	// for the process environment (in the test services: no credentials, so both refuse alike).
	t.Setenv("TRADESMART_CLIENT_ID", "")
	t.Setenv("TRADESMART_ACCESS_TOKEN", "")
	t.Setenv("TRADESMART_APP_KEY", "")
	t.Setenv("TRADESMART_TOKEN_FILE", t.TempDir()+"/token.json")
	_, errWith := FromEnvWith(nil)
	_, errPlain := FromEnv(nil)
	if errWith == nil || errPlain == nil || errorClassName(errWith) != errorClassName(errPlain) {
		t.Fatalf("FromEnvWith(nil) = %v, FromEnv(nil) = %v", errWith, errPlain)
	}
}
