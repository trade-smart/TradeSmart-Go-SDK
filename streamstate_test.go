package tradesmart

import (
	"slices"
	"testing"
	"time"
)

var allStreamStates = []StreamState{
	StreamStateDisconnected, StreamStateConnecting, StreamStateAuthenticating, StreamStateConnected,
	StreamStateReconnecting, StreamStateClosed,
}

func TestStreamTransitionsOfTheContract(t *testing.T) {
	allowed := map[[2]StreamState]bool{
		{StreamStateDisconnected, StreamStateConnecting}:   true,
		{StreamStateConnecting, StreamStateAuthenticating}: true,
		{StreamStateAuthenticating, StreamStateConnected}:  true,
		{StreamStateConnected, StreamStateReconnecting}:    true,
		{StreamStateReconnecting, StreamStateConnected}:    true,
		{StreamStateDisconnected, StreamStateClosed}:       true,
		{StreamStateConnecting, StreamStateClosed}:         true,
		{StreamStateAuthenticating, StreamStateClosed}:     true,
		{StreamStateConnected, StreamStateClosed}:          true,
		{StreamStateReconnecting, StreamStateClosed}:       true,
	}
	for _, from := range allStreamStates {
		for _, to := range allStreamStates {
			if got := streamTransitionAllowed(from, to); got != allowed[[2]StreamState{from, to}] {
				t.Errorf("%s -> %s allowed = %v, want %v", from, to, got, !got)
			}
		}
	}
}

func TestStateMachineReportsEachTransitionOnce(t *testing.T) {
	var reported []StreamState
	m := newStateMachine(func(s StreamState) { reported = append(reported, s) })
	if m.current() != StreamStateDisconnected {
		t.Fatalf("initial state %s", m.current())
	}
	path := []StreamState{StreamStateConnecting, StreamStateAuthenticating, StreamStateConnected,
		StreamStateReconnecting, StreamStateConnected, StreamStateReconnecting, StreamStateConnected, StreamStateClosed}
	for _, s := range path {
		if !m.transition(s) {
			t.Fatalf("transition to %s refused from %s", s, m.current())
		}
	}
	if !slices.Equal(reported, path) {
		t.Fatalf("reported %v, want %v", reported, path)
	}
}

func TestStateMachineRefusesForbiddenTransitions(t *testing.T) {
	for _, from := range allStreamStates {
		for _, to := range allStreamStates {
			if streamTransitionAllowed(from, to) {
				continue
			}
			var reported []StreamState
			m := newStateMachine(func(s StreamState) { reported = append(reported, s) })
			m.state.Store(from)
			if m.transition(to) {
				t.Errorf("%s -> %s was made", from, to)
			}
			if m.current() != from || len(reported) != 0 {
				t.Errorf("%s -> %s: state %s, reported %v", from, to, m.current(), reported)
			}
		}
	}
}

func TestClosedIsTerminal(t *testing.T) {
	var reported []StreamState
	m := newStateMachine(func(s StreamState) { reported = append(reported, s) })
	m.transition(StreamStateClosed)
	for _, s := range allStreamStates {
		if m.transition(s) {
			t.Errorf("CLOSED -> %s was made", s)
		}
	}
	if !slices.Equal(reported, []StreamState{StreamStateClosed}) {
		t.Fatalf("reported %v", reported)
	}
}

func TestReconnectDelayOfTheContract(t *testing.T) {
	base, capDelay := time.Second, 60*time.Second
	// U = 0: half the ceiling; U close to 1: almost the ceiling.
	low := func(int64) int64 { return 0 }
	high := func(n int64) int64 { return n - 1 }
	ceilings := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 60}
	for attempt, c := range ceilings {
		ceiling := c * time.Second
		if got := reconnectDelay(attempt, base, capDelay, low); got != ceiling/2 {
			t.Errorf("attempt %d, U=0: %v, want %v", attempt, got, ceiling/2)
		}
		if got := reconnectDelay(attempt, base, capDelay, high); got != ceiling-1 {
			t.Errorf("attempt %d, U~1: %v, want %v", attempt, got, ceiling-1)
		}
	}
	if got := reconnectDelay(10_000, base, capDelay, low); got != 30*time.Second {
		t.Errorf("a huge attempt: %v, want the cap's half", got)
	}
	if got := reconnectDelay(70, time.Duration(1)<<62, time.Duration(1)<<62, low); got != time.Duration(1)<<61 {
		t.Errorf("a huge base: %v", got)
	}
}
