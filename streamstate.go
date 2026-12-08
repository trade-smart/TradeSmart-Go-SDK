package tradesmart

import (
	"sync"
	"sync/atomic"
)

// streamTransitionAllowed reports whether contract section 9.6 allows from -> to: DISCONNECTED ->
// CONNECTING -> AUTHENTICATING -> CONNECTED; on loss CONNECTED -> RECONNECTING -> CONNECTED; any state but
// CLOSED -> CLOSED. CLOSED is terminal, and a state never changes to itself.
func streamTransitionAllowed(from, to StreamState) bool {
	if from == StreamStateClosed || from == to {
		return false
	}
	switch to {
	case StreamStateClosed:
		return true
	case StreamStateConnecting:
		return from == StreamStateDisconnected
	case StreamStateAuthenticating:
		return from == StreamStateConnecting
	case StreamStateConnected:
		return from == StreamStateAuthenticating || from == StreamStateReconnecting
	case StreamStateReconnecting:
		return from == StreamStateConnected
	}
	return false
}

// stateMachine is the state of one stream (contract section 9.6). Each transition is reported once to
// report, inside the machine's lock, so reports never overtake each other; report must not block and must
// not call transition. current may be read from any goroutine.
type stateMachine struct {
	mu     sync.Mutex
	state  atomic.Value // StreamState
	report func(StreamState)
}

// newStateMachine returns a machine in DISCONNECTED.
func newStateMachine(report func(StreamState)) *stateMachine {
	m := &stateMachine{report: report}
	m.state.Store(StreamStateDisconnected)
	return m
}

// current returns the state.
func (m *stateMachine) current() StreamState {
	s, _ := m.state.Load().(StreamState)
	return s
}

// transition moves to next and reports it, when section 9.6 allows it; it reports whether the state
// changed (false, and nothing reported, for a forbidden transition).
func (m *stateMachine) transition(next StreamState) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !streamTransitionAllowed(m.current(), next) {
		return false
	}
	m.state.Store(next)
	if m.report != nil {
		m.report(next)
	}
	return true
}
