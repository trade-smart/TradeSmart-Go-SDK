package tradesmart

import (
	"bufio"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// moduleRoot is the folder holding go.mod: the package folder of package tradesmart, where go test runs.
func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatalf("go.mod not found in %s: %v", dir, err)
	}
	return dir
}

// skippedDirs are never scanned: version control data and the local-only live recordings.
var skippedDirs = []string{".git", ".live-results"}

// walkModule calls visit for every regular file under the module root (paths relative to it, with forward
// slashes) and dir for every folder below the root, skipping skippedDirs.
func walkModule(t *testing.T, visit func(rel string, data []byte), dir func(rel string)) {
	t.Helper()
	root := moduleRoot(t)
	// Files are read through an os.Root, so the walk never leaves the module folder.
	scope, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open the module folder: %v", err)
	}
	defer func() { _ = scope.Close() }()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			// bin/ at the root holds the live-order driver binaries its build command writes (gitignored, never
			// exported).
			if slices.Contains(skippedDirs, d.Name()) || rel == "bin" {
				return filepath.SkipDir
			}
			if dir != nil {
				dir(rel)
			}
			return nil
		}
		if d.Name() == ".git" || !d.Type().IsRegular() {
			return nil
		}
		if visit != nil {
			data, err := scope.ReadFile(filepath.FromSlash(rel))
			if err != nil {
				return err
			}
			visit(rel, data)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the module: %v", err)
	}
}

func TestLayoutHasNoReservedFolderNames(t *testing.T) {
	// No Go internal packages (one main package instead), and no folder the public export never ships.
	reserved := []string{"intern" + "al", "dist", "build"}
	walkModule(t, nil, func(rel string) {
		if slices.Contains(reserved, filepath.Base(rel)) {
			t.Errorf("folder %s: the name %q is not allowed under the module", rel, filepath.Base(rel))
		}
	})
}

func TestLayoutNamesNoPrivateMaterial(t *testing.T) {
	// Built at run time, so this file does not contain the text it looks for.
	needles := []string{"intern" + "al/", "." + "superpowers"}
	walkModule(t, func(rel string, data []byte) {
		text := string(data)
		for _, needle := range needles {
			if strings.Contains(text, needle) {
				t.Errorf("%s names %q", rel, needle)
			}
		}
	}, nil)
}

// The versions are pinned here as well as in go.mod, so an update (a Dependabot pull request, say) fails until
// someone has reviewed what changed in the library and moves both together.
func TestGoModRequiresExactlyTheRuntimeDependencies(t *testing.T) {
	want := map[string]string{
		"github.com/coder/websocket":    "v1.8.17",
		"github.com/shopspring/decimal": "v1.6.0",
	}
	f, err := os.Open(filepath.Join(moduleRoot(t), "go.mod"))
	if err != nil {
		t.Fatalf("open go.mod: %v", err)
	}
	defer func() { _ = f.Close() }()

	got := map[string]string{}
	var module, goLine string
	inRequire := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if i := strings.Index(line, "//"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		fields := strings.Fields(line)
		switch {
		case len(fields) == 0:
		case inRequire && fields[0] == ")":
			inRequire = false
		case inRequire:
			got[fields[0]] = fields[len(fields)-1]
		case fields[0] == "require" && len(fields) == 2 && fields[1] == "(":
			inRequire = true
		case fields[0] == "require" && len(fields) >= 3:
			got[fields[1]] = fields[2]
		case fields[0] == "module" && len(fields) == 2:
			module = fields[1]
		case fields[0] == "go" && len(fields) == 2:
			goLine = fields[1]
		case fields[0] == "toolchain":
			t.Errorf("go.mod has a toolchain line: %q", line)
		case fields[0] == "replace" || fields[0] == "tool":
			t.Errorf("go.mod has a %s directive: %q", fields[0], line)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if module != "github.com/trade-smart/TradeSmart-Go-SDK/v2" {
		t.Errorf("module = %q", module)
	}
	if goLine != "1.26.0" {
		t.Errorf("go line = %q, want 1.26.0", goLine)
	}
	if len(got) != len(want) {
		t.Errorf("go.mod requires %v, want exactly %v", got, want)
	}
	for path, version := range want {
		if got[path] != version {
			t.Errorf("go.mod requires %s %q, want %q (review the library's changes, then update this test too)", path, got[path], version)
		}
	}
}
