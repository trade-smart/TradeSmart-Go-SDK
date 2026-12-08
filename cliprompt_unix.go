//go:build linux || darwin

package tradesmart

import (
	"os"
	"syscall"
	"unsafe"
)

// echoOff turns the echo of the terminal f off (canonical line input and signals stay on, so Ctrl-C still
// cancels) and returns the function that restores the terminal as it was; false when f is not a terminal.
// The terminal settings are read and written with the TCGETS/TCSETS (Linux) or TIOCGETA/TIOCSETA (macOS)
// ioctl calls (termiosGet and termiosSet).
func echoOff(f *os.File) (restore func(), ok bool) {
	fd := f.Fd()
	var old syscall.Termios
	if !termios(fd, termiosGet, &old) {
		return nil, false
	}
	quiet := old
	quiet.Lflag &^= syscall.ECHO
	quiet.Lflag |= syscall.ICANON | syscall.ISIG
	if !termios(fd, termiosSet, &quiet) {
		return nil, false
	}
	return func() { termios(fd, termiosSet, &old) }, true
}

// termios runs one terminal-settings ioctl on fd; false when it fails (fd is not a terminal).
func termios(fd, request uintptr, t *syscall.Termios) bool {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, request, uintptr(unsafe.Pointer(t))) //nolint:gosec // G103: the ioctl takes a pointer to the termios structure
	return errno == 0
}
