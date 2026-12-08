package tradesmart

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The script master over real loopback HTTP (contract section 8): the download writes the file and its
// sidecar into the cache folder, is never redirected or retried, and a fresh or recently checked file is
// reused without a request.

// nseText is the synthetic NSE script master the test servers serve.
const nseText = "Exchange,Token,LotSize,Symbol,TradingSymbol,Instrument,TickSize,\n" +
	"NSE,22,1,ACC,ACC-EQ,EQ,0.05,\n" +
	"NSE,2885,1,RELIANCE,RELIANCE-EQ,EQ,0.10,\n"

// masterServer serves zip at /<EXCH>_symbols.txt.zip with Last-Modified lastModified, recording requests.
type masterServer struct {
	*trackedServer
	mu       sync.Mutex
	requests []*http.Request
}

func startMasterServer(t *testing.T, zipBody []byte, lastModified time.Time) *masterServer {
	t.Helper()
	s := &masterServer{}
	s.trackedServer = startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, r.Clone(context.Background()))
		s.mu.Unlock()
		if !lastModified.IsZero() {
			w.Header().Set("Last-Modified", lastModified.UTC().Format(http.TimeFormat))
		}
		_, _ = w.Write(zipBody)
	})
	return s
}

func (s *masterServer) seen() []*http.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// instrumentsClient is a client over the in-memory REST transport (so any REST call would show) whose
// script-master downloads go to baseURL over real HTTP, in the environment env.
func instrumentsClient(t *testing.T, env *fakeEnvironment, baseURL string, cfg *ClientConfig) (*TradeSmart, *memTransport, *logRecorder) {
	t.Helper()
	if cfg == nil {
		c := memClientConfig()
		cfg = &c
	}
	cfg.ScriptMasterBaseURL = baseURL
	cfg.ReadTimeout = 5 * time.Second
	rec := newLogRecorder()
	mem := newMemTransport()
	c, err := newWithDeps(testClientID, &Options{AccessToken: NewSecret(testToken), Config: cfg, Logger: slog.New(rec)}, mem, env)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, mem, rec
}

// filesIn lists the names in dir (none when it does not exist).
func filesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestDownloadInstrumentsWritesTheFileAndSidecarInTheCacheFolder(t *testing.T) {
	lastModified := time.Now().Add(-time.Hour).Truncate(time.Second)
	cases := []struct {
		name   string
		setup  func(env *fakeEnvironment)
		folder func(env *fakeEnvironment) string
	}{
		{"windows", func(env *fakeEnvironment) { env.plat = platformWindows },
			func(env *fakeEnvironment) string {
				return filepath.Join(env.vars["LOCALAPPDATA"], "tradesmart", "Cache")
			}},
		{"windows without LOCALAPPDATA", func(env *fakeEnvironment) {
			env.plat = platformWindows
			delete(env.vars, "LOCALAPPDATA")
		}, func(env *fakeEnvironment) string {
			return filepath.Join(env.home, "AppData", "Local", "tradesmart", "Cache")
		}},
		// macOS follows the Linux rule: XDG_CACHE_HOME, else ~/.cache (never ~/Library/Caches).
		{"macos", func(env *fakeEnvironment) {
			env.plat = platformPosix
			delete(env.vars, "XDG_CACHE_HOME")
		}, func(env *fakeEnvironment) string { return filepath.Join(env.home, ".cache", "tradesmart") }},
		{"linux with XDG_CACHE_HOME", func(env *fakeEnvironment) {
			env.plat = platformPosix
			env.vars["XDG_CACHE_HOME"] = posixAbsolute(filepath.Join(env.dir, "xdg"))
		}, func(env *fakeEnvironment) string { return filepath.Join(env.dir, "xdg", "tradesmart") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkNoLeaks(t)
			srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), lastModified)
			env := testEnv(t)
			tc.setup(env)
			c, mem, _ := instrumentsClient(t, env, srv.url, nil)
			path, err := c.DownloadInstruments(context.Background(), Exchange("nse"), nil)
			if err != nil {
				t.Fatal(err)
			}
			folder := tc.folder(env)
			if want := filepath.Join(folder, "NSE_symbols.txt"); path != want {
				t.Fatalf("path %q, want %q", path, want)
			}
			if names := filesIn(t, folder); !slices.Equal(names, []string{"NSE_symbols.txt", "NSE_symbols.txt.checked"}) {
				t.Fatalf("folder holds %q", names)
			}
			content, err := os.ReadFile(path)
			if err != nil || string(content) != nseText {
				t.Fatalf("file %q (%v)", content, err)
			}
			info, err := os.Stat(path)
			if err != nil || !info.ModTime().Equal(lastModified) {
				t.Fatalf("file time %v (%v), want the Last-Modified %v", info.ModTime(), err, lastModified)
			}
			stamp, err := os.ReadFile(path + ".checked")
			if err != nil {
				t.Fatal(err)
			}
			if checked, ok := parseCheckStamp(stamp); !ok || time.Since(checked) > time.Minute {
				t.Fatalf("sidecar %q", stamp)
			}
			reqs := srv.seen()
			if len(reqs) != 1 {
				t.Fatalf("%d requests", len(reqs))
			}
			r := reqs[0]
			if r.Method != http.MethodGet || r.URL.Path != "/NSE_symbols.txt.zip" || r.Header.Get("Authorization") != "" ||
				r.UserAgent() != "tradesmart-go/"+Version || r.Header.Get("If-Modified-Since") != "" {
				t.Fatalf("request %s %s, Authorization %q, User-Agent %q, If-Modified-Since %q", r.Method, r.URL.Path,
					r.Header.Get("Authorization"), r.UserAgent(), r.Header.Get("If-Modified-Since"))
			}
			if mem.count() != 0 {
				t.Fatalf("%d REST requests", mem.count())
			}
			srv.waitForNoOpenConns(t)
		})
	}
}

func TestDownloadInstrumentsRedirectIsNotFollowed(t *testing.T) {
	checkNoLeaks(t)
	other := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Time{})
	srv := startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", other.url+"/NSE_symbols.txt.zip")
		w.WriteHeader(http.StatusFound)
	})
	env := testEnv(t)
	c, _, _ := instrumentsClient(t, env, srv.url, nil)
	_, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
	var parse *ResponseParseError
	if !errors.As(err, &parse) || !strings.Contains(err.Error(), "redirected (HTTP 302); redirects are never followed") {
		t.Fatalf("error %T %v", err, err)
	}
	if n := srv.requests.Load(); n != 1 {
		t.Fatalf("%d requests", n)
	}
	if n := len(other.seen()); n != 0 {
		t.Fatalf("the redirect target was called %d time(s)", n)
	}
	folder, _ := resolveCacheFolder(env, c.cfg)
	if names := filesIn(t, folder); len(names) != 0 {
		t.Fatalf("folder holds %q", names)
	}
}

// A failed download is one request, never retried (the REST read retries do not apply).
func TestDownloadInstrumentsFailureIsOneRequest(t *testing.T) {
	cases := []struct {
		name    string
		handler func(s *trackedServer, w http.ResponseWriter, r *http.Request)
		want    string
	}{
		{"server error", func(_ *trackedServer, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"stat":"Not_Ok","emsg":"down","susertoken":"abc123"}`))
		}, "ServerError"},
		{"rate limited", func(_ *trackedServer, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		}, "RateLimitError"},
		{"teapot", func(_ *trackedServer, w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTeapot)
		}, "APIError"},
		{"connection dropped", func(_ *trackedServer, w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}, "NetworkError"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkNoLeaks(t)
			srv := startTrackedServer(t, tc.handler)
			c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
			_, err := c.DownloadInstruments(context.Background(), ExchangeNFO, nil)
			if errorClassName(err) != tc.want {
				t.Fatalf("error %T %v, want %s", err, err, tc.want)
			}
			if n := srv.requests.Load(); n != 1 {
				t.Fatalf("%d requests, want 1", n)
			}
			if strings.Contains(err.Error(), "abc123") {
				t.Fatalf("a secret in the error: %q", err.Error())
			}
			var api *APIError
			if errors.As(err, &api) {
				if api.Endpoint != "script_master" || api.HTTPStatus == nil {
					t.Fatalf("endpoint %q, status %v", api.Endpoint, api.HTTPStatus)
				}
				if api.Raw != nil && strings.Contains(api.Raw.String(), "abc123") {
					t.Fatalf("a secret in Raw: %s", api.Raw)
				}
			}
		})
	}
}

// A second call within the re-check window sends nothing: a file older than the last daily refresh is used
// while its server check is recent; a file newer than it is used without a check.
func TestDownloadInstrumentsSecondCallWithinTheWindowSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		name         string
		lastModified time.Time
	}{
		{"stale file checked just now", time.Now().Add(-72 * time.Hour).Truncate(time.Second)},
		{"file newer than the last refresh", time.Now().Truncate(time.Second)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkNoLeaks(t)
			srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), tc.lastModified)
			c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
			first, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
			if err != nil {
				t.Fatal(err)
			}
			second, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
			if err != nil || second != first {
				t.Fatalf("second call %q, %v", second, err)
			}
			rows, err := c.Instruments(context.Background(), ExchangeNSE, nil)
			if err != nil || len(rows) != 2 {
				t.Fatalf("rows %q, %v", rows, err)
			}
			if n := len(srv.seen()); n != 1 {
				t.Fatalf("%d requests, want 1", n)
			}
		})
	}
}

// A stale file whose check is older than the window is re-checked with If-Modified-Since; a 304 keeps it.
func TestDownloadInstrumentsRechecksAStaleFile(t *testing.T) {
	checkNoLeaks(t)
	var ims []string
	var mu sync.Mutex
	srv := startTrackedServer(t, func(_ *trackedServer, w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ims = append(ims, r.Header.Get("If-Modified-Since"))
		mu.Unlock()
		w.WriteHeader(http.StatusNotModified)
	})
	cfg := memClientConfig()
	cfg.InstrumentsDir = t.TempDir()
	target := filepath.Join(cfg.InstrumentsDir, "MCX_symbols.txt")
	mtime := time.Date(2026, 11, 9, 1, 30, 0, 0, time.UTC)
	writeCachedFile(t, target, nseText, mtime)
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, &cfg)
	if _, err := c.DownloadInstruments(context.Background(), ExchangeMCX, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DownloadInstruments(context.Background(), ExchangeMCX, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(ims, []string{"Mon, 09 Nov 2026 01:30:00 GMT"}) {
		t.Fatalf("If-Modified-Since %q", ims)
	}
}

// Force downloads a fresh file again; DestDir (with a leading ~) wins over InstrumentsDir; a relative
// DestDir is made absolute against the current folder.
func TestDownloadInstrumentsForceAndDestDir(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "BSE_symbols.txt", nseText), time.Now().Truncate(time.Second))
	env := testEnv(t)
	cfg := memClientConfig()
	cfg.InstrumentsDir = filepath.Join(env.dir, "configured")
	c, _, _ := instrumentsClient(t, env, srv.url, &cfg)
	ctx := context.Background()
	path, err := c.DownloadInstruments(ctx, ExchangeBSE, &DownloadInstrumentsOptions{DestDir: "~/masters"})
	if err != nil || path != filepath.Join(env.home, "masters", "BSE_symbols.txt") {
		t.Fatalf("path %q, %v", path, err)
	}
	if _, err := c.DownloadInstruments(ctx, ExchangeBSE, &DownloadInstrumentsOptions{DestDir: "~/masters", Force: true}); err != nil {
		t.Fatal(err)
	}
	path, err = c.DownloadInstruments(ctx, ExchangeBSE, &DownloadInstrumentsOptions{DestDir: "relative"})
	if err != nil || path != filepath.Join(env.dir, "relative", "BSE_symbols.txt") {
		t.Fatalf("path %q, %v", path, err)
	}
	path, err = c.DownloadInstruments(ctx, ExchangeBSE, nil)
	if err != nil || path != filepath.Join(env.dir, "configured", "BSE_symbols.txt") {
		t.Fatalf("path %q, %v", path, err)
	}
	if n := len(srv.seen()); n != 4 {
		t.Fatalf("%d requests, want 4", n)
	}
}

// A Last-Modified in the future never makes the file look newer than now.
func TestDownloadInstrumentsFutureLastModifiedIsCapped(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Now().Add(240*time.Hour))
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	before := time.Now()
	path, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.ModTime().After(time.Now()) || info.ModTime().Before(before.Add(-time.Second)) {
		t.Fatalf("file time %v (%v)", info.ModTime(), err)
	}
}

// The download's own size limit: a longer body is abandoned, nothing is saved.
func TestDownloadInstrumentsSizeLimit(t *testing.T) {
	checkNoLeaks(t)
	body := zipOf(t, "NSE_symbols.txt", strings.Repeat("Exchange,Token\n", 2000))
	srv := startMasterServer(t, body, time.Time{})
	env := testEnv(t)
	c, _, _ := instrumentsClient(t, env, srv.url, nil)
	if maxScriptMasterDownloadBytes != 64<<20 || c.scripts.downloadLimit != maxScriptMasterDownloadBytes {
		t.Fatalf("download limit %d", c.scripts.downloadLimit)
	}
	c.scripts.downloadLimit = int64(len(body) - 1)
	_, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
	if errorClassName(err) != "NetworkError" || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("error %T %v", err, err)
	}
	folder, _ := resolveCacheFolder(env, c.cfg)
	if names := filesIn(t, folder); len(names) != 0 {
		t.Fatalf("folder holds %q", names)
	}
	c.scripts.downloadLimit = int64(len(body))
	if _, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil); err != nil {
		t.Fatalf("a body at the limit: %v", err)
	}
}

// The zip guards: a member that inflates past the limit, too many entries, no .txt member and a body that
// is not a zip are parse errors that save nothing and leave no temp file.
func TestDownloadInstrumentsZipGuards(t *testing.T) {
	manyEntries := make([]string, 0, 2*(maxScriptMasterZipEntries+1))
	for i := range maxScriptMasterZipEntries + 1 {
		manyEntries = append(manyEntries, "f"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+".bin", "")
	}
	cases := []struct {
		name    string
		body    []byte
		inflate int64
		want    string
	}{
		{"zip bomb", zipOf(t, "NSE_symbols.txt", strings.Repeat("0", 100_000)), 10_000, "larger than the 10000-byte limit once unzipped"},
		{"too many entries", zipOf(t, manyEntries...), maxScriptMasterInflatedBytes, "holds more than"},
		{"no text member", zipOf(t, "NSE_symbols.csv", nseText), maxScriptMasterInflatedBytes, "contains no .txt file"},
		{"not a zip", []byte("<html>maintenance</html>"), maxScriptMasterInflatedBytes, "is not a valid zip file"},
		{"damaged member", corruptZip(t), maxScriptMasterInflatedBytes, "is not a valid zip file"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkNoLeaks(t)
			srv := startMasterServer(t, tc.body, time.Time{})
			env := testEnv(t)
			c, _, _ := instrumentsClient(t, env, srv.url, nil)
			c.scripts.inflateLimit = tc.inflate
			_, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
			var parse *ResponseParseError
			if !errors.As(err, &parse) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %T %v, want %q", err, err, tc.want)
			}
			folder, _ := resolveCacheFolder(env, c.cfg)
			if names := filesIn(t, folder); len(names) != 0 {
				t.Fatalf("folder holds %q", names)
			}
		})
	}
	if maxScriptMasterInflatedBytes != 512<<20 {
		t.Fatalf("inflate limit %d", maxScriptMasterInflatedBytes)
	}
}

// corruptZip is a zip whose member's data no longer matches its CRC-32.
func corruptZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	f, err := w.CreateHeader(&zip.FileHeader{Name: "NSE_symbols.txt", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(nseText)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	i := bytes.Index(data, []byte("RELIANCE"))
	data[i] = 'X'
	return data
}

// The member is the first .txt whose base name starts with the exchange code (any case), else the first
// .txt; member paths are never used for writing.
func TestDownloadInstrumentsMemberChoice(t *testing.T) {
	cases := []struct {
		name    string
		members []string
		want    string
	}{
		{"exchange prefix wins", []string{"readme.txt", "first", "../../evil/nfo_SYMBOLS.TXT", "chosen"}, "chosen"},
		{"first txt otherwise", []string{"notes.csv", "x", "dir/a.TXT", "chosen", "b.txt", "later"}, "chosen"},
		{"folders are skipped", []string{"NFO.txt/", "", "NFO_symbols.txt", "chosen"}, "chosen"},
		{"windows separators", []string{`C:\tmp\NFO_symbols.txt`, "chosen"}, "chosen"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkNoLeaks(t)
			body := zipOf(t, tc.members...)
			srv := startMasterServer(t, body, time.Time{})
			env := testEnv(t)
			c, _, _ := instrumentsClient(t, env, srv.url, nil)
			path, err := c.DownloadInstruments(context.Background(), ExchangeNFO, nil)
			if err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(path)
			if err != nil || string(content) != tc.want {
				t.Fatalf("file %q (%v)", content, err)
			}
			if _, err := os.Stat(filepath.Join(env.dir, "evil")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a member path was used: %v", err)
			}
		})
	}
}

func TestInstrumentsReturnsAFreshListEachCall(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Now().Truncate(time.Second))
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	rows, err := c.Instruments(context.Background(), ExchangeNSE, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"Exchange": "NSE", "Token": "22", "LotSize": "1", "Symbol": "ACC",
		"TradingSymbol": "ACC-EQ", "Instrument": "EQ", "TickSize": "0.05", "": ""}
	if len(rows) != 2 || !maps.Equal(rows[0], want) {
		t.Fatalf("rows %q", rows)
	}
	rows[0]["Token"] = "changed"
	again, err := c.Instruments(context.Background(), ExchangeNSE, &InstrumentsOptions{})
	if err != nil || again[0]["Token"] != "22" {
		t.Fatalf("second call %q, %v", again, err)
	}
}

// An unknown exchange, a closed client and a cancelled ctx send nothing.
func TestInstrumentsRefusalsSendNothing(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Time{})
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	_, err := c.DownloadInstruments(context.Background(), Exchange("XYZ"), nil)
	var invalid *RequestValidationError
	if !errors.As(err, &invalid) || invalid.Errors[0].Loc[0] != "exch" {
		t.Fatalf("unknown exchange: %T %v", err, err)
	}
	if _, err := c.Instruments(context.Background(), Exchange(""), nil); !errors.As(err, &invalid) {
		t.Fatalf("empty exchange: %T %v", err, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.DownloadInstruments(ctx, ExchangeNSE, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %T %v", err, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = c.Instruments(context.Background(), ExchangeNSE, nil)
	var closed *ConfigurationError
	if !errors.As(err, &closed) || !strings.Contains(err.Error(), closedMessage) {
		t.Fatalf("closed: %T %v", err, err)
	}
	if n := len(srv.seen()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

// Close ends a download in flight with the closed-client error and waits for the call to end: when Close
// returns, the call is no longer registered on the client (the goroutine reports its result just after).
func TestCloseEndsADownloadInFlight(t *testing.T) {
	checkNoLeaks(t)
	arrived := make(chan struct{})
	srv := startTrackedServer(t, func(s *trackedServer, _ http.ResponseWriter, r *http.Request) {
		close(arrived)
		s.wait(r)
	})
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	done := make(chan error, 1)
	go func() {
		_, err := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
		done <- err
	}()
	<-arrived
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	inflight := len(c.inflight)
	c.mu.Unlock()
	if inflight != 0 {
		t.Fatalf("Close returned with %d call(s) still in flight", inflight)
	}
	select {
	case err := <-done:
		var closed *ConfigurationError
		if !errors.As(err, &closed) || !strings.Contains(err.Error(), closedMessage) {
			t.Fatalf("error %T %v", err, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the download did not end after Close")
	}
}

// Goroutines of one client that find the same file missing share one download.
func TestConcurrentDownloadsShareOneRequest(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Now().Truncate(time.Second))
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			_, err := c.Instruments(context.Background(), ExchangeNSE, nil)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if n := len(srv.seen()); n != 1 {
		t.Fatalf("%d requests, want 1", n)
	}
}

// A file removed between the download and the read is downloaded once more; removed again, the error asks
// for a new download.
func TestScriptMasterFileRemovedBeforeTheRead(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Now().Truncate(time.Second))
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	reads := 0
	got, err := withFile(context.Background(), c.scripts, ExchangeNSE, func(path string) (int, error) {
		reads++
		if reads == 1 {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := loadScriptMaster(path, ExchangeNSE)
		return len(rows), err
	})
	if err != nil || got != 2 || reads != 2 || len(srv.seen()) != 2 {
		t.Fatalf("rows %d, %v, reads %d, requests %d", got, err, reads, len(srv.seen()))
	}
	_, err = withFile(context.Background(), c.scripts, ExchangeNSE, func(path string) (int, error) {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		_, err := loadScriptMaster(path, ExchangeNSE)
		return 0, err
	})
	var parse *ResponseParseError
	if !errors.As(err, &parse) ||
		err.Error() != "script master file NSE_symbols.txt was removed before it could be read; download the instruments again" {
		t.Fatalf("error %T %v", err, err)
	}
}

// The row cache through the client: one parse per file version, a refreshed file parsed again.
func TestScriptMasterIndexThroughTheClient(t *testing.T) {
	checkNoLeaks(t)
	srv := startMasterServer(t, zipOf(t, "NSE_symbols.txt", nseText), time.Now().Truncate(time.Second))
	c, _, _ := instrumentsClient(t, testEnv(t), srv.url, nil)
	first, err := c.scripts.index(context.Background(), ExchangeNSE)
	if err != nil {
		t.Fatal(err)
	}
	second, err := c.scripts.index(context.Background(), Exchange("nse"))
	if err != nil || second != first {
		t.Fatalf("second index %p (%v), want the cached %p", second, err, first)
	}
	if row, ok := first.instrumentRow(" reliance-eq "); !ok || row["Token"] != "2885" {
		t.Fatalf("instrument row %q", row)
	}
	if _, err := c.DownloadInstruments(context.Background(), ExchangeNSE, &DownloadInstrumentsOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	path, _ := c.DownloadInstruments(context.Background(), ExchangeNSE, nil)
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	third, err := c.scripts.index(context.Background(), ExchangeNSE)
	if err != nil || third == first {
		t.Fatalf("a changed file was not parsed again (%v)", err)
	}
}
