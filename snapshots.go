package tradesmart

import (
	"encoding/json"
	"maps"
	"strings"
	"sync"
)

// snapshotStore keeps the merged snapshots of contract section 9.3: per e|tk, the latest value of every
// field (all keys except t) of the tk, tf, dk and df messages, as exact wire text. The reader updates it
// before the message is delivered; any goroutine reads it. Safe for concurrent use.
type snapshotStore struct {
	mu      sync.Mutex
	entries map[string]map[string]string
}

func newSnapshotStore() *snapshotStore {
	return &snapshotStore{entries: map[string]map[string]string{}}
}

// update merges the fields of one message into its instrument's snapshot; a message without a non-empty e
// and tk changes nothing.
func (s *snapshotStore) update(wire *RawObject) {
	key, ok := instrumentOf(wire)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.entries[key]
	if entry == nil {
		entry = make(map[string]string, wire.Len())
		s.entries[key] = entry
	}
	for _, name := range wire.Keys() {
		if name == "t" {
			continue
		}
		value, _ := wire.Get(name)
		entry[name] = snapshotText(name, value)
	}
}

// get returns a copy of the snapshot of key (EXCH|TOKEN as the server sends it), and whether it exists.
func (s *snapshotStore) get(key string) (map[string]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[key]
	if !ok {
		return nil, false
	}
	return maps.Clone(entry), true
}

// instrumentOf returns the e|tk key of a message, and whether both parts are present and not empty.
func instrumentOf(wire *RawObject) (string, bool) {
	if wire == nil {
		return "", false
	}
	exchange, token := wireText(wire, "e"), wireText(wire, "tk")
	if exchange == "" || token == "" {
		return "", false
	}
	return exchange + "|" + token, true
}

// wireText returns a text or number field as its text ("" for any other value or when absent).
func wireText(wire *RawObject, key string) string {
	value, _ := wire.Get(key)
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return string(v)
	}
	return ""
}

// snapshotText is a field's exact wire text: a string as itself, a number as its text, any other value as
// compact JSON; the value of a secret key (at any depth) is masked.
func snapshotText(name string, value any) string {
	if isRedactedKey(name) {
		return redactMask
	}
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return string(v)
	}
	masked, _, err := redactValue(value)
	if err != nil {
		return ""
	}
	var b strings.Builder
	writeJSONValue(&b, masked)
	return b.String()
}
