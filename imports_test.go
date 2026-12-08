package tradesmart

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The module's runtime dependencies: the only non-standard imports a library package may name.
const (
	decimalModule   = "github.com/shopspring/decimal"
	websocketModule = "github.com/coder/websocket"
)

// isStandardImport reports whether path is a standard-library package (its first element has no dot).
func isStandardImport(path string) bool {
	first, _, _ := strings.Cut(path, "/")
	return !strings.Contains(first, ".")
}

// nonTestImports returns the imports of every non-test Go file in the folder rel of the module, by file.
func nonTestImports(t *testing.T, rel string) map[string][]string {
	t.Helper()
	dir := filepath.Join(moduleRoot(t), filepath.FromSlash(rel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	fset := token.NewFileSet()
	out := map[string][]string{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s/%s: %v", rel, name, err)
		}
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s/%s: import %s: %v", rel, name, spec.Path.Value, err)
			}
			out[name] = append(out[name], path)
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s has no non-test Go file", rel)
	}
	return out
}

// importProblems lists the imports of files that allowed refuses.
func importProblems(rel string, files map[string][]string, allowed func(string) bool) []string {
	var problems []string
	for name, paths := range files {
		for _, path := range paths {
			if !allowed(path) {
				problems = append(problems, rel+"/"+name+" imports "+path)
			}
		}
	}
	slices.Sort(problems)
	return problems
}

// leafImportRules are the import rules of the leaf packages (design section 7.13): greeks and analytics take
// only the standard library and decimal; tradesmarttest only the public API of the module's library packages,
// the standard library and the two dependencies.
func leafImportRules() map[string]func(string) bool {
	leaf := func(path string) bool { return isStandardImport(path) || path == decimalModule }
	return map[string]func(string) bool{
		"greeks":    leaf,
		"analytics": leaf,
		"tradesmarttest": func(path string) bool {
			switch path {
			case modulePath, modulePath + "/greeks", modulePath + "/analytics", decimalModule, websocketModule:
				return true
			}
			return isStandardImport(path)
		},
	}
}

// rootImportAllowed is the rule of the root package: nothing of tradesmarttest, cmd/... or tests/....
func rootImportAllowed(path string) bool {
	for _, banned := range []string{"/tradesmarttest", "/cmd", "/tests"} {
		if path == modulePath+banned || strings.HasPrefix(path, modulePath+banned+"/") {
			return false
		}
	}
	return true
}

func TestImportsKeepTheLeafRules(t *testing.T) {
	for rel, allowed := range leafImportRules() {
		for _, p := range importProblems(rel, nonTestImports(t, rel), allowed) {
			t.Error(p)
		}
	}
	for _, p := range importProblems(".", nonTestImports(t, "."), rootImportAllowed) {
		t.Error(p)
	}
}

func TestImportsCheckCatchesEachKind(t *testing.T) {
	rules := leafImportRules()
	bad := map[string]string{
		"greeks":         websocketModule,
		"analytics":      modulePath,
		"tradesmarttest": "example.org/other",
	}
	for rel, path := range bad {
		if got := importProblems(rel, map[string][]string{"x.go": {"fmt", path}}, rules[rel]); len(got) != 1 {
			t.Errorf("%s importing %s: problems %q, want one", rel, path, got)
		}
	}
	if got := importProblems("tradesmarttest", map[string][]string{"x.go": {modulePath + "/analytics", decimalModule}},
		rules["tradesmarttest"]); len(got) != 0 {
		t.Errorf("allowed imports refused: %q", got)
	}
	for _, path := range []string{modulePath + "/tradesmarttest", modulePath + "/cmd/tradesmart", modulePath + "/tests/live"} {
		if rootImportAllowed(path) {
			t.Errorf("the root package may import %s", path)
		}
	}
	if !rootImportAllowed(modulePath+"/analytics") || !rootImportAllowed(modulePath+"/tradesmarttestx") {
		t.Error("the root rule refuses an allowed import")
	}
}
