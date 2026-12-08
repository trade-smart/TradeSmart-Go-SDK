package tradesmart

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// skipReasonPrefix starts every pinned skip reason: only a case whose input cannot be written in Go at all
// may be skipped (specifications/conformance/README.md, "Inexpressible cases").
const skipReasonPrefix = "not expressible in Go's type system"

// TestMain runs the tests, then, after a run of the whole package (no -run, -skip or -list filter) that
// passed, checks that every case of every vector file with a conformance test was reached by runVector:
// run, or skipped through pinnedSkips.
func TestMain(m *testing.M) {
	code := m.Run()
	if code == 0 && wholeRun() {
		problems, err := vectorCompleteness()
		if err != nil {
			problems = append(problems, err.Error())
		}
		if len(problems) > 0 {
			fmt.Fprintln(os.Stderr, "FAIL: conformance completeness:")
			for _, p := range problems {
				fmt.Fprintln(os.Stderr, "  "+p)
			}
			code = 1
		}
	}
	os.Exit(code)
}

// wholeRun reports whether the run had no -run, -skip or -list filter, so every conformance test ran.
func wholeRun() bool {
	for _, name := range []string{"test.run", "test.skip", "test.list"} {
		if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
			return false
		}
	}
	return true
}

// vectorCompleteness lists the cases of the vector files that no test reached.
func vectorCompleteness() ([]string, error) {
	dir, err := conformanceDir()
	if err != nil {
		return nil, err
	}
	cases, err := allVectorCases(dir)
	if err != nil {
		return nil, err
	}
	return unreachedCases(cases, recordedVectorCases()), nil
}

// conformanceDir returns specifications/conformance in the first parent of the working folder holding it.
func conformanceDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		candidate := filepath.Join(dir, "specifications", "conformance")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("no specifications/conformance folder above the package folder")
		}
		dir = parent
	}
}

// allVectorCases reads every *.json vector file of dir: file name to its case names.
func allVectorCases(dir string) (map[string][]string, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, p := range paths {
		names, err := vectorCaseNames(p)
		if err != nil {
			return nil, err
		}
		out[filepath.Base(p)] = names
	}
	return out, nil
}

// vectorCaseNames returns the names of the cases of a vector file: the "name" of every object in every
// top-level array ("cases", and "recenter_cases" in chain_window.json).
func vectorCaseNames(path string) ([]string, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a vector file the test names
	if err != nil {
		return nil, err
	}
	tree, err := parseJSON(markLoneSurrogates(data))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", filepath.Base(path), err)
	}
	root, ok := tree.(*RawObject)
	if !ok {
		return nil, fmt.Errorf("decode %s: the file is not a JSON object", filepath.Base(path))
	}
	var names []string
	for _, key := range root.Keys() {
		value, _ := root.Get(key)
		items, ok := value.([]any)
		if !ok {
			continue
		}
		for _, item := range items {
			obj, ok := item.(*RawObject)
			if !ok {
				continue
			}
			if name, ok := obj.Get("name"); ok {
				if s, ok := name.(string); ok {
					names = append(names, s)
				}
			}
		}
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("%s has no named cases", filepath.Base(path))
	}
	return names, nil
}

// vectorFileProblems checks that every vector file has a conformance_<name>_test.go.
func vectorFileProblems(vectorFiles []string, testFiles map[string]bool) []string {
	var problems []string
	for _, file := range vectorFiles {
		if !testFiles[conformanceTestFile(file)] {
			problems = append(problems, fmt.Sprintf("%s has no %s", file, conformanceTestFile(file)))
		}
	}
	return problems
}

// conformanceTestFile is the test file that owns a vector file: conformance_<stem>_test.go.
func conformanceTestFile(vectorFile string) string {
	return "conformance_" + strings.TrimSuffix(vectorFile, ".json") + "_test.go"
}

// pinnedSkipProblems checks every pinned skip: its file is a vector file with a test, its case still exists,
// and its reason says the input is not expressible in Go.
func pinnedSkipProblems(skips map[string]map[string]string, cases map[string][]string) []string {
	var problems []string
	for file, names := range skips {
		fileCases, ok := cases[file]
		if !ok {
			problems = append(problems, fmt.Sprintf("pinnedSkips lists %s, which is not a vector file", file))
			continue
		}
		for name, reason := range names {
			if !slices.Contains(fileCases, name) {
				problems = append(problems, fmt.Sprintf("pinned skip %q is not a case of %s", name, file))
			}
			if !strings.HasPrefix(reason, skipReasonPrefix) {
				problems = append(problems, fmt.Sprintf("pinned skip %q of %s: the reason must start with %q", name, file, skipReasonPrefix))
			}
		}
	}
	slices.Sort(problems)
	return problems
}

// unreachedCases lists the cases of the vector files that are not in reached.
func unreachedCases(cases map[string][]string, reached map[string]map[string]bool) []string {
	var problems []string
	for file, names := range cases {
		for _, name := range names {
			if !reached[file][name] {
				problems = append(problems, fmt.Sprintf("case %q of %s was neither run nor skipped through pinnedSkips", name, file))
			}
		}
	}
	slices.Sort(problems)
	return problems
}

// directSkips lists the Skip, Skipf and SkipNow calls in a conformance test file's source: every conformance
// skip goes through runVector and pinnedSkips.
func directSkips(filename string, src any) ([]string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
			switch sel.Sel.Name {
			case "Skip", "Skipf", "SkipNow":
				found = append(found, fmt.Sprintf("%s: %s call outside runVector", fset.Position(call.Pos()), sel.Sel.Name))
			}
		}
		return true
	})
	return found, nil
}

// conformanceTestFiles returns the conformance_*_test.go files of the package folder (this file excluded).
func conformanceTestFiles(t *testing.T) map[string]bool {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(moduleRoot(t), "conformance_*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, p := range paths {
		if name := filepath.Base(p); name != "conformance_completeness_test.go" {
			out[name] = true
		}
	}
	return out
}

// loadAllVectorCases reads every vector file's case names.
func loadAllVectorCases(t *testing.T) map[string][]string {
	t.Helper()
	dir, err := conformanceDir()
	if err != nil {
		t.Fatal(err)
	}
	cases, err := allVectorCases(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestEveryVectorFileHasATest(t *testing.T) {
	cases := loadAllVectorCases(t)
	files := make([]string, 0, len(cases))
	for file := range cases {
		files = append(files, file)
	}
	slices.Sort(files)
	tests := conformanceTestFiles(t)
	for _, p := range vectorFileProblems(files, tests) {
		t.Error(p)
	}
	for name := range tests {
		vector := strings.TrimSuffix(strings.TrimPrefix(name, "conformance_"), "_test.go") + ".json"
		if _, ok := cases[vector]; !ok {
			t.Errorf("%s names no vector file (%s does not exist)", name, vector)
		}
	}
}

func TestPinnedSkipsExist(t *testing.T) {
	for _, p := range pinnedSkipProblems(pinnedSkips, loadAllVectorCases(t)) {
		t.Error(p)
	}
}

func TestConformanceTestsSkipOnlyThroughPinnedSkips(t *testing.T) {
	for name := range conformanceTestFiles(t) {
		found, err := directSkips(filepath.Join(moduleRoot(t), name), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range found {
			t.Error(f)
		}
	}
}

// TestCompletenessChecksCatchProblems feeds each check a broken input and expects it to be named.
func TestCompletenessChecksCatchProblems(t *testing.T) {
	t.Run("vector file without a test", func(t *testing.T) {
		got := vectorFileProblems([]string{"a.json", "b.json"}, map[string]bool{"conformance_a_test.go": true})
		want := []string{"b.json has no conformance_b_test.go"}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("pinned skip whose case no longer exists", func(t *testing.T) {
		skips := map[string]map[string]string{"a.json": {"renamed": skipReasonPrefix + ": x"}}
		got := pinnedSkipProblems(skips, map[string][]string{"a.json": {"kept"}})
		want := []string{`pinned skip "renamed" is not a case of a.json`}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("pinned skip of an unknown file, or without the reason", func(t *testing.T) {
		skips := map[string]map[string]string{
			"gone.json": {"x": skipReasonPrefix},
			"a.json":    {"x": "awkward to write"},
		}
		got := pinnedSkipProblems(skips, map[string][]string{"a.json": {"x"}})
		want := []string{
			`pinned skip "x" of a.json: the reason must start with "not expressible in Go's type system"`,
			"pinnedSkips lists gone.json, which is not a vector file",
		}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("case no test reached", func(t *testing.T) {
		cases := map[string][]string{"a.json": {"ran", "missed"}}
		reached := map[string]map[string]bool{"a.json": {"ran": true}}
		got := unreachedCases(cases, reached)
		want := []string{`case "missed" of a.json was neither run nor skipped through pinnedSkips`}
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("skip outside runVector", func(t *testing.T) {
		src := "package p\nimport \"testing\"\nfunc TestX(t *testing.T) { t.Skip(\"no\"); t.Skipf(\"%d\", 1); t.SkipNow() }\n"
		got, err := directSkips("conformance_x_test.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 3 {
			t.Errorf("got %q, want three direct skips", got)
		}
	})
}

// TestRunVectorRecordsAndSkips checks that runVector records a run case and a pinned skip, and skips the
// listed one with its reason.
func TestRunVectorRecordsAndSkips(t *testing.T) {
	const file = "scrip_keys.json"
	ran := false
	runVector(t, "runvector-self-check.json", "body_runs", func(*testing.T) { ran = true })
	if !ran {
		t.Error("the body of an unlisted case did not run")
	}
	if !recordedVectorCases()["runvector-self-check.json"]["body_runs"] {
		t.Error("the run case was not recorded")
	}
	for name := range pinnedSkips[file] {
		runVector(t, file, name, func(t *testing.T) { t.Error("the body of a pinned skip ran") })
		if !recordedVectorCases()[file][name] {
			t.Errorf("the pinned skip %q was not recorded", name)
		}
	}
}
