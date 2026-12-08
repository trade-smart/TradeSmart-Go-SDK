package tradesmart

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// nfoText is a synthetic NFO script master: options of two expiries, futures of two symbols, an option
// whose futures use the OPT -> FUT fallback symbol, and a duplicate trading symbol.
const nfoText = "Exchange,Token,LotSize,Symbol,TradingSymbol,Expiry,Instrument,OptionType,StrikePrice,TickSize,\n" +
	"NFO,1,65,NIFTY,NIFTY25NOV26F,25-NOV-2026,FUTIDX,XX,0,0.10,\n" +
	"NFO,2,65,NIFTY,NIFTY25NOV2626000CE,25-NOV-2026,OPTIDX,CE,26000,0.05,\n" +
	"NFO,3,65,NIFTY,NIFTY25NOV2626000PE,25-NOV-2026,OPTIDX,PE,26000,0.05,\n" +
	"NFO,4,65,nifty ,NIFTY30DEC26F,30-DEC-2026,futidx,XX,0,0.10,\n" +
	"NFO,5,20,BSXOPT,SENSEX26NOV81400CE,26-NOV-2026,OPTIDX,CE,81400,0.05,\n" +
	"NFO,6,20,BSXFUT,SENSEX26NOVFUT,26-NOV-2026,FUTIDX,XX,0,0.05,\n" +
	"NFO,7,1,ACC,ACC-EQ,,EQ,,,0.05,\n" +
	"NFO,8,1,ACC,acc-eq,,EQ,,,0.05,\n"

// writeScriptFile writes text as a script master at dir/<code>_symbols.txt.
func writeScriptFile(t *testing.T, dir, code, text string) string {
	t.Helper()
	path := filepath.Join(dir, code+"_symbols.txt")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// tokens lists the Token of each row.
func tokens(rows []map[string]string) []string {
	out := []string{}
	for _, r := range rows {
		out = append(out, r["Token"])
	}
	return out
}

func TestRowIndexLookups(t *testing.T) {
	path := writeScriptFile(t, t.TempDir(), "NFO", nfoText)
	cache := newRowCache()
	idx, err := cache.get(context.Background(), "NFO", path)
	if err != nil {
		t.Fatal(err)
	}
	if got := tokens(idx.rows); !slices.Equal(got, []string{"1", "2", "3", "4", "5", "6", "7", "8"}) {
		t.Fatalf("rows %q", got)
	}
	if got := tokens(idx.optionRows(" nifty25nov2626000ce")); !slices.Equal(got, []string{"2"}) {
		t.Fatalf("option rows %q", got)
	}
	if got := tokens(idx.futureRows("Nifty", "nfo")); !slices.Equal(got, []string{"1", "4"}) {
		t.Fatalf("future rows %q", got)
	}
	if got := tokens(idx.futureRows("BSXFUT", "NFO")); !slices.Equal(got, []string{"6"}) {
		t.Fatalf("fallback future rows %q", got)
	}
	if got := tokens(idx.futureRows("BSXOPT", "NFO")); len(got) != 0 {
		t.Fatalf("future rows of an option symbol %q", got)
	}
	if row, ok := idx.instrumentRow("ACC-EQ"); !ok || row["Token"] != "7" {
		t.Fatalf("first instrument row %q", row)
	}
	if row, ok := idx.instrumentRow("nifty25nov26f"); !ok || row["Token"] != "1" {
		t.Fatalf("future instrument row %q", row)
	}
	if _, ok := idx.instrumentRow("MISSING"); ok {
		t.Fatal("a missing symbol was found")
	}
	if got := tokens(idx.optionSeries("nifty", "NFO")); !slices.Equal(got, []string{"2", "3"}) {
		t.Fatalf("option series %q", got)
	}
	got := idx.optionSymbols("nfo")
	slices.Sort(got)
	if !slices.Equal(got, []string{"BSXOPT", "NIFTY"}) {
		t.Fatalf("option symbols %q", got)
	}
	if got := idx.optionRows("MISSING"); got == nil || len(got) != 0 {
		t.Fatalf("missing option rows %v", got)
	}
}

// One entry per exchange, keyed by path, modification time and size: an unchanged file is not parsed again,
// a changed one is, and the old entry is dropped.
func TestRowCacheKeepsOneVersionPerExchange(t *testing.T) {
	dir := t.TempDir()
	path := writeScriptFile(t, dir, "NFO", nfoText)
	var parses atomic.Int32
	cache := newRowCache()
	cache.parse = func(p string, e Exchange) ([]map[string]string, error) {
		parses.Add(1)
		return loadScriptMaster(p, e)
	}
	ctx := context.Background()
	first, err := cache.get(ctx, "NFO", path)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := cache.get(ctx, "NFO", path)
	if again != first || parses.Load() != 1 {
		t.Fatalf("parses %d, same %v", parses.Load(), again == first)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	changed, err := cache.get(ctx, "NFO", path)
	if err != nil || changed == first || parses.Load() != 2 {
		t.Fatalf("parses %d, %v", parses.Load(), err)
	}
	other := writeScriptFile(t, dir, "BFO", nfoText)
	if _, err := cache.get(ctx, "BFO", other); err != nil {
		t.Fatal(err)
	}
	if n := cache.size(); n != 2 {
		t.Fatalf("%d entries, want 2", n)
	}
}

// Concurrent first calls parse once; every caller gets the same index.
func TestRowCacheConcurrentFirstCallsParseOnce(t *testing.T) {
	path := writeScriptFile(t, t.TempDir(), "NFO", nfoText)
	var parses atomic.Int32
	release := make(chan struct{})
	cache := newRowCache()
	cache.parse = func(p string, e Exchange) ([]map[string]string, error) {
		parses.Add(1)
		<-release
		return loadScriptMaster(p, e)
	}
	var wg sync.WaitGroup
	results := make([]*rowIndex, 16)
	for i := range results {
		wg.Go(func() {
			idx, err := cache.get(context.Background(), "NFO", path)
			if err != nil {
				t.Error(err)
			}
			results[i] = idx
		})
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if parses.Load() != 1 {
		t.Fatalf("%d parses", parses.Load())
	}
	for _, idx := range results {
		if idx != results[0] || idx == nil {
			t.Fatal("callers got different indexes")
		}
	}
}

// A failed parse reaches the callers waiting for it and is not kept: the next call parses again. A waiting
// caller's ctx ends its wait.
func TestRowCacheFailureIsNotKept(t *testing.T) {
	path := writeScriptFile(t, t.TempDir(), "NFO", nfoText)
	boom := errors.New("parse failed")
	fail := true
	cache := newRowCache()
	cache.parse = func(p string, e Exchange) ([]map[string]string, error) {
		if fail {
			return nil, boom
		}
		return loadScriptMaster(p, e)
	}
	if _, err := cache.get(context.Background(), "NFO", path); !errors.Is(err, boom) {
		t.Fatalf("error %v", err)
	}
	fail = false
	if idx, err := cache.get(context.Background(), "NFO", path); err != nil || len(idx.rows) != 8 {
		t.Fatalf("retry: %v", err)
	}

	release := make(chan struct{})
	started := make(chan struct{})
	blocked := newRowCache()
	blocked.parse = func(p string, e Exchange) ([]map[string]string, error) {
		close(started)
		<-release
		return loadScriptMaster(p, e)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = blocked.get(context.Background(), "NFO", path)
	}()
	<-started // the first caller is parsing
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := blocked.get(ctx, "NFO", path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting caller: %v", err)
	}
	close(release)
	<-done
}

// A parse that panics still ends the wait of every other caller (with an error, not kept), and the panic
// reaches the caller that parsed.
func TestRowCacheParsePanicReleasesTheWaitingCallers(t *testing.T) {
	path := writeScriptFile(t, t.TempDir(), "NFO", nfoText)
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		cache := newRowCache()
		cache.parse = func(string, Exchange) ([]map[string]string, error) {
			<-release
			panic("parse bug")
		}
		panicked := make(chan any, 1)
		go func() {
			defer func() { panicked <- recover() }()
			_, _ = cache.get(context.Background(), "NFO", path)
		}()
		synctest.Wait() // the first caller is parsing
		waited := make(chan error, 1)
		go func() {
			_, err := cache.get(context.Background(), "NFO", path)
			waited <- err
		}()
		synctest.Wait() // the second caller waits for the first
		close(release)
		if got := <-panicked; got != "parse bug" {
			t.Fatalf("the parsing caller recovered %v, want the parse panic", got)
		}
		var parse *ResponseParseError
		if err := <-waited; !errors.As(err, &parse) {
			t.Fatalf("the waiting caller got %v (%T), want a *ResponseParseError", err, err)
		}
		if cache.size() != 0 {
			t.Fatalf("%d entries kept after a parse that panicked, want 0", cache.size())
		}
	})
}

// A missing file is reported as such (the callers download it once more).
func TestRowCacheMissingFile(t *testing.T) {
	_, err := newRowCache().get(context.Background(), "NFO", filepath.Join(t.TempDir(), "NFO_symbols.txt"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("error %v", err)
	}
}

// Two clients keep separate caches.
func TestRowCacheBelongsToTheClient(t *testing.T) {
	a, _, _ := memClient(t, nil)
	b, _, _ := memClient(t, nil)
	if a.scripts == b.scripts || a.scripts.rows == b.scripts.rows {
		t.Fatal("two clients share the script master or its row cache")
	}
}
