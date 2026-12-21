//go:build !windows

package tradesmart

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestReadTokenFileRefusesAFileOfAnotherUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	saveLogin(t, path, tokenValue)
	if err := os.Chown(path, os.Geteuid()+1, -1); err != nil {
		t.Skipf("cannot give the file to another user here (needs root): %v", err)
	}
	login, err := readTokenFile(path, time.Now(), platformPosix, EnvironmentProduction)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || login != nil || !strings.Contains(err.Error(), "is owned by another user") {
		t.Fatalf("readTokenFile = %+v, %v; want the other-user error", login, err)
	}
}

func TestReadTokenFileRefusesAFIFOWithoutWaiting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := readTokenFile(path, time.Now(), platformPosix, EnvironmentProduction)
		done <- err
	}()
	select {
	case err := <-done:
		var ce *ConfigurationError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), "is empty or not a regular file") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO blocked")
	}
}

func TestWriteTokenFileSetsTheModesWhateverTheUmask(t *testing.T) {
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	path := filepath.Join(t.TempDir(), "made", "token.json")
	saveLogin(t, path, tokenValue)
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, info.Mode().Perm(), want)
		}
	}
}
