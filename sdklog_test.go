package tradesmart

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func jsonLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

func TestOrderOutcomeLineHasNoTokenAndNamesTheOrdersLogger(t *testing.T) {
	var buf bytes.Buffer
	l := newSDKLog(jsonLogger(&buf))
	l.log(context.Background(), logOrders, slog.LevelInfo,
		safe("PlaceOrder accepted order_id=susertoken=abc123 Bearer abc123 in 41 ms"),
		safeString("endpoint", safe(`jData={"susertoken":"abc123"}`)),
		safeInt("elapsed_ms", 41),
		safeDuration("wait", 1500*time.Millisecond))
	line := buf.String()
	if strings.Contains(line, "abc123") {
		t.Fatalf("the log line holds the token: %s", line)
	}
	var record map[string]any
	if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
		t.Fatalf("not one JSON record: %v: %s", err, line)
	}
	if record["logger"] != "tradesmart.orders" {
		t.Errorf("logger = %v, want tradesmart.orders", record["logger"])
	}
	if record["level"] != "INFO" {
		t.Errorf("level = %v", record["level"])
	}
	if record["elapsed_ms"] != float64(41) {
		t.Errorf("elapsed_ms = %v", record["elapsed_ms"])
	}
}

func TestLoggerNames(t *testing.T) {
	want := []string{"tradesmart", "tradesmart.transport", "tradesmart.orders", "tradesmart.stream", "tradesmart.instruments"}
	if got := loggerNames(); !slices.Equal(got, want) {
		t.Fatalf("loggerNames() = %v, want %v", got, want)
	}
	for _, name := range want {
		var buf bytes.Buffer
		newSDKLog(jsonLogger(&buf)).named(name).Info("x")
		var record map[string]any
		if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
			t.Fatal(err)
		}
		if record["logger"] != name {
			t.Errorf("named(%q) logs logger=%v", name, record["logger"])
		}
	}
	// A name that is not one of the five falls back to the root.
	var buf bytes.Buffer
	newSDKLog(jsonLogger(&buf)).named("tradesmart.other").Info("x")
	if !strings.Contains(buf.String(), `"logger":"tradesmart"`) {
		t.Errorf("an unknown name logged %s", buf.String())
	}
}

func TestNilLoggerWritesNothing(t *testing.T) {
	// Even the process-wide default logger stays untouched: the SDK never falls back to it.
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(jsonLogger(&buf))
	t.Cleanup(func() { slog.SetDefault(previous) })

	for _, l := range []sdkLog{newSDKLog(nil), {}} {
		for _, name := range loggerNames() {
			if l.named(name).Enabled(context.Background(), slog.LevelError) {
				t.Errorf("%s is enabled without a logger", name)
			}
			l.log(context.Background(), name, slog.LevelError, safe("boom"))
		}
		if l.enabled(context.Background(), logOrders, slog.LevelError) {
			t.Error("enabled() is true without a logger")
		}
	}
	if buf.Len() != 0 {
		t.Errorf("a nil logger wrote: %s", buf.String())
	}
}

// panicHandler fails on every record, as a broken user handler might.
type panicHandler struct{ slog.Handler }

func (panicHandler) Enabled(context.Context, slog.Level) bool  { return true }
func (panicHandler) Handle(context.Context, slog.Record) error { panic("handler failed") }
func (h panicHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }

func TestFailingHandlerDoesNotDisturbTheCaller(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the handler's panic reached the caller: %v", r)
		}
	}()
	l := newSDKLog(slog.New(panicHandler{}))
	l.log(context.Background(), logOrders, slog.LevelInfo, safe("PlaceOrder accepted order_id=- in 1 ms"))
}

func TestSafeTextIsRedacted(t *testing.T) {
	if got := safe("code=AUTH123").String(); got != "code=***" {
		t.Errorf("safe().String() = %q", got)
	}
}

// enabledPanicHandler panics in Enabled, as a broken user handler might (a nil field, a closed sink), and
// counts its Enabled calls, so a test proves the guard was reached. WithAttrs returns the same handler, so
// the five named loggers share the count.
type enabledPanicHandler struct{ enabledCalls atomic.Int64 }

func (h *enabledPanicHandler) Enabled(context.Context, slog.Level) bool {
	h.enabledCalls.Add(1)
	panic("enabled failed")
}
func (*enabledPanicHandler) Handle(context.Context, slog.Record) error { return nil }
func (h *enabledPanicHandler) WithAttrs([]slog.Attr) slog.Handler      { return h }
func (h *enabledPanicHandler) WithGroup(string) slog.Handler           { return h }

// wantEnabledCalled fails t when h's Enabled was never called: the guard was not exercised.
func wantEnabledCalled(t *testing.T, h *enabledPanicHandler) {
	t.Helper()
	if h.enabledCalls.Load() == 0 {
		t.Error("the handler's Enabled was never called: the guard was not exercised")
	}
}

// attrsPanicHandler panics in WithAttrs, as a broken user handler might, and counts the records it is
// handed.
type attrsPanicHandler struct{ handled atomic.Int64 }

func (*attrsPanicHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *attrsPanicHandler) Handle(context.Context, slog.Record) error {
	h.handled.Add(1)
	return nil
}
func (*attrsPanicHandler) WithAttrs([]slog.Attr) slog.Handler { panic("with attrs failed") }
func (h *attrsPanicHandler) WithGroup(string) slog.Handler    { return h }

func TestPanickingWithAttrsDiscardsTheLogging(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the handler's WithAttrs panic reached the caller: %v", r)
		}
	}()
	h := &attrsPanicHandler{}
	l := newSDKLog(slog.New(h))
	for _, name := range loggerNames() {
		l.log(context.Background(), name, slog.LevelError, safe("PlaceOrder accepted order_id=- in 1 ms"))
	}
	if l.enabled(context.Background(), logTransport, slog.LevelError) {
		t.Error("a logger whose WithAttrs panicked answered enabled")
	}
	if got := h.handled.Load(); got != 0 {
		t.Errorf("the handler got %d records, want 0 (a record without its logger attribute is never written)", got)
	}
}

func TestPanickingWithAttrsNeverEscapesNew(t *testing.T) {
	h := &attrsPanicHandler{}
	c, mem, _ := memClient(t, &Options{AccessToken: NewSecret(testToken), Logger: slog.New(h)},
		okReply(`{"stat":"Ok","exch":"NSE","token":"11536","lp":"2099.00"}`))
	got, err := c.Quote(context.Background(), ExchangeNSE, "11536")
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	eqDecimal(t, "LastPrice", got.LastPrice, "2099.00")
	if mem.count() != 1 || h.handled.Load() != 0 {
		t.Errorf("%d requests, %d records; want 1 and 0", mem.count(), h.handled.Load())
	}
}

// The guard also covers a stream: NewStream with a handler whose WithAttrs panics builds the stream, and its
// first record (the unencrypted-connection WARN of a plain ws:// URL) reaches no handler.
func TestPanickingWithAttrsNeverEscapesNewStream(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the handler's WithAttrs panic reached the caller: %v", r)
		}
	}()
	h := &attrsPanicHandler{}
	cfg := DefaultConfig()
	cfg.WsURL = "ws://stream.example.invalid/NorenWSAPI/"
	s, err := NewStream(testClientID, testToken, &StreamOptions{Config: &cfg, Logger: slog.New(h)})
	if err != nil {
		t.Fatalf("NewStream: %v", err)
	}
	_ = s.Stop(context.Background())
	if got := h.handled.Load(); got != 0 {
		t.Errorf("the handler got %d records, want 0", got)
	}
}

func TestPanickingEnabledCountsAsDisabled(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the handler's Enabled panic reached the caller: %v", r)
		}
	}()
	h := &enabledPanicHandler{}
	l := newSDKLog(slog.New(h))
	if l.enabled(context.Background(), logTransport, slog.LevelDebug) {
		t.Error("a panicking Enabled answered enabled")
	}
	l.log(context.Background(), logOrders, slog.LevelInfo, safe("PlaceOrder accepted order_id=- in 1 ms"))
	if got := h.enabledCalls.Load(); got != 2 {
		t.Errorf("Enabled called %d times, want 2 (enabled, then log)", got)
	}
}

func TestPanickingEnabledNeverEscapes(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("the handler's Enabled panic reached the caller: %v", r)
		}
	}()
	h := &enabledPanicHandler{}
	c, mem, _ := memClient(t, &Options{AccessToken: NewSecret(testToken), Logger: slog.New(h)},
		okReply(`{"stat":"Ok","exch":"NSE","token":"11536","lp":"2099.00"}`))
	got, err := c.Quote(context.Background(), ExchangeNSE, "11536")
	if err != nil {
		t.Fatalf("Quote: %v", err)
	}
	eqDecimal(t, "LastPrice", got.LastPrice, "2099.00")
	if mem.count() != 1 {
		t.Errorf("%d requests, want 1", mem.count())
	}
	wantEnabledCalled(t, h)
}

func TestPanickingEnabledOnStreamReader(t *testing.T) {
	checkNoLeaks(t)
	synctest.Test(t, func(t *testing.T) {
		frames, _ := loadWSMessages(t)
		srv := newPipeWSServer(t)
		srv.setScript(ackScript("Ok"))
		cfg := DefaultConfig()
		cfg.WsURL = loopbackURL(t, srv.url)
		rec := newEventRecorder()
		h := &enabledPanicHandler{}
		e, err := newStreamEngine(streamCredentials{clientID: testClientID, token: NewSecret(testToken)}, cfg,
			slog.New(h), srv.dialer, rec.sink)
		if err != nil {
			t.Fatalf("newStreamEngine: %v", err)
		}
		t.Cleanup(func() { _ = e.close(context.Background()) })
		connectOrFail(t, e)
		h.enabledCalls.Store(0) // from here, count only what the reader goroutine logs
		// A model failure is logged at WARNING from the reader goroutine; the stream keeps delivering.
		srv.conn(0).send(`{"t":"tf","e":"NSE","tk":"22","lp":{"a":1}}`)
		srv.conn(0).send(frames["tf"])
		synctest.Wait()
		var types []string
		for _, m := range rec.messages() {
			types = append(types, m.MessageType())
		}
		if !slices.Equal(types, []string{"tf", "tf"}) {
			t.Errorf("delivered %q, want the unparseable tf and the good tf", types)
		}
		if e.state() != StreamStateConnected {
			t.Errorf("state %s, want CONNECTED", e.state())
		}
		wantEnabledCalled(t, h)
	})
}
