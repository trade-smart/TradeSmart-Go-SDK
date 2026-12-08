package tradesmart

import (
	"context"
	"fmt"
	"log/slog"
	"runtime"
	"strconv"
	"strings"
)

// Delivery (contract sections 9.7 and 9.8): the engine's sink, which only enqueues, and the dispatch
// goroutine, which runs the handlers one at a time in arrival order and then passes each message on to the
// range loop.
//
// Locks: the sink runs with the engine's lock held and takes only the dispatch queue's own lock. The
// delivery lock (dmu) is taken before a queue's lock, never the other way round, and nothing holding it
// calls the engine or a handler. Handlers run with no lock held, so they may call the engine (subscribe,
// stop) freely.

// controlKind is the kind of a control entry of the dispatch queue.
type controlKind int

const (
	// controlState runs OnStateChange.
	controlState controlKind = iota + 1
	// controlConnect runs OnConnect.
	controlConnect
	// controlReconnect runs OnReconnect.
	controlReconnect
	// controlDisconnect runs OnDisconnect.
	controlDisconnect
	// controlError passes the terminal error to OnError.
	controlError
	// controlRefused passes a live option chain's refusal in the receive path to OnError.
	controlRefused
	// controlChain runs a live option chain's waiting updates (OnUpdate).
	controlChain
)

// streamControl is one event for the handlers besides a message.
type streamControl struct {
	kind  controlKind
	state StreamState
	err   error
	chain *LiveOptionChain
}

// sink is the engine's sink (called with the engine's lock held): it only enqueues. Messages are kept only
// for a consumer (a message handler, or a range loop that has started); state changes become the
// OnStateChange, OnConnect, OnReconnect and OnDisconnect entries; the end adds the terminal error and ends
// the queue. wasConnected and connectedBefore are touched only here.
func (s *TradeSmartStream) sink(ev streamEvent) {
	switch ev.kind {
	case eventMessage:
		if s.keepMessages || s.loopActive.Load() || (s.chainCount.Load() > 0 && isTouchline(ev.msg)) {
			s.queue.put(ev.msg, ev.wire)
		}
	case eventState:
		s.queue.putControl(&streamControl{kind: controlState, state: ev.state})
		switch {
		case ev.state == StreamStateConnected:
			s.wasConnected = true
			s.queue.putControl(&streamControl{kind: controlConnect})
			if s.connectedBefore {
				s.queue.putControl(&streamControl{kind: controlReconnect})
			}
			s.connectedBefore = true
		case (ev.state == StreamStateReconnecting || ev.state == StreamStateClosed) && s.wasConnected:
			s.wasConnected = false // one OnDisconnect per disconnection
			s.queue.putControl(&streamControl{kind: controlDisconnect})
		}
	case eventEnded:
		s.abandonChains() // the stream has ended: its chains go with it, no u
		if ev.err != nil {
			s.queue.putControl(&streamControl{kind: controlError, err: ev.err})
		}
		s.queue.end(ev.err)
	}
}

// ensureDispatcher starts the dispatch goroutine, once.
func (s *TradeSmartStream) ensureDispatcher() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dispatching {
		return
	}
	s.dispatching = true
	go s.dispatch()
}

// dispatch is the dispatch goroutine: it handles the queue's entries one at a time until the queue has
// ended and every entry was handled (or the handlers were abandoned).
func (s *TradeSmartStream) dispatch() {
	s.dispatcherID.Store(currentGoroutineID())
	done := false
	defer func() {
		if !done {
			// A handler ended the goroutine (runtime.Goexit): nothing more can be dispatched, so the stream
			// ends as a Stop inside a handler does, and Run and the range loop report why.
			s.stopRequested.Store(true)
			s.abandonChains()
			s.closeFromHandler()
			s.abandon("a stream handler ended the dispatch goroutine; the remaining handlers were abandoned",
				&TradeSmartError{Message: "a stream handler ended the dispatch goroutine; the stream was stopped"})
		}
		close(s.dispatcherExited)
	}()
	for {
		item, status := s.claim()
		if status != takeItem {
			s.finishDelivery()
			done = true
			return
		}
		if item.ctl != nil {
			s.runControl(item.ctl)
		} else {
			s.deliver(item.msg, item.wire)
		}
	}
}

// claim takes the next entry, waiting for one, and records a message as in flight in the same step under the
// delivery lock that abandon drains under: a message is always either waiting or in flight, never lost.
// takeEnded once the queue has ended and is empty, or the handlers were abandoned.
func (s *TradeSmartStream) claim() (backlogItem, takeStatus) {
	for {
		s.dmu.Lock()
		if s.abandoned {
			s.dmu.Unlock()
			return backlogItem{}, takeEnded
		}
		item, status := s.queue.tryTake()
		if status == takeItem && item.msg != nil {
			s.inFlight = &item
		}
		s.dmu.Unlock()
		if status != takeEmpty {
			return item, status
		}
		<-s.queue.wake
	}
}

// deliver runs the handlers of one message (none once Stop was called), then passes it to the range loop.
func (s *TradeSmartStream) deliver(msg StreamMessage, wire *RawObject) {
	if s.stopRequested.Load() {
		s.dmu.Lock()
		s.countSkippedLocked(msg)
		s.dmu.Unlock()
	} else {
		h := &s.h
		// Stop can come between the handlers of one message: the later ones are then skipped (callMessage),
		// and a message none of whose handlers ran is counted as skipped.
		var ran, skipped bool
		messageCall := func(name string, fn func()) {
			if s.callMessage(name, fn) {
				ran = true
			} else if s.stopRequested.Load() {
				skipped = true
			}
		}
		if h.OnMessage != nil {
			messageCall("OnMessage", func() { h.OnMessage(msg) })
		}
		switch m := msg.(type) {
		case *TouchlineAck, *TouchlineFeed:
			if h.OnTouchline != nil {
				messageCall("OnTouchline", func() { h.OnTouchline(msg) })
			}
			s.notifyChains(wire) // OnUpdate follows the client's own handler
		case *DepthAck, *DepthFeed:
			if h.OnDepth != nil {
				messageCall("OnDepth", func() { h.OnDepth(msg) })
			}
		case *OrderUpdate:
			if h.OnOrderUpdate != nil {
				messageCall("OnOrderUpdate", func() { h.OnOrderUpdate(m) })
			}
		case *PositionAck, *PositionUpdate:
			if h.OnPosition != nil {
				messageCall("OnPosition", func() { h.OnPosition(msg) })
			}
		}
		if skipped && !ran {
			s.dmu.Lock()
			s.countSkippedLocked(msg)
			s.dmu.Unlock()
		}
	}
	s.dmu.Lock()
	defer s.dmu.Unlock()
	if s.abandoned {
		return // abandon passed it on
	}
	s.inFlight = nil
	if s.loopActive.Load() {
		s.loop.put(msg, wire)
	}
}

// runControl runs the handler of one control entry; these run after Stop too.
func (s *TradeSmartStream) runControl(c *streamControl) {
	h := &s.h
	switch c.kind {
	case controlState:
		if h.OnStateChange != nil {
			s.call("OnStateChange", func() { h.OnStateChange(c.state) }, false)
		}
	case controlConnect:
		if h.OnConnect != nil {
			s.call("OnConnect", h.OnConnect, true)
		}
	case controlReconnect:
		if h.OnReconnect != nil {
			s.call("OnReconnect", h.OnReconnect, true)
		}
	case controlDisconnect:
		if h.OnDisconnect != nil {
			s.call("OnDisconnect", h.OnDisconnect, true)
		}
	case controlError, controlRefused:
		s.reportError(c.err)
	case controlChain:
		if !s.stopRequested.Load() {
			s.runChain(c.chain)
		}
	}
}

// call runs one handler. A panic is recovered and logged at ERROR with its type only (never its value),
// then passed to OnError when report is set.
func (s *TradeSmartStream) call(name string, fn func(), report bool) {
	s.runHandler(name, fn, report, false)
}

// callMessage runs one message handler (OnMessage, OnTouchline, OnDepth, OnOrderUpdate, OnPosition, a live
// chain's OnUpdate) as call does, reporting a panic to OnError, unless Stop was called; it reports whether
// the handler ran.
func (s *TradeSmartStream) callMessage(name string, fn func()) bool {
	return s.runHandler(name, fn, true, true)
}

// runHandler runs one handler and reports whether it ran. The call is numbered before a message handler
// checks for Stop, and Stop sets its flag before it reads the count, so a message handler numbered after
// Stop was called always sees the flag and is skipped: no message handler starts after Stop, not even
// between the handlers of one message.
func (s *TradeSmartStream) runHandler(name string, fn func(), report, message bool) bool {
	if s.halted.Load() {
		return false // the handlers were abandoned
	}
	var failure error
	number := s.handlerCalls.Add(1)
	if message && s.stopRequested.Load() {
		return false
	}
	s.runningCall.Store(number)
	func() {
		defer func() {
			s.runningCall.Store(0)
			if r := recover(); r != nil {
				s.log.log(context.Background(), logStream, slog.LevelError,
					safe(name+" handler panicked ("+fmt.Sprintf("%T", r)+")"))
				failure = handlerPanicError(name, r)
			}
		}()
		fn()
	}()
	if failure != nil && report {
		s.reportError(failure)
	}
	return true
}

// reportError passes err to OnError; a panic there is only logged.
func (s *TradeSmartStream) reportError(err error) {
	if s.h.OnError != nil {
		s.call("OnError", func() { s.h.OnError(err) }, false)
	}
}

// handlerPanicError is what OnError gets for a handler panic: the panic value itself when it is an error,
// else an error naming the handler and holding the value (the user's own value; the SDK never logs it).
func handlerPanicError(name string, r any) error {
	if err, ok := r.(error); ok {
		return err
	}
	return fmt.Errorf("tradesmart: %s handler panicked: %v", name, r)
}

// finishDelivery ends delivery after the queue has ended and every entry was handled: the range loop ends
// with the terminal error, and the skipped messages are logged.
func (s *TradeSmartStream) finishDelivery() {
	s.dmu.Lock()
	if s.finished || s.abandoned {
		s.dmu.Unlock()
		return
	}
	s.finished = true
	s.terminal = s.queue.terminalError()
	s.loop.end(s.terminal)
	s.dmu.Unlock()
	s.logSkipped()
	close(s.deliveryDone)
}

// abandon gives up on a dispatch goroutine still inside a handler (Stop's context ended) or ended by one: no
// handler runs any more, the message in flight and those waiting still reach the range loop, which then ends
// with terminal, or with the error that ended the stream when terminal is nil.
func (s *TradeSmartStream) abandon(reason string, terminal error) {
	s.dmu.Lock()
	if s.finished || s.abandoned {
		s.dmu.Unlock()
		return
	}
	s.abandoned = true
	s.halted.Store(true)
	keep := s.loopActive.Load()
	if s.inFlight != nil {
		if keep {
			s.loop.put(s.inFlight.msg, s.inFlight.wire)
		}
		s.inFlight = nil
	}
	for _, item := range s.queue.drain() {
		if item.msg == nil {
			continue
		}
		s.countSkippedLocked(item.msg)
		if keep {
			s.loop.put(item.msg, item.wire)
		}
	}
	s.terminal = s.queue.terminalError()
	if terminal != nil {
		s.terminal = terminal
	}
	s.queue.end(nil) // wakes the dispatch goroutine if it waits
	s.loop.end(s.terminal)
	s.dmu.Unlock()
	s.log.log(context.Background(), logStream, slog.LevelWarn, safe(reason))
	s.logSkipped()
	close(s.deliveryDone)
}

// countSkippedLocked counts a message that never reaches the message handlers (the stream was stopped).
func (s *TradeSmartStream) countSkippedLocked(msg StreamMessage) {
	if !s.keepMessages {
		return
	}
	s.skipped++
	switch msg.(type) {
	case *OrderUpdate, *PositionUpdate:
		s.skippedUpdates++
	}
}

// logSkipped logs the skipped messages once, at DEBUG (contract section 9.8).
func (s *TradeSmartStream) logSkipped() {
	s.dmu.Lock()
	if s.skipLogged || s.skipped == 0 {
		s.dmu.Unlock()
		return
	}
	s.skipLogged = true
	skipped, updates := s.skipped, s.skippedUpdates
	s.dmu.Unlock()
	s.log.log(context.Background(), logStream, slog.LevelDebug,
		safe("stream stopped: "+strconv.FormatInt(skipped, 10)+" received messages were not delivered to the "+
			"callbacks ("+strconv.FormatInt(updates, 10)+" order/position updates)"))
}

// onDispatcher reports whether the caller runs on the stream's dispatch goroutine (inside a handler).
func (s *TradeSmartStream) onDispatcher() bool {
	id := s.dispatcherID.Load()
	return id != 0 && id == currentGoroutineID()
}

// currentGoroutineID returns the id of the calling goroutine, read from the header of its stack trace
// ("goroutine 18 [running]:"); 0 if it cannot be read.
func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	text := strings.TrimPrefix(string(buf[:n]), "goroutine ")
	end := strings.IndexByte(text, ' ')
	if end <= 0 {
		return 0
	}
	id, err := strconv.ParseUint(text[:end], 10, 64)
	if err != nil {
		return 0
	}
	return id
}

// isTouchline reports whether msg is a touchline message (tk or tf).
func isTouchline(msg StreamMessage) bool {
	switch msg.(type) {
	case *TouchlineAck, *TouchlineFeed:
		return true
	}
	return false
}
