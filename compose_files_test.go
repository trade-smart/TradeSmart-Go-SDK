package tradesmart

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The monorepo's compose file mounts the repository's parent folder and works in the module's folder;
// the public repository's compose file (repo-root/compose.yaml, placed at the public root) mounts the
// repository itself and works at its root. Everything else, services, images, commands and comments,
// is the same line for line, so the public CI's Docker gates run what the monorepo runs.
var composeAllowedDifferences = strings.NewReplacer("..:/repo", ".:/repo", "/repo/sdk-go", "/repo")

func composeLines(t *testing.T, data []byte) []string {
	t.Helper()
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}

func TestComposeFilesDifferOnlyInTheMountAndTheWorkingDirectory(t *testing.T) {
	public, err := os.ReadFile(filepath.Join("repo-root", "compose.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("monorepo only: the public repository has one compose file")
	}
	if err != nil {
		t.Fatal(err)
	}
	monorepo, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, got := composeLines(t, monorepo), composeLines(t, public)
	if len(want) != len(got) {
		t.Fatalf("compose.yaml has %d lines, repo-root/compose.yaml %d: keep them line for line equal", len(want), len(got))
	}
	changed := 0
	for i := range want {
		expected := composeAllowedDifferences.Replace(want[i])
		if expected != want[i] {
			changed++
		}
		if got[i] != expected {
			t.Errorf("line %d: repo-root/compose.yaml has %q, want %q (compose.yaml: %q)", i+1, got[i], expected, want[i])
		}
	}
	// The two allowed differences exist (three mounts and the working directory), so the files are
	// really the monorepo and the public form, not two copies of one.
	if changed != 4 {
		t.Errorf("%d lines differ by the mount or the working directory, want 4", changed)
	}
	if strings.Contains(string(public), "sdk-go") {
		t.Error("repo-root/compose.yaml names sdk-go/, which the public repository does not have")
	}
}
