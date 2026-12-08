package tradesmart

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fresh script master replaces the saved one while another client (or process) still has the old file
// open for reading through openShared, as loadScriptMaster opens it: the replace succeeds and the reader keeps
// its old copy.
// On Windows a rename over an open file depends on the reader's sharing mode, so the Windows CI job runs
// this test by name.
func TestWriteFileAtomicReplacesAFileAReaderHoldsOpen(t *testing.T) {
	target := filepath.Join(t.TempDir(), "NSE_symbols.txt")
	if err := os.WriteFile(target, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := openShared(target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()

	err = writeFileAtomic(target, func(w io.Writer) error {
		_, err := io.WriteString(w, "new\n")
		return err
	})
	if err != nil {
		t.Fatalf("replacing a file another reader holds open: %v", err)
	}
	got, err := os.ReadFile(target) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new\n" {
		t.Errorf("the file holds %q after the replace, want %q", got, "new\n")
	}
	old, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("the open reader failed after the replace: %v", err)
	}
	if string(old) != "old\n" {
		t.Errorf("the open reader read %q, want the old copy %q", old, "old\n")
	}
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("the folder holds %d entries after the replace, want 1 (no temp file left)", len(entries))
	}
}

// A replace that fails (here: the target is a folder that is not empty; on Windows also a foreign reader
// without delete sharing) leaves the saved copy as it was, removes the temp file and says so.
func TestWriteFileAtomicThatCannotReplaceKeepsTheSavedCopy(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "NSE_symbols.txt")
	if err := os.MkdirAll(filepath.Join(target, "inside"), 0o750); err != nil {
		t.Fatal(err)
	}
	err := writeFileAtomic(target, func(w io.Writer) error {
		_, err := io.WriteString(w, "new\n")
		return err
	})
	if err == nil {
		t.Fatal("replacing a non-empty folder succeeded")
	}
	if !strings.Contains(err.Error(), "could not replace NSE_symbols.txt") ||
		!strings.Contains(err.Error(), "the saved copy is unchanged") {
		t.Errorf("error %q does not say the file was kept", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || !entries[0].IsDir() {
		t.Errorf("the folder holds %v after the failed replace, want only the untouched target", entries)
	}
}
