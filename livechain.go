package tradesmart

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
)

// The live option chain (contract section 9.9): one option series watched on the stream, its contracts from
// the script master, its values from the touchline messages. Building, reading, recentring, reconnecting and
// closing a chain send no REST request; the script-master download is its only HTTP traffic.
//
// Locks. op orders the window changes (the factory's first window, explicit and automatic recentres, the
// release at Close); it is taken before the engine's lock and never inside it, and never across I/O (a
// recentre reads the script master first). mu guards the chain's state; it is taken inside the engine's lock
// (the feed runs on the reader goroutine under it) and is never held while calling the engine or user code.
// The stream's chain list (chainsMu) is a leaf lock.
//
// Goroutines. The feed only records, marks keys as waiting (one entry per chain in the dispatch queue) and
// starts an automatic move on a goroutine of its own, which the stream waits for when it stops. OnUpdate runs
// only on the stream's dispatch goroutine.

// chainClosedMessage is the error of a call on a closed chain.
const chainClosedMessage = "live option chain is closed"

// chainRecenterCooldown is the least time between two automatic tries (the first window or a recentre),
// counted from the start of the previous try, refused or not.
const chainRecenterCooldown = 5 * time.Second

// LiveOptionChain is one option series watched live on a TradeSmartStream (contract section 9.9): the CE and
// PE of Count listed strikes on each side of a centre, their values from the stream's touchline messages, and
// optionally the underlying, which can move the window. Build one with TradeSmartStream.OptionChain; Close it
// when done (closing or stopping the stream closes it too). Its methods are safe for concurrent use; reading
// a closed chain returns its last values.
type LiveOptionChain struct {
	s            *TradeSmartStream
	exchange     Exchange
	code         string
	symbol       string
	expiry       time.Time
	count        int
	underlying   string
	autoRecenter bool
	// fromUnderlying says the first centre comes from the underlying's price (no strike given).
	fromUnderlying bool
	onUpdate       func(*LiveOptionChain, *analytics.ChainRow)

	op sync.Mutex

	mu        sync.Mutex
	series    []chainContract
	listed    []decimal.Decimal
	centre    *decimal.Decimal
	strikes   []decimal.Decimal
	contracts []chainContract
	byKey     map[string]chainContract
	// updated is the receive instant of each key's last touchline message while the chain held it.
	updated map[string]time.Time
	// pending are the keys whose updates wait for the dispatch goroutine; markerWaiting says the chain's entry
	// is in the dispatch queue.
	pending       map[string]struct{}
	markerWaiting bool
	// moveQueued says an automatic move was started and has not finished; move is closed when it finishes.
	moveQueued bool
	move       chan struct{}
	lastTry    time.Time
	tried      bool
	closed     bool
	// abandoned says the stream closed the chain (it stopped or ended) before any Close: the factory's reason
	// to fail. A chain its own Close closed first (from its first OnUpdate, before the factory returned) is
	// returned closed.
	abandoned bool

	stopped  chan struct{} // closed when the chain is closed
	stopOnce sync.Once
}

// OptionChain watches one option series live (contract section 9.9): its contracts from the script master of
// exchange (downloaded or reused like a client's, into the same instruments folder), its values from the
// touchline messages; no REST request is ever sent. symbol is the script master's Symbol (NIFTY; on BFO
// the common name, SENSEX, or the code in the file, BSXOPT), compared trimmed and ignoring case. opts must give Strike, Underlying or both.
//
// OptionChain returns once the contracts are read and the first window is subscribed (with no Strike: once
// the underlying is subscribed, or, when the stream already holds it with a known price, once that first
// window is). Before Start only the subscriptions are registered, as with SubscribeTouchline. A chain its own
// first OnUpdate closed before OptionChain returned is returned closed.
//
// Errors: an argument the contract refuses is a *RequestValidationError, before anything is downloaded or
// subscribed; no matching contract an error naming similar symbols, nothing subscribed; more than 1000
// subscriptions a *SubscriptionLimitError, nothing sent; a stopped stream (also one that stops while the
// chain starts) a *TradeSmartError; a script-master download failure its error (the stream stays usable);
// ctx's error when ctx ends during the download or the wait for the first window.
func (s *TradeSmartStream) OptionChain(ctx context.Context, exchange Exchange, symbol string,
	opts *OptionChainOptions) (*LiveOptionChain, error) {
	args, err := checkChainArgs(exchange, symbol, opts)
	if err != nil {
		return nil, err
	}
	index, err := s.chainIndex(ctx, args.exchange)
	if err != nil {
		return nil, err
	}
	series, err := seriesContracts(index, args.code, args.symbol, args.expiry, time.Now())
	if err != nil {
		return nil, err
	}
	c := &LiveOptionChain{
		s: s, exchange: args.exchange, code: args.code, symbol: args.symbol, expiry: series.expiry,
		count: args.count, underlying: args.underlying, autoRecenter: args.autoRecenter,
		fromUnderlying: args.strike == nil, onUpdate: args.onUpdate,
		series: series.contracts, listed: listedOf(series.contracts), byKey: map[string]chainContract{},
		updated: map[string]time.Time{}, pending: map[string]struct{}{}, stopped: make(chan struct{}),
	}
	if err := c.start(ctx, args.strike); err != nil {
		return nil, err
	}
	return c, nil
}

// listedOf is the listed strikes of contracts.
func listedOf(contracts []chainContract) []decimal.Decimal {
	strikes := make([]decimal.Decimal, 0, len(contracts))
	for _, c := range contracts {
		strikes = append(strikes, c.strike)
	}
	return listedStrikes(strikes)
}

// start registers the chain with the stream and holds the first window, or only the underlying (no strike).
// With no strike and an underlying someone already held (no new acknowledgement comes), its known positive
// price makes the first window here; a move the feed started meanwhile is waited for. On failure the chain is
// closed (its keys released) and the error returned.
func (c *LiveOptionChain) start(ctx context.Context, strike *decimal.Decimal) error {
	if err := c.s.registerChain(c); err != nil {
		return err
	}
	known := false
	var err error
	c.op.Lock()
	if strike != nil {
		err = c.moveTo(*strike, nil)
	} else {
		known = c.s.engine.isHeld(c.underlying)
		err = c.s.engine.chainAcquire(c, []string{c.underlying})
	}
	c.op.Unlock()
	if hook := c.s.afterChainHeld; hook != nil {
		hook()
	}
	if err == nil && strike == nil && known {
		err = c.firstWindowFromKnownPrice(ctx)
	}
	return c.finishStart(err)
}

// firstWindowFromKnownPrice makes the first window from the underlying's known price (that counts as the first
// automatic try), or waits for the move the feed started meanwhile.
func (c *LiveOptionChain) firstWindowFromKnownPrice(ctx context.Context) error {
	c.mu.Lock()
	due := c.dueMoveLocked(time.Now())
	var queued chan struct{}
	if due == nil && c.moveQueued {
		queued = c.move
	}
	c.mu.Unlock()
	if due != nil {
		return c.automaticMove(due, true) //nolint:contextcheck // here, so a refusal reaches the caller; a move is never cancelled
	}
	if queued != nil {
		select {
		case <-queued:
		case <-c.stopped:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// finishStart is the factory's result once the first window is held: the closed error when the stream closed
// the chain (also when an OnUpdate closed it afterwards); nil when the chain's own Close closed it first (its
// first OnUpdate can run before the factory returns); else err, the chain closed when err is not nil.
func (c *LiveOptionChain) finishStart(err error) error {
	c.mu.Lock()
	closed, abandoned := c.closed, c.abandoned
	c.mu.Unlock()
	switch {
	case abandoned:
		_ = c.Close()
		return &TradeSmartError{Message: chainClosedMessage}
	case closed:
		return nil
	case err != nil:
		_ = c.Close()
		return err
	}
	return nil
}

// ---- reading ----

// Exchange returns the chain's exchange.
func (c *LiveOptionChain) Exchange() Exchange { return c.exchange }

// Symbol returns the symbol as passed, trimmed.
func (c *LiveOptionChain) Symbol() string { return c.symbol }

// Expiry returns the series' expiry date, at 00:00 IST.
func (c *LiveOptionChain) Expiry() time.Time { return c.expiry }

// Centre returns the pivot of the window (the listed strike nearest to the centre), or nil while there is no
// window yet.
func (c *LiveOptionChain) Centre() *decimal.Decimal {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.centre == nil {
		return nil
	}
	centre := *c.centre
	return &centre
}

// Strikes returns the window's strikes, ascending.
func (c *LiveOptionChain) Strikes() []decimal.Decimal {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.strikes)
}

// IsClosed reports whether the chain is closed.
func (c *LiveOptionChain) IsClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// Rows returns the window's rows, by strike, then CE before PE: the stream's latest values of each contract
// (nil until its first message) and UpdatedAt, the receive instant (IST) of its last touchline message while
// the chain held it.
func (c *LiveOptionChain) Rows() []analytics.ChainRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	rows := make([]analytics.ChainRow, 0, len(c.contracts))
	for _, contract := range c.contracts {
		row, _ := c.rowLocked(contract)
		rows = append(rows, row)
	}
	return rows
}

// Snapshot returns the current values as an OptionChainSnapshot, so the analytics work on it: the contracts
// with no values yet are named in Missing (their trading symbol, else their token), Tradingsymbol is the
// symbol passed and FetchedAt the instant of the read (IST).
func (c *LiveOptionChain) Snapshot() *analytics.OptionChainSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	snap := &analytics.OptionChainSnapshot{Exchange: c.code, Tradingsymbol: c.symbol, FetchedAt: time.Now().In(IST),
		Rows: []analytics.ChainRow{}, Missing: []string{}}
	for _, contract := range c.contracts {
		row, seen := c.rowLocked(contract)
		if seen {
			snap.Rows = append(snap.Rows, row)
			continue
		}
		name := contract.tradingSymbol
		if name == "" {
			name = contract.token
		}
		snap.Missing = append(snap.Missing, name)
	}
	return snap
}

// String shows the chain's exchange, symbol, expiry, centre and whether it is closed.
func (c *LiveOptionChain) String() string {
	centre := "nil"
	if p := c.Centre(); p != nil {
		centre = plainDecimal(*p)
	}
	closed := "false"
	if c.IsClosed() {
		closed = "true"
	}
	return "LiveOptionChain(exchange=" + c.code + ", symbol=" + c.symbol + ", expiry=" +
		c.expiry.Format(time.DateOnly) + ", centre=" + centre + ", closed=" + closed + ")"
}

// rowLocked is the row of contract (mu is held), and whether the stream has values for it.
func (c *LiveOptionChain) rowLocked(contract chainContract) (analytics.ChainRow, bool) {
	row := analytics.ChainRow{Strike: contract.strike, OptionType: contract.optionType,
		Tradingsymbol: contract.tradingSymbol, Token: contract.token}
	values, seen := c.s.engine.snapshots.get(contract.key())
	if seen {
		row.LastPrice = snapshotPrice(values, "lp")
		row.OpenInterest = snapshotVolume(values, "oi")
		row.Volume = snapshotVolume(values, "v")
		row.Close = snapshotPrice(values, "c")
		row.Bid = snapshotPrice(values, "bp1")
		row.Ask = snapshotPrice(values, "sp1")
		row.PreviousOpenInterest = snapshotVolume(values, "poi")
	}
	if at, ok := c.updated[contract.key()]; ok {
		local := at.In(IST)
		row.UpdatedAt = &local
	}
	return row, seen
}

// snapshotPrice reads a price of a snapshot; absent or unparsable is nil.
func snapshotPrice(values map[string]string, key string) *decimal.Decimal {
	text, ok := values[key]
	if !ok {
		return nil
	}
	d, err := fieldStreamPrice(text)
	if err != nil {
		return nil
	}
	return d
}

// snapshotVolume reads a volume or open interest of a snapshot; absent or unparsable is nil.
func snapshotVolume(values map[string]string, key string) *decimal.Decimal {
	text, ok := values[key]
	if !ok {
		return nil
	}
	d, err := fieldVolume(text)
	if err != nil {
		return nil
	}
	return d
}

// ---- updates (the feed runs on the reader goroutine with the engine's lock held) ----

// touchline records a touchline message of key: the underlying's may start an automatic move; an option's
// receive instant is kept and, when the client's handlers do not get it, its update waits for the dispatch
// goroutine (one queue entry per chain, however many keys wait).
func (c *LiveOptionChain) touchline(key string, at time.Time, delivered bool) {
	signal := false
	var move chan struct{}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if key == c.underlying {
		move = c.dueMoveLocked(at)
	} else {
		c.updated[key] = at
		if !delivered && c.onUpdate != nil {
			c.pending[key] = struct{}{}
			signal = !c.markerWaiting
			c.markerWaiting = true
		}
	}
	c.mu.Unlock()
	if signal {
		c.s.chainPending(c)
	}
	if move != nil {
		c.s.launchChainMove(func() { _ = c.automaticMove(move, false) })
	}
}

// takePending returns the rows of the window keys whose updates wait (latest values, window order); they
// leave the set. A waiting key a move acquired but has not committed yet stays (the commit signals it). None
// once closed.
func (c *LiveOptionChain) takePending() []analytics.ChainRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.markerWaiting = false
	if c.closed {
		clear(c.pending)
		return nil
	}
	var rows []analytics.ChainRow
	for _, contract := range c.contracts {
		if _, ok := c.pending[contract.key()]; ok {
			delete(c.pending, contract.key())
			row, _ := c.rowLocked(contract)
			rows = append(rows, row)
		}
	}
	return rows
}

// notifyDelivered is called after the client's handlers got a touchline message of key: the row to pass to
// OnUpdate, or nil when the chain is closed, has no OnUpdate or lacks the key. A key a move acquired but has
// not committed yet waits like a chain-only update.
func (c *LiveOptionChain) notifyDelivered(key string) *analytics.ChainRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.onUpdate == nil {
		return nil
	}
	contract, ok := c.byKey[key]
	if !ok {
		if _, fed := c.updated[key]; fed && key != c.underlying {
			c.pending[key] = struct{}{}
		}
		return nil
	}
	row, _ := c.rowLocked(contract)
	return &row
}

// ---- moves ----

// dueMoveLocked starts an automatic try when one is due (no window yet, or a recentre by at least 2 listed
// strikes) outside the 5-second wait: it records the try's start and returns the channel the move closes when
// it ends, else nil (mu is held). It never calls the engine.
func (c *LiveOptionChain) dueMoveLocked(now time.Time) chan struct{} {
	if c.closed || c.underlying == "" || c.moveQueued {
		return nil
	}
	if c.centre == nil && !c.fromUnderlying {
		return nil // the factory makes the first window from the strike
	}
	price, ok := c.underlyingPrice()
	if !ok {
		return nil
	}
	if c.centre != nil {
		if !c.autoRecenter {
			return nil
		}
		if _, move := recenterTarget(c.listed, *c.centre, price); !move {
			return nil
		}
	}
	if c.tried && now.Sub(c.lastTry) < chainRecenterCooldown {
		return nil
	}
	c.lastTry, c.tried = now, true
	c.moveQueued = true
	c.move = make(chan struct{})
	return c.move
}

// underlyingPrice is the underlying's last price, and whether it is known and positive.
func (c *LiveOptionChain) underlyingPrice() (decimal.Decimal, bool) {
	values, ok := c.s.engine.snapshots.get(c.underlying)
	if !ok {
		return decimal.Decimal{}, false
	}
	price := snapshotPrice(values, "lp")
	if price == nil || !price.IsPositive() {
		return decimal.Decimal{}, false
	}
	return *price, true
}

// automaticMove makes the first window or an automatic recentre, then closes done. From the receive path
// (fromFactory false) nothing is returned: a refusal over the limit is logged at WARNING and passed to the
// stream's OnError, and the old window is kept. From the factory a refusal is returned to the caller.
func (c *LiveOptionChain) automaticMove(done chan struct{}, fromFactory bool) error {
	defer func() {
		c.mu.Lock()
		c.moveQueued = false
		c.mu.Unlock()
		close(done)
	}()
	c.op.Lock()
	defer c.op.Unlock()
	price, ok := c.underlyingPrice()
	c.mu.Lock()
	var target decimal.Decimal
	move := false
	if ok && !c.closed {
		if c.centre == nil {
			target, move = price, true
		} else if c.autoRecenter {
			target, move = recenterTarget(c.listed, *c.centre, price)
		}
	}
	c.mu.Unlock()
	if !move {
		return nil
	}
	err := c.moveTo(target, nil)
	if err == nil || fromFactory {
		return err
	}
	var limit *SubscriptionLimitError
	if errors.As(err, &limit) {
		c.s.log.log(context.Background(), logStream, slog.LevelWarn,
			safe("live option chain window not moved (old window kept): "+err.Error()))
		c.s.chainRefused(err)
		return nil
	}
	// The chain or the stream closed meanwhile.
	c.s.log.log(context.Background(), logStream, slog.LevelDebug, safe("live option chain move skipped: "+err.Error()))
	return nil
}

// moveTo moves the window to the listed strike nearest target (op is held): acquire the new keys (over the
// limit this fails and changes nothing), commit, release the dropped keys. fresh is a contract list just read
// from the script master; nil keeps the current one.
func (c *LiveOptionChain) moveTo(target decimal.Decimal, fresh *chainSeries) error {
	c.mu.Lock()
	all, listed := c.series, c.listed
	c.mu.Unlock()
	if fresh != nil {
		all, listed = fresh.contracts, listedOf(fresh.contracts)
	}
	pivot := nearestIndex(listed, target)
	window := windowAround(listed, pivot, c.count)
	low, high := window[0], window[len(window)-1]
	var picked []chainContract
	byKey := map[string]chainContract{}
	var keys []string
	for _, contract := range all {
		if contract.strike.LessThan(low) || contract.strike.GreaterThan(high) {
			continue
		}
		picked = append(picked, contract)
		if _, dup := byKey[contract.key()]; !dup {
			keys = append(keys, contract.key())
		}
		byKey[contract.key()] = contract // two rows with one token: the last one wins
	}
	if c.underlying != "" && !slices.Contains(keys, c.underlying) {
		keys = append(keys, c.underlying)
	}
	before := c.s.engine.heldBy(c)
	var added []string
	for _, k := range keys {
		if !slices.Contains(before, k) {
			added = append(added, k)
		}
	}
	if err := c.s.engine.chainAcquire(c, added); err != nil {
		return err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return &TradeSmartError{Message: chainClosedMessage} // whoever closed it releases what it holds
	}
	if fresh != nil {
		c.series, c.listed = fresh.contracts, listed
	}
	centre := listed[pivot]
	c.centre, c.strikes, c.contracts, c.byKey = &centre, window, picked, byKey
	signal := len(c.pending) > 0 && !c.markerWaiting
	c.markerWaiting = c.markerWaiting || signal
	c.mu.Unlock()
	if signal {
		c.s.chainPending(c) // updates that came in before the commit
	}
	var dropped []string
	for _, k := range c.s.engine.heldBy(c) {
		if !slices.Contains(keys, k) {
			dropped = append(dropped, k)
		}
	}
	if len(dropped) > 0 {
		c.s.engine.chainRelease(c, dropped)
		c.mu.Lock()
		for _, k := range dropped {
			delete(c.updated, k) // their feed has ended: no later instant comes
			delete(c.pending, k)
		}
		c.mu.Unlock()
	}
	return nil
}

// ---- recentre and close ----

// Recenter reads the script master again for the chain's series (strikes listed since are used), then moves
// the window to strike: the new contracts are subscribed first, the dropped ones released after; contracts in
// both windows keep their values. ctx bounds the script-master read.
//
// Errors: a strike that is not a decimal is a *RequestValidationError; the expiry no longer listed an error
// (the chain unchanged); more than 1000 subscriptions a *SubscriptionLimitError (the chain unchanged); a
// closed chain (also one closed meanwhile) or stream a *TradeSmartError; a download failure its error.
func (c *LiveOptionChain) Recenter(ctx context.Context, strike Price) error {
	if c.IsClosed() {
		return &TradeSmartError{Message: chainClosedMessage}
	}
	target, err := chainDecimal(strike, "strike")
	if err != nil {
		return err
	}
	index, err := c.s.chainIndex(ctx, c.exchange)
	if err != nil {
		if c.IsClosed() {
			return &TradeSmartError{Message: chainClosedMessage}
		}
		return err
	}
	expiry := c.expiry
	fresh, err := seriesContracts(index, c.code, c.symbol, &expiry, time.Now())
	if err != nil {
		return err
	}
	c.op.Lock()
	defer c.op.Unlock()
	if c.IsClosed() {
		return &TradeSmartError{Message: chainClosedMessage}
	}
	return c.moveTo(target, &fresh)
}

// Close stops the chain (no further OnUpdate, its feed unregistered, a started automatic move does nothing),
// then, after the window change in progress, releases every key it holds: a u goes out for those no one else
// holds. Idempotent; usable inside OnUpdate and any other handler. A chain the stream closed releases nothing
// (the socket is closing). Always nil.
func (c *LiveOptionChain) Close() error {
	c.stop()
	c.op.Lock()
	defer c.op.Unlock()
	c.mu.Lock()
	abandoned := c.abandoned
	c.mu.Unlock()
	if abandoned {
		return nil
	}
	if held := c.s.engine.heldBy(c); len(held) > 0 {
		c.s.engine.chainRelease(c, held)
	}
	return nil
}

// stop closes the chain: no further update, its feed and its place in the stream's list given up.
func (c *LiveOptionChain) stop() {
	c.mu.Lock()
	first := !c.closed
	c.closed = true
	clear(c.pending)
	c.mu.Unlock()
	c.stopOnce.Do(func() { close(c.stopped) })
	if first {
		c.s.engine.chainUnregister(c)
		c.s.unregisterChain(c)
	}
}

// abandon closes the chain because the stream is closing: nothing is sent and no lock but the chain's own is
// taken (the stream's sink calls it with the engine's lock held).
func (c *LiveOptionChain) abandon() {
	c.mu.Lock()
	if !c.closed {
		c.abandoned = true
	}
	c.closed = true
	clear(c.pending)
	c.mu.Unlock()
	c.stopOnce.Do(func() { close(c.stopped) })
}

// ---- the stream's side ----

// chainsAllowedLocked refuses a chain on a stopped or ended stream (chainsMu is held).
func (s *TradeSmartStream) chainsAllowedLocked() error {
	if s.chainsClosed || s.stopRequested.Load() {
		return &TradeSmartError{Message: closedStreamMessage}
	}
	return nil
}

// registerChain adds c to the stream's chains and its feed to the engine; a stopped stream refuses it.
func (s *TradeSmartStream) registerChain(c *LiveOptionChain) error {
	s.chainsMu.Lock()
	if err := s.chainsAllowedLocked(); err != nil {
		s.chainsMu.Unlock()
		return err
	}
	s.chains = append(s.chains, c)
	s.chainCount.Add(1)
	s.chainsMu.Unlock()
	s.engine.chainRegister(c, c)
	return nil
}

// unregisterChain removes c from the stream's chains.
func (s *TradeSmartStream) unregisterChain(c *LiveOptionChain) {
	s.chainsMu.Lock()
	defer s.chainsMu.Unlock()
	if i := slices.Index(s.chains, c); i >= 0 {
		s.chains = slices.Delete(s.chains, i, i+1)
		s.chainCount.Add(-1)
	}
}

// abandonChains closes every chain because the stream is closing, and refuses new ones. It takes only
// chainsMu and each chain's own lock: the sink calls it with the engine's lock held.
func (s *TradeSmartStream) abandonChains() {
	s.chainsMu.Lock()
	s.chainsClosed = true
	chains := s.chains
	s.chains = nil
	s.chainCount.Store(0)
	s.chainsMu.Unlock()
	for _, c := range chains {
		c.abandon()
	}
}

// chainScriptMaster is the stream's own script master, built on first use: the client's download, cache and
// folder rules, in the stream's configuration and environment.
func (s *TradeSmartStream) chainScriptMaster() *scriptMaster {
	s.chainsMu.Lock()
	defer s.chainsMu.Unlock()
	if s.chainScripts == nil {
		s.chainScripts = newScriptMaster(s.engine.cfg, s.scriptEnv, s.log)
	}
	return s.chainScripts
}

// chainIndex reads the script master of exchange for a chain: refused once the stream is stopped, and a
// download the stop cuts short is the stream's closed error.
func (s *TradeSmartStream) chainIndex(ctx context.Context, exchange Exchange) (*rowIndex, error) {
	s.chainsMu.Lock()
	err := s.chainsAllowedLocked()
	s.chainsMu.Unlock()
	if err != nil {
		return nil, err
	}
	scripts := s.chainScriptMaster()
	linked, cancel := s.engine.linked(ctx)
	defer cancel()
	index, err := scripts.index(linked, exchange)
	if err != nil && ctx.Err() == nil && s.engine.stop.Err() != nil {
		return nil, &TradeSmartError{Message: closedStreamMessage}
	}
	return index, err
}

// chainPending puts c's entry in the dispatch queue (the feed or a move has updates waiting); it only takes
// the queue's lock.
func (s *TradeSmartStream) chainPending(c *LiveOptionChain) {
	if !s.stopRequested.Load() {
		s.queue.putSignal(&streamControl{kind: controlChain, chain: c})
	}
}

// chainRefused passes a refusal of the receive path to OnError, in order with the other handlers.
func (s *TradeSmartStream) chainRefused(err error) {
	if !s.stopRequested.Load() {
		s.queue.putControl(&streamControl{kind: controlRefused, err: err})
	}
}

// launchChainMove runs an automatic move on a goroutine of its own, which Stop waits for; nothing once the
// stream has stopped. The feed calls it with the engine's lock held: it only starts the goroutine.
func (s *TradeSmartStream) launchChainMove(run func()) {
	if queue := s.queueChainMove; queue != nil {
		queue(run)
		return
	}
	s.chainsMu.Lock()
	if s.movesClosed {
		s.chainsMu.Unlock()
		return
	}
	s.chainMoves.Add(1)
	s.chainsMu.Unlock()
	go func() {
		defer s.chainMoves.Done()
		run()
	}()
}

// endChainMoves refuses further automatic moves and waits for those running (they take no I/O and no
// handler, so they end promptly).
func (s *TradeSmartStream) endChainMoves() {
	s.chainsMu.Lock()
	s.movesClosed = true
	s.chainsMu.Unlock()
	s.chainMoves.Wait()
}

// runChain passes c's waiting updates to its OnUpdate (the dispatch goroutine).
func (s *TradeSmartStream) runChain(c *LiveOptionChain) {
	for _, row := range c.takePending() {
		if s.stopRequested.Load() || s.halted.Load() {
			return
		}
		s.raiseUpdate(c, row)
	}
}

// notifyChains runs, after the client's handlers got a touchline message, OnUpdate of the chains holding its
// key (the dispatch goroutine).
func (s *TradeSmartStream) notifyChains(wire *RawObject) {
	if s.chainCount.Load() == 0 {
		return
	}
	key, ok := instrumentOf(wire)
	if !ok {
		return
	}
	s.chainsMu.Lock()
	chains := slices.Clone(s.chains)
	s.chainsMu.Unlock()
	for _, c := range chains {
		if s.stopRequested.Load() || s.halted.Load() {
			return
		}
		if row := c.notifyDelivered(key); row != nil {
			s.raiseUpdate(c, *row)
		}
	}
}

// raiseUpdate runs c's OnUpdate with row, unless c was closed meanwhile.
func (s *TradeSmartStream) raiseUpdate(c *LiveOptionChain, row analytics.ChainRow) {
	if c.onUpdate == nil || c.IsClosed() {
		return
	}
	s.callMessage("OnUpdate", func() { c.onUpdate(c, &row) })
}
