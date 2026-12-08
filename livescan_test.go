package tradesmart

import (
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// liveSuiteDir is the read-only live suite, relative to the module root.
const liveSuiteDir = "tests/live"

// liveForbiddenNames are the selectors the read-only live suite never names: every order, GTT and OCO write,
// the login exchange, the raw request escape hatch, and t.Parallel (the live suite runs serially). A
// selector is refused whether it is called or only taken as a value.
var liveForbiddenNames = []string{
	"PlaceOrder", "PlaceSlicedOrder", "ModifyOrder", "CancelOrder", "ExitOrder",
	"PlaceGtt", "ModifyGtt", "CancelGtt",
	"PlaceOco", "ModifyOco", "CancelOco",
	"GenerateSession", "Request", "Parallel",
}

// liveSuiteProblems returns what is wrong with one Go file of the live suite: a forbidden selector, a
// missing live build constraint, a package other than live, or a file that does not parse.
func liveSuiteProblems(name string, src []byte) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		return []string{name + ": does not parse: " + err.Error()}
	}
	var problems []string
	if file.Name.Name != "live" {
		problems = append(problems, name+": package "+file.Name.Name+", want live")
	}
	if !hasLiveConstraint(file) {
		problems = append(problems, name+": no //go:build live constraint")
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if ok && slices.Contains(liveForbiddenNames, sel.Sel.Name) {
			problems = append(problems, fset.Position(sel.Sel.Pos()).String()+": names ."+sel.Sel.Name)
		}
		return true
	})
	return problems
}

// hasLiveConstraint reports whether the file's build constraint requires the live tag.
func hasLiveConstraint(file *ast.File) bool {
	for _, group := range file.Comments {
		if group.Pos() >= file.Package {
			break
		}
		for _, c := range group.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			expr, err := constraint.Parse(c.Text)
			if err != nil {
				return false
			}
			return !expr.Eval(func(tag string) bool { return tag != "live" })
		}
	}
	return false
}

func TestLiveSuiteIsReadOnlyAndSerial(t *testing.T) {
	root := filepath.Join(moduleRoot(t), filepath.FromSlash(liveSuiteDir))
	var files []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".live-results" {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".go") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", liveSuiteDir, err)
	}
	if len(files) == 0 {
		t.Fatalf("no Go files under %s: the read-only live suite is missing", liveSuiteDir)
	}
	sort.Strings(files)
	for _, path := range files {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		rel, _ := filepath.Rel(moduleRoot(t), path)
		// Only the read-only suite: the live-order driver (tests/livedriver) names the writes by design and has
		// its own scan (livedriverscan_test.go).
		if !strings.HasPrefix(filepath.ToSlash(rel), liveSuiteDir+"/") {
			t.Fatalf("%s is outside %s/", rel, liveSuiteDir)
		}
		for _, problem := range liveSuiteProblems(filepath.ToSlash(rel), src) {
			t.Error(problem)
		}
	}
}

func TestLiveSuiteScanCatchesEachKind(t *testing.T) {
	const header = "//go:build live\n\npackage live\n\n"
	for _, name := range liveForbiddenNames {
		src := header + "func f(c any) { c." + name + "(nil) }\n"
		if problems := liveSuiteProblems("x.go", []byte(src)); len(problems) != 1 ||
			!strings.Contains(problems[0], "."+name) {
			t.Errorf("a call of .%s: problems %q, want one naming it", name, problems)
		}
		value := header + "func f(c any) { g := c." + name + "; _ = g }\n"
		if problems := liveSuiteProblems("x.go", []byte(value)); len(problems) != 1 {
			t.Errorf("the method value .%s: problems %q, want one", name, problems)
		}
	}
	clean := header + "func f(c any) { c.Orders(nil); c.Quote(nil) } // PlaceOrder in a comment is fine\n" +
		"const s = \"GenerateSession in a string is fine\"\n"
	if problems := liveSuiteProblems("x.go", []byte(clean)); len(problems) != 0 {
		t.Errorf("a read-only file: problems %q, want none", problems)
	}
	if problems := liveSuiteProblems("x.go", []byte("package live\n")); len(problems) != 1 ||
		!strings.Contains(problems[0], "constraint") {
		t.Errorf("a file without the live tag: problems %q, want the constraint", problems)
	}
	if problems := liveSuiteProblems("x.go", []byte("//go:build !live\n\npackage live\n")); len(problems) != 1 {
		t.Errorf("a file built without the live tag: problems %q, want the constraint", problems)
	}
	if problems := liveSuiteProblems("x.go", []byte("//go:build live\n\npackage other\n")); len(problems) != 1 ||
		!strings.Contains(problems[0], "package other") {
		t.Errorf("another package: problems %q, want the package", problems)
	}
	if problems := liveSuiteProblems("x.go", []byte("package {")); len(problems) != 1 {
		t.Errorf("a broken file: problems %q, want one", problems)
	}
}
