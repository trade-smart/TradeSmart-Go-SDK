//go:build !windows

package tradesmart

import (
	"os"
	"syscall"
)

// openPrivateFile opens path for reading without waiting: a FIFO swapped in after the path check does not
// block the open (O_NONBLOCK has no effect on a regular file).
func openPrivateFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0) //nolint:gosec // the user's own token file
}

// ownerProblem returns why an opened file is refused under Posix rules, like ssh: owned by another user, or
// open to group or others; "" when it is private.
func ownerProblem(info os.FileInfo) string {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return "is owned by another user; delete it and log in again"
	}
	if info.Mode().Perm()&0o077 != 0 {
		return "has unsafe permissions (group or others can access it); delete it and log in again, or restrict " +
			"it with chmod 600"
	}
	return ""
}

// createPrivateTemp creates a new temp file .<base>.<random>.tmp in dir with os.CreateTemp (mode 0600,
// created exclusively). A Unix host has no Windows access lists, so the platform changes nothing here; the
// caller sets the mode again under Posix rules, whatever the umask.
func createPrivateTemp(dir, base string, _ platform) (*os.File, error) {
	return os.CreateTemp(dir, "."+base+".*.tmp")
}
