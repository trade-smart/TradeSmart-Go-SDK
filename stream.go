package tradesmart

import (
	"context"
	"errors"
	"iter"
	"log/slog"
	"math"
	"sync"
	"sync/atomic"
	"time"
)

// defaultStopTimeout is how long Close waits for the stream to stop (the contract's stop timeout).
const defaultStopTimeout = 5 * time.Second

// stopHandlerGrace is how long Stop still waits, after its ctx has ended, for the handlers the stop itself
// runs (OnStateChange, OnDisconnect, OnError) before it gives up on the one running: the closing
// handshake's bound.
const stopHandlerGrace = closeTimeout

// TradeSmartStream is the WebSocket stream of one account (contract section 9): touchline, depth, order and
// position updates, with heartbeats, reconnects with back-off, resubscription and the merged snapshots.
//
// Messages reach the caller through the handlers of StreamOptions, through a range loop over Messages, or
// both (each message goes to the handlers first, then to the loop). The goroutine that reads the connection
// never waits for either: messages wait in a backlog whose limit and merge rule (contract section 9.7) keep a
// slow consumer from holding more than about StreamBacklogLimit messages plus two per instrument.
//
// A stream is single-use: Start connects it once, Stop or Close ends it, and every goroutine it started has
// ended when Stop returns. The exception is a handler that Stop gave up on after its context ended (at once
// for one already running when Stop was called, after a 2 s grace for the stop's own handlers): its goroutine
// ends when the handler returns. It is safe for concurrent use. Formatting a stream shows only its client id
// and state, never the token.
type TradeSmartStream struct {
	clientID     string
	engine       *streamEngine
	log          sdkLog
	h            StreamOptions // the handlers only
	keepMessages bool          // a message handler is set
	startTimeout time.Duration // Start's timeout when its ctx has no deadline

	queue      *backlog // the dispatch queue: messages and control entries for the handlers
	loop       *backlog // the messages waiting for the range loop
	loopActive atomic.Bool

	// Touched only by the sink, always with the engine's lock held.
	wasConnected, connectedBefore bool

	stopRequested atomic.Bool
	halted        atomic.Bool // the handlers were abandoned: none runs any more
	dispatcherID  atomic.Uint64
	// handlerCalls counts the handler calls begun; runningCall is the number of the one in progress (0: none).
	handlerCalls atomic.Uint64
	runningCall  atomic.Uint64

	// mu guards the lifecycle fields below.
	mu          sync.Mutex
	startCalled bool
	dispatching bool
	stopping    bool          // a Stop from outside the handlers has begun
	closerDone  chan struct{} // the close a handler started; nil when none

	dispatcherExited chan struct{} // closed when the dispatch goroutine has returned
	deliveryDone     chan struct{} // closed when delivery has finished or was abandoned

	// dmu (the delivery lock) guards the fields below; it is taken before a backlog's lock.
	dmu            sync.Mutex
	inFlight       *backlogItem
	abandoned      bool
	finished       bool
	looping        bool
	skipped        int64
	skippedUpdates int64
	skipLogged     bool
	terminal       error

	// The live option chains (livechain.go). chainsMu is a leaf lock: nothing is called while it is held.
	chainsMu     sync.Mutex
	chains       []*LiveOptionChain
	chainsClosed bool // the stream stopped or ended: no new chain
	movesClosed  bool // no new automatic move
	chainCount   atomic.Int32
	chainMoves   sync.WaitGroup
	// chainScripts is the stream's own script master (built on the first chain) in the environment scriptEnv.
	chainScripts *scriptMaster
	scriptEnv    environment
	// afterChainHeld runs in a chain factory once the first window (or the underlying) is held, before the
	// factory checks the chain: a test seam, nil in production.
	afterChainHeld func()
	// queueChainMove, when set, receives each automatic move instead of a goroutine of the stream (the feed calls
	// it with the engine's lock held: it must only keep the move): a test seam, nil in production.
	queueChainMove func(run func())
}

// NewStream returns the stream of clientID with token as text, which is sent as it is (stripped of
// surrounding whitespace) and never checked for expiry. opts may be nil. An empty client id or token, or an
// invalid configuration, is a *ConfigurationError. Nothing is connected until Start.
// It never reads TRADESMART_ENVIRONMENT: the stream is a production stream unless opts.Config sets
// Environment; for a sandbox client's stream use StreamFromClient.
func NewStream(clientID string, token string, opts *StreamOptions) (*TradeSmartStream, error) {
	text := pyStrip(token)
	if text == "" {
		return nil, newConfigurationError("No access token for the stream")
	}
	return newStreamWithDeps(streamCredentials{clientID: clientID, token: NewSecret(text)}, opts, nil, nil, nil)
}

// NewStreamWithToken returns the stream of clientID with token, whose expiry is checked before connecting
// and before every reconnect while ClientConfig.CheckTokenExpiry is on (an expired token is an
// *AuthenticationError). opts may be nil.
func NewStreamWithToken(clientID string, token AccessToken, opts *StreamOptions) (*TradeSmartStream, error) {
	if token.Value().Reveal() == "" {
		return nil, newConfigurationError("No access token for the stream")
	}
	held := token
	return newStreamWithDeps(streamCredentials{clientID: clientID, token: token.Value(), access: &held}, opts,
		nil, nil, nil)
}

// StreamFromEnv returns the stream the environment and the saved login describe, as FromEnv does for a
// client (contract section 6.4); a stream ignores TRADESMART_APP_KEY and TRADESMART_SECRET_KEY. opts may be
// nil; its Logger receives the stream's log records. Without a usable token the error names the login
// command (an *AuthenticationError when the saved login has expired, else a *ConfigurationError). The
// environment is opts.Config's when set, else TRADESMART_ENVIRONMENT, else production; in the sandbox the
// TRADESMART_SANDBOX_* variables and sandbox-token.json are read. It never follows a client: for a stream
// in a client's environment use StreamFromClient.
func StreamFromEnv(opts *StreamOptions) (*TradeSmartStream, error) {
	return streamFromEnvWithDeps(opts, processEnvironment{})
}

// streamFromEnvWithDeps is StreamFromEnv over the environment env.
func streamFromEnvWithDeps(opts *StreamOptions, env environment) (*TradeSmartStream, error) {
	var cfg *ClientConfig
	if opts != nil {
		cfg = opts.Config
	}
	config, err := clientConfig(cfg, env)
	if err != nil {
		return nil, err
	}
	found, err := resolveCredentialsWith(env, time.Now(),
		resolveOptions{stream: true, ignoreExpiry: !config.CheckTokenExpiry, environment: config.Environment,
			source: environmentSourceOf(cfg, env)})
	if err != nil {
		return nil, err
	}
	creds := streamCredentials{clientID: found.ClientID}
	switch {
	case found.EnvToken.Reveal() != "":
		creds.token = found.EnvToken
	case found.SavedToken != nil:
		held := *found.SavedToken
		creds.token, creds.access = held.Value(), &held
	default:
		return nil, newConfigurationError("No access token for the stream; " + loginHintOf(config.Environment))
	}
	// The resolved configuration is the stream's: a Config in opts must not replace it, or the environment the
	// variable chose would be lost.
	streamOpts := StreamOptions{}
	if opts != nil {
		streamOpts = *opts
	}
	streamOpts.Config = &config
	s, err := newStreamWithDeps(creds, &streamOpts, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	s.scriptEnv = env
	return s, nil
}

// StreamFromClient returns a stream for client c: its client id and token (an AccessToken keeps its expiry
// check), its configuration unless opts gives one, and its logger unless opts gives one. A client without a
// token, or with an expired AccessToken under CheckTokenExpiry, is an *AuthenticationError.
func StreamFromClient(c *TradeSmart, opts *StreamOptions) (*TradeSmartStream, error) {
	if c == nil {
		return nil, newConfigurationError("client must not be nil")
	}
	text, err := c.bearer("WebSocket")
	if err != nil {
		return nil, err
	}
	creds := streamCredentials{clientID: c.clientID, token: NewSecret(text)}
	if typed := c.AccessToken(); typed != nil && typed.Value().Reveal() == text {
		creds.access = typed
	}
	cfg := c.Config()
	streamOpts := StreamOptions{}
	if opts != nil {
		streamOpts = *opts
	}
	if streamOpts.Config != nil {
		// A passed configuration is resolved in the client's environment: not set means the client's, and the
		// other environment is refused.
		passed := copyConfig(*streamOpts.Config)
		switch {
		case !passed.Environment.valid():
			// The bad value is named as such, before any comparison with the client's.
			return nil, newConfigurationError("environment must be 'production' or 'sandbox'")
		case passed.Environment == "":
			passed.Environment = c.Environment()
		case passed.Environment != c.Environment():
			return nil, newConfigurationError("the stream's config environment '" + string(passed.Environment) +
				"' differs from the client's '" + string(c.Environment()) + "'; leave Environment unset in the " +
				"stream's config (or pass no Config) and the stream takes the client's")
		}
		streamOpts.Config = &passed
	}
	s, err := newStreamWithDeps(creds, &streamOpts, &cfg, c.logger, nil)
	if err != nil {
		return nil, err
	}
	s.scriptEnv = c.env
	return s, nil
}

// newStreamWithDeps builds a stream: the configuration and logger of opts, else baseCfg (nil:
// DefaultConfig) and baseLogger (nil: none), over the dialer d (nil: the SDK's own).
func newStreamWithDeps(creds streamCredentials, opts *StreamOptions, baseCfg *ClientConfig,
	baseLogger *slog.Logger, d dialer) (*TradeSmartStream, error) {
	o := StreamOptions{}
	if opts != nil {
		o = *opts
	}
	cfg := o.Config
	if cfg == nil {
		cfg = baseCfg
	}
	config, err := clientConfig(cfg, nil) // a plain stream constructor never reads TRADESMART_ENVIRONMENT
	if err != nil {
		return nil, err
	}
	logger := o.Logger
	if logger == nil {
		logger = baseLogger
	}
	o.Config, o.Logger = nil, nil
	s := &TradeSmartStream{
		clientID:         creds.clientID,
		log:              newSDKLog(logger),
		h:                o,
		keepMessages:     o.hasMessageHandlers(),
		startTimeout:     startTimeoutFor(config.WsAuthTimeout),
		dispatcherExited: make(chan struct{}),
		deliveryDone:     make(chan struct{}),
		scriptEnv:        processEnvironment{},
	}
	s.queue = newBacklog(config.StreamBacklogLimit, s.log)
	s.loop = newBacklog(config.StreamBacklogLimit, s.log)
	e, err := newStreamEngine(creds, config, logger, d, s.sink)
	if err != nil {
		return nil, err
	}
	s.engine = e
	announceEnvironment(s.log, config)
	warnUnencrypted(s.log, logStream, streamURLKinds(config))
	return s, nil
}

// startTimeoutFor is Start's default timeout: 2 x the auth timeout + 5 s (socket open plus the connect
// acknowledgement), saturated instead of overflowing.
func startTimeoutFor(auth time.Duration) time.Duration {
	if auth > (math.MaxInt64-5*time.Second)/2 {
		return math.MaxInt64
	}
	return 2*auth + 5*time.Second
}

// ---- lifecycle ----

// Start connects the stream and returns once it is CONNECTED (contract section 9.1); the handlers start
// running. When ctx has no deadline, 2 x WsAuthTimeout + 5 s applies and a stream not connected by then is a
// *RequestTimeoutError. A failed connect is not retried and ends the stream: the error is an
// *AuthenticationError (an expired token, or the server rejected the login), a *RequestTimeoutError, a
// *NetworkError, or ctx's error. Start may be called once; after Stop or Close it fails.
func (s *TradeSmartStream) Start(ctx context.Context) error {
	s.mu.Lock()
	s.startCalled = true
	s.mu.Unlock()
	s.ensureDispatcher() //nolint:contextcheck // the dispatcher outlives the call and ends with the stream
	connectCtx := ctx
	var timeout time.Duration
	if _, has := ctx.Deadline(); !has {
		timeout = s.startTimeout
		var cancel context.CancelFunc
		connectCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	err := s.engine.connect(connectCtx)
	if err != nil && timeout > 0 && errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return requestTimeoutError("Stream did not connect within " + secondsText(timeout) + "s")
	}
	return err
}

// Stop ends the stream: from the moment it is called no further message reaches the message handlers
// (their count is logged at DEBUG); the socket is closed with a closing handshake of at most 2 s (ctx ending
// cuts it short); the range loop gets the messages already received, then ends; OnStateChange, OnDisconnect
// and OnError still run. Stop waits for every goroutine of the stream. When ctx ends first, a handler that
// was already running when Stop was called is given up on at once; the handlers the stop itself runs get a
// grace of 2 s more (also when ctx had already ended, as in a deferred Stop after a signal), then the one
// still running is given up on. A handler given up on keeps its goroutine until it returns, no handler runs
// after it, and Stop returns ctx's error. Inside a handler Stop ignores ctx: it only begins the stop and
// returns at once; a Stop from another goroutine that a running handler waits on blocks until ctx ends.
// Idempotent.
func (s *TradeSmartStream) Stop(ctx context.Context) error {
	s.stopRequested.Store(true)
	// The handler calls begun before this Stop: only one of them is given up on when ctx ends.
	before := s.handlerCalls.Load()
	s.abandonChains() // the socket is closing: the chains go without u
	if s.onDispatcher() {
		s.closeFromHandler() //nolint:contextcheck // the stop outlives the handler that asked for it
		return nil
	}
	s.mu.Lock()
	s.stopping = true
	closer := s.closerDone
	s.mu.Unlock()
	s.ensureDispatcher() //nolint:contextcheck // a stream never started still reports CLOSED
	err := s.engine.close(ctx)
	if closer != nil {
		<-closer // the engine has ended, so the close a handler started returns at once
	}
	s.endChainMoves()
	select {
	case <-s.dispatcherExited:
		return err
	default:
	}
	select {
	case <-s.dispatcherExited:
		return err
	case <-ctx.Done():
	}
	// ctx has ended. A handler begun before this Stop may be waiting for Stop itself: give up on it now.
	// Otherwise the handlers of the stop (OnStateChange, OnDisconnect, OnError) get stopHandlerGrace more to
	// finish, and whatever handler still runs then is given up on.
	if running := s.runningCall.Load(); running == 0 || running > before {
		grace := time.NewTimer(stopHandlerGrace)
		defer grace.Stop()
		select {
		case <-s.dispatcherExited:
			return err
		case <-grace.C:
		}
	}
	//nolint:contextcheck // giving up on the handlers is not tied to the ctx that ended
	s.abandon("a stream handler is still running after the stream stopped; the remaining handlers were abandoned", nil)
	if err == nil {
		err = ctx.Err()
	}
	return err
}

// closeFromHandler begins the stop on its own goroutine, once; a later Stop from outside waits for it.
func (s *TradeSmartStream) closeFromHandler() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping || s.closerDone != nil {
		return
	}
	done := make(chan struct{})
	s.closerDone = done
	go func() {
		defer close(done)
		_ = s.engine.close(context.Background()) //nolint:contextcheck // the stop outlives the handler that asked for it
		s.endChainMoves()
	}()
}

// Close is Stop with a 5 s timeout. At worst it returns after about 7 s: the 5 s timeout, then the 2 s
// grace Stop gives the handlers of the stop itself (OnStateChange, OnDisconnect, OnError) to finish.
func (s *TradeSmartStream) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), defaultStopTimeout)
	defer cancel()
	return s.Stop(ctx)
}

// Run starts the stream if Start was not called, then blocks until the stream has ended and every handler
// has run: it returns the terminal error that ended the stream (also given to OnError), a *TradeSmartError
// when a handler ended the dispatch goroutine (runtime.Goexit: the stream is then stopped), or nil after Stop.
// When ctx ends first, Run stops the stream (as Close) and returns ctx's error. Not allowed inside a handler
// (it would wait for itself): there it returns a *TradeSmartError at once.
func (s *TradeSmartStream) Run(ctx context.Context) error {
	if s.onDispatcher() {
		return &TradeSmartError{Message: "Run cannot be called from a stream handler"}
	}
	s.mu.Lock()
	started := s.startCalled
	s.mu.Unlock()
	if !started {
		if err := s.Start(ctx); err != nil {
			return err
		}
	}
	select {
	case <-s.deliveryDone:
		return s.terminalError()
	case <-ctx.Done():
		_ = s.Close() //nolint:contextcheck // ctx has ended; the stop has its own timeout
		return ctx.Err()
	}
}

// terminalError is the error that ended the stream, once delivery has finished.
func (s *TradeSmartStream) terminalError() error {
	s.dmu.Lock()
	defer s.dmu.Unlock()
	return s.terminal
}

// ---- the range loop ----

// Messages returns the stream's messages for a range loop, in arrival order, each one after its handlers:
//
//	for msg, err := range stream.Messages(ctx) {
//		if err != nil {
//			// the stream's terminal error, ctx's error, or a refused loop; the loop then ends
//			break
//		}
//		switch m := msg.(type) {
//		case *tradesmart.TouchlineFeed:
//			...
//		}
//	}
//
// Messages are kept for the loop from the moment the first loop starts, under the backlog limit and merge
// rule (contract section 9.7); breaking out of a loop leaves them waiting for the next one. One loop at a
// time: a second loop running at the same time yields one error and ends. A loop ends when the stream has
// stopped, after the messages already received, yielding the terminal error last when one ended the stream;
// when ctx ends it yields ctx's error and ends. Not allowed inside a handler (it yields one error there).
func (s *TradeSmartStream) Messages(ctx context.Context) iter.Seq2[StreamMessage, error] {
	return func(yield func(StreamMessage, error) bool) {
		if s.onDispatcher() {
			yield(nil, &TradeSmartError{Message: "Messages cannot be ranged over inside a stream handler"})
			return
		}
		s.dmu.Lock()
		if s.looping {
			s.dmu.Unlock()
			yield(nil, &TradeSmartError{Message: "Messages allows one loop at a time; end the current loop first"})
			return
		}
		s.looping = true
		s.loopActive.Store(true)
		s.dmu.Unlock()
		defer func() {
			s.dmu.Lock()
			s.looping = false
			s.dmu.Unlock()
		}()
		for {
			item, status := s.loop.next(ctx.Done()) //nolint:contextcheck // ctx ends the wait; a rebuild logs without it
			switch status {
			case takeItem:
				if !yield(item.msg, nil) {
					return
				}
			case takeCancelled:
				yield(nil, ctx.Err())
				return
			default:
				if err := s.loop.terminalError(); err != nil {
					yield(nil, err)
				}
				return
			}
		}
	}
}

// ---- subscriptions (contract section 9.4) ----

// SubscribeTouchline subscribes to the touchline of keys. While the stream is not CONNECTED the subscription
// is only registered and sent on (re)connect. Over the limit of 1000 subscriptions it is a
// *SubscriptionLimitError and nothing is sent; an invalid key a *RequestValidationError; after Stop a
// *TradeSmartError. Usable inside a handler.
func (s *TradeSmartStream) SubscribeTouchline(ctx context.Context, keys ...ScripKey) error {
	return s.engine.subscribe(ctx, subTouchline, keys)
}

// UnsubscribeTouchline unsubscribes from the touchline of keys.
func (s *TradeSmartStream) UnsubscribeTouchline(ctx context.Context, keys ...ScripKey) error {
	return s.engine.unsubscribe(ctx, subTouchline, keys)
}

// SubscribeDepth subscribes to the market depth of keys, as SubscribeTouchline.
func (s *TradeSmartStream) SubscribeDepth(ctx context.Context, keys ...ScripKey) error {
	return s.engine.subscribe(ctx, subDepth, keys)
}

// UnsubscribeDepth unsubscribes from the market depth of keys.
func (s *TradeSmartStream) UnsubscribeDepth(ctx context.Context, keys ...ScripKey) error {
	return s.engine.unsubscribe(ctx, subDepth, keys)
}

// SubscribeOrders subscribes to the account's order updates.
func (s *TradeSmartStream) SubscribeOrders(ctx context.Context) error {
	return s.engine.subscribe(ctx, subOrders, nil)
}

// UnsubscribeOrders unsubscribes from the order updates.
func (s *TradeSmartStream) UnsubscribeOrders(ctx context.Context) error {
	return s.engine.unsubscribe(ctx, subOrders, nil)
}

// SubscribePositions subscribes to the account's position updates.
func (s *TradeSmartStream) SubscribePositions(ctx context.Context) error {
	return s.engine.subscribe(ctx, subPositions, nil)
}

// UnsubscribePositions unsubscribes from the position updates.
func (s *TradeSmartStream) UnsubscribePositions(ctx context.Context) error {
	return s.engine.unsubscribe(ctx, subPositions, nil)
}

// ---- state ----

// State returns the stream's state (contract section 9.6).
func (s *TradeSmartStream) State() StreamState { return s.engine.state() }

// ReconnectCount returns the number of successful reconnects.
func (s *TradeSmartStream) ReconnectCount() int { return s.engine.reconnectCount() }

// HeartbeatAcks returns the number of heartbeat acknowledgements received over all connections.
func (s *TradeSmartStream) HeartbeatAcks() int64 { return s.engine.heartbeatAcks() }

// Snapshot returns a copy of the latest merged fields of one instrument (contract section 9.3): wire key to
// exact wire text, from its tk, tf, dk and df messages. key is "EXCH|TOKEN", normalised like a subscription
// ("nse|22" finds NSE|22). An instrument never seen gives nil; an invalid key is a *RequestValidationError.
func (s *TradeSmartStream) Snapshot(key string) (map[string]string, error) {
	if snap, ok := s.engine.snapshots.get(key); ok {
		return snap, nil
	}
	k, err := ParseScripKey(key)
	if err != nil {
		return nil, err
	}
	snap, _ := s.engine.snapshots.get(k.String())
	return snap, nil
}

// Environment returns the environment the stream was built for, EnvironmentProduction or EnvironmentSandbox
// (never "not set").
func (s *TradeSmartStream) Environment() Environment { return s.engine.cfg.Environment.orProduction() }

// String shows the client id, the environment and the state only.
func (s *TradeSmartStream) String() string {
	return "TradeSmartStream(client_id=" + s.clientID + ", environment=" + string(s.Environment()) +
		", state=" + string(s.State()) + ")"
}

// GoString is String, so %#v never shows the token either.
func (s *TradeSmartStream) GoString() string { return s.String() }

// LogValue logs the client id, the environment and the state only.
func (s *TradeSmartStream) LogValue() slog.Value {
	return slog.GroupValue(slog.String("client_id", s.clientID), slog.String("environment", string(s.Environment())),
		slog.String("state", string(s.State())))
}
