//go:build live

// Package live is the read-only live suite of the Go SDK: every read method, one script-master download, a
// touchline subscription and a live option chain against the real server. It is opt-in
// (TRADESMART_LIVE_TESTS=1), runs one at a time (an exclusive lock file) and serially, and never places,
// modifies or cancels anything. Run it from sdk-go/ after logging in:
//
//	docker compose run --rm -e TRADESMART_LIVE_TESTS=1 live
//
// Without the opt-in every live test is skipped and only the offline tests of the suite's helpers run.
package live

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

// optInVariable is the opt-in: the suite reaches the server only when it is exactly 1.
const optInVariable = "TRADESMART_LIVE_TESTS"

// lockFileName is the lock file in the temporary folder that keeps two live runs from overlapping.
const lockFileName = "tradesmart-go-live.lock"

// optInRefusal returns why the live tests must not reach the server, or "" when the owner opted in.
func optInRefusal(getenv func(string) string) string {
	if getenv(optInVariable) == "1" {
		return ""
	}
	return optInVariable + " is not 1: the read-only live suite is opt-in"
}

// takeLock creates the lock file in dir, failing when it already exists (another live run holds it). The
// returned function removes the file.
func takeLock(dir string) (release func(), err error) {
	path := filepath.Join(dir, lockFileName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // our own lock file
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("another live run holds %s: the live suite runs one at a time "+
				"(delete the file only when no live run is in progress)", path)
		}
		return nil, fmt.Errorf("take the live-run lock %s: %w", path, err)
	}
	_, writeErr := f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		_ = os.Remove(path)
		return nil, fmt.Errorf("write the live-run lock %s: %w", path, err)
	}
	return func() { _ = os.Remove(path) }, nil
}
