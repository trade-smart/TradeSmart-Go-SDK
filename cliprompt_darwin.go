package tradesmart

import "syscall"

// The ioctl requests that read and write a terminal's settings on macOS (used by cliprompt_unix.go).
const (
	termiosGet = syscall.TIOCGETA
	termiosSet = syscall.TIOCSETA
)
