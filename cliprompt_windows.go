//go:build windows

package tradesmart

import (
	"os"
	"syscall"
)

// enableEchoInput is the console input mode ENABLE_ECHO_INPUT.
const enableEchoInput = 0x0004

// echoOff turns the echo of the console f off (line input and Ctrl-C handling stay on) and returns the
// function that restores the console mode as it was; false when f is not a console. The mode is read with
// GetConsoleMode and written with SetConsoleMode from kernel32.dll.
func echoOff(f *os.File) (restore func(), ok bool) {
	handle := syscall.Handle(f.Fd())
	var mode uint32
	if err := syscall.GetConsoleMode(handle, &mode); err != nil {
		return nil, false
	}
	setConsoleMode := syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleMode")
	if done, _, _ := setConsoleMode.Call(uintptr(handle), uintptr(mode&^enableEchoInput)); done == 0 {
		return nil, false
	}
	return func() { _, _, _ = setConsoleMode.Call(uintptr(handle), uintptr(mode)) }, true
}
