//go:build livedriver

// Package protocol is the Go live-order driver's protocol loop (specifications/live-driver.md, protocol 2):
// JSON lines in, JSON lines out, exactly one SDK call per request. The live-order harness starts the driver
// (tests/livedriver) as a child process to make the matrix's state-changing calls with this SDK; every gate
// stays in the harness. The driver never holds or re-implements a gate, never sends a call it was not asked
// for, never sends two calls for one request, never retries, batches or looks an order up after an
// ambiguous reply. An unclear outcome of a state-changing call is OrderStatusUnknownError, never a guess.
//
// Stdout is the protocol: Serve's one writer (writeLine) writes the handshake and one reply per request, and
// nothing else. Logs go to the logger the caller gives (the driver's masked stderr).
package protocol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// Exit statuses of the driver.
const (
	// ExitOK: stdin ended.
	ExitOK = 0
	// ExitViolation: a protocol violation (no reply was written for it), or the protocol stream closed.
	ExitViolation = 1
	// ExitRefused: the driver refused to start (nothing was written to stdout).
	ExitRefused = 2
)

const (
	// SDKName is the SDK's name in the handshake.
	SDKName = "go"
	// Version is the protocol version (2 added the OCO calls).
	Version = 2
	// maxLine is the longest request line read, in bytes; a longer one is a violation.
	maxLine = 1_000_000
)

// Hello is the handshake (live-driver.md, "Handshake").
type Hello struct {
	SDK, Version, Environment, ClientID, Run string
	Protocol                                 int
}

// NewHello is this SDK's handshake: "go", the SDK's version, protocol 2, for a client built for environment
// ("uat", "production") that holds clientID, with the harness's nonce run.
func NewHello(environment, clientID, run string) Hello {
	return Hello{SDK: SDKName, Version: tradesmart.Version, Environment: environment, ClientID: clientID, Run: run,
		Protocol: Version}
}

func (h Hello) line() (string, error) {
	return writeJSON(newObject().set("hello", newObject().set("sdk", h.SDK).set("version", h.Version).
		set("environment", h.Environment).set("client_id", h.ClientID).set("run", h.Run).
		set("protocol", int64(h.Protocol))))
}

// ---- the wire tap ----

// recorder keeps what the client's wire tap saw: the responses of the current request, and how many requests
// (and state-changing ones) were handed over.
type recorder struct {
	mu      sync.Mutex
	entries []tradesmart.WireEntry
	sends   atomic.Int64
	writes  atomic.Int64
}

func (r *recorder) onSend(_ string, stateChanging bool) {
	r.sends.Add(1)
	if stateChanging {
		r.writes.Add(1)
	}
}

func (r *recorder) onResponse(e tradesmart.WireEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, e)
}

func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = nil
}

func (r *recorder) seen() []tradesmart.WireEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tradesmart.WireEntry(nil), r.entries...)
}

// recorders holds the recorder of each client Tap was called for.
var recorders sync.Map

// Tap returns the wire tap whose records Serve reads for client: pass it to tradesmart.TapResponses before
// Serve. Calling it again for the same client replaces the recorder Serve reads (the earlier tap's records are
// then never seen, so every write is an unknown outcome).
func Tap(client *tradesmart.TradeSmart) tradesmart.WireTap {
	rec := &recorder{}
	recorders.Store(client, rec)
	return tradesmart.WireTap{OnSend: rec.onSend, OnResponse: rec.onResponse}
}

// ---- the loop ----

// Serve serves the protocol for client: it writes the handshake, then answers one request at a time, each
// before the next is read, with exactly one SDK call on a fresh context.Background() (no deadline of the
// driver's own: the SDK's timeouts apply). It returns ExitOK when in ends, ExitViolation on a protocol
// violation (a line that is not one JSON object, a request without an integer id or a method, args that are
// not an object, an unknown method, a last line without its newline, input that is not UTF-8, a line over
// 1,000,000 bytes: that line gets no reply and no call) or when out fails, and ExitViolation at once, writing
// nothing, for a client without the driver's tap (Tap and tradesmart.TapResponses).
func Serve(in io.Reader, out io.Writer, client *tradesmart.TradeSmart, hello Hello, logger *slog.Logger) int {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	value, tapped := recorders.Load(client)
	if client == nil || !tapped {
		logger.Error("driver: the client has no driver tap (protocol.Tap with tradesmart.TapResponses)")
		return ExitViolation
	}
	rec := value.(*recorder)
	m := newMasker(hello.Run, hello.ClientID)
	if token := client.AccessToken(); token != nil {
		m.add(token.Value().Reveal())
	}
	helloLine, err := hello.line()
	if err != nil || !writeLine(out, helloLine) {
		logger.Error("driver: the protocol stream is closed")
		return ExitViolation
	}
	reader := bufio.NewReaderSize(in, 64*1024)
	for {
		line, err := readLine(reader)
		if errors.Is(err, io.EOF) {
			return ExitOK
		}
		if err != nil {
			logger.Error("driver: protocol violation: " + err.Error())
			return ExitViolation
		}
		req, err := parseRequest(line)
		if err != nil {
			logger.Error("driver: protocol violation: " + m.mask(err.Error()))
			return ExitViolation
		}
		if !writeLine(out, replyLine(req, client, rec, m, logger)) {
			logger.Error("driver: the protocol stream is closed")
			return ExitViolation
		}
	}
}

// writeLine is the driver's one writer of the protocol stream: the line and its newline in one write.
func writeLine(out io.Writer, line string) bool {
	_, err := io.WriteString(out, line+"\n")
	return err == nil
}

// readLine reads one line without its newline; io.EOF at the end of the input, any other error a violation.
func readLine(r *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxLine+1 {
			return nil, errors.New("a line longer than 1000000 bytes")
		}
		switch {
		case err == nil:
			line = line[:len(line)-1]
			if !utf8.Valid(line) {
				return nil, errors.New("input that is not UTF-8 text")
			}
			return line, nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			if len(line) == 0 {
				return nil, io.EOF
			}
			return nil, errors.New("the last line has no newline")
		default:
			return nil, errors.New("stdin could not be read")
		}
	}
}

// request is one parsed request.
type request struct {
	id     int64
	method string
	args   *object
	call   call
	// write: a state-changing call (its unknown outcome is OrderStatusUnknownError, never NetworkError).
	write bool
}

func parseRequest(line []byte) (request, error) {
	value, err := parseJSON(line)
	if err != nil {
		return request{}, errors.New("a line that is not one JSON value")
	}
	msg, ok := value.(*object)
	if !ok {
		return request{}, errors.New("a line that is not a JSON object")
	}
	idValue, _ := msg.get("id")
	number, ok := idValue.(json.Number)
	if !ok || !integerRE.MatchString(string(number)) {
		return request{}, errors.New("a request without an integer id")
	}
	id, err := strconv.ParseInt(string(number), 10, 64)
	if err != nil {
		return request{}, errors.New("a request whose id is not a 64-bit integer")
	}
	methodValue, _ := msg.get("method")
	method, ok := methodValue.(string)
	if !ok || method == "" {
		return request{}, errors.New("a request without a method")
	}
	argsValue, _ := msg.get("args")
	argsObject, isObject := argsValue.(*object)
	if argsValue != nil && !isObject {
		return request{}, errors.New("args is not an object")
	}
	c, known := calls[method]
	if !known {
		if len(method) > 40 {
			method = method[:40] + "..."
		}
		return request{}, errors.New("unknown method " + strconv.Quote(method))
	}
	write := c.kind != kindRead
	if method == "request" && argsObject != nil {
		if flag, _ := argsObject.get("state_changing"); flag == true {
			write = true
		}
	}
	return request{id: id, method: method, args: argsObject, call: c, write: write}, nil
}

// replyLine is the reply to one request; a reply that cannot be built is the fixed fallback (never a success).
func replyLine(req request, client *tradesmart.TradeSmart, rec *recorder, m *masker, logger *slog.Logger) (line string) {
	defer func() {
		if p := recover(); p != nil {
			logger.Error("driver: the reply could not be built", "method", req.method, "panic", m.mask(panicText(p)))
			line = fallbackReply(idText(req.id), req.write)
		}
	}()
	text, err := writeJSON(answer(req, client, rec, m, logger))
	if err != nil {
		logger.Error("driver: the reply could not be written", "method", req.method, "error", m.mask(err.Error()))
		return fallbackReply(idText(req.id), req.write)
	}
	return text
}

// answer makes the one SDK call of req and builds its reply.
func answer(req request, client *tradesmart.TradeSmart, rec *recorder, m *masker, logger *slog.Logger) *object {
	rec.reset()
	sends, writes := rec.sends.Load(), rec.writes.Load()
	value, err := invoke(req, client)
	reply := newObject().set("id", req.id)
	if err == nil {
		err = success(req, value, rec, writes, m, reply)
		if err == nil {
			return reply
		}
		reply = newObject().set("id", req.id)
	}
	if _, named := contractType(err); !named && !isValueError(err) {
		var pan *panicked
		if errors.As(err, &pan) {
			logger.Error("driver: unexpected panic", "method", req.method, "panic", m.mask(panicText(pan.value)))
		} else {
			logger.Error("driver: unexpected error", "method", req.method, "type", typeName(err),
				"error", m.mask(err.Error()))
		}
	}
	c := errContext{
		method: req.method, write: req.write,
		sentAny: rec.sends.Load() != sends, writeSent: rec.writes.Load() != writes,
		partial: func(r *tradesmart.SlicedOrderResult) (*object, error) { return slicedObject(r, rec.seen(), m, true) },
	}
	return reply.set("error", errorObject(err, c, m))
}

// invoke runs the request's one SDK call; a panic in it is an error (never a crash of the driver).
func invoke(req request, client *tradesmart.TradeSmart) (value any, err error) {
	defer func() {
		if p := recover(); p != nil {
			value, err = nil, &panicked{value: p}
		}
	}()
	return req.call.run(context.Background(), client, newArgs(req.args))
}

// success fills reply with a returned call's result; an error when it is not one the driver can report.
func success(req request, value any, rec *recorder, writesBefore int64, m *masker, reply *object) error {
	switch req.call.kind {
	case kindWrite:
		// A success is reported only with the wire body of its one request: the harness acts on the body.
		id, _ := value.(string)
		seen := rec.seen()
		if id == "" || len(seen) != 1 || seen[0].Endpoint != req.call.endpoint || rec.writes.Load()-writesBefore != 1 {
			return &unreplyable{message: "the SDK answered " + req.method +
				" but its wire body was not seen exactly once; the outcome is unknown"}
		}
		raw, err := wireBody(seen[0].Body)
		if err != nil {
			return &unreplyable{message: req.method + ": " + err.Error()}
		}
		reply.set("result", id).set("raw", raw).set("http_status", int64(seen[0].Status))
	case kindSliced:
		result, ok := value.(*tradesmart.SlicedOrderResult)
		if !ok || result == nil {
			return &unreplyable{message: "the SDK answered place_sliced_order without a result"}
		}
		sliced, err := slicedObject(result, rec.seen(), m, false)
		if err != nil {
			return err
		}
		reply.set("result", sliced)
	default:
		encoded, err := encodeResult(value)
		if err != nil {
			return &unreplyable{message: req.method + ": " + err.Error()}
		}
		reply.set("result", encoded)
	}
	return nil
}

// slicedObject is a sliced result with the wire body of every placed slice, in order, one per order id.
// partial marks the partial result of an unknown outcome (an error reply), not a returned result.
func slicedObject(r *tradesmart.SlicedOrderResult, seen []tradesmart.WireEntry, m *masker, partial bool) (*object, error) {
	var placed []tradesmart.WireEntry
	for _, e := range seen {
		if e.Endpoint == "PlaceOrder" {
			placed = append(placed, e)
		}
	}
	// One body per placed slice. One more only for the slice that stopped the run: the definite failure of an
	// incomplete result (its body, when it got one), or the unknown slice of a partial result. A complete result has
	// exactly one body per slice.
	extra := len(placed) - len(r.OrderIDs)
	if extra < 0 || extra > 1 || (extra == 1 && !partial && r.Error == nil) {
		return nil, &unreplyable{message: "the wire bodies of the placed slices were not seen; the outcome is unknown"}
	}
	slices := make([]any, len(r.OrderIDs))
	ids := make([]any, len(r.OrderIDs))
	for i, id := range r.OrderIDs {
		raw, err := wireBody(placed[i].Body)
		if err != nil {
			return nil, &unreplyable{message: "a slice's " + err.Error()}
		}
		ids[i] = id
		slices[i] = newObject().set("order_id", id).set("raw", raw).set("http_status", int64(placed[i].Status))
	}
	quantities := make([]any, len(r.SliceQuantities))
	for i, q := range r.SliceQuantities {
		quantities[i] = q
	}
	var sliceError any
	if r.Error != nil {
		// The failing slice's own error, as the SDK classified it (one PlaceOrder: never a partial result).
		sliceError = errorObject(r.Error, errContext{method: "place_order", write: true, sentAny: true}, m)
	}
	return newObject().set("requested_quantity", r.RequestedQuantity).set("slice_quantities", quantities).
		set("order_ids", ids).set("placed_quantity", r.PlacedQuantity).set("unsent_quantity", r.UnsentQuantity).
		set("complete", r.Complete).set("error", sliceError).set("slices", slices), nil
}

// panicText is a recovered panic value as text (for the masked log only, never a reply).
func panicText(p any) string { return fmt.Sprint(p) }

// typeName is the Go type of an error (for the log).
func typeName(err error) string { return fmt.Sprintf("%T", err) }

// ---- the methods ----

// kind says how a method's reply is built.
type kind int

const (
	// kindWrite: a state-changing call that returns an id; the reply carries its wire body.
	kindWrite kind = iota
	// kindSliced: place_sliced_order; the result carries one wire body per placed slice.
	kindSliced
	// kindRead: a read; the result as returned.
	kindRead
)

// call is one protocol method: how its reply is built, the endpoint of a write, and its one SDK call.
type call struct {
	kind     kind
	endpoint string
	run      func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error)
}

// then makes the SDK call f once every argument is converted and none is left over; otherwise it calls
// nothing.
func then[T any](a *args, f func() (T, error)) (any, error) {
	if err := a.finish(); err != nil {
		return nil, err
	}
	return f()
}

func write(endpoint string, run func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error)) call {
	return call{kind: kindWrite, endpoint: endpoint, run: run}
}

func read(run func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error)) call {
	return call{kind: kindRead, run: run}
}

// calls are the protocol methods by their contract (snake_case) names: exactly one SDK call each, made by
// then after every argument was converted (and an unknown one refused).
var calls = map[string]call{
	"place_order": write("PlaceOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		p := placeOrderParams(a)
		return then(a, func() (string, error) { return c.PlaceOrder(ctx, p) })
	}),
	"place_sliced_order": {kind: kindSliced, endpoint: "PlaceOrder", run: func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		p := placeSlicedOrderParams(a)
		return then(a, func() (*tradesmart.SlicedOrderResult, error) { return c.PlaceSlicedOrder(ctx, p) })
	}},
	"modify_order": write("ModifyOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id, p := a.required("order_id"), modifyOrderParams(a)
		return then(a, func() (string, error) { return c.ModifyOrder(ctx, id, p) })
	}),
	"cancel_order": write("CancelOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id := a.required("order_id")
		return then(a, func() (string, error) { return c.CancelOrder(ctx, id) })
	}),
	"exit_order": write("ExitSNOOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id, product := a.required("order_id"), tradesmart.ParseProduct(a.required("product"))
		return then(a, func() (string, error) { return c.ExitOrder(ctx, id, product) })
	}),
	"place_gtt": write("PlaceGTTOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		p := placeGttParams(a)
		return then(a, func() (string, error) { return c.PlaceGtt(ctx, p) })
	}),
	"modify_gtt": write("ModifyGTTOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id, p := a.required("alert_id"), tradesmart.ModifyGttParams(placeGttParams(a))
		return then(a, func() (string, error) { return c.ModifyGtt(ctx, id, p) })
	}),
	"cancel_gtt": write("CancelGTTOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id := a.required("alert_id")
		return then(a, func() (string, error) { return c.CancelGtt(ctx, id) })
	}),
	"place_oco": write("PlaceOCOOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		p := placeOcoParams(a)
		return then(a, func() (string, error) { return c.PlaceOco(ctx, p) })
	}),
	"modify_oco": write("ModifyOCOOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id, p := a.required("alert_id"), tradesmart.ModifyOcoParams(placeOcoParams(a))
		return then(a, func() (string, error) { return c.ModifyOco(ctx, id, p) })
	}),
	"cancel_oco": write("CancelOCOOrder", func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id := a.required("alert_id")
		return then(a, func() (string, error) { return c.CancelOco(ctx, id) })
	}),
	"profile": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() (*tradesmart.UserDetails, error) { return c.Profile(ctx) })
	}),
	"margins": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() (*tradesmart.Limits, error) { return c.Margins(ctx) })
	}),
	"positions": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() ([]tradesmart.Position, error) { return c.Positions(ctx) })
	}),
	"holdings": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		opts := &tradesmart.HoldingsOptions{Product: a.product("product")}
		return then(a, func() ([]tradesmart.Holding, error) { return c.Holdings(ctx, opts) })
	}),
	"orders": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() ([]tradesmart.Order, error) { return c.Orders(ctx) })
	}),
	"order_history": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		id := a.required("order_id")
		return then(a, func() ([]tradesmart.OrderHistoryEntry, error) { return c.OrderHistory(ctx, id) })
	}),
	"trades": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() ([]tradesmart.Trade, error) { return c.Trades(ctx) })
	}),
	"order_margin": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		p := tradesmart.OrderMarginParams{
			Exchange: a.exchange("exchange"), Tradingsymbol: a.text("tradingsymbol"), Quantity: a.whole("quantity"),
			Price: a.price("price"), Product: a.product("product"), TransactionType: a.side("transaction_type"),
			OrderType: a.orderType("order_type"), TriggerPrice: a.price("trigger_price"),
			BookLossPrice: a.price("book_loss_price"), OrderID: a.text("order_id"), SnoNumber: a.text("sno_number"),
		}
		return then(a, func() (*tradesmart.OrderMargin, error) { return c.OrderMargin(ctx, p) })
	}),
	"pending_gtts": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() ([]tradesmart.Gtt, error) { return c.PendingGtts(ctx) })
	}),
	"triggered_gtts": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() ([]tradesmart.TriggeredGtt, error) { return c.TriggeredGtts(ctx) })
	}),
	"gtt_alert_types": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		return then(a, func() ([]string, error) { return c.GttAlertTypes(ctx) })
	}),
	"search_instruments": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		text := a.required("text")
		return then(a, func() ([]tradesmart.ScripMatch, error) { return c.SearchInstruments(ctx, text) })
	}),
	"quote": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange, token := a.requiredExchange("exchange"), a.required("token")
		return then(a, func() (*tradesmart.Quote, error) { return c.Quote(ctx, exchange, token) })
	}),
	"security_info": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange, token := a.requiredExchange("exchange"), a.required("token")
		return then(a, func() (*tradesmart.SecurityInfo, error) { return c.SecurityInfo(ctx, exchange, token) })
	}),
	"option_chain": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange, symbol := a.requiredExchange("exchange"), a.required("tradingsymbol")
		strike, count := a.requiredPrice("strike_price"), a.count("count", true)
		return then(a, func() ([]tradesmart.OptionContract, error) {
			return c.OptionChain(ctx, exchange, symbol, strike, count)
		})
	}),
	"historical_data": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange, token := a.requiredExchange("exchange"), a.required("token")
		opts := &tradesmart.HistoricalDataOptions{From: a.timeInput("from_date", false),
			To: a.timeInput("to_date", false), Interval: a.interval("interval")}
		return then(a, func() ([]tradesmart.Candle, error) { return c.HistoricalData(ctx, exchange, token, opts) })
	}),
	"daily_history": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange, symbol := a.requiredExchange("exchange"), a.required("tradingsymbol")
		from, to := a.timeInput("from_date", true), a.timeInput("to_date", true)
		return then(a, func() ([]tradesmart.DailyCandle, error) { return c.DailyHistory(ctx, exchange, symbol, from, to) })
	}),
	"instruments": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange := a.requiredExchange("exchange")
		return then(a, func() ([]map[string]string, error) { return c.Instruments(ctx, exchange, nil) })
	}),
	"download_instruments": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		exchange := a.requiredExchange("exchange")
		opts := &tradesmart.DownloadInstrumentsOptions{DestDir: a.text("dest_dir"), Force: a.flag("force")}
		return then(a, func() (string, error) { return c.DownloadInstruments(ctx, exchange, opts) })
	}),
	"request": read(func(ctx context.Context, c *tradesmart.TradeSmart, a *args) (any, error) {
		endpoint, payload := a.required("endpoint"), a.payload("payload")
		opts := &tradesmart.RequestOptions{StateChanging: a.requiredFlag("state_changing"), ExpectList: a.expectList()}
		return then(a, func() (any, error) { return c.Request(ctx, endpoint, payload, opts) })
	}),
}

func placeOrderParams(a *args) tradesmart.PlaceOrderParams {
	return tradesmart.PlaceOrderParams{
		Exchange: a.exchange("exchange"), Tradingsymbol: a.text("tradingsymbol"), Quantity: a.whole("quantity"),
		TransactionType: a.side("transaction_type"), Product: a.product("product"), OrderType: a.orderType("order_type"),
		Price: a.price("price"), TriggerPrice: a.price("trigger_price"), Validity: a.validity("validity"),
		DisclosedQuantity: a.optionalWhole("disclosed_quantity"), Amo: a.flag("amo"), Tag: a.text("tag"),
		BookLossPrice: a.price("book_loss_price"), BookProfitPrice: a.price("book_profit_price"),
		TrailPrice: a.price("trail_price"), MarketProtection: a.price("market_protection"),
		AlgoID: a.optionalText("algo_id"),
	}
}

func placeSlicedOrderParams(a *args) tradesmart.PlaceSlicedOrderParams {
	o := placeOrderParams(a)
	return tradesmart.PlaceSlicedOrderParams{
		Exchange: o.Exchange, Tradingsymbol: o.Tradingsymbol, Quantity: o.Quantity, TransactionType: o.TransactionType,
		Product: o.Product, OrderType: o.OrderType, Price: o.Price, TriggerPrice: o.TriggerPrice, Validity: o.Validity,
		DisclosedQuantity: o.DisclosedQuantity, Amo: o.Amo, Tag: o.Tag, BookLossPrice: o.BookLossPrice,
		BookProfitPrice: o.BookProfitPrice, TrailPrice: o.TrailPrice, MarketProtection: o.MarketProtection,
		AlgoID: o.AlgoID, MaxSliceQuantity: a.optionalWhole("max_slice_quantity"), MaxSlices: a.count("max_slices", false),
	}
}

func modifyOrderParams(a *args) tradesmart.ModifyOrderParams {
	return tradesmart.ModifyOrderParams{
		Exchange: a.exchange("exchange"), Tradingsymbol: a.text("tradingsymbol"), Quantity: a.whole("quantity"),
		Price: a.price("price"), OrderType: a.orderType("order_type"), Product: a.product("product"),
		TriggerPrice: a.price("trigger_price"), Validity: a.validity("validity"), Tag: a.text("tag"),
		BookLossPrice: a.price("book_loss_price"), BookProfitPrice: a.price("book_profit_price"),
		TrailPrice: a.price("trail_price"), AlgoID: a.optionalText("algo_id"),
	}
}

func placeGttParams(a *args) tradesmart.PlaceGttParams {
	return tradesmart.PlaceGttParams{
		Exchange: a.exchange("exchange"), Tradingsymbol: a.text("tradingsymbol"), AlertType: a.alertType("alert_type"),
		TriggerValue: a.price("trigger_value"), Quantity: a.whole("quantity"),
		TransactionType: a.side("transaction_type"), Product: a.product("product"), OrderType: a.orderType("order_type"),
		Tag: a.text("tag"), Price: a.price("price"), TriggerPrice: a.price("trigger_price"),
		Validity: a.validity("validity"), AlertValidity: a.gttValidity("alert_validity"),
		DisclosedQuantity: a.optionalWhole("disclosed_quantity"),
	}
}

func placeOcoParams(a *args) tradesmart.PlaceOcoParams {
	return tradesmart.PlaceOcoParams{
		Exchange: a.exchange("exchange"), Tradingsymbol: a.text("tradingsymbol"),
		TransactionType: a.side("transaction_type"), Quantity: a.whole("quantity"), Product: a.product("product"),
		StopLoss: a.leg("stop_loss"), Target: a.leg("target"), Tag: a.text("tag"), Validity: a.validity("validity"),
		AlertValidity: a.gttValidity("alert_validity"),
	}
}
