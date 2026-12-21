//go:build !windows

package tradesmart

import (
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO at the token path is not a file the environment check can judge: the commands must not wait for a
// writer to open it, and treat it as any other unreadable file.
func TestCliSandboxCommandsDoNotWaitOnAFIFOAtTheTokenPath(t *testing.T) {
	for _, args := range [][]string{
		{"login", "--sandbox", "--no-browser"},
		{"logout", "--sandbox"},
	} {
		t.Run(args[0], func(t *testing.T) {
			s := newSessionServer(t, http.StatusOK, okSession)
			r := newCLIRunner(t, loginInput(cliCode))
			r.useSandboxServer(s)
			path := r.sandboxTokenFile()
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0o600); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
			done := make(chan int, 1)
			go func() { done <- r.run(args...) }()
			select {
			case <-done:
				// Returned without waiting; what it did with the FIFO is the behaviour for any unreadable file.
			case <-time.After(5 * time.Second):
				// Give the stuck open a writer so the goroutine ends, then fail.
				if f, err := os.OpenFile(path, os.O_RDWR, 0); err == nil {
					_ = f.Close()
				}
				t.Fatalf("%s waited on a FIFO at the token path", args[0])
			}
		})
	}
}
