package tradesmart

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"sync"
)

// The bounded, merging hand-off of contract section 9.7 (vectors stream_backlog.json) between a producer and
// one consumer of the stream: a FIFO of messages and control entries. put never blocks: the stream engine
// calls it from its sink, with the engine's lock held, so it only appends or merges, takes no lock but its
// own and never calls the engine.
//
// Once limit entries wait, a touchline or depth feed (tf / df) of an instrument (e, tk) may be merged into a
// waiting entry of the same instrument instead of being appended (latest value per field wins; the entry
// keeps its position). Only the instrument's two newest waiting entries are considered: (a) the newest is a
// feed of the same type: merge into it; (b) the newest is a feed of the other type and the second newest a
// feed of the same type: merge into the second newest and copy the fields the newest's type can carry into
// the newest too. Otherwise it is appended. Acks, order and position updates, unknown messages and control
// entries are never merged; nothing merges across an entry of the same instrument, and nothing at all across
// a control entry (except a live option chain's signal, which carries no values; see putSignal). One
// WARNING when merging starts, one when the backlog falls below max(1, limit/2).

// takeStatus is the result of taking from a backlog.
type takeStatus int

const (
	// takeItem: an entry was taken.
	takeItem takeStatus = iota + 1
	// takeEmpty: nothing waits (tryTake only).
	takeEmpty
	// takeEnded: the backlog has ended and every entry was taken.
	takeEnded
	// takeCancelled: the wait of next ended first.
	takeCancelled
)

// backlogItem is one entry handed out: a message with its wire object (the merged one when something was
// merged into it), or a control entry.
type backlogItem struct {
	msg  StreamMessage
	wire *RawObject
	ctl  *streamControl
}

// backlogEntry is one waiting entry.
type backlogEntry struct {
	msg    StreamMessage
	wire   *RawObject // as received; nil when the frame was not a JSON object
	merged *RawObject // the merged fields, once something was merged in
	// instrument is the e and tk of the wire object ("" when it has not both); feed is tf or df for a
	// touchline or depth feed of an instrument, else "".
	instrument string
	feed       string
	ctl        *streamControl
}

// fields returns the entry's current wire object.
func (e *backlogEntry) fields() *RawObject {
	if e.merged != nil {
		return e.merged
	}
	return e.wire
}

// mergeIn overwrites the entry's fields with the given ones (in place, new keys at the end).
func (e *backlogEntry) mergeIn(from *RawObject, keys []string) {
	if e.merged == nil {
		e.merged = cloneRawObject(e.wire)
	}
	for _, k := range keys {
		value, _ := from.Get(k)
		e.merged.set(k, value)
	}
}

// isIdentityKey reports whether k is an identity key (t, e, tk), which rule b never copies.
func isIdentityKey(k string) bool { return k == "t" || k == "e" || k == "tk" }

// backlog is the queue described at the top of this file. Safe for concurrent use; one consumer at a time
// waits in next.
type backlog struct {
	limit int
	log   sdkLog
	// pc rebuilds merged messages without reporting anything again (each field was reported on receipt).
	pc *parseContext

	mu      sync.Mutex
	entries []*backlogEntry
	head    int
	// recent holds each instrument's waiting entries, newest last: at most the two newest.
	recent map[string][]*backlogEntry
	// carried caches the (feed type, wire key) pairs whose model names the key; bounded by the two models.
	carried  map[string]bool
	merged   int64
	merging  bool
	ended    bool
	terminal error
	// wake is signalled after every put and at the end; the waiting consumer re-checks the queue.
	wake chan struct{}
}

// newBacklog returns an empty backlog; merging starts once limit entries wait (at least 1).
func newBacklog(limit int, log sdkLog) *backlog {
	return &backlog{
		limit: max(1, limit), log: log, pc: newParseContext(),
		recent: map[string][]*backlogEntry{}, carried: map[string]bool{}, wake: make(chan struct{}, 1),
	}
}

// put appends (or merges) one message and its wire object (nil when the frame was not a JSON object).
// Nothing is kept after end. Never blocks.
func (b *backlog) put(msg StreamMessage, wire *RawObject) {
	entry := &backlogEntry{msg: msg, wire: wire}
	if instrument, ok := backlogInstrument(wire); ok {
		entry.instrument = instrument
		switch msg.(type) {
		case *TouchlineFeed:
			entry.feed = "tf"
		case *DepthFeed:
			entry.feed = "df"
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return
	}
	if entry.feed != "" && b.waitingLocked() >= b.limit && b.mergeLocked(entry) {
		return
	}
	b.appendLocked(entry)
}

// putControl appends a control entry; nothing that arrives later merges into an entry before it.
func (b *backlog) putControl(c *streamControl) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return
	}
	clear(b.recent)
	b.appendLocked(&backlogEntry{ctl: c})
}

// putSignal appends a control entry that is not a merge barrier: a live option chain's "updates wait" entry,
// which carries no values (the chain reads its latest ones when the entry is handled) and of which at most one
// per chain waits.
func (b *backlog) putSignal(c *streamControl) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return
	}
	b.appendLocked(&backlogEntry{ctl: c})
}

// end says no more entries will come: once the rest is taken, takes report takeEnded. The first end's err
// is the terminal error (nil: none).
func (b *backlog) end(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return
	}
	b.ended = true
	b.terminal = err
	b.signal()
}

// terminalError is the error of the first end.
func (b *backlog) terminalError() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.terminal
}

// length is the number of waiting entries.
func (b *backlog) length() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.waitingLocked()
}

// mergedCount is how many messages were merged into an earlier waiting entry so far.
func (b *backlog) mergedCount() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.merged
}

// tryTake takes the next entry: takeItem, else takeEmpty, or takeEnded once ended and empty.
func (b *backlog) tryTake() (backlogItem, takeStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.waitingLocked() > 0 {
		return b.popLocked(), takeItem
	}
	if b.ended {
		return backlogItem{}, takeEnded
	}
	return backlogItem{}, takeEmpty
}

// next takes the next entry, waiting for one: takeItem, takeEnded once ended and empty, or takeCancelled
// when done is closed first (a nil done never is). One consumer at a time.
func (b *backlog) next(done <-chan struct{}) (backlogItem, takeStatus) {
	for {
		if item, status := b.tryTake(); status != takeEmpty {
			return item, status
		}
		select {
		case <-b.wake:
		case <-done:
			return backlogItem{}, takeCancelled
		}
	}
}

// drain removes and returns every waiting entry, in order.
func (b *backlog) drain() []backlogItem {
	b.mu.Lock()
	defer b.mu.Unlock()
	items := make([]backlogItem, 0, b.waitingLocked())
	for b.waitingLocked() > 0 {
		items = append(items, b.popLocked())
	}
	return items
}

func (b *backlog) signal() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *backlog) waitingLocked() int { return len(b.entries) - b.head }

func (b *backlog) appendLocked(entry *backlogEntry) {
	b.entries = append(b.entries, entry)
	if entry.instrument != "" {
		mine := append(b.recent[entry.instrument], entry)
		if len(mine) > 2 {
			mine = mine[1:]
		}
		b.recent[entry.instrument] = mine
	}
	b.signal()
}

// mergeLocked applies rule a or b to the feed entry; false when it must be appended.
func (b *backlog) mergeLocked(entry *backlogEntry) bool {
	mine := b.recent[entry.instrument]
	if len(mine) == 0 {
		return false
	}
	newest := mine[len(mine)-1]
	var target *backlogEntry
	switch {
	case newest.feed == entry.feed: // a
		target = newest
	case newest.feed != "" && len(mine) == 2 && mine[0].feed == entry.feed: // b
		target = mine[0]
		// The newest is delivered after the target: it gets the newer values of the fields it can carry.
		held := newest.fields()
		var shared []string
		for _, k := range entry.wire.Keys() {
			if isIdentityKey(k) {
				continue
			}
			if _, has := held.Get(k); has || b.canCarryLocked(newest.feed, k) {
				shared = append(shared, k)
			}
		}
		if len(shared) > 0 {
			newest.mergeIn(entry.wire, shared)
		}
	default:
		return false
	}
	target.mergeIn(entry.wire, entry.wire.Keys())
	target.msg = entry.msg
	b.merged++
	if !b.merging {
		b.merging = true
		b.log.log(context.Background(), logStream, slog.LevelWarn,
			safe("Stream consumer is falling behind ("+strconv.Itoa(b.waitingLocked())+
				" messages waiting); merging market-data updates per instrument"))
	}
	return true
}

func (b *backlog) popLocked() backlogItem {
	entry := b.entries[b.head]
	b.entries[b.head] = nil
	b.head++
	if b.head == len(b.entries) {
		b.entries, b.head = b.entries[:0], 0
	} else if b.head > 64 && b.head*2 >= len(b.entries) {
		b.entries, b.head = append(b.entries[:0], b.entries[b.head:]...), 0
	}
	if entry.instrument != "" {
		if mine := b.recent[entry.instrument]; len(mine) > 0 && mine[0] == entry {
			if len(mine) == 1 {
				delete(b.recent, entry.instrument)
			} else {
				b.recent[entry.instrument] = mine[1:]
			}
		}
	}
	item := b.itemOf(entry)
	if b.merging && b.waitingLocked() < max(1, b.limit/2) {
		b.merging = false
		b.log.log(context.Background(), logStream, slog.LevelWarn,
			safe("Stream consumer caught up ("+strconv.Itoa(b.waitingLocked())+" messages waiting); "+
				strconv.FormatInt(b.merged, 10)+" updates merged so far"))
	}
	return item
}

// itemOf is the entry as an item: a merged message is rebuilt from its merged fields.
func (b *backlog) itemOf(entry *backlogEntry) backlogItem {
	if entry.ctl != nil {
		return backlogItem{ctl: entry.ctl}
	}
	if entry.merged == nil {
		return backlogItem{msg: entry.msg, wire: entry.wire}
	}
	rebuilt, err := parseStreamMessage(entry.merged, b.pc)
	if err != nil || rebuilt == nil || rebuilt.MessageType() != entry.msg.MessageType() {
		// Deliver the latest update rather than nothing.
		b.log.log(context.Background(), logStream, slog.LevelWarn,
			safe("Could not rebuild a merged "+strconv.Quote(entry.msg.MessageType())+" stream message"))
		return backlogItem{msg: entry.msg, wire: entry.merged}
	}
	return backlogItem{msg: rebuilt, wire: entry.merged}
}

// canCarry reports whether the model of feed type t (tf or df) names the wire key k.
func (b *backlog) canCarry(t, k string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.canCarryLocked(t, k)
}

// canCarryLocked finds it by parsing {"t": t, k: null}: a key the model does not name lands in its Extra, and
// a null is absent for every field type, so the probe never fails the record. Only named keys are cached.
func (b *backlog) canCarryLocked(t, k string) bool {
	cacheKey := t + "\x00" + k
	if b.carried[cacheKey] {
		return true
	}
	probe := newRawObject()
	probe.set("t", t)
	probe.set(k, nil)
	msg, err := parseStreamMessage(probe, b.pc)
	if err != nil {
		return false
	}
	var extra *RawObject
	switch m := msg.(type) {
	case *TouchlineFeed:
		extra = m.Extra
	case *DepthFeed:
		extra = m.Extra
	default:
		return false
	}
	if _, unnamed := extra.Get(k); unnamed {
		return false
	}
	b.carried[cacheKey] = true
	return true
}

// backlogInstrument returns the instrument of a wire object: its e and tk, both present and not null.
func backlogInstrument(wire *RawObject) (string, bool) {
	if wire == nil {
		return "", false
	}
	e, hasE := wire.Get("e")
	tk, hasTk := wire.Get("tk")
	if !hasE || !hasTk || e == nil || tk == nil {
		return "", false
	}
	return backlogKeyText(e) + "\x1f" + backlogKeyText(tk), true
}

// backlogKeyText is a value's text: a string as itself, a number as its text, any other value as JSON.
func backlogKeyText(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return string(v)
	}
	var sb strings.Builder
	writeJSONValue(&sb, value)
	return sb.String()
}

// cloneRawObject returns a shallow copy of o (an empty object for nil).
func cloneRawObject(o *RawObject) *RawObject {
	c := newRawObject()
	for _, k := range o.Keys() {
		value, _ := o.Get(k)
		c.set(k, value)
	}
	return c
}
