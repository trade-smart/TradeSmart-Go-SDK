//go:build live

package live

import (
	"maps"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

const (
	// capacityOptIn is the second opt-in of the capacity test, "1" to run it: it fills the login's stream and
	// closes any other stream of that login.
	capacityOptIn = "TRADESMART_LIVE_STREAM_CAPACITY"
	// capacity is the SDK's subscription limit.
	capacity = 5000
	// capacityWatch is how long each half of the test collects price updates.
	capacityWatch = 90 * time.Second
)

// served collects the instruments a stream acknowledged, how many prices each sent, and how often the
// stream was disconnected. Safe for concurrent use.
type served struct {
	mu          sync.Mutex
	acked       map[string]bool
	prices      map[string]int
	disconnects int
}

func newServed() *served { return &served{acked: map[string]bool{}, prices: map[string]int{}} }

func (s *served) observe(m tradesmart.StreamMessage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch m := m.(type) {
	case *tradesmart.TouchlineAck:
		if m.Exchange != nil && m.Token != nil {
			s.acked[*m.Exchange+"|"+*m.Token] = true
		}
	case *tradesmart.TouchlineFeed:
		if m.Exchange != nil && m.Token != nil {
			s.prices[*m.Exchange+"|"+*m.Token]++
		}
	}
}

// disconnected starts afresh: what came over the old connection does not count for the replay. Events and
// messages arrive in order.
func (s *served) disconnected() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acked, s.prices = map[string]bool{}, map[string]int{}
	s.disconnects++
}

// seen returns copies of what was collected on the current connection, and the disconnects so far.
func (s *served) seen() (acked map[string]bool, prices map[string]int, disconnects int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.acked), maps.Clone(s.prices), s.disconnects
}

// noteServed logs and records what arrived for the capacity test's instruments.
func noteServed(t *testing.T, when string, acked map[string]bool, prices map[string]int) {
	t.Helper()
	t.Logf("%s: %d of %d acknowledged, %d sent a price", when, len(acked), capacity, len(prices))
	record(t, map[string]any{"when": when, "asked": capacity, "acknowledged": len(acked), "priced": len(prices)})
}

// TestStreamCapacityThroughAReconnect subscribes to as many instruments as the SDK allows, checks that prices
// arrive across the whole list, makes the server drop the stream and checks the same of the replay. Read-only;
// in market hours, with no other stream of the login running.
func TestStreamCapacityThroughAReconnect(t *testing.T) {
	if os.Getenv(capacityOptIn) != "1" {
		t.Skipf("set %s=1 to run it (it closes every other stream of this login)", capacityOptIn)
	}
	order := capacityKeys(scriptRows(t, tradesmart.ExchangeNSE), nfoRows(t), time.Now(), capacity)
	if len(order) < capacity {
		t.Fatalf("only %d instruments to subscribe to, %d are needed", len(order), capacity)
	}
	keys := make([]tradesmart.ScripKey, len(order))
	for i, text := range order {
		key, err := tradesmart.ParseScripKey(text)
		if err != nil {
			t.Fatalf("ParseScripKey: %v", err)
		}
		keys[i] = key
	}
	ctx := callContext(t, 8*time.Minute)
	served := newServed()
	stream := liveStream(ctx, t, &tradesmart.StreamOptions{OnTouchline: served.observe, OnDisconnect: served.disconnected})
	if err := stream.SubscribeTouchline(ctx, keys...); err != nil {
		t.Fatalf("SubscribeTouchline: %v", err)
	}
	waitFor(ctx, capacityWatch, func() bool { return false })
	acked, before, disconnects := served.seen()
	if disconnects != 0 || stream.State() != tradesmart.StreamStateConnected {
		t.Fatalf("the stream was lost by itself (%d disconnects, state %s): another stream of this login is running, "+
			"or the server refused the load", disconnects, stream.State())
	}
	noteServed(t, "after subscribing", acked, before)
	if problem := ackProblem(order, acked); problem != "" {
		t.Fatalf("after subscribing: %s", problem)
	}
	if len(before) == 0 {
		t.Skipf("no price within %s: the market is closed, so nothing is shown about prices", capacityWatch)
	}
	for _, problem := range priceProblems(order, before) {
		t.Errorf("after subscribing: %s", problem)
	}

	// TradeSmart keeps only the newest stream of a login, so a second one makes the server drop this one.
	second := liveStream(ctx, t, nil)
	if err := second.Close(); err != nil { //nolint:contextcheck // Close is Stop with its own 5 s timeout
		t.Fatalf("closing the second stream: %v", err)
	}
	waitFor(ctx, time.Minute, func() bool {
		return stream.ReconnectCount() > 0 && stream.State() == tradesmart.StreamStateConnected
	})
	if stream.ReconnectCount() == 0 {
		t.Fatal("the stream was not dropped and replayed after the second one: the replay was not tested")
	}
	waitFor(ctx, capacityWatch, func() bool { return false })
	acked, after, disconnects := served.seen()
	noteServed(t, "after the reconnect", acked, after)
	if disconnects != 1 || stream.State() != tradesmart.StreamStateConnected {
		t.Fatalf("%d disconnects, want 1; state %s", disconnects, stream.State())
	}
	replay := slices.Sorted(slices.Values(order)) // the order the SDK replays in
	if problem := ackProblem(replay, acked); problem != "" {
		t.Errorf("after the reconnect: %s", problem)
	}
	for _, problem := range replayProblems(replay, before, after) {
		t.Errorf("after the reconnect: %s", problem)
	}
}
