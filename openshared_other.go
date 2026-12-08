//go:build !windows

package tradesmart

import "os"

// openShared opens the SDK's own script master (or its sidecar) for reading. On Unix a replace by rename
// never conflicts with an open reader, which keeps its old copy.
func openShared(path string) (*os.File, error) {
	return os.Open(path) //nolint:gosec // the SDK's own script-master file
}
