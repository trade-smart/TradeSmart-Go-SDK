//go:build windows

package tradesmart

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// A foreign program that holds the script master open without delete sharing (Python's open(), .NET's
// default FileShare.Read) blocks the replace on Windows: the refresh fails with a clear error and the saved
// copy stays whole, as in the other SDKs.
func TestWriteFileAtomicBlockedByAForeignReaderKeepsTheSavedCopy(t *testing.T) {
	target := filepath.Join(t.TempDir(), "NSE_symbols.txt")
	if err := os.WriteFile(target, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		t.Fatal(err)
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = syscall.CloseHandle(h)
		}
	}()

	err = writeFileAtomic(target, func(w io.Writer) error {
		_, err := io.WriteString(w, "new\n")
		return err
	})
	if err == nil {
		t.Fatal("the replace succeeded although a reader holds the file without delete sharing")
	}
	if !strings.Contains(err.Error(), "the saved copy is unchanged") {
		t.Errorf("error %q does not say the file was kept", err)
	}
	_ = syscall.CloseHandle(h)
	closed = true
	got, err := os.ReadFile(target) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old\n" {
		t.Errorf("the saved copy holds %q after the failed replace, want %q", got, "old\n")
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the folder holds %d entries after the failed replace, want 1 (no temp file left)", len(entries))
	}
}
