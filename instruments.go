package tradesmart

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The script master (contract section 8): every instrument of an exchange, from the file TradeSmart
// publishes as {ScriptMasterBaseURL}/{EXCH}_symbols.txt.zip. The download is a GET with the User-Agent (and
// If-Modified-Since for a re-check), no Authorization, no rate limit, on a fresh connection, never retried
// and never redirected (a 3xx is a *ResponseParseError). The file is saved atomically as
// <EXCH>_symbols.txt, stamped with the server's Last-Modified time, and reused while it is fresh (section
// 8.2, freshness.go). A failed re-check of a saved file keeps that file (one WARNING on
// tradesmart.instruments).

// InstrumentsOptions are the optional settings of Instruments. It has none yet; pass nil. It exists so that
// options can be added later without changing the method's signature.
type InstrumentsOptions struct{}

// DownloadInstrumentsOptions are the optional settings of DownloadInstruments; nil means the defaults.
type DownloadInstrumentsOptions struct {
	// DestDir is the folder of the file; "" means ClientConfig.InstrumentsDir, else the user cache folder
	// (%LOCALAPPDATA%\tradesmart\Cache on Windows, $XDG_CACHE_HOME/tradesmart or ~/.cache/tradesmart on
	// Linux and macOS). A leading ~ is the home folder; a relative folder is taken from the current folder.
	DestDir string
	// Force downloads the file even when the saved one is fresh.
	Force bool
}

// Instruments returns every instrument of the exchange: the script master's rows, keyed by its header
// cells (trimmed; the files end with an empty column, key ""), every value a trimmed string, in file order.
// The file is downloaded at most once per daily refresh (goroutines of one client that find it stale at the
// same time share one download) and parsed afresh on every call: the rows are the caller's own. opts may be
// nil.
//
// An unknown exchange is a *RequestValidationError (field exch) and nothing is sent. The errors of
// DownloadInstruments apply; a file that is not UTF-8 text or not valid CSV, or one removed twice before it
// could be read, is a *ResponseParseError.
func (c *TradeSmart) Instruments(ctx context.Context, exchange Exchange, opts *InstrumentsOptions) ([]map[string]string, error) {
	_ = opts
	return runScriptCall(ctx, c, func(ctx context.Context) ([]map[string]string, error) {
		return withFile(ctx, c.scripts, exchange, func(path string) ([]map[string]string, error) {
			return loadScriptMaster(path, exchange)
		})
	})
}

// DownloadInstruments saves the script master of the exchange as <EXCH>_symbols.txt unless the saved file
// is still fresh, and returns its absolute path. opts may be nil.
//
// Errors: an unknown exchange is a *RequestValidationError (field exch), nothing sent; a closed client, or
// an unknown home or current folder, a *ConfigurationError; HTTP 401/403 an *AuthenticationError, 404 a
// *NotFoundError, 429 a *RateLimitError, 5xx a *ServerError, any other 4xx an *APIError (Endpoint
// "script_master"); a redirect, or a body that is not a zip with a .txt file, a *ResponseParseError; a
// timeout a *RequestTimeoutError, another failure a *NetworkError; a cancelled ctx its context error. A
// failed re-check (a network error, a timeout or a 5xx) of a saved file returns that file instead. A file
// that cannot be written returns the file system's error.
func (c *TradeSmart) DownloadInstruments(ctx context.Context, exchange Exchange, opts *DownloadInstrumentsOptions) (string, error) {
	if opts == nil {
		opts = &DownloadInstrumentsOptions{}
	}
	return runScriptCall(ctx, c, func(ctx context.Context) (string, error) {
		return c.scripts.download(ctx, exchange, opts.DestDir, opts.Force)
	})
}

// runScriptCall runs a script-master call as a call of c: refused on a closed client, ended by Close (the
// closed-client error) or by ctx (its error).
func runScriptCall[T any](ctx context.Context, c *TradeSmart, fn func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	callCtx, end, err := c.begin(ctx)
	if err != nil {
		return zero, err
	}
	defer end()
	result, err := fn(callCtx)
	if err != nil {
		if isContextError(err) && callCtx.Err() != nil {
			return zero, c.stopped(ctx, callCtx)
		}
		return zero, err
	}
	return result, nil
}

// scriptMasterEndpoint is the endpoint name script-master errors carry.
const scriptMasterEndpoint = "script_master"

// maxScriptMasterDownloadBytes is the longest script-master download read (64 MiB, the limit of the Java
// and .NET SDKs; the largest real file, the NFO zip, is a few MB). A longer one is abandoned with a
// *NetworkError and nothing is saved.
const maxScriptMasterDownloadBytes = 64 << 20

// maxScriptMasterInflatedBytes is the most bytes the chosen zip member may inflate to (512 MiB, the limit
// of the Java and .NET SDKs, many times the largest real file): a small download that inflates to
// gigabytes (a zip bomb) is a *ResponseParseError and nothing is saved.
const maxScriptMasterInflatedBytes = 512 << 20

// maxScriptMasterZipEntries is the most entries a script-master zip may hold (a real one holds one): more
// is a *ResponseParseError.
const maxScriptMasterZipEntries = 256

// scriptMaster is the script master of one client: the download with the freshness rules, the unzip, the
// atomic save, the parse and the parsed-row cache. Safe for concurrent use; it starts no goroutine.
type scriptMaster struct {
	cfg ClientConfig
	env environment
	log sdkLog
	// now is the clock (freshness, the sidecar stamp).
	now func() time.Time
	// fetch sends one GET; nil means httpFetch (tests answer in memory).
	fetch func(ctx context.Context, url string, header http.Header) (rawResponse, error)
	// downloadLimit, inflateLimit are the size guards (tests lower them).
	downloadLimit, inflateLimit int64
	// rows is the parsed-row cache.
	rows *rowCache

	// gatesMu guards gates: one download at a time per target file, by path.
	gatesMu sync.Mutex
	gates   map[string]chan struct{}
}

func newScriptMaster(cfg ClientConfig, env environment, log sdkLog) *scriptMaster {
	return &scriptMaster{
		cfg:           cfg,
		env:           env,
		log:           log,
		now:           time.Now,
		downloadLimit: maxScriptMasterDownloadBytes,
		inflateLimit:  maxScriptMasterInflatedBytes,
		rows:          newRowCache(),
		gates:         map[string]chan struct{}{},
	}
}

// httpFetch is the download over HTTP: a fresh connection, one attempt, no redirect.
func (s *scriptMaster) httpFetch(ctx context.Context, url string, header http.Header) (rawResponse, error) {
	return downloadOnce(ctx, s.cfg, url, header, s.downloadLimit)
}

// index returns the section 8.4 indexes of the exchange's script master (downloaded or reused, parsed once
// per file version).
func (s *scriptMaster) index(ctx context.Context, exchange Exchange) (*rowIndex, error) {
	code, err := exchangeCode(exchange)
	if err != nil {
		return nil, err
	}
	return withFile(ctx, s, exchange, func(path string) (*rowIndex, error) {
		return s.rows.get(ctx, code, path)
	})
}

// withFile downloads (or reuses) the exchange's file into the default folder and reads it. A file removed
// between the download and the read (a cleanup job, another process) is downloaded once more; removed
// again, a *ResponseParseError (contract section 8.2).
func withFile[T any](ctx context.Context, s *scriptMaster, exchange Exchange, read func(path string) (T, error)) (T, error) {
	var zero T
	path, err := s.download(ctx, exchange, "", false)
	if err != nil {
		return zero, err
	}
	result, err := read(path)
	if !errors.Is(err, fs.ErrNotExist) {
		return result, err
	}
	if path, err = s.download(ctx, exchange, "", false); err != nil {
		return zero, err
	}
	result, err = read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return zero, scriptMasterParseError("script master file " + filepath.Base(path) +
			" was removed before it could be read; download the instruments again")
	}
	return result, err
}

// download saves the exchange's file unless it is fresh and returns its path (DownloadInstruments).
func (s *scriptMaster) download(ctx context.Context, exchange Exchange, destDir string, force bool) (string, error) {
	code, err := exchangeCode(exchange) // checked before any path is built
	if err != nil {
		return "", err
	}
	target, err := scriptMasterTarget(s.env, s.cfg, code, destDir)
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	now := s.now()
	if freshnessDecision(target, force, s.cfg, now).action == freshnessUseCached {
		return target, nil
	}
	release, err := s.gate(ctx, target)
	if err != nil {
		return "", err
	}
	defer release()
	// Decided again: a download that ran while this call waited may have made the file fresh.
	now = s.now()
	decision := freshnessDecision(target, force, s.cfg, now)
	switch decision.action {
	case freshnessUseCached:
		return target, nil
	case freshnessConditional:
		path, gone, err := s.fetchOnce(ctx, code, target, decision.ifModifiedSince, now)
		if !gone {
			return path, err
		}
		s.log.log(ctx, logInstruments, slog.LevelDebug,
			safe("cached "+filepath.Base(target)+" vanished during the re-check; downloading it"))
	}
	path, _, err := s.fetchOnce(ctx, code, target, "", now)
	return path, err
}

// gate waits (within ctx) until no other call of this script master downloads target; release ends the
// wait of the next one.
func (s *scriptMaster) gate(ctx context.Context, target string) (release func(), err error) {
	s.gatesMu.Lock()
	ch, ok := s.gates[target]
	if !ok {
		ch = make(chan struct{}, 1)
		s.gates[target] = ch
	}
	s.gatesMu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// fetchOnce sends one GET (conditional when ifModifiedSince is set) and handles its answer; gone is true
// when a 304 found the file deleted meanwhile (the caller downloads it in full).
func (s *scriptMaster) fetchOnce(ctx context.Context, code, target, ifModifiedSince string, now time.Time) (
	path string, gone bool, err error) {
	header := http.Header{}
	if ifModifiedSince != "" {
		header.Set("If-Modified-Since", ifModifiedSince)
	}
	fetch := s.fetch
	if fetch == nil {
		fetch = s.httpFetch
	}
	url := strings.TrimRight(s.cfg.ScriptMasterBaseURL, "/") + "/" + code + "_symbols.txt.zip"
	conditional := ifModifiedSince != ""
	resp, err := fetch(ctx, url, header)
	if err != nil {
		var failure *sendError
		if !errors.As(err, &failure) {
			return "", false, err // a request that could not be built: nothing sent
		}
		failed := failure.toError(false, scriptMasterEndpoint)
		var network *NetworkError
		var timeout *RequestTimeoutError
		if (errors.As(failed, &network) || errors.As(failed, &timeout)) && s.keepCached(ctx, target, conditional, failed, now) {
			return target, false, nil
		}
		return "", false, failed
	}
	path, gone, err = s.finish(ctx, resp, code, target, conditional, now)
	return path, gone, err
}

// finish handles a download's answer: a 304 to a re-check keeps the file; a 5xx to a re-check of a saved
// file keeps it too; any other error status is the section 8.1 error; a 200 is unzipped and saved.
func (s *scriptMaster) finish(ctx context.Context, resp rawResponse, code, target string, conditional bool,
	now time.Time) (string, bool, error) {
	status := resp.Status
	switch {
	case conditional && status == http.StatusNotModified:
		if !isRegularFile(target) {
			return "", true, nil
		}
		s.markChecked(ctx, target, now) // not modified: the file is left untouched
		return target, false, nil
	case status >= 500:
		failed := downloadStatusError(resp)
		if s.keepCached(ctx, target, conditional, failed, now) {
			return target, false, nil
		}
		return "", false, failed
	case status >= 400:
		return "", false, downloadStatusError(resp)
	case status != http.StatusOK:
		// A 304 answers only a re-check; to a full download it is just not a zip.
		message := "script master download returned HTTP " + strconv.Itoa(status) + ", not a zip file"
		if status >= 300 && status < 400 && status != http.StatusNotModified {
			message = "script master download was redirected (HTTP " + strconv.Itoa(status) +
				"); redirects are never followed"
		}
		return "", false, scriptMasterParseError(message)
	}
	err := writeFileAtomic(target, func(w io.Writer) error {
		return extractTextMember(resp.Body, code, w, s.inflateLimit)
	})
	if err != nil {
		return "", false, err
	}
	s.stampLastModified(ctx, target, resp.Header.Get("Last-Modified"), now)
	s.markChecked(ctx, target, now)
	return target, false, nil
}

// keepCached decides a failed re-check (a network error, a timeout or a 5xx) of a saved file: it keeps the
// file (one WARNING) and records the check, so during an outage the server is asked at most once per
// re-check window. A first or forced download still fails, and so does any failure once the file has gone.
func (s *scriptMaster) keepCached(ctx context.Context, target string, conditional bool, failed error, now time.Time) bool {
	if !conditional || !isRegularFile(target) {
		return false
	}
	s.log.log(ctx, logInstruments, slog.LevelWarn,
		safe("using the cached script master; re-check failed: "+errorClassOf(failed)))
	s.markChecked(ctx, target, now)
	return true
}

// errorClassOf is the contract class name of a download failure, for the WARNING.
func errorClassOf(err error) string {
	switch err.(type) {
	case *RequestTimeoutError:
		return "RequestTimeoutError"
	case *ServerError:
		return "ServerError"
	default:
		return "NetworkError"
	}
}

// markChecked records now as the last server check of target; a failure is logged at DEBUG only.
func (s *scriptMaster) markChecked(ctx context.Context, target string, now time.Time) {
	stamp := checkStampText(now)
	err := writeFileAtomic(checkedPath(target), func(w io.Writer) error {
		_, err := io.WriteString(w, stamp)
		return err
	})
	if err != nil {
		s.log.log(ctx, logInstruments, slog.LevelDebug, safe("Could not record the check time of "+filepath.Base(target)))
	}
}

// stampLastModified sets target's modification time to the server's Last-Modified, never later than now (a
// future-dated header cannot make a stale file look fresh). Without a usable header, or when the time
// cannot be set, the write time stays.
func (s *scriptMaster) stampLastModified(ctx context.Context, target, header string, now time.Time) {
	modified, err := http.ParseTime(strings.TrimSpace(header))
	if header == "" || err != nil {
		return
	}
	if modified.After(now) {
		modified = now
	}
	if err := os.Chtimes(target, modified, modified); err != nil {
		s.log.log(ctx, logInstruments, slog.LevelDebug,
			safe("Could not set the modification time of "+filepath.Base(target)+"; keeping the write time"))
	}
}

// downloadStatusError is the error of a refused download (contract section 8.1): 401/403
// *AuthenticationError, 404 *NotFoundError, 429 *RateLimitError, 5xx *ServerError, any other *APIError.
// Raw is the body when it is a JSON object (redacted); the message holds the status only, never the body.
func downloadStatusError(resp rawResponse) error {
	status := resp.Status
	var raw *RawObject
	if tree, err := parseJSON(resp.Body); err == nil {
		raw, _ = tree.(*RawObject)
	}
	base := apiErrorOf(scriptMasterEndpoint+": HTTP "+strconv.Itoa(status), scriptMasterEndpoint, &status, "", nil, raw)
	switch {
	case status == 401 || status == 403:
		return &AuthenticationError{APIError: base}
	case status == 404:
		return &NotFoundError{APIError: base}
	case status == 429:
		return &RateLimitError{APIError: base}
	case status >= 500:
		return &ServerError{APIError: base}
	default:
		return &base
	}
}

// extractTextMember copies the chosen .txt member of the zip body to w: the first .txt member whose base
// name starts with the exchange code, else the first .txt member (both matched ignoring case; folders
// skipped). Member paths are never used for writing. A body that is not a zip, a damaged member (its CRC-32
// is checked), a zip with more than maxScriptMasterZipEntries entries, no .txt member, or a member that
// inflates past limit bytes is a *ResponseParseError; w's own failure passes through.
func extractTextMember(body []byte, code string, w io.Writer, limit int64) error {
	archive, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return notAZip()
	}
	if len(archive.File) > maxScriptMasterZipEntries {
		return scriptMasterParseError("script master zip holds more than " +
			strconv.Itoa(maxScriptMasterZipEntries) + " entries; nothing was saved")
	}
	var chosen *zip.File
	for _, f := range archive.File {
		name := f.Name[strings.LastIndexAny(f.Name, `/\`)+1:]
		if name == "" || f.FileInfo().IsDir() || !strings.HasSuffix(strings.ToLower(name), ".txt") {
			continue
		}
		if strings.HasPrefix(strings.ToUpper(name), strings.ToUpper(code)) {
			chosen = f
			break
		}
		if chosen == nil {
			chosen = f
		}
	}
	if chosen == nil {
		return scriptMasterParseError("script master zip contains no .txt file")
	}
	member, err := chosen.Open()
	if err != nil {
		return notAZip()
	}
	defer func() { _ = member.Close() }()
	n, err := io.Copy(&writeTarget{w: w}, io.LimitReader(member, limit+1))
	var target *writeTargetError
	switch {
	case errors.As(err, &target):
		return target.err
	case err != nil:
		return notAZip() // damaged deflate data or a CRC-32 mismatch
	case n > limit:
		return scriptMasterParseError("script master zip is larger than the " + strconv.FormatInt(limit, 10) +
			"-byte limit once unzipped; nothing was saved")
	}
	return nil
}

// notAZip is the *ResponseParseError of a body that is not a valid zip.
func notAZip() *ResponseParseError {
	return scriptMasterParseError("script master response is not a valid zip file")
}

// writeTarget marks the destination's own write errors, so they are told apart from a damaged member.
type writeTarget struct{ w io.Writer }

func (t *writeTarget) Write(p []byte) (int, error) {
	n, err := t.w.Write(p)
	if err != nil {
		return n, &writeTargetError{err: err}
	}
	return n, nil
}

// writeTargetError is a write failure of the destination.
type writeTargetError struct{ err error }

func (e *writeTargetError) Error() string { return e.err.Error() }
