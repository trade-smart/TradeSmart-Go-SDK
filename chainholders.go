package tradesmart

import (
	"context"
	"log/slog"
	"slices"
	"time"
)

// The holders of touchline keys (contract sections 9.4 and 9.9; vectors chain_holders.json): the client
// itself (one holder however often it subscribes) and each live option chain. The replay and the 5000 limit
// use the union of every holder's keys, each key counted once. The engine keeps one table under its lock.
//
//   - The client's subscribe always sends t for every key given and makes the client a holder.
//   - The client's unsubscribe removes the client as a holder of the keys given and sends u only for those of
//     them that no chain holds.
//   - A chain sends t only for keys no one held before it, and u only for keys it was the last holder of.
//   - A tk / tf is withheld from the client's handlers only when its key is held by a chain and not by the
//     client.

// holderTable is the holder registry; not safe for concurrent use (the engine's lock guards it).
type holderTable struct {
	// client holds the keys the client holds.
	client map[string]struct{}
	// chains holds each chain holder's keys.
	chains map[any]map[string]struct{}
	// refs counts each held key's holders (the client counts once); a key with no holder is absent.
	refs map[string]int
}

func newHolderTable() *holderTable {
	return &holderTable{client: map[string]struct{}{}, chains: map[any]map[string]struct{}{}, refs: map[string]int{}}
}

// held reports whether some holder holds key.
func (h *holderTable) held(key string) bool { return h.refs[key] > 0 }

// clientHolds reports whether the client holds key.
func (h *holderTable) clientHolds(key string) bool {
	_, ok := h.client[key]
	return ok
}

// chainHolds reports whether at least one chain holds key.
func (h *holderTable) chainHolds(key string) bool {
	n := h.refs[key]
	if h.clientHolds(key) {
		n--
	}
	return n > 0
}

// delivers reports whether a touchline message of key reaches the client's handlers: the client holds it,
// or no chain does.
func (h *holderTable) delivers(key string) bool { return h.clientHolds(key) || !h.chainHolds(key) }

// size is the number of distinct held keys.
func (h *holderTable) size() int { return len(h.refs) }

// keys returns every held key, sorted.
func (h *holderTable) keys() []string { return sortedKeysOf(h.refs) }

// clientAdd makes the client a holder of keys.
func (h *holderTable) clientAdd(keys []string) {
	for _, k := range keys {
		if _, ok := h.client[k]; !ok {
			h.client[k] = struct{}{}
			h.refs[k]++
		}
	}
}

// clientRemove removes the client as a holder of keys and returns those of them that no chain holds (the
// keys to send u for), in order.
func (h *holderTable) clientRemove(keys []string) []string {
	out := []string{}
	for _, k := range keys {
		if _, ok := h.client[k]; ok {
			delete(h.client, k)
			h.unref(k)
		}
		if !h.chainHolds(k) {
			out = append(out, k)
		}
	}
	return out
}

// acquire makes holder a holder of keys and returns the keys that had no holder before (the keys to send t
// for), in order.
func (h *holderTable) acquire(holder any, keys []string) []string {
	mine := h.chains[holder]
	if mine == nil {
		mine = map[string]struct{}{}
		h.chains[holder] = mine
	}
	first := []string{}
	for _, k := range keys {
		if _, ok := mine[k]; ok {
			continue
		}
		mine[k] = struct{}{}
		if h.refs[k] == 0 {
			first = append(first, k)
		}
		h.refs[k]++
	}
	return first
}

// release removes holder as a holder of keys and returns the keys left without a holder (the keys to send u
// for), in order. Keys holder does not hold are ignored.
func (h *holderTable) release(holder any, keys []string) []string {
	mine := h.chains[holder]
	last := []string{}
	for _, k := range keys {
		if _, ok := mine[k]; !ok {
			continue
		}
		delete(mine, k)
		if h.unref(k) {
			last = append(last, k)
		}
	}
	if len(mine) == 0 {
		delete(h.chains, holder)
	}
	return last
}

// drop forgets holder and its keys without returning any (the stream is closing: nothing is sent).
func (h *holderTable) drop(holder any) {
	for k := range h.chains[holder] {
		h.unref(k)
	}
	delete(h.chains, holder)
}

// holds reports whether holder holds key.
func (h *holderTable) holds(holder any, key string) bool {
	_, ok := h.chains[holder][key]
	return ok
}

// heldBy returns the keys holder holds, sorted.
func (h *holderTable) heldBy(holder any) []string { return sortedKeysOf(h.chains[holder]) }

// extra is how many of keys no holder holds yet (distinct).
func (h *holderTable) extra(keys []string) int {
	n := 0
	seen := map[string]struct{}{}
	for _, k := range keys {
		if _, dup := seen[k]; dup || h.held(k) {
			continue
		}
		seen[k] = struct{}{}
		n++
	}
	return n
}

// unref drops one holder of k and reports whether k has none left.
func (h *holderTable) unref(k string) bool {
	h.refs[k]--
	if h.refs[k] <= 0 {
		delete(h.refs, k)
		return true
	}
	return false
}

// sortedKeysOf returns the keys of m, sorted.
func sortedKeysOf[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ---- the chains' side of the stream engine ----

// chainFeed receives the touchline messages of the keys its chain holds. The engine calls it on the reader
// goroutine with its lock held: it must only record and enqueue, never block, call the engine or run user
// code.
type chainFeed interface {
	// touchline reports a tk or tf of key received at at; delivered says whether it also reaches the client's
	// handlers.
	touchline(key string, at time.Time, delivered bool)
}

// feedChainsLocked hands a touchline message to the feeds of the chains holding its key (the lock is held)
// and reports whether it also goes to the client's handlers: it is withheld when a chain holds its key and
// the client does not (contract section 9.4). A feed that panics is logged at ERROR and the reader goes on.
func (e *streamEngine) feedChainsLocked(wire *RawObject) bool {
	key, ok := instrumentOf(wire)
	if !ok || !e.holders.chainHolds(key) {
		return true
	}
	delivered := e.holders.delivers(key)
	if len(e.feeds) == 0 {
		return delivered
	}
	at := time.Now()
	for holder, feed := range e.feeds {
		if e.holders.holds(holder, key) {
			e.feedOne(feed, key, at, delivered)
		}
	}
	return delivered
}

// feedOne calls one feed, recovering a panic (defensive: a feed only records).
func (e *streamEngine) feedOne(feed chainFeed, key string, at time.Time, delivered bool) {
	defer func() {
		if r := recover(); r != nil {
			e.log.log(context.Background(), logStream, slog.LevelError, safe("live option chain feed failed"))
		}
	}()
	feed.touchline(key, at, delivered)
}

// chainAcquire makes holder (a live chain) a holder of keys (EXCH|TOKEN wire keys); when CONNECTED, a t goes
// out for the keys that had no holder. Over the limit of 5000 subscriptions it is a *SubscriptionLimitError
// and nothing is registered or sent; on a closed stream a *TradeSmartError.
func (e *streamEngine) chainAcquire(holder any, keys []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return &TradeSmartError{Message: closedStreamMessage}
	}
	if len(keys) == 0 {
		return nil
	}
	if err := e.checkLimitLocked(keys, nil); err != nil {
		return err
	}
	if first := e.holders.acquire(holder, keys); len(first) > 0 {
		e.sendLocked(keyedFrames("t", first)...)
	}
	return nil
}

// chainRelease removes holder as a holder of keys; when CONNECTED, a u goes out for the keys left without a
// holder. Once the stream is closing it does nothing.
func (e *streamEngine) chainRelease(holder any, keys []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closing {
		return
	}
	if last := e.holders.release(holder, keys); len(last) > 0 {
		e.sendLocked(keyedFrames("u", last)...)
	}
}

// chainRegister makes feed receive holder's touchline messages from now on.
func (e *streamEngine) chainRegister(holder any, feed chainFeed) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.feeds[holder] = feed
}

// chainUnregister stops holder's feed; the keys it holds stay held.
func (e *streamEngine) chainUnregister(holder any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.feeds, holder)
}

// isHeld reports whether some holder (the client or a chain) holds the touchline key.
func (e *streamEngine) isHeld(key string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.holders.held(key)
}

// heldBy returns the touchline keys holder holds, sorted.
func (e *streamEngine) heldBy(holder any) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.holders.heldBy(holder)
}

// sendLocked queues frames, in order, when CONNECTED (the lock is held); otherwise the replay sends the
// registry.
func (e *streamEngine) sendLocked(frames ...[]byte) {
	if e.conn != nil && e.machine.current() == StreamStateConnected {
		e.conn.outbox = append(e.conn.outbox, frames...)
		e.conn.signal()
	}
}
