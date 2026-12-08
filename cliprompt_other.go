//go:build !linux && !darwin && !windows

package tradesmart

import "os"

// echoOff cannot turn the echo off on this system: the key prompts read the plain line after a warning.
func echoOff(*os.File) (restore func(), ok bool) { return nil, false }
