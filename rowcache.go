package tradesmart

import (
	"context"
	"os"
	"strings"
	"sync"
)

// The parsed-row cache of one client (contract section 8.4), used by the sliced orders, the option Greeks
// and the live option chain; Instruments does not use it and always returns a fresh list. One entry per
// exchange, keyed by the file's path, modification time (ns) and size: a refreshed file is parsed again and
// the old entry dropped. Concurrent first calls for one version parse once (the first caller parses, the
// others wait for it, each within its own ctx). A failed parse reaches every caller waiting for it and is
// not kept, so the next call parses again. Safe for concurrent use; it starts no goroutine.

// rowCache is the parsed-row cache of one client or stream.
type rowCache struct {
	// parse reads and parses a script-master file (loadScriptMaster; tests count the parses).
	parse func(path string, exchange Exchange) ([]map[string]string, error)

	mu      sync.Mutex
	entries map[string]*rowEntry
}

// rowEntry is one version of an exchange's file: done is closed once index or err is set.
type rowEntry struct {
	key   rowFileKey
	done  chan struct{}
	index *rowIndex
	err   error
}

// rowFileKey is a file version.
type rowFileKey struct {
	path  string
	mtime int64
	size  int64
}

func newRowCache() *rowCache {
	return &rowCache{parse: loadScriptMaster, entries: map[string]*rowEntry{}}
}

// get returns the index of path, the script master of the exchange code: the cached one while the file is
// unchanged, else parsed now (once, however many callers ask at the same time). A missing file is an error
// for which errors.Is(err, fs.ErrNotExist) holds.
func (c *rowCache) get(ctx context.Context, code, path string) (*rowIndex, error) {
	// The key is read before the file: content newer than its key only costs a parse more.
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	key := rowFileKey{path: path, mtime: info.ModTime().UnixNano(), size: info.Size()}
	c.mu.Lock()
	entry := c.entries[code]
	first := entry == nil || entry.key != key
	if first {
		entry = &rowEntry{key: key, done: make(chan struct{})}
		c.entries[code] = entry // never two versions of one exchange
	}
	c.mu.Unlock()
	if first {
		c.fill(entry, code, path)
	}
	select {
	case <-entry.done:
		return entry.index, entry.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fill parses path into entry and releases every caller waiting for it. The release is deferred, so a
// parse that panics still ends the others' wait (with a *ResponseParseError; the entry is not kept)
// while the panic goes on to the caller that parsed.
func (c *rowCache) fill(entry *rowEntry, code, path string) {
	finished := false
	defer func() {
		if !finished {
			entry.index, entry.err = nil, scriptMasterParseError("the script master parse did not finish")
		}
		close(entry.done)
		if entry.err != nil {
			c.mu.Lock()
			if c.entries[code] == entry {
				delete(c.entries, code)
			}
			c.mu.Unlock()
		}
	}()
	rows, err := c.parse(path, Exchange(code))
	if err == nil {
		entry.index = buildRowIndex(rows)
	}
	entry.err = err
	finished = true
}

// size is how many exchanges have an entry.
func (c *rowCache) size() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// symbolKey is a (Symbol, Exchange) pair, trimmed and upper-cased.
type symbolKey struct{ symbol, exchange string }

// rowIndex is the indexes of one parsed script master, each in file order. It is shared by every caller and
// must never be changed; a row handed to a user is copied first.
type rowIndex struct {
	// rows is every row, in file order.
	rows []map[string]string
	// options are the option rows (Instrument starting OPT) by TradingSymbol.
	options map[string][]map[string]string
	// futures are the future rows (Instrument starting FUT) by (Symbol, Exchange).
	futures map[symbolKey][]map[string]string
	// instruments is the first row of every TradingSymbol, any instrument.
	instruments map[string]map[string]string
	// series are the option rows by (Symbol, Exchange), every expiry.
	series map[symbolKey][]map[string]string
}

// normalSymbol is text trimmed (Python's str.strip()) and upper-cased.
func normalSymbol(text string) string { return strings.ToUpper(pyStrip(text)) }

// buildRowIndex builds the indexes of rows.
func buildRowIndex(rows []map[string]string) *rowIndex {
	idx := &rowIndex{
		rows:        rows,
		options:     map[string][]map[string]string{},
		futures:     map[symbolKey][]map[string]string{},
		instruments: map[string]map[string]string{},
		series:      map[symbolKey][]map[string]string{},
	}
	for _, row := range rows {
		name := normalSymbol(row["TradingSymbol"])
		if _, seen := idx.instruments[name]; name != "" && !seen {
			idx.instruments[name] = row
		}
		instrument := strings.ToUpper(row["Instrument"])
		key := symbolKey{normalSymbol(row["Symbol"]), normalSymbol(row["Exchange"])}
		switch {
		case strings.HasPrefix(instrument, "OPT"):
			if name != "" {
				idx.options[name] = append(idx.options[name], row)
			}
			idx.series[key] = append(idx.series[key], row)
		case strings.HasPrefix(instrument, "FUT"):
			idx.futures[key] = append(idx.futures[key], row)
		}
	}
	return idx
}

// optionRows are the option rows with this TradingSymbol (trimmed, any case), in file order; empty when
// there is none.
func (x *rowIndex) optionRows(tradingSymbol string) []map[string]string {
	return orEmpty(x.options[normalSymbol(tradingSymbol)])
}

// futureRows are the future rows of one Symbol on one Exchange (trimmed, any case), in file order. A caller
// that needs contract section 10.4's OPT -> FUT fallback asks for each symbol in turn.
func (x *rowIndex) futureRows(symbol, exchange string) []map[string]string {
	return orEmpty(x.futures[symbolKey{normalSymbol(symbol), normalSymbol(exchange)}])
}

// instrumentRow is the first row of any instrument with this TradingSymbol (trimmed, any case): what the
// sliced orders resolve (contract section 5.7).
func (x *rowIndex) instrumentRow(tradingSymbol string) (map[string]string, bool) {
	row, ok := x.instruments[normalSymbol(tradingSymbol)]
	return row, ok
}

// optionSeries are the option rows of one Symbol on one Exchange (trimmed, any case), every expiry, in file
// order: the live option chain's series (contract section 9.9).
func (x *rowIndex) optionSeries(symbol, exchange string) []map[string]string {
	return orEmpty(x.series[symbolKey{normalSymbol(symbol), normalSymbol(exchange)}])
}

// optionSymbols are the Symbols (trimmed, upper-cased) that have option rows on the exchange (any case),
// unordered: the live option chain's no-match hint.
func (x *rowIndex) optionSymbols(exchange string) []string {
	wanted := normalSymbol(exchange)
	out := []string{}
	for key := range x.series {
		if key.exchange == wanted {
			out = append(out, key.symbol)
		}
	}
	return out
}

// orEmpty is rows, or an empty slice for nil.
func orEmpty(rows []map[string]string) []map[string]string {
	if rows == nil {
		return []map[string]string{}
	}
	return rows
}
