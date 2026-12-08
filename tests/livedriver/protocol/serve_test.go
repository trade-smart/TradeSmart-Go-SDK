//go:build livedriver

package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest"
)

// The tests run the driver's protocol loop on clients of the offline broker (loopback only): no account,
// no network, no order anywhere but in the broker's memory.

const (
	testAccount = "DRVTEST01"
	testNonce   = "nonce-for-the-offline-tests-0001"
	optionSym   = "NIFTY27NOV27C24000"
)

// contractErrors are the contract's error names (live-driver.md, "Reply").
var contractErrors = []string{
	"APIError", "AuthenticationError", "RateLimitError", "NotFoundError", "ServerError", "OrderRejectedError",
	"ResponseParseError", "OrderStatusUnknownError", "NetworkError", "RequestTimeoutError",
	"RequestValidationError", "ConfigurationError", "ValueError",
}

// newBroker starts a broker for one test with the two instruments the tests trade.
func newBroker(t *testing.T) *tradesmarttest.OfflineBroker {
	t.Helper()
	broker := tradesmarttest.NewOfflineBrokerForTest(t, testAccount)
	strike := decimal.RequireFromString("24000")
	for _, in := range []tradesmarttest.Instrument{
		{Exchange: "NSE", Token: "3045", Symbol: "ITC-EQ"},
		{Exchange: "NFO", Token: "2003", Symbol: optionSym, LotSize: 75, Kind: "OPTIDX",
			Expiry: time.Date(2027, 11, 25, 0, 0, 0, 0, time.UTC), Strike: &strike, OptionType: "CE",
			Underlying: "NIFTY", WireExtra: map[string]string{"frzqty": "1801"}},
	} {
		if err := broker.AddInstrument(in); err != nil {
			t.Fatal(err)
		}
	}
	return broker
}

// brokerClient is a client of broker with retries off (and change applied), not yet tapped.
func brokerClient(t *testing.T, broker *tradesmarttest.OfflineBroker, change func(*tradesmart.ClientConfig)) *tradesmart.TradeSmart {
	t.Helper()
	cfg := broker.Config()
	cfg.MaxRetries = 0
	if change != nil {
		change(cfg)
	}
	client, err := broker.Client(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// tappedClient is brokerClient with the driver's own tap.
func tappedClient(t *testing.T, broker *tradesmarttest.OfflineBroker, change func(*tradesmart.ClientConfig)) *tradesmart.TradeSmart {
	t.Helper()
	client := brokerClient(t, broker, change)
	if err := tradesmart.TapResponses(client, Tap(client)); err != nil {
		t.Fatal(err)
	}
	return client
}

// syncBuffer is a bytes.Buffer safe for concurrent use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// session is Serve running on pipes: the test writes request lines and reads each reply as it comes.
type session struct {
	t       *testing.T
	in      *io.PipeWriter
	lines   chan string
	done    chan int
	stdout  *syncBuffer
	stderr  *syncBuffer
	nextID  int
	stopped bool
}

// start runs Serve for client and reads its hello.
func start(t *testing.T, client *tradesmart.TradeSmart, secrets ...string) *session {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &session{t: t, in: inW, lines: make(chan string, 64), done: make(chan int, 1), stdout: &syncBuffer{},
		stderr: &syncBuffer{}}
	logger := slog.New(slog.NewTextHandler(NewMaskingWriter(s.stderr, secrets...), &slog.HandlerOptions{Level: slog.LevelDebug}))
	go func() {
		code := Serve(inR, outW, client, NewHello("production", client.ClientID(), testNonce), logger)
		_ = outW.Close()
		s.done <- code
	}()
	go func() {
		reader := bufio.NewReader(outR)
		for {
			line, err := reader.ReadString('\n')
			if line != "" {
				_, _ = s.stdout.Write([]byte(line))
				s.lines <- line
			}
			if err != nil {
				close(s.lines)
				return
			}
		}
	}()
	t.Cleanup(func() { s.stop() })
	hello := s.read()
	if _, ok := hello["hello"]; !ok {
		t.Fatalf("first line %v is not the hello", hello)
	}
	return s
}

// read returns the next stdout line, decoded (numbers kept as json.Number).
func (s *session) read() map[string]any {
	s.t.Helper()
	select {
	case line, ok := <-s.lines:
		if !ok {
			s.t.Fatal("the driver's output ended")
		}
		return decodeLine(s.t, line)
	case <-time.After(30 * time.Second):
		s.t.Fatal("no reply within 30 s")
	}
	return nil
}

func decodeLine(t *testing.T, line string) map[string]any {
	t.Helper()
	if !strings.HasSuffix(line, "\n") {
		t.Fatalf("line %q has no newline", line)
	}
	dec := json.NewDecoder(strings.NewReader(line))
	dec.UseNumber()
	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("line %q is not a JSON object: %v", line, err)
	}
	if dec.More() {
		t.Fatalf("line %q holds more than one value", line)
	}
	return out
}

// call sends one request and returns its reply, checking the id is echoed.
func (s *session) call(method string, args map[string]any) map[string]any {
	s.t.Helper()
	s.nextID++
	line, err := json.Marshal(map[string]any{"id": s.nextID, "method": method, "args": args})
	if err != nil {
		s.t.Fatal(err)
	}
	if _, err := s.in.Write(append(line, '\n')); err != nil {
		s.t.Fatal(err)
	}
	reply := s.read()
	if id, _ := reply["id"].(json.Number); id.String() != jsonInt(s.nextID) {
		s.t.Fatalf("reply %v does not echo id %d", reply, s.nextID)
	}
	return reply
}

// stop closes stdin and returns Serve's exit code.
func (s *session) stop() int {
	if !s.stopped {
		s.stopped = true
		_ = s.in.Close()
	}
	select {
	case code := <-s.done:
		s.done <- code
		return code
	case <-time.After(30 * time.Second):
		s.t.Fatal("Serve did not return after stdin closed")
	}
	return -1
}

func jsonInt(n int) string { return strconv.Itoa(n) }

// result returns the reply's result, failing on an error reply.
func result(t *testing.T, method string, reply map[string]any) any {
	t.Helper()
	if e, failed := reply["error"]; failed {
		t.Fatalf("%s: error reply %v", method, e)
	}
	value, ok := reply["result"]
	if !ok {
		t.Fatalf("%s: reply %v has no result", method, reply)
	}
	return value
}

// errorOf returns the reply's error object, failing on a result.
func errorOf(t *testing.T, method string, reply map[string]any) map[string]any {
	t.Helper()
	if _, ok := reply["result"]; ok {
		t.Fatalf("%s: a result, want an error: %v", method, reply)
	}
	e, ok := reply["error"].(map[string]any)
	if !ok {
		t.Fatalf("%s: reply %v has no error object", method, reply)
	}
	return e
}

// checkWireReply checks a write's reply: an id result, a raw object without account ids at any depth and an
// integer http_status.
func checkWireReply(t *testing.T, method string, reply map[string]any) string {
	t.Helper()
	id, ok := result(t, method, reply).(string)
	if !ok || strings.TrimSpace(id) == "" {
		t.Fatalf("%s: result %v is not an id", method, reply["result"])
	}
	raw, ok := reply["raw"].(map[string]any)
	if !ok {
		t.Fatalf("%s: raw %v is not an object", method, reply["raw"])
	}
	checkNoAccountKeys(t, method, raw)
	status, ok := reply["http_status"].(json.Number)
	if !ok || status.String() != "200" {
		t.Fatalf("%s: http_status %v, want the integer 200", method, reply["http_status"])
	}
	return id
}

var accountIDKeys = []string{"client_id", "user_id", "account_id", "uid", "actid"}

func checkNoAccountKeys(t *testing.T, where string, v any) {
	t.Helper()
	switch v := v.(type) {
	case map[string]any:
		for key, item := range v {
			if slices.Contains(accountIDKeys, strings.ToLower(key)) {
				t.Errorf("%s: account key %q in a reply", where, key)
			}
			checkNoAccountKeys(t, where, item)
		}
	case []any:
		for _, item := range v {
			checkNoAccountKeys(t, where, item)
		}
	}
}

func requestCount(b *tradesmarttest.OfflineBroker) int { return len(b.Requests()) }

// one checks that exactly want SDK requests reached the broker during fn.
func one(t *testing.T, b *tradesmarttest.OfflineBroker, want int, what string, fn func()) {
	t.Helper()
	before := requestCount(b)
	fn()
	if got := requestCount(b) - before; got != want {
		t.Errorf("%s: %d request(s) reached the broker, want %d", what, got, want)
	}
}

var itcOrder = map[string]any{
	"exchange": "NSE", "tradingsymbol": "ITC-EQ", "quantity": 1, "transaction_type": "BUY", "product": "CNC",
	"order_type": "LIMIT", "price": "300.00", "tag": "drv-test-1",
}

func with(base map[string]any, more map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	return out
}

var gttArgs = map[string]any{
	"exchange": "NSE", "tradingsymbol": "ITC-EQ", "alert_type": "LTP_B_O", "trigger_value": "300",
	"quantity": 1, "transaction_type": "BUY", "product": "CNC", "order_type": "LIMIT", "tag": "drv-gtt",
	"price": "300", "validity": "DAY", "alert_validity": "GTT",
}

var ocoArgs = map[string]any{
	"exchange": "NSE", "tradingsymbol": "ITC-EQ", "transaction_type": "SELL", "quantity": 1, "product": "CNC",
	"stop_loss": map[string]any{"trigger_value": "95", "price": "94.5", "order_type": "LMT", "trigger_price": nil},
	"target":    map[string]any{"trigger_value": "105", "price": "105", "order_type": "LMT", "trigger_price": nil},
	"validity":  "DAY", "alert_validity": "GTT", "tag": "drv-oco",
}

var slicedArgs = map[string]any{
	"exchange": "NFO", "tradingsymbol": optionSym, "quantity": 3600, "transaction_type": "BUY", "product": "NRML",
	"order_type": "LIMIT", "price": "100.00", "tag": "drv-sliced", "max_slices": 5, "max_slice_quantity": 1800,
}

// ---- the handshake and the end ----

func TestServeWritesTheHelloFirstAndExitsZeroAtEndOfInput(t *testing.T) {
	client := tappedClient(t, newBroker(t), nil)
	var out bytes.Buffer
	code := Serve(strings.NewReader(""), &out, client, NewHello("uat", client.ClientID(), testNonce), slog.New(slog.DiscardHandler))
	if code != ExitOK {
		t.Fatalf("exit %d, want 0", code)
	}
	if want := `{"hello":{"sdk":"go","version":"` + tradesmart.Version + `","environment":"uat","client_id":"` +
		testAccount + `","run":"` + testNonce + `","protocol":2}}` + "\n"; out.String() != want {
		t.Fatalf("output %q, want %q", out.String(), want)
	}
}

func TestServeRefusesAClientWithoutTheDriversTap(t *testing.T) {
	broker := newBroker(t)
	client := brokerClient(t, broker, nil)
	var out, logs bytes.Buffer
	code := Serve(strings.NewReader(`{"id":1,"method":"profile","args":{}}`+"\n"), &out, client,
		NewHello("production", client.ClientID(), testNonce), slog.New(slog.NewTextHandler(&logs, nil)))
	if code != ExitViolation || out.Len() != 0 || requestCount(broker) != 0 {
		t.Fatalf("exit %d, output %q, %d requests: want 1, nothing written, nothing sent", code, out.String(),
			requestCount(broker))
	}
	if !strings.Contains(logs.String(), "tap") {
		t.Errorf("log %q does not say why", logs.String())
	}
}

// ---- the eleven writes ----

func TestServeAnswersTheElevenWritesEachWithItsWireBodyAndOneRequest(t *testing.T) {
	broker := newBroker(t)
	s := start(t, tappedClient(t, broker, nil))

	var placed string
	one(t, broker, 1, "place_order", func() { placed = checkWireReply(t, "place_order", s.call("place_order", itcOrder)) })
	one(t, broker, 1, "modify_order", func() {
		args := map[string]any{"order_id": placed, "exchange": "NSE", "tradingsymbol": "ITC-EQ", "order_type": "LIMIT",
			"product": "CNC", "price": "301.00", "quantity": 1}
		if id := checkWireReply(t, "modify_order", s.call("modify_order", args)); id != placed {
			t.Errorf("modify_order result %q, want %q", id, placed)
		}
	})
	one(t, broker, 1, "cancel_order", func() {
		if id := checkWireReply(t, "cancel_order", s.call("cancel_order", map[string]any{"order_id": placed})); id != placed {
			t.Errorf("cancel_order result %q, want %q", id, placed)
		}
	})
	var cover string
	one(t, broker, 1, "place_order CO", func() {
		cover = checkWireReply(t, "place_order", s.call("place_order",
			with(itcOrder, map[string]any{"product": "CO", "book_loss_price": "290.00", "tag": "drv-test-2"})))
	})
	one(t, broker, 1, "exit_order", func() {
		if id := checkWireReply(t, "exit_order", s.call("exit_order", map[string]any{"order_id": cover, "product": "CO"})); id != cover {
			t.Errorf("exit_order result %q, want %q", id, cover)
		}
	})
	var alert string
	one(t, broker, 1, "place_gtt", func() { alert = checkWireReply(t, "place_gtt", s.call("place_gtt", gttArgs)) })
	one(t, broker, 1, "modify_gtt", func() {
		args := with(gttArgs, map[string]any{"alert_id": alert, "trigger_value": "290", "price": "290"})
		if id := checkWireReply(t, "modify_gtt", s.call("modify_gtt", args)); id != alert {
			t.Errorf("modify_gtt result %q, want %q", id, alert)
		}
	})
	one(t, broker, 1, "cancel_gtt", func() {
		checkWireReply(t, "cancel_gtt", s.call("cancel_gtt", map[string]any{"alert_id": alert}))
	})
	var oco string
	one(t, broker, 1, "place_oco", func() { oco = checkWireReply(t, "place_oco", s.call("place_oco", ocoArgs)) })
	one(t, broker, 1, "modify_oco", func() {
		moved := with(ocoArgs, map[string]any{"alert_id": oco,
			"stop_loss": map[string]any{"trigger_value": "96", "price": "95.5", "order_type": "LMT"}})
		if id := checkWireReply(t, "modify_oco", s.call("modify_oco", moved)); id != oco {
			t.Errorf("modify_oco result %q, want %q", id, oco)
		}
	})
	one(t, broker, 1, "cancel_oco", func() {
		if id := checkWireReply(t, "cancel_oco", s.call("cancel_oco", map[string]any{"alert_id": oco})); id != oco {
			t.Errorf("cancel_oco result %q, want %q", id, oco)
		}
	})
	// GetSecurityInfo, then one PlaceOrder per slice (the script master is a download, not a REST request).
	one(t, broker, 3, "place_sliced_order", func() {
		res, ok := result(t, "place_sliced_order", s.call("place_sliced_order", slicedArgs)).(map[string]any)
		if !ok || res["complete"] != true || res["error"] != nil {
			t.Fatalf("sliced result %v", res)
		}
	})
	if code := s.stop(); code != ExitOK {
		t.Errorf("exit %d at end of input, want 0", code)
	}
}

func TestServeRawDropsTheAccountIDsAtAnyDepth(t *testing.T) {
	broker := newBroker(t)
	if err := broker.SetReply("PlaceOrder", map[string]any{
		"request_time": "10:00:00 01-01-2026", "stat": "Ok", "norenordno": "240101000000077", "uid": testAccount,
		"nested": map[string]any{"actid": testAccount, "list": []any{map[string]any{"client_id": testAccount, "k": "v"}}},
	}); err != nil {
		t.Fatal(err)
	}
	s := start(t, tappedClient(t, broker, nil))
	reply := s.call("place_order", itcOrder)
	checkWireReply(t, "place_order", reply)
	nested, _ := reply["raw"].(map[string]any)["nested"].(map[string]any)
	if nested == nil || nested["list"] == nil {
		t.Fatalf("raw %v lost its other keys", reply["raw"])
	}
	if strings.Count(s.stdout.String(), testAccount) != 1 {
		t.Errorf("the account id appears outside the hello: %s", s.stdout.String())
	}
}

func TestServeAnInvalidOiIsARejectionAndTheDriverGoesOn(t *testing.T) {
	broker := newBroker(t)
	s := start(t, tappedClient(t, broker, nil))
	oco := checkWireReply(t, "place_oco", s.call("place_oco", ocoArgs))
	checkWireReply(t, "cancel_oco", s.call("cancel_oco", map[string]any{"alert_id": oco}))
	e := errorOf(t, "cancel_oco", s.call("cancel_oco", map[string]any{"alert_id": oco}))
	if e["type"] != "OrderRejectedError" || e["stat"] != "Invalid Oi" {
		t.Fatalf("error %v, want OrderRejectedError with stat Invalid Oi", e)
	}
	raw, _ := e["raw"].(map[string]any)
	if raw == nil || raw["stat"] != "Invalid Oi" {
		t.Errorf("raw %v", e["raw"])
	}
	if status, _ := e["http_status"].(json.Number); status.String() != "200" {
		t.Errorf("http_status %v", e["http_status"])
	}
	checkWireReply(t, "place_order", s.call("place_order", itcOrder)) // the driver still runs
}

// ---- the sliced order ----

func TestServeASlicedOrderCarriesOneSliceEntryPerPlacedSlice(t *testing.T) {
	broker := newBroker(t)
	s := start(t, tappedClient(t, broker, nil))
	res := result(t, "place_sliced_order", s.call("place_sliced_order", slicedArgs)).(map[string]any)
	ids, _ := res["order_ids"].([]any)
	sliceList, _ := res["slices"].([]any)
	if len(ids) != 2 || len(sliceList) != 2 {
		t.Fatalf("order_ids %v, slices %v: want two of each", ids, sliceList)
	}
	for i, entry := range sliceList {
		slice := entry.(map[string]any)
		raw, _ := slice["raw"].(map[string]any)
		if slice["order_id"] != ids[i] || raw == nil || raw["norenordno"] != ids[i] {
			t.Errorf("slice %d = %v, want the order id %v and its wire body", i, slice, ids[i])
		}
		if status, _ := slice["http_status"].(json.Number); status.String() != "200" {
			t.Errorf("slice %d http_status %v", i, slice["http_status"])
		}
		checkNoAccountKeys(t, "slice", raw)
	}
	want := map[string]string{"requested_quantity": "3600", "placed_quantity": "3600", "unsent_quantity": "0"}
	for key, value := range want {
		if n, _ := res[key].(json.Number); n.String() != value {
			t.Errorf("%s = %v, want %s", key, res[key], value)
		}
	}
	if q, _ := res["slice_quantities"].([]any); len(q) != 2 || q[0].(json.Number).String() != "1800" {
		t.Errorf("slice_quantities %v", res["slice_quantities"])
	}
}

func TestServeASlicedOrderWhoseFirstSliceIsRejectedIsIncompleteWithItsError(t *testing.T) {
	broker := newBroker(t)
	if err := broker.FailNext("PlaceOrder", tradesmarttest.DrillReject("RMS:Margin Exceeds")); err != nil {
		t.Fatal(err)
	}
	s := start(t, tappedClient(t, broker, nil))
	res := result(t, "place_sliced_order", s.call("place_sliced_order", slicedArgs)).(map[string]any)
	if res["complete"] != false || len(res["order_ids"].([]any)) != 0 || len(res["slices"].([]any)) != 0 {
		t.Fatalf("result %v, want incomplete with no order and no slice", res)
	}
	e, _ := res["error"].(map[string]any)
	if e == nil || e["type"] != "OrderRejectedError" {
		t.Fatalf("error %v, want the slice's OrderRejectedError", res["error"])
	}
}

func TestServeAnAmbiguousSliceIsUnknownWithItsPartialResult(t *testing.T) {
	broker := newBroker(t)
	if err := broker.FailNext("PlaceOrder", tradesmarttest.DrillTimeoutAfterSend()); err != nil {
		t.Fatal(err)
	}
	s := start(t, tappedClient(t, broker, func(c *tradesmart.ClientConfig) { c.ReadTimeout = 300 * time.Millisecond }))
	e := errorOf(t, "place_sliced_order", s.call("place_sliced_order", slicedArgs))
	if e["type"] != "OrderStatusUnknownError" {
		t.Fatalf("error %v, want OrderStatusUnknownError", e)
	}
	partial, _ := e["sliced_result"].(map[string]any)
	if partial == nil || partial["complete"] != false {
		t.Fatalf("sliced_result %v, want the partial result", e["sliced_result"])
	}
	if got, _ := partial["slices"].([]any); len(got) != len(partial["order_ids"].([]any)) {
		t.Errorf("slices %v do not match order_ids %v", partial["slices"], partial["order_ids"])
	}
}

// ---- the reads ----

func TestServeAnswersTheReadsWithContractShapedResults(t *testing.T) {
	broker := newBroker(t)
	if err := broker.SetReply("GetOrderMargin", map[string]any{"request_time": "10:00:00 01-01-2026", "stat": "Ok",
		"cash": "1000.00", "marginused": "300.00", "remarks": "Order Success"}); err != nil {
		t.Fatal(err)
	}
	if err := broker.SetQuote("NSE", "3045", map[string]any{"last_price": "301.25", "volume": 1000}); err != nil {
		t.Fatal(err)
	}
	s := start(t, tappedClient(t, broker, nil))
	placed := checkWireReply(t, "place_order", s.call("place_order", itcOrder))
	reads := []struct {
		method string
		args   map[string]any
		keys   []string // contract names the result (or its first row) carries
	}{
		{"profile", nil, []string{"raw", "stat"}},
		{"orders", nil, []string{"order_id", "tradingsymbol", "raw"}},
		{"order_history", map[string]any{"order_id": placed}, []string{"order_id"}},
		{"order_margin", map[string]any{"exchange": "NSE", "tradingsymbol": "ITC-EQ", "quantity": 1, "price": "300",
			"product": "CNC", "transaction_type": "BUY", "order_type": "LIMIT"}, []string{"cash", "raw"}},
		{"gtt_alert_types", nil, nil},
		{"search_instruments", map[string]any{"text": "ITC"}, []string{"tradingsymbol"}},
		{"quote", map[string]any{"exchange": "NSE", "token": "3045"}, []string{"raw"}},
		{"security_info", map[string]any{"exchange": "NSE", "token": "3045"}, []string{"raw"}},
		{"option_chain", map[string]any{"exchange": "NFO", "tradingsymbol": optionSym, "strike_price": "24000",
			"count": 2}, nil},
		{"instruments", map[string]any{"exchange": "NSE"}, nil},
		{"download_instruments", map[string]any{"exchange": "NSE"}, nil},
		{"request", map[string]any{"endpoint": "UserDetails", "payload": map[string]any{}, "state_changing": false}, []string{"stat"}},
	}
	for _, r := range reads {
		var value any
		one(t, broker, map[bool]int{true: 0, false: 1}[r.method == "instruments" || r.method == "download_instruments"],
			r.method, func() { value = result(t, r.method, s.call(r.method, r.args)) })
		checkNoAccountKeys(t, r.method, value)
		row := value
		if list, ok := value.([]any); ok && len(list) > 0 {
			row = list[0]
		}
		for _, key := range r.keys {
			if m, ok := row.(map[string]any); !ok || !hasKey(m, key) {
				t.Errorf("%s: result %v has no %q", r.method, row, key)
			}
		}
	}
	// The reads the broker may answer with no data: a contract-shaped result or a contract error, one request each.
	for _, method := range []string{"margins", "positions", "holdings", "trades", "pending_gtts", "triggered_gtts"} {
		one(t, broker, 1, method, func() { checkOneOf(t, method, s.call(method, nil)) })
	}
	for _, r := range []struct {
		method string
		args   map[string]any
	}{
		{"historical_data", map[string]any{"exchange": "NSE", "token": "3045", "from_date": "2026-11-02T09:15:00+05:30",
			"to_date": "2026-11-02T15:30:00+05:30", "interval": "5"}},
		{"daily_history", map[string]any{"exchange": "NSE", "tradingsymbol": "ITC-EQ", "from_date": "2026-11-02",
			"to_date": "2026-11-30"}},
	} {
		checkOneOf(t, r.method, s.call(r.method, r.args))
	}
}

func hasKey(m map[string]any, key string) bool { _, ok := m[key]; return ok }

// checkOneOf checks a reply has exactly one of result and error, and an error a contract name.
func checkOneOf(t *testing.T, method string, reply map[string]any) {
	t.Helper()
	_, hasResult := reply["result"]
	e, hasError := reply["error"]
	if hasResult == hasError {
		t.Fatalf("%s: reply %v needs exactly one of result and error", method, reply)
	}
	if hasError {
		if typ, _ := e.(map[string]any)["type"].(string); !slices.Contains(contractErrors, typ) {
			t.Errorf("%s: error type %q is not a contract name", method, typ)
		}
	}
	checkNoAccountKeys(t, method, reply["result"])
}

func TestServeAReadOfTheProfileDropsTheAccountFields(t *testing.T) {
	broker := newBroker(t)
	s := start(t, tappedClient(t, broker, nil))
	profile := result(t, "profile", s.call("profile", nil)).(map[string]any)
	for _, key := range accountIDKeys {
		if hasKey(profile, key) {
			t.Errorf("profile carries %q", key)
		}
	}
	if !hasKey(profile, "uname") || !hasKey(profile, "request_time") {
		t.Errorf("profile %v lacks its contract fields", profile)
	}
}

// ---- errors ----

func TestServeMapsTheSDKErrorsToTheContractNames(t *testing.T) {
	cases := []struct {
		name     string
		endpoint string
		drill    tradesmarttest.Drill
		method   string
		args     map[string]any
		want     string
		status   string // "" means null
	}{
		{"reject", "PlaceOrder", tradesmarttest.DrillReject("RMS:Margin Exceeds"), "place_order", itcOrder,
			"OrderRejectedError", "200"},
		{"gtt reject", "PlaceGTTOrder", tradesmarttest.DrillReject("RMS:Margin Exceeds"), "place_gtt", gttArgs,
			"OrderRejectedError", "200"},
		{"price band reject", "PlaceOrder", tradesmarttest.DrillReject("17070: The Price is out of the current LPP range."),
			"place_order", itcOrder, "OrderRejectedError", "200"},
		{"timeout after send", "PlaceOrder", tradesmarttest.DrillTimeoutAfterSend(), "place_order", itcOrder,
			"OrderStatusUnknownError", ""},
		{"server rate limit", "PlaceOrder", tradesmarttest.DrillRateLimit(nil), "place_order", itcOrder,
			"RateLimitError", "429"},
		{"session expired", "PlaceOrder", tradesmarttest.DrillSessionExpired(), "place_order", itcOrder,
			"AuthenticationError", ""},
		{"connect error on a write (the SDK cannot know it was not sent)", "PlaceOrder", tradesmarttest.DrillConnectError(),
			"place_order", itcOrder, "OrderStatusUnknownError", ""},

		{"connect error on a read", "UserDetails", tradesmarttest.DrillConnectError(), "profile", nil, "NetworkError", ""},
		{"bad body on a read", "UserDetails", tradesmarttest.DrillBadBody(), "profile", nil, "ResponseParseError", ""},
		{"server error on a read", "UserDetails", tradesmarttest.DrillServerError(500, true), "profile", nil,
			"ServerError", "500"},
		{"server error on a request read", "UserDetails", tradesmarttest.DrillServerError(503, true), "request",
			map[string]any{"endpoint": "UserDetails", "payload": map[string]any{}, "state_changing": false},
			"ServerError", "503"},
		{"bad body on a write", "PlaceOrder", tradesmarttest.DrillBadBody(), "place_order", itcOrder,
			"OrderStatusUnknownError", "200"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			broker := newBroker(t)
			if err := broker.FailNext(c.endpoint, c.drill); err != nil {
				t.Fatal(err)
			}
			s := start(t, tappedClient(t, broker, func(cfg *tradesmart.ClientConfig) { cfg.ReadTimeout = 300 * time.Millisecond }))
			e := errorOf(t, c.method, s.call(c.method, c.args))
			if e["type"] != c.want {
				t.Fatalf("type %v (%v), want %s", e["type"], e["message"], c.want)
			}
			status, _ := e["http_status"].(json.Number)
			if c.status != "" && status.String() != c.status {
				t.Errorf("http_status %v, want %s", e["http_status"], c.status)
			}
			for _, key := range []string{"type", "message", "stat", "emsg", "http_status", "raw", "sliced_result", "fields"} {
				if !hasKey(e, key) {
					t.Errorf("error object lacks %q: %v", key, e)
				}
			}
			if e["sliced_result"] != nil {
				t.Errorf("sliced_result %v in a %s error", e["sliced_result"], c.method)
			}
			if c.want == "RateLimitError" && e["sent"] != true {
				t.Errorf("sent %v, want true (the server answered)", e["sent"])
			}
			if c.want == "OrderRejectedError" {
				raw, _ := e["raw"].(map[string]any)
				if raw == nil || raw["stat"] != "Not_Ok" || e["stat"] != "Not_Ok" || e["emsg"] == nil {
					t.Errorf("rejection %v lacks its wire body", e)
				}
			}
			// A definite answer: the driver still serves the next request.
			checkOneOf(t, "profile", s.call("profile", nil))
		})
	}
}

func TestServeAClientSideRateLimitSaysNothingWasSent(t *testing.T) {
	broker := newBroker(t)
	s := start(t, tappedClient(t, broker, func(c *tradesmart.ClientConfig) {
		c.OrderRateLimitPerSecond = 1
		c.RateLimitMode = tradesmart.RateLimitRaise
	}))
	checkWireReply(t, "place_order", s.call("place_order", itcOrder))
	one(t, broker, 0, "the refused place_order", func() {
		e := errorOf(t, "place_order", s.call("place_order", itcOrder))
		if e["type"] != "RateLimitError" || e["sent"] != false || e["http_status"] != nil {
			t.Errorf("error %v, want RateLimitError with sent false and no http_status", e)
		}
	})
}

func TestServeRefusesBadArgumentsBeforeAnyRequest(t *testing.T) {
	broker := newBroker(t)
	s := start(t, tappedClient(t, broker, nil))
	cases := []struct {
		name   string
		args   map[string]any
		want   string
		fields []any
	}{
		{"quantity 0", with(itcOrder, map[string]any{"quantity": 0}), "RequestValidationError", []any{"qty"}},
		{"an argument the method does not take", with(itcOrder, map[string]any{"colour": "red"}), "ValueError", []any{}},
		{"a price as a JSON fraction", with(itcOrder, map[string]any{"price": 300.5}), "ValueError", []any{}},
		{"a quantity as text", with(itcOrder, map[string]any{"quantity": "1"}), "ValueError", []any{}},
	}
	for _, c := range cases {
		one(t, broker, 0, c.name, func() {
			e := errorOf(t, c.name, s.call("place_order", c.args))
			if e["type"] != c.want {
				t.Fatalf("%s: type %v (%v), want %s", c.name, e["type"], e["message"], c.want)
			}
			if got, _ := e["fields"].([]any); !slices.Equal(got, c.fields) {
				t.Errorf("%s: fields %v, want %v", c.name, e["fields"], c.fields)
			}
		})
	}
	one(t, broker, 0, "a bad OCO leg", func() {
		bad := with(ocoArgs, map[string]any{"stop_loss": map[string]any{"trigger_value": "95", "colour": "red"}})
		if e := errorOf(t, "place_oco", s.call("place_oco", bad)); e["type"] != "ValueError" {
			t.Errorf("a leg with an unknown key: %v", e)
		}
	})
}

// ---- protocol violations ----

func TestServeAViolationEndsTheDriverWithNoReplyAndNoCall(t *testing.T) {
	lines := map[string]string{
		"an unknown method":           `{"id":1,"method":"place_basket","args":{}}` + "\n",
		"a line that is not JSON":     "place_order\n",
		"a JSON array":                `[1,2]` + "\n",
		"no id":                       `{"method":"profile","args":{}}` + "\n",
		"a text id":                   `{"id":"1","method":"profile","args":{}}` + "\n",
		"a fractional id":             `{"id":1.5,"method":"profile","args":{}}` + "\n",
		"no method":                   `{"id":1,"args":{}}` + "\n",
		"args that are a list":        `{"id":1,"method":"profile","args":[]}` + "\n",
		"two values on a line":        `{"id":1,"method":"profile","args":{}} {}` + "\n",
		"a last line without its \\n": `{"id":1,"method":"profile","args":{}}`,
		"text that is not UTF-8":      "{\"id\":1,\"method\":\"profile\",\"args\":{\"x\":\"\xff\"}}\n",
	}
	for name, line := range lines {
		t.Run(name, func(t *testing.T) {
			broker := newBroker(t)
			client := tappedClient(t, broker, nil)
			var out, logs bytes.Buffer
			code := Serve(strings.NewReader(line), &out, client, NewHello("production", client.ClientID(), testNonce),
				slog.New(slog.NewTextHandler(&logs, nil)))
			if code != ExitViolation {
				t.Fatalf("exit %d, want 1", code)
			}
			if got := strings.Count(out.String(), "\n"); got != 1 || !strings.HasPrefix(out.String(), `{"hello":`) {
				t.Errorf("output %q, want the hello only", out.String())
			}
			if n := requestCount(broker); n != 0 {
				t.Errorf("%d requests reached the broker, want 0", n)
			}
			if !strings.Contains(logs.String(), "protocol violation") {
				t.Errorf("log %q does not name the violation", logs.String())
			}
		})
	}
}

func TestServeAnswersTheRequestsBeforeAViolation(t *testing.T) {
	broker := newBroker(t)
	client := tappedClient(t, broker, nil)
	var out bytes.Buffer
	in := `{"id":1,"method":"profile"}` + "\n" + `{"id":2,"method":"nope","args":{}}` + "\n" + `{"id":3,"method":"profile"}` + "\n"
	code := Serve(strings.NewReader(in), &out, client, NewHello("production", client.ClientID(), testNonce),
		slog.New(slog.DiscardHandler))
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if code != ExitViolation || len(lines) != 2 || requestCount(broker) != 1 {
		t.Fatalf("exit %d, lines %q, requests %d: want 1, hello and one reply, one request", code, lines, requestCount(broker))
	}
}

// ---- stdout is the protocol ----

// panicTap is the driver's tap for client, with an OnResponse that panics once with value when armed.
func panicTap(t *testing.T, client *tradesmart.TradeSmart, value any) *bool {
	t.Helper()
	armed := new(bool)
	tap := Tap(client)
	record := tap.OnResponse
	tap.OnResponse = func(e tradesmart.WireEntry) {
		record(e)
		if *armed {
			*armed = false
			panic(value)
		}
	}
	if err := tradesmart.TapResponses(client, tap); err != nil {
		t.Fatal(err)
	}
	return armed
}

func TestServeAPanicAfterAWriteWasSentIsUnknownAndTheDriverGoesOn(t *testing.T) {
	broker := newBroker(t)
	client := brokerClient(t, broker, nil)
	armed := panicTap(t, client, "the tap broke")
	s := start(t, client)
	*armed = true
	one(t, broker, 1, "the write that panicked", func() {
		e := errorOf(t, "place_order", s.call("place_order", itcOrder))
		if e["type"] != "OrderStatusUnknownError" {
			t.Fatalf("type %v, want OrderStatusUnknownError (the write reached the broker)", e["type"])
		}
	})
	checkWireReply(t, "place_order", s.call("place_order", with(itcOrder, map[string]any{"tag": "drv-test-3"})))
	*armed = true
	if e := errorOf(t, "profile", s.call("profile", nil)); e["type"] != "NetworkError" {
		t.Errorf("a read that panicked: type %v, want NetworkError", e["type"])
	}
	checkOneOf(t, "profile", s.call("profile", nil))
	checkStdoutIsTheProtocol(t, s.stdout.String())
}

func TestServeAWriteWhoseWireBodyWasNotSeenIsUnknown(t *testing.T) {
	broker := newBroker(t)
	client := brokerClient(t, broker, nil)
	tap := Tap(client)
	tap.OnResponse = nil // the recorder never sees a body
	if err := tradesmart.TapResponses(client, tap); err != nil {
		t.Fatal(err)
	}
	s := start(t, client)
	e := errorOf(t, "place_order", s.call("place_order", itcOrder))
	if e["type"] != "OrderStatusUnknownError" || !strings.Contains(e["message"].(string), "wire body") {
		t.Fatalf("error %v, want OrderStatusUnknownError naming the wire body", e)
	}
	if res := s.call("place_sliced_order", slicedArgs); hasKey(res, "result") {
		t.Fatalf("a sliced order without its wire bodies was a success: %v", res)
	}
}

func TestServeLogsOnlyToTheLoggerAndMasksTheToken(t *testing.T) {
	broker := newBroker(t)
	token := broker.Token()
	client := brokerClient(t, broker, nil)
	armed := panicTap(t, client, errors.New("boom with "+token))
	s := start(t, client, token, testNonce)
	*armed = true
	e := errorOf(t, "place_order", s.call("place_order", itcOrder))
	if strings.Contains(e["message"].(string), token) {
		t.Errorf("the reply's message shows the token")
	}
	s.stop()
	logs := s.stderr.String()
	if logs == "" || strings.Contains(logs, token) || strings.Contains(logs, testNonce) {
		t.Fatalf("stderr %q: want log lines with the token and nonce masked", logs)
	}
	if !strings.Contains(logs, "***") {
		t.Errorf("stderr %q shows no mask", logs)
	}
	checkStdoutIsTheProtocol(t, s.stdout.String())
}

// checkStdoutIsTheProtocol checks every stdout line is one JSON object: the hello, or an id with exactly one
// of result and error.
func checkStdoutIsTheProtocol(t *testing.T, stdout string) {
	t.Helper()
	for i, line := range strings.SplitAfter(stdout, "\n") {
		if line == "" {
			continue
		}
		m := decodeLine(t, line)
		if i == 0 {
			if len(m) != 1 || !hasKey(m, "hello") {
				t.Errorf("line 1 %q is not the hello", line)
			}
			continue
		}
		_, r := m["result"]
		_, e := m["error"]
		if !hasKey(m, "id") || r == e {
			t.Errorf("line %d %q is not a reply", i+1, line)
		}
	}
}

func TestMaskingWriterMasksSecretsBearerTokensAndSecretPairs(t *testing.T) {
	var out bytes.Buffer
	w := NewMaskingWriter(&out, "xyz", "a-known-secret-value")
	w.Add("ACCOUNT77")
	lines := []string{
		"msg=\"Bearer abc.def-123\"\n",
		"payload {\"susertoken\":\"tok123456\",\"x\":1}\n",
		"text a-KNOWN-secret-value and account77 and xyz\n",
		"form access_token=zzz999&x=1\n",
	}
	for _, line := range lines {
		if n, err := w.Write([]byte(line)); err != nil || n != len(line) {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	got := out.String()
	for _, secret := range []string{"abc.def-123", "tok123456", "a-KNOWN-secret-value", "account77", "zzz999"} {
		if strings.Contains(got, secret) {
			t.Errorf("%q survived: %s", secret, got)
		}
	}
	if !strings.Contains(got, "xyz") {
		t.Errorf("%q: a value under four characters is not a known secret and stays", got)
	}
}

// ---- the contract names of the model fields ----

// initialisms mirror the model generator's (scripts/genmodels): a snake_case part written in upper case.
var initialisms = map[string]string{
	"api": "API", "html": "HTML", "http": "HTTP", "id": "ID", "ids": "IDs", "ip": "IP", "iv": "IV",
	"json": "JSON", "ltp": "LTP", "oi": "OI", "ui": "UI", "uid": "UID", "url": "URL", "utc": "UTC", "ist": "IST",
}

// goField is the generator's Go name of a contract field name.
func goField(name string) string {
	var b strings.Builder
	for _, part := range strings.Split(name, "_") {
		if part == "" {
			continue
		}
		if up, ok := initialisms[part]; ok {
			b.WriteString(up)
			continue
		}
		r := []rune(part)
		r[0] = []rune(strings.ToUpper(string(r[0])))[0]
		b.WriteString(string(r))
	}
	return b.String()
}

func TestEveryModelFieldTakesItsContractName(t *testing.T) {
	data, err := os.ReadFile(modelsJSONPath(t))
	if err != nil {
		t.Fatal(err)
	}
	var spec struct {
		Models []struct {
			Fields []struct {
				Name string `json:"name"`
			} `json:"fields"`
		} `json:"models"`
		Records []struct {
			Fields []struct {
				Name string `json:"name"`
			} `json:"fields"`
		} `json:"records"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}
	count := 0
	check := func(name string) {
		count++
		if got := contractName(goField(name)); got != name {
			t.Errorf("contractName(%s) = %q, want %q", goField(name), got, name)
		}
	}
	for _, m := range spec.Models {
		for _, f := range m.Fields {
			check(f.Name)
		}
	}
	for _, r := range spec.Records {
		for _, f := range r.Fields {
			check(f.Name)
		}
	}
	if count < 200 {
		t.Errorf("only %d fields checked", count)
	}
}

// ---- the error mapping, directly ----

func TestErrorObjectNeverTurnsAnUnclearWriteIntoADefiniteAnswer(t *testing.T) {
	m := newMasker()
	typeOf := func(err error, c errContext) string {
		out := errorObject(err, c, m)
		typ, _ := out.values["type"].(string)
		return typ
	}
	config := &tradesmart.ConfigurationError{TradeSmartError: tradesmart.TradeSmartError{Message: "closed"}}
	if got := typeOf(config, errContext{method: "place_order", write: true}); got != "ConfigurationError" {
		t.Errorf("a configuration error before anything was sent: %s", got)
	}
	if got := typeOf(config, errContext{method: "place_order", write: true, writeSent: true}); got != unknownType {
		t.Errorf("a configuration error after the write was handed over: %s, want %s", got, unknownType)
	}
	if got := typeOf(&argError{message: "bad"}, errContext{method: "place_order", write: true, writeSent: true}); got != unknownType {
		t.Errorf("a ValueError after the write was handed over: %s, want %s", got, unknownType)
	}
	other := errors.New("something else")
	if got := typeOf(other, errContext{method: "place_order", write: true}); got != unknownType {
		t.Errorf("an unknown error on a write: %s", got)
	}
	if got := typeOf(other, errContext{method: "profile"}); got != networkType {
		t.Errorf("an unknown error on a read: %s", got)
	}
	wrapped := fmt.Errorf("pricing: %w", greeks.ErrInvalidInput)
	if got := typeOf(wrapped, errContext{method: "profile"}); got != "ValueError" {
		t.Errorf("a helper's invalid input: %s, want ValueError", got)
	}
	if got := typeOf(&panicked{value: 1}, errContext{method: "cancel_order", write: true, writeSent: true}); got != unknownType {
		t.Errorf("a panic: %s", got)
	}
	unknown := &tradesmart.OrderStatusUnknownError{Body: "not json " + testNonce}
	out := errorObject(unknown, errContext{method: "place_order", write: true}, newMasker(testNonce))
	if raw, _ := out.values["raw"].(string); raw != "not json ***" {
		t.Errorf("an unknown outcome's body that is not JSON: raw %q, want the masked text", raw)
	}
}

// A *PriceBandError is an *OrderRejectedError of the contract: the driver reports it as OrderRejectedError (a
// definite refusal), never as an unknown outcome, with the wire fields of the refusal.
func TestAPriceBandErrorIsReportedAsOrderRejectedError(t *testing.T) {
	status := 200
	band := &tradesmart.PriceBandError{OrderRejectedError: tradesmart.OrderRejectedError{
		APIError: tradesmart.APIError{Endpoint: "PlaceOrder", HTTPStatus: &status,
			Emsg: "17070: The Price is out of the current LPP range."}}}
	for name, err := range map[string]error{"direct": band, "wrapped": fmt.Errorf("slice 2: %w", band)} {
		got, ok := contractType(err)
		if !ok || got != "OrderRejectedError" {
			t.Errorf("%s: contractType = %q, %v, want OrderRejectedError", name, got, ok)
		}
		out := errorObject(err, errContext{method: "place_order", write: true, writeSent: true}, newMasker())
		if typ, _ := out.values["type"].(string); typ != "OrderRejectedError" {
			t.Errorf("%s: reply type %q, want OrderRejectedError", name, typ)
		}
		if emsg, _ := out.values["emsg"].(string); emsg != band.Emsg {
			t.Errorf("%s: reply emsg %q, want %q", name, emsg, band.Emsg)
		}
	}
}

func TestFallbackReplyIsAnErrorReply(t *testing.T) {
	for _, write := range []bool{true, false} {
		m := decodeLine(t, fallbackReply("42", write)+"\n")
		e, _ := m["error"].(map[string]any)
		want := map[bool]string{true: unknownType, false: networkType}[write]
		if m["id"].(json.Number).String() != "42" || e == nil || e["type"] != want || hasKey(m, "result") {
			t.Errorf("fallback (write %v) = %v", write, m)
		}
	}
}

func TestMaskingWriterMasksASecretPairInsideAQuotedLogValue(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(NewMaskingWriter(&out), nil))
	logger.Info("body", "payload", `{"susertoken":"tok-abc-123","jkey":"k-456"}`)
	if got := out.String(); strings.Contains(got, "tok-abc-123") || strings.Contains(got, "k-456") {
		t.Errorf("log %q shows a secret", got)
	}
}

// ---- the sliced result's wire bodies ----

func placeEntry(id string) tradesmart.WireEntry {
	return tradesmart.WireEntry{Endpoint: "PlaceOrder", Status: 200,
		Body: []byte(`{"request_time":"10:00:00 01-01-2026","stat":"Ok","norenordno":"` + id + `"}`)}
}

func TestSlicedObjectNeedsExactlyOneBodyPerSliceOfACompleteResult(t *testing.T) {
	complete := &tradesmart.SlicedOrderResult{RequestedQuantity: 3600, SliceQuantities: []int64{1800, 1800},
		OrderIDs: []string{"1", "2"}, PlacedQuantity: 3600, Complete: true}
	if _, err := slicedObject(complete, []tradesmart.WireEntry{placeEntry("1"), placeEntry("2")}, newMasker(), false); err != nil {
		t.Errorf("a complete result with its two bodies: %v", err)
	}
	for name, seen := range map[string][]tradesmart.WireEntry{
		"one body too many": {placeEntry("1"), placeEntry("2"), placeEntry("3")},
		"one body missing":  {placeEntry("1")},
	} {
		var unrep *unreplyable
		if _, err := slicedObject(complete, seen, newMasker(), false); !errors.As(err, &unrep) {
			t.Errorf("a complete result with %s: %v, want an unknown outcome", name, err)
		}
	}
	rejected := &tradesmart.SlicedOrderResult{RequestedQuantity: 3600, SliceQuantities: []int64{1800, 1800},
		OrderIDs: []string{"1"}, PlacedQuantity: 1800, UnsentQuantity: 1800,
		Error: &tradesmart.OrderRejectedError{}}
	for name, seen := range map[string][]tradesmart.WireEntry{
		"the failed slice's body":                              {placeEntry("1"), placeEntry("x")},
		"no body of the failed slice (refused before sending)": {placeEntry("1")},
	} {
		if _, err := slicedObject(rejected, seen, newMasker(), false); err != nil {
			t.Errorf("an incomplete result with %s: %v", name, err)
		}
	}
	if _, err := slicedObject(rejected, []tradesmart.WireEntry{placeEntry("1"), placeEntry("x"), placeEntry("y")},
		newMasker(), false); err == nil {
		t.Error("an incomplete result with two bodies beyond its slices: no error")
	}
	partial := &tradesmart.SlicedOrderResult{RequestedQuantity: 3600, SliceQuantities: []int64{1800, 1800},
		OrderIDs: []string{"1"}, PlacedQuantity: 1800, UnsentQuantity: 1800}
	if _, err := slicedObject(partial, []tradesmart.WireEntry{placeEntry("1"), placeEntry("x")}, newMasker(), true); err != nil {
		t.Errorf("a partial result with the unknown slice's body: %v", err)
	}
}

// armAfterFirstPlace is the driver's tap for client, arming drill on the broker's PlaceOrder once the first
// PlaceOrder response was recorded: the first slice is placed, the second meets the drill.
func armAfterFirstPlace(t *testing.T, broker *tradesmarttest.OfflineBroker, client *tradesmart.TradeSmart, drill tradesmarttest.Drill) {
	t.Helper()
	tap := Tap(client)
	record := tap.OnResponse
	armed := false
	tap.OnResponse = func(e tradesmart.WireEntry) {
		record(e)
		if e.Endpoint == "PlaceOrder" && !armed {
			armed = true
			if err := broker.FailNext("PlaceOrder", drill); err != nil {
				t.Error(err)
			}
		}
	}
	if err := tradesmart.TapResponses(client, tap); err != nil {
		t.Fatal(err)
	}
}

func TestServeASliceWithAnUnknownOutcomeAfterAPlacedOneKeepsThePlacedSlicesBody(t *testing.T) {
	for name, drill := range map[string]tradesmarttest.Drill{
		"no reply":   tradesmarttest.DrillTimeoutAfterSend(),
		"a bad body": tradesmarttest.DrillBadBody(),
	} {
		t.Run(name, func(t *testing.T) {
			broker := newBroker(t)
			client := brokerClient(t, broker, func(c *tradesmart.ClientConfig) { c.ReadTimeout = 300 * time.Millisecond })
			armAfterFirstPlace(t, broker, client, drill)
			s := start(t, client)
			var e map[string]any
			// GetSecurityInfo, the placed slice, the slice with the unknown outcome; the third is never sent.
			one(t, broker, 3, "place_sliced_order", func() {
				e = errorOf(t, "place_sliced_order", s.call("place_sliced_order",
					with(slicedArgs, map[string]any{"quantity": 5400})))
			})
			if e["type"] != unknownType {
				t.Fatalf("type %v (%v), want %s", e["type"], e["message"], unknownType)
			}
			partial, _ := e["sliced_result"].(map[string]any)
			if partial == nil {
				t.Fatalf("no sliced_result: %v", e)
			}
			ids, _ := partial["order_ids"].([]any)
			entries, _ := partial["slices"].([]any)
			if len(ids) != 1 || len(entries) != 1 || partial["complete"] != false || partial["error"] != nil {
				t.Fatalf("partial %v: want one placed slice with its body, incomplete, no error of its own", partial)
			}
			slice := entries[0].(map[string]any)
			raw, _ := slice["raw"].(map[string]any)
			if slice["order_id"] != ids[0] || raw == nil || raw["norenordno"] != ids[0] {
				t.Errorf("slice %v, want order id %v and its own wire body", slice, ids[0])
			}
			if n, _ := partial["placed_quantity"].(json.Number); n.String() != "1800" {
				t.Errorf("placed_quantity %v", partial["placed_quantity"])
			}
		})
	}
}

func TestServeARequestMarkedStateChangingIsAWrite(t *testing.T) {
	broker := newBroker(t)
	client := brokerClient(t, broker, nil)
	armed := panicTap(t, client, "the tap broke")
	s := start(t, client)
	args := map[string]any{"endpoint": "UserDetails", "payload": map[string]any{}, "state_changing": true}
	*armed = true
	one(t, broker, 1, "request, state-changing", func() {
		if e := errorOf(t, "request", s.call("request", args)); e["type"] != unknownType {
			t.Errorf("a state-changing request whose outcome is unclear: type %v, want %s", e["type"], unknownType)
		}
	})
	*armed = true
	read := with(args, map[string]any{"state_changing": false})
	if e := errorOf(t, "request", s.call("request", read)); e["type"] != networkType {
		t.Errorf("a read request whose outcome is unclear: type %v, want %s", e["type"], networkType)
	}
	checkOneOf(t, "request", s.call("request", args)) // the driver goes on
	checkStdoutIsTheProtocol(t, s.stdout.String())
}

// modelsJSONPath is specifications/models.json in the first folder above the package folder that holds
// specifications/conformance/: ../../../../specifications in the monorepo, ../../../specifications in the
// public repository, where the module is the repository root.
func modelsJSONPath(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	for {
		info, err := os.Stat(filepath.Join(dir, "specifications", "conformance"))
		if err == nil && info.IsDir() {
			return filepath.Join(dir, "specifications", "models.json")
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no specifications/conformance folder above the package folder")
		}
		dir = parent
	}
}
