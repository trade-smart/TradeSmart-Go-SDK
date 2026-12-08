package tradesmart

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Script-master freshness (contract section 8.2; vector script_master_freshness.json):
//
//   - no file, or Force: a full download;
//   - a file modified at or after the last daily refresh (ScriptMasterRefreshTime IST today, or yesterday
//     before that time): used, no request;
//   - an older file whose server check (the .checked sidecar) is less than ScriptMasterRecheckMinutes old:
//     used, no request; a sidecar that is unreadable, not ASCII, not an ISO 8601 stamp with a zone, or in the
//     future counts as no check;
//   - otherwise a conditional GET with If-Modified-Since = the file's modification time.
//
// Also here: the sidecar stamp, the HTTP dates and the atomic file writer of the cache.

// freshnessAction is what a download call does.
type freshnessAction int

const (
	// freshnessFull downloads the file in full: there is none, or Force.
	freshnessFull freshnessAction = iota
	// freshnessUseCached uses the saved file and sends nothing.
	freshnessUseCached
	// freshnessConditional asks the server whether the file changed (If-Modified-Since).
	freshnessConditional
)

// freshness is the decision for one saved file: the action and, for a conditional request, the
// If-Modified-Since value (the file's modification time as an HTTP date).
type freshness struct {
	action          freshnessAction
	ifModifiedSince string
}

// freshnessDecision decides whether the script master at target needs a request at now.
func freshnessDecision(target string, force bool, cfg ClientConfig, now time.Time) freshness {
	info, err := os.Stat(target)
	if force || err != nil || !info.Mode().IsRegular() {
		return freshness{action: freshnessFull}
	}
	modified := info.ModTime()
	if !modified.Before(lastRefresh(now, cfg.ScriptMasterRefreshTime)) {
		return freshness{action: freshnessUseCached}
	}
	if checked, ok := lastChecked(target); ok {
		age := now.Sub(checked)
		if age >= 0 && age < time.Duration(cfg.ScriptMasterRecheckMinutes)*time.Minute {
			return freshness{action: freshnessUseCached}
		}
	}
	return freshness{action: freshnessConditional, ifModifiedSince: httpDate(modified)}
}

// lastRefresh is the most recent daily refresh (refreshTime "HH:MM", IST, validated by the configuration)
// at or before now.
func lastRefresh(now time.Time, refreshTime string) time.Time {
	hour, _ := strconv.Atoi(refreshTime[:2])
	minute, _ := strconv.Atoi(refreshTime[3:])
	local := now.In(IST)
	today := time.Date(local.Year(), local.Month(), local.Day(), hour, minute, 0, 0, IST)
	if now.Before(today) {
		return today.AddDate(0, 0, -1)
	}
	return today
}

// isRegularFile reports whether path is a regular file now.
func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// checkedPath is the sidecar of a script master: <file>.checked.
func checkedPath(target string) string { return target + ".checked" }

// lastChecked is when the server was last checked for target, from its sidecar; false when there is none
// or it is unreadable.
func lastChecked(target string) (time.Time, bool) {
	f, err := openShared(checkedPath(target))
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 256))
	if err != nil {
		return time.Time{}, false // a folder, unreadable
	}
	return parseCheckStamp(data)
}

// checkStampPattern is a sidecar stamp: date, T or a space, HH:MM, optional seconds and fraction, a zone.
var checkStampPattern = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2})[T ]([0-9]{2}:[0-9]{2})(?::([0-9]{2})(?:\.([0-9]{1,9}))?)?(Z|z|[+-][0-9]{2}(?::?[0-9]{2})?)$`)

// parseCheckStamp reads a sidecar's text: an ISO 8601 date-time with a zone, surrounding whitespace
// ignored; false for anything else (not ASCII, no zone, a day or time out of range).
func parseCheckStamp(data []byte) (time.Time, bool) {
	for _, b := range data {
		if b > 0x7F {
			return time.Time{}, false
		}
	}
	m := checkStampPattern.FindStringSubmatch(pyStrip(string(data)))
	if m == nil {
		return time.Time{}, false
	}
	seconds := m[3]
	if seconds == "" {
		seconds = "00"
	}
	local, err := time.Parse("2006-01-02T15:04:05", m[1]+"T"+m[2]+":"+seconds)
	if err != nil {
		return time.Time{}, false
	}
	if m[4] != "" {
		nanos, _ := strconv.Atoi((m[4] + "000000000")[:9])
		local = local.Add(time.Duration(nanos))
	}
	zone := m[5]
	if zone == "Z" || zone == "z" {
		return local, true
	}
	digits := strings.ReplaceAll(zone[1:], ":", "")
	hours, _ := strconv.Atoi(digits[:2])
	minutes := 0
	if len(digits) > 2 {
		minutes, _ = strconv.Atoi(digits[2:])
	}
	if hours > 23 || minutes > 59 {
		return time.Time{}, false
	}
	offset := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute
	if zone[0] == '-' {
		offset = -offset
	}
	return local.Add(-offset), true
}

// checkStampText is now as the sidecar holds it: UTC ISO 8601 with a +00:00 zone and six fraction digits
// only when there is a fraction (Python's isoformat(); finer digits are dropped).
func checkStampText(now time.Time) string {
	utc := now.UTC()
	text := utc.Format("2006-01-02T15:04:05")
	if micros := utc.Nanosecond() / 1000; micros != 0 {
		text += "." + strconv.Itoa(1_000_000 + micros)[1:]
	}
	return text + "+00:00"
}

// httpDate is t as an HTTP date (If-Modified-Since), whole seconds.
func httpDate(t time.Time) string { return t.UTC().Format(http.TimeFormat) }

// writeFileAtomic writes target through fill into a new temp file in the same folder (created when
// needed), flushes it to disk and renames it over target, so target is always whole. On any failure,
// fill's included, the temp file is removed and an existing target is left as it was. The cache is not
// secret: the folder gets the usual permissions and the temp file os.CreateTemp's.
//
// The replace goes through os.Root's Rename, which on Windows asks for POSIX rename semantics (falling back to
// a plain replace where the file system has none), so a reader that opened target through openShared keeps
// its old copy and does not block the replace. A program that holds target open without delete sharing (on
// Windows, as Python's open() and .NET's default sharing do) still blocks it, as in the other SDKs: the error
// then says that the saved copy is unchanged.
func writeFileAtomic(target string, fill func(w io.Writer) error) error {
	dir := filepath.Dir(target)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(dir, filepath.Base(target)+".*.tmp")
	if err != nil {
		return err
	}
	temp := f.Name()
	err = fill(f)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		if err = replaceInFolder(dir, filepath.Base(temp), filepath.Base(target)); err != nil {
			err = &replaceError{name: filepath.Base(target), err: err}
		}
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

// replaceInFolder renames the file from over the file to, both in dir.
func replaceInFolder(dir, from, to string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return root.Rename(from, to)
}

// replaceError is a failed replace of a saved file: the new content was written to a temp file (now removed)
// and the saved copy is unchanged. It names the file, never its contents.
type replaceError struct {
	name string
	err  error
}

func (e *replaceError) Error() string {
	return "could not replace " + e.name + " (the saved copy is unchanged; another program may have it open): " +
		e.err.Error()
}

func (e *replaceError) Unwrap() error { return e.err }
