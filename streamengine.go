package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// The stream engine behind TradeSmartStream, one per stream (contract sections 9.1 to 9.6): connect and the
// connect acknowledgement, the auth timeout, heartbeat and liveness, reconnect with back-off and replay,
// snapshots, the subscription limit and the state machine.
//
// Everything the engine reports goes to one sink as streamEvents in one total order: messages in arrival
// order, each state change once, and the end last. The sink is called with the engine's lock held, from the
// reader goroutine for messages and from whichever goroutine changes the state; it must only hand the event
// on and return (contract section 9.7: the reader is never blocked by user code), and must not call the
// engine. A sink that panics is logged at ERROR and ignored.
//
// Goroutines: one reader per connection (it only parses, updates snapshots and calls the sink) and one
// supervisor for the stream's life after the first connect (it writes every frame of the connection,
// heartbeats included, watches liveness and reconnects). No lock is held across network I/O: subscriptions
// queue their frames under the lock and the supervisor writes them. close ends both and waits for them.
// Never logs a frame or the token (contract section 13).

// subKind is what a subscription is for (contract section 9.2).
type subKind int

const (
	// subTouchline is touchline (t / u); it takes instrument keys.
	subTouchline subKind = iota + 1
	// subDepth is depth (d / ud); it takes instrument keys.
	subDepth
	// subOrders is order updates (o / uo).
	subOrders
	// subPositions is position updates (p / up).
	subPositions
)

// streamEventKind is the kind of a streamEvent.
type streamEventKind int

const (
	// eventMessage is a message the server sent (never an ak or hk, which are consumed).
	eventMessage streamEventKind = iota + 1
	// eventState is a state change, reported once per transition.
	eventState
	// eventEnded is the end of the stream, after CLOSED: err is the terminal error, or nil after close
	// (and after a failed initial connect, whose error connect returns).
	eventEnded
)

// streamEvent is one event the engine reports to its sink.
type streamEvent struct {
	kind  streamEventKind
	msg   StreamMessage
	wire  *RawObject // the message's JSON object, nil when the frame was not one
	state StreamState
	err   error
}

// streamCredentials says who connects: the client id (uid and actid of the connect frame), the token sent,
// and the AccessToken whose expiry is checked before connecting and before each reconnect (nil for a plain
// token, never checked).
type streamCredentials struct {
	clientID string
	token    Secret
	access   *AccessToken
}

// streamClosedSignal is returned inside the engine when the stream started closing during a wait; it never
// leaves the engine.
type streamClosedSignal struct{}

func (streamClosedSignal) Error() string { return "stream closed" }

func isStreamClosed(err error) bool {
	var signal streamClosedSignal
	return errors.As(err, &signal)
}

// closedStreamMessage is the refusal of every call on a closed stream (a stream is single-use).
const closedStreamMessage = "stream is closed; create a new stream"

// wsConn is one WebSocket connection of the stream.
type wsConn struct {
	ws *websocket.Conn
	// ctx is the connection's own context: the reader reads with it, writes derive from it, and cancelling it
	// drops the connection.
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}    // closed when the reader ends
	ack    chan *ConnectAck // the first ak
	wake   chan struct{}    // the outbox has frames
	opened time.Time
	last   atomic.Int64 // time of the last frame, as nanoseconds since opened
	normal atomic.Bool  // the server sent a close frame with the code 1000, a normal close
	outbox [][]byte     // frames for the supervisor to write; guarded by the engine's lock
}

func newWSConn(ctx context.Context, ws *websocket.Conn) *wsConn {
	cctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &wsConn{ws: ws, ctx: cctx, cancel: cancel, done: make(chan struct{}), ack: make(chan *ConnectAck, 1),
		wake: make(chan struct{}, 1), opened: time.Now()}
}

// markFrame records that a frame arrived now.
func (c *wsConn) markFrame() { c.last.Store(int64(time.Since(c.opened))) }

// idle is the time since the last frame.
func (c *wsConn) idle() time.Duration { return time.Since(c.opened) - time.Duration(c.last.Load()) }

// signal tells the supervisor the outbox has frames.
func (c *wsConn) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

// ended reports whether the reader has ended (the connection is lost).
func (c *wsConn) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// streamEngine is the engine of one stream; see the comment at the top of this file.
type streamEngine struct {
	creds     streamCredentials
	cfg       ClientConfig
	log       sdkLog
	pc        *parseContext
	dialer    dialer
	sink      func(streamEvent)
	header    http.Header
	machine   *stateMachine
	snapshots *snapshotStore
	// jitter returns a uniform value in [0, n): the U of the reconnect delay (a test seam).
	jitter func(n int64) int64

	stop       context.Context // cancelled when the stream starts closing
	cancelStop context.CancelFunc
	done       chan struct{} // closed once the end is reported
	wg         sync.WaitGroup

	heartbeats atomic.Int64
	reconnects atomic.Int64
	attempts   int // consecutive reconnect attempts; the supervisor's own

	mu          sync.Mutex
	conn        *wsConn // the connection being opened, or the current one
	closingConn *wsConn // the connection close or terminate is closing; a later close may cut it short
	started     bool
	closing     bool
	ended       bool
	connectedAt time.Time
	// holders are the holders of the touchline keys (the client and the live option chains); feeds the
	// chains' feeds, by holder.
	holders   *holderTable
	feeds     map[any]chainFeed
	depth     map[string]struct{}
	orders    bool
	positions bool
}

// newStreamEngine returns an engine in DISCONNECTED; nothing is opened and no goroutine started until
// connect. cfg is validated and copied; a nil logger discards every record, a nil dialer is the SDK's own.
func newStreamEngine(creds streamCredentials, cfg ClientConfig, logger *slog.Logger, d dialer,
	sink func(streamEvent)) (*streamEngine, error) {
	config, err := clientConfig(&cfg, nil)
	if err != nil {
		return nil, err
	}
	if creds.clientID == "" {
		return nil, newConfigurationError("client_id must not be empty")
	}
	if d == nil {
		d = newNetDialer(config)
	}
	if sink == nil {
		sink = func(streamEvent) {}
	}
	log := newSDKLog(logger)
	header := http.Header{}
	header.Set("User-Agent", userAgentHeader(config.UserAgent))
	e := &streamEngine{
		creds: creds, cfg: config, log: log, pc: newStreamParseContext(log), dialer: d, sink: sink, header: header,
		snapshots: newSnapshotStore(), jitter: rand.Int64N, done: make(chan struct{}),
		holders: newHolderTable(), feeds: map[any]chainFeed{}, depth: map[string]struct{}{},
	}
	e.machine = newStateMachine(e.reportState)
	e.stop, e.cancelStop = context.WithCancel(context.Background())
	return e, nil
}

// state returns the current state (contract section 9.6).
func (e *streamEngine) state() StreamState { return e.machine.current() }

// reconnectCount is the number of successful reconnects.
func (e *streamEngine) reconnectCount() int { return int(e.reconnects.Load()) }

// heartbeatAcks is the number of hk messages received over all connections of the stream.
func (e *streamEngine) heartbeatAcks() int64 { return e.heartbeats.Load() }

// snapshot returns a copy of the latest merged fields of one instrument (contract section 9.3): the key as
// the server reports it, or else normalised like a subscription ("nse|22" finds NSE|22). An invalid key, or
// an instrument never seen, gives false.
func (e *streamEngine) snapshot(key string) (map[string]string, bool) {
	if snap, ok := e.snapshots.get(key); ok {
		return snap, true
	}
	k, err := ParseScripKey(key)
	if err != nil {
		return nil, false
	}
	return e.snapshots.get(k.String())
}

// ---- lifecycle ----

// connect opens the socket, authenticates and replays the subscriptions (contract section 9.1); then the
// supervisor runs. It may be called once; the initial connect is never retried. On failure the stream is
// CLOSED and the error is returned: an *AuthenticationError (an expired token, or the server rejected the
// connect), a *RequestTimeoutError (no acknowledgement within WsAuthTimeout), a *NetworkError, or ctx's
// error when ctx ends first.
func (e *streamEngine) connect(ctx context.Context) error {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return &TradeSmartError{Message: closedStreamMessage}
	}
	if e.started {
		e.mu.Unlock()
		return &TradeSmartError{Message: "connect() can only be called once per stream"}
	}
	e.started = true
	e.mu.Unlock()

	err := e.checkExpiry()
	if err == nil {
		linked, cancel := e.linked(ctx)
		var c *wsConn
		c, err = e.openAndAuthenticate(linked, true)
		if err == nil {
			err = e.activate(c, false)
		}
		cancel()
		if err == nil {
			go e.supervise(c) //nolint:contextcheck // the supervisor outlives the connect call and ends with the stream
			return nil
		}
	}
	if isStreamClosed(err) {
		return &TradeSmartError{Message: "stream closed while connecting"}
	}
	e.failInitial() //nolint:contextcheck // the end of the stream is not tied to the caller's ctx
	return err
}

// close stops the stream: it ends every wait, closes the socket with a closing handshake of at most
// closeTimeout, waits for the engine's goroutines, then reports CLOSED and the end. When ctx ends during the
// handshake the socket is dropped at once instead; the goroutines then end promptly, close still waits for
// them and reports the end, and returns ctx's error. Idempotent: a later call, or a call while a terminal
// error is ending the stream, waits for the same end; when its ctx ends first it drops the socket being
// closed, so that end comes at once, and returns ctx's error. Either way, when close returns the engine has
// ended and none of its goroutines remains.
func (e *streamEngine) close(ctx context.Context) error {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		select {
		case <-e.done:
			e.wg.Wait()
			return nil
		case <-ctx.Done():
		}
		e.mu.Lock()
		c := e.closingConn
		e.mu.Unlock()
		if c != nil {
			c.cancel() // cuts the closing handshake short
		}
		<-e.done
		e.wg.Wait()
		return ctx.Err()
	}
	e.closing = true
	c := e.conn
	e.conn = nil
	e.closingConn = c
	e.mu.Unlock()
	e.cancelStop()
	cut := false
	if c != nil {
		cut = e.closeGracefully(ctx, c)
	}
	e.wg.Wait()
	e.finish(nil) //nolint:contextcheck // the end of the stream is not tied to the caller's ctx
	if cut {
		return ctx.Err()
	}
	return nil
}

// failInitial ends the stream after a failed initial connect (CLOSED, the end without error), unless close
// is already ending it.
func (e *streamEngine) failInitial() {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return
	}
	e.closing = true
	c := e.conn
	e.conn = nil
	e.mu.Unlock()
	e.cancelStop()
	if c != nil {
		e.abort(c)
	}
	e.finish(nil) //nolint:contextcheck // the end of the stream is not tied to the caller's ctx
}

// terminate ends a running stream with a terminal error (the supervisor only): the socket is closed, then
// CLOSED and the end are reported.
func (e *streamEngine) terminate(err error) {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return
	}
	e.closing = true
	c := e.conn
	e.conn = nil
	e.closingConn = c
	e.mu.Unlock()
	e.cancelStop()
	e.log.log(context.Background(), logStream, slog.LevelError, safe("Stream stopped: "+err.Error()))
	if c != nil {
		e.closeGracefully(context.Background(), c)
	}
	e.finish(err)
}

// finish reports CLOSED and the end, once.
func (e *streamEngine) finish(err error) {
	e.mu.Lock()
	if e.ended {
		e.mu.Unlock()
		return
	}
	e.ended = true
	e.machine.transition(StreamStateClosed)
	e.emit(streamEvent{kind: eventEnded, err: err})
	e.mu.Unlock()
	close(e.done)
}

// linked returns a context that ends with ctx or when the stream starts closing.
func (e *streamEngine) linked(ctx context.Context) (context.Context, context.CancelFunc) {
	linked, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(e.stop, cancel)
	return linked, func() {
		stop()
		cancel()
	}
}

// checkExpiry returns the *AuthenticationError of an expired AccessToken (under CheckTokenExpiry), else nil
// (contract sections 9.1 and 9.5; a plain token is never checked).
func (e *streamEngine) checkExpiry() error {
	token := e.creds.access
	if token == nil || !e.cfg.CheckTokenExpiry || !token.IsExpired(time.Now()) {
		return nil
	}
	return authenticationError("Access token expired at "+tokenTimeText(token.ExpiresAt())+
		" (tokens are valid until 06:00 IST); log in again: "+loginHintOf(e.cfg.Environment), "")
}

// ---- connection (contract section 9.1) ----

// openAndAuthenticate opens a socket (within WsAuthTimeout; a failure is a *NetworkError), sends the
// connect frame and waits up to WsAuthTimeout for the ak (*RequestTimeoutError; a socket lost meanwhile is
// a *NetworkError; a rejection an *AuthenticationError). Frames arriving before the ak are delivered
// normally. On failure the socket is closed before the error is returned.
func (e *streamEngine) openAndAuthenticate(ctx context.Context, initial bool) (*wsConn, error) {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return nil, streamClosedSignal{}
	}
	if initial {
		e.machine.transition(StreamStateConnecting)
	}
	e.mu.Unlock()

	dialCtx, cancel := context.WithTimeout(ctx, e.cfg.WsAuthTimeout)
	ws, err := e.dialer.dial(dialCtx, e.cfg.WsURL, e.header.Clone())
	cancel()
	if err != nil {
		return nil, e.waitFailure(ctx, networkError("WebSocket connection failed: "+dialFailureKind(err)))
	}
	ws.SetReadLimit(streamReadLimit)
	c := newWSConn(ctx, ws)
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		c.cancel()
		_ = ws.CloseNow()
		return nil, streamClosedSignal{}
	}
	e.conn = c
	if initial {
		e.machine.transition(StreamStateAuthenticating)
	}
	e.wg.Add(1)
	e.mu.Unlock()
	go e.read(c) //nolint:gosec,contextcheck // the reader reads with the connection's own context

	if err := e.authenticate(ctx, c); err != nil {
		e.discard(ctx, c, err)
		return nil, err
	}
	return c, nil
}

// authenticate sends the connect frame and waits for the ak.
func (e *streamEngine) authenticate(ctx context.Context, c *wsConn) error {
	timer := time.NewTimer(e.cfg.WsAuthTimeout)
	defer timer.Stop()
	lost := networkError("WebSocket closed during authentication")
	//nolint:contextcheck // a write is bounded by the connection's own context; ctx bounds the wait below
	if err := e.write(c, connectFrame(e.creds.clientID, e.creds.token.Reveal())); err != nil {
		return e.waitFailure(ctx, lost)
	}
	return e.awaitAck(ctx, c, timer.C, lost)
}

// awaitAck waits for c's ak until expired fires, the connection ends or ctx ends; lost is the error of a
// connection that ended. An ak that is ready as well decides: the reader hands the ak over before the
// connection's end, so a rejection followed by the socket closing stays a rejection (terminal, never
// retried), and an ak arriving with the timeout is not reported as a timeout.
func (e *streamEngine) awaitAck(ctx context.Context, c *wsConn, expired <-chan time.Time, lost error) error {
	select {
	case ack := <-c.ack:
		return ackVerdict(ack, authNote(e.cfg, true))
	case <-c.done:
		select {
		case ack := <-c.ack:
			return ackVerdict(ack, authNote(e.cfg, true))
		default:
		}
		return e.waitFailure(ctx, lost)
	case <-expired:
		select {
		case ack := <-c.ack:
			return ackVerdict(ack, authNote(e.cfg, true))
		default:
		}
		return requestTimeoutError("No connect acknowledgement within " + secondsText(e.cfg.WsAuthTimeout) + "s")
	case <-ctx.Done():
		return e.waitFailure(ctx, ctx.Err())
	}
}

// ackVerdict is the outcome of an ak: nil when accepted, else the *AuthenticationError, whose message ends
// with note, the stream's environment note (contract sections 4.2 and 9.1).
func ackVerdict(ack *ConnectAck, note string) error {
	status := ""
	if ack.Status != nil {
		status = *ack.Status
	}
	if !ackAccepted(status) {
		return &AuthenticationError{APIError: apiErrorOf("WebSocket authentication rejected (s="+status+")"+note,
			"WebSocket", nil, "", nil, ack.Raw)}
	}
	return nil
}

// waitFailure is the error of a wait that failed: the closed signal when the stream is closing, ctx's error
// when ctx ended, else err.
func (e *streamEngine) waitFailure(ctx context.Context, err error) error {
	e.mu.Lock()
	closing := e.closing
	e.mu.Unlock()
	if closing {
		return streamClosedSignal{}
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

// dialFailureKind names a failed open without its text: the HTTP status, a timeout or a connection error.
func dialFailureKind(err error) string {
	var status *dialStatusError
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "connection error"
	}
}

// discard forgets a socket that failed to authenticate and closes it: gracefully after a rejection or a
// timeout (it is open; ctx ending cuts the handshake short), at once otherwise; nothing when close already
// took it (close closes it).
func (e *streamEngine) discard(ctx context.Context, c *wsConn, cause error) {
	e.mu.Lock()
	owned := e.conn == c
	if owned {
		e.conn = nil
	}
	e.mu.Unlock()
	if !owned {
		return
	}
	var auth *AuthenticationError
	var timeout *RequestTimeoutError
	if errors.As(cause, &auth) || errors.As(cause, &timeout) {
		e.closeGracefully(ctx, c)
		return
	}
	e.abort(c)
}

// activate replays the registry and goes CONNECTED, in one step under the lock the subscriptions also hold
// (contract sections 9.1 step 6 and 9.4), so a subscription made meanwhile is sent exactly once.
func (e *streamEngine) activate(c *wsConn, reconnected bool) error {
	e.mu.Lock()
	if e.closing {
		e.mu.Unlock()
		return streamClosedSignal{}
	}
	if e.conn != c || c.ended() {
		if e.conn == c {
			e.conn = nil
		}
		e.mu.Unlock()
		e.abort(c)
		return networkError("WebSocket closed while restoring subscriptions")
	}
	e.replayLocked(c)
	e.connectedAt = time.Now()
	c.markFrame()
	if reconnected {
		e.reconnects.Add(1)
	} else {
		e.wg.Add(1) // the supervisor, started by connect
	}
	e.machine.transition(StreamStateConnected)
	e.mu.Unlock()
	return nil
}

// closeGracefully closes c with a closing handshake; a peer that does not answer within closeTimeout, or
// before ctx ends, is disconnected. It returns once the reader has ended, and reports whether ctx cut the
// handshake short.
func (e *streamEngine) closeGracefully(ctx context.Context, c *wsConn) (cut bool) {
	timer := time.AfterFunc(closeTimeout, c.cancel)
	stopWatch := context.AfterFunc(ctx, c.cancel)
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
	timer.Stop()
	cut = !stopWatch()
	e.abort(c)
	return cut
}

// abort drops c at once and waits for its reader.
func (e *streamEngine) abort(c *wsConn) {
	c.cancel() // a read with the cancelled context closes the connection
	<-c.done
	_ = c.ws.CloseNow()
}

// ---- reader ----

// read is the reader goroutine of c: it reads frames until the connection ends and hands each to onFrame.
func (e *streamEngine) read(c *wsConn) {
	defer e.wg.Done()
	defer close(c.done)
	for {
		_, data, err := c.ws.Read(c.ctx)
		if err != nil {
			c.normal.Store(websocket.CloseStatus(err) == websocket.StatusNormalClosure)
			if errors.Is(err, websocket.ErrMessageTooBig) {
				e.log.log(context.Background(), logStream, slog.LevelWarn,
					safe("WebSocket message over "+strconv.Itoa(streamReadLimit)+" bytes; connection dropped"))
			}
			return
		}
		c.markFrame()
		e.onFrame(c, data)
	}
}

// onFrame parses one frame and reports it: an hk is counted, an ak goes to the waiting authentication, and
// every other message updates the snapshots (tk, tf, dk, df) and goes to the sink. Frames of a connection
// that is no longer the stream's are dropped.
func (e *streamEngine) onFrame(c *wsConn, data []byte) {
	in := parseInbound(data, e.pc, e.log)
	e.mu.Lock()
	defer e.mu.Unlock()
	if c != e.conn || e.ended {
		return
	}
	switch m := in.msg.(type) {
	case *HeartbeatAck:
		e.heartbeats.Add(1)
	case *ConnectAck:
		select {
		case c.ack <- m:
		default: // a later ak is consumed and dropped
		}
	case *TouchlineAck, *TouchlineFeed:
		e.snapshots.update(in.wire)
		if e.feedChainsLocked(in.wire) {
			e.emit(streamEvent{kind: eventMessage, msg: m, wire: in.wire})
		}
	case *DepthAck, *DepthFeed:
		e.snapshots.update(in.wire)
		e.emit(streamEvent{kind: eventMessage, msg: m, wire: in.wire})
	default:
		e.emit(streamEvent{kind: eventMessage, msg: m, wire: in.wire})
	}
}

// ---- subscriptions (contract section 9.4) ----

// subscribe registers a subscription and, when CONNECTED, queues its request, in one step under the lock the
// (re)connect replay also holds, so it is sent exactly once. While not CONNECTED only the registry changes:
// the replay sends it. An empty key list does nothing; duplicate keys are sent once. Over the limit it is a
// *SubscriptionLimitError and nothing is registered or sent.
func (e *streamEngine) subscribe(ctx context.Context, kind subKind, keys []ScripKey) error {
	return e.change(ctx, kind, keys, true)
}

// unsubscribe removes a subscription, as subscribe adds one.
func (e *streamEngine) unsubscribe(ctx context.Context, kind subKind, keys []ScripKey) error {
	return e.change(ctx, kind, keys, false)
}

func (e *streamEngine) change(ctx context.Context, kind subKind, keys []ScripKey, add bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return &TradeSmartError{Message: closedStreamMessage}
	}
	var wire []string
	if kind == subTouchline || kind == subDepth {
		var err error
		if wire, err = normaliseScripKeys(keys); err != nil {
			return err
		}
		if len(wire) == 0 {
			return nil
		}
	}
	var f []byte
	switch kind {
	case subTouchline:
		if add {
			if err := e.checkLimitLocked(wire, nil); err != nil {
				return err
			}
			e.holders.clientAdd(wire)
			f = keyedFrame("t", wire)
		} else {
			// A key a live option chain still holds stays subscribed (contract section 9.4).
			last := e.holders.clientRemove(wire)
			if len(last) == 0 {
				return nil
			}
			f = keyedFrame("u", last)
		}
	case subDepth:
		if add {
			if err := e.checkLimitLocked(nil, wire); err != nil {
				return err
			}
			addKeys(e.depth, wire)
			f = keyedFrame("d", wire)
		} else {
			removeKeys(e.depth, wire)
			f = keyedFrame("ud", wire)
		}
	case subOrders:
		e.orders = add
		f = unsubscribeOrdersFrame()
		if add {
			f = ordersFrame(e.creds.clientID)
		}
	case subPositions:
		e.positions = add
		f = unsubscribePositionsFrame()
		if add {
			f = positionsFrame(e.creds.clientID)
		}
	default:
		return &TradeSmartError{Message: "unknown subscription kind"}
	}
	if e.conn != nil && e.machine.current() == StreamStateConnected {
		e.conn.outbox = append(e.conn.outbox, f)
		e.conn.signal()
	}
	return nil
}

// checkLimitLocked refuses a subscription that would take the distinct touchline keys plus the distinct
// depth keys over maxSubscriptions (a key in both counts twice).
func (e *streamEngine) checkLimitLocked(touchline, depth []string) error {
	total := e.holders.size() + len(e.depth) + e.holders.extra(touchline)
	for _, k := range depth {
		if _, held := e.depth[k]; !held {
			total++
		}
	}
	if total > maxSubscriptions {
		return &SubscriptionLimitError{TradeSmartError{Message: "Subscription limit exceeded: " +
			strconv.Itoa(total) + " > " + strconv.Itoa(maxSubscriptions) + " per connection"}}
	}
	return nil
}

// replayLocked queues the requests that restore every subscription on c: touchline (keys sorted), depth
// (sorted), orders, positions.
func (e *streamEngine) replayLocked(c *wsConn) {
	if e.holders.size() > 0 {
		c.outbox = append(c.outbox, keyedFrame("t", e.holders.keys()))
	}
	if len(e.depth) > 0 {
		c.outbox = append(c.outbox, keyedFrame("d", sortedKeys(e.depth)))
	}
	if e.orders {
		c.outbox = append(c.outbox, ordersFrame(e.creds.clientID))
	}
	if e.positions {
		c.outbox = append(c.outbox, positionsFrame(e.creds.clientID))
	}
	c.signal()
}

func addKeys(set map[string]struct{}, keys []string) {
	for _, k := range keys {
		set[k] = struct{}{}
	}
}

func removeKeys(set map[string]struct{}, keys []string) {
	for _, k := range keys {
		delete(set, k)
	}
}

func sortedKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// ---- writing ----

// write sends one frame on c, bounded by the liveness period (a write that cannot finish drops the
// connection).
func (e *streamEngine) write(c *wsConn, f []byte) error {
	ctx, cancel := context.WithTimeout(c.ctx, silencePeriod(e.cfg.HeartbeatInterval))
	defer cancel()
	return c.ws.Write(ctx, websocket.MessageText, f)
}

// flush writes the frames queued on c, in order.
func (e *streamEngine) flush(c *wsConn) error {
	e.mu.Lock()
	frames := c.outbox
	c.outbox = nil
	e.mu.Unlock()
	for _, f := range frames {
		if err := e.write(c, f); err != nil {
			return err
		}
	}
	return nil
}

// ---- reporting ----

// reportState is the state machine's report: logged at DEBUG and handed to the sink.
func (e *streamEngine) reportState(s StreamState) {
	e.log.log(context.Background(), logStream, slog.LevelDebug, safe("stream state -> "+string(s)))
	e.emit(streamEvent{kind: eventState, state: s})
}

// emit hands one event to the sink (the lock is held); a sink that panics is logged and ignored.
func (e *streamEngine) emit(ev streamEvent) {
	defer func() {
		if r := recover(); r != nil {
			e.log.log(context.Background(), logStream, slog.LevelError, safe("stream sink failed"))
		}
	}()
	e.sink(ev)
}

// secondsText writes a duration in seconds as Python prints a float: 10.0, 0.5, 1.25.
func secondsText(d time.Duration) string {
	whole := strconv.FormatInt(int64(d/time.Second), 10)
	frac := int64(d % time.Second)
	if frac == 0 {
		return whole + ".0"
	}
	digits := strconv.FormatInt(frac, 10)
	digits = strings.Repeat("0", 9-len(digits)) + digits
	return whole + "." + strings.TrimRight(digits, "0")
}
