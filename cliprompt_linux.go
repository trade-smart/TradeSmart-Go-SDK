package tradesmart

import "syscall"

// The ioctl requests that read and write a terminal's settings on Linux (used by cliprompt_unix.go).
const (
	termiosGet = syscall.TCGETS
	termiosSet = syscall.TCSETS
)
