package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeModels creates dir/specifications/models.json and returns its path.
func writeModels(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "specifications", "models.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// mkdir creates dir and returns it.
func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestFindModelsInThePublicLayout(t *testing.T) {
	root := t.TempDir() // the flattened repository: specifications/ beside go.mod
	want := writeModels(t, root)
	got, err := findModels(root)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("findModels = %q, want %q", got, want)
	}
}

func TestFindModelsInTheMonorepoLayout(t *testing.T) {
	repo := t.TempDir() // the monorepo: specifications/ beside sdk-go/
	want := writeModels(t, repo)
	module := mkdir(t, filepath.Join(repo, "sdk-go"))
	got, err := findModels(module)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("findModels = %q, want %q", got, want)
	}
}

func TestFindModelsPrefersTheModuleFolder(t *testing.T) {
	repo := t.TempDir()
	writeModels(t, repo)
	module := mkdir(t, filepath.Join(repo, "sdk-go"))
	want := writeModels(t, module)
	got, err := findModels(module)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("findModels = %q, want %q", got, want)
	}
}

func TestFindModelsNamesBothPlacesWhenNeitherExists(t *testing.T) {
	module := mkdir(t, filepath.Join(t.TempDir(), "sdk-go"))
	_, err := findModels(module)
	if err == nil {
		t.Fatal("findModels found a models file that does not exist")
	}
	for _, place := range []string{
		filepath.Join(module, "specifications", "models.json"),
		filepath.Join(filepath.Dir(module), "specifications", "models.json"),
		"-models",
	} {
		if !strings.Contains(err.Error(), place) {
			t.Errorf("error %q does not name %q", err, place)
		}
	}
}

func TestRunUsesAnExplicitModelsPath(t *testing.T) {
	// An explicit -models wins over the lookup: a missing file is an error even where the lookup would succeed.
	root := t.TempDir()
	writeModels(t, root)
	t.Chdir(root)
	err := run(filepath.Join(root, "elsewhere", "models.json"), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "elsewhere") {
		t.Errorf("run with an explicit missing -models = %v, want an error naming it", err)
	}
}

// realModels returns the content of the repository's specifications/models.json, found from the module root
// (two folders above this package) as go generate finds it.
func realModels(t *testing.T) []byte {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	path, err := findModels(filepath.Join(wd, "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path) //nolint:gosec // the repository's own models file
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRunWithoutModelsFindsTheFileAsGoGenerateDoes(t *testing.T) {
	// go generate runs the directive (no -models) in the module root; the lookup finds the file there.
	data := realModels(t)
	root := t.TempDir()
	path := writeModels(t, root)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	t.Chdir(root)
	if err := run("", out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "models_gen.go")); err != nil {
		t.Errorf("run wrote no models_gen.go: %v", err)
	}
}

func TestRunPrefersAnExplicitModelsPathOverTheFoundOne(t *testing.T) {
	root := t.TempDir()
	writeModels(t, root) // "{}": generating from it would fail
	explicit := filepath.Join(t.TempDir(), "models.json")
	if err := os.WriteFile(explicit, realModels(t), 0o600); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	t.Chdir(root)
	if err := run(explicit, out); err != nil {
		t.Fatalf("run with an explicit valid -models: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out, "models_gen.go")); err != nil {
		t.Errorf("run wrote no models_gen.go: %v", err)
	}
}

func TestFindModelsSaysWhereAFailedCheckCameFrom(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a path through a file is not-exist on Windows, not a different error")
	}
	module := t.TempDir()
	// specifications is a file, so checking specifications/models.json fails with "not a directory".
	if err := os.WriteFile(filepath.Join(module, "specifications"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := findModels(module)
	if err == nil || !strings.Contains(err.Error(), "looking for models.json") {
		t.Errorf("findModels = %v, want an error that says it came from the lookup", err)
	}
}
