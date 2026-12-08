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
	"strconv"
	"strings"
	"testing"
)

// The live-order driver (tests/livedriver, built only with the livedriver tag) places real orders when the
// shared harness runs it, so its source is checked here in every default test run: its refusal checks come
// before the client is built, the real driver never links the offline broker, the offline twin reads no opt-in
// and never builds a client from the environment, and nothing but the protocol loop's one writer writes to
// stdout.

const liveDriverDir = "tests/livedriver"

// driverOptIns are the variables the driver's refusal checks read before any client exists.
var driverOptIns = []string{"TRADESMART_LIVE_DRIVER_RUN", "TRADESMART_LIVE_TESTS", "TRADESMART_LIVE_ORDER_TESTS"}

// offlineHarnessNames are the TRADESMART_LIVE_ variables the offline twin may read: the nonce and the account
// its handshake must echo for the harness to accept it. Neither is an opt-in.
var offlineHarnessNames = []string{"TRADESMART_LIVE_DRIVER_RUN", "TRADESMART_LIVE_ORDER_ACCOUNT"}

type driverFile struct {
	rel  string
	fset *token.FileSet
	file *ast.File
}

// parseDriverFile parses one Go file of the driver.
func parseDriverFile(rel string, src []byte) (driverFile, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, rel, src, parser.ParseComments)
	return driverFile{rel: rel, fset: fset, file: f}, err
}

func (d driverFile) pos(p token.Pos) string { return d.fset.Position(p).String() }

// funcDecl returns the top-level function name, or nil.
func (d driverFile) funcDecl(name string) *ast.FuncDecl {
	for _, decl := range d.file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == name {
			return fn
		}
	}
	return nil
}

// calledName is the called function's name (f or x.f), or "".
func calledName(call *ast.CallExpr) string {
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name
	case *ast.SelectorExpr:
		return fun.Sel.Name
	case *ast.IndexExpr: // a generic call f[T](...)
		if id, ok := fun.X.(*ast.Ident); ok {
			return id.Name
		}
	}
	return ""
}

// selectorOf reports whether e is pkg.name.
func selectorOf(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg && sel.Sel.Name == name
}

// firstCall is the position of the first call of name inside n, or token.NoPos.
func firstCall(n ast.Node, name string) token.Pos {
	first := token.NoPos
	ast.Inspect(n, func(x ast.Node) bool {
		if call, ok := x.(*ast.CallExpr); ok && calledName(call) == name && (first == token.NoPos || call.Pos() < first) {
			first = call.Pos()
		}
		return true
	})
	return first
}

func stringLiterals(n ast.Node) []string {
	var out []string
	ast.Inspect(n, func(x ast.Node) bool {
		if lit, ok := x.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, err := strconv.Unquote(lit.Value); err == nil {
				out = append(out, s)
			}
		}
		return true
	})
	return out
}

func hasDriverConstraint(f *ast.File) bool {
	for _, group := range f.Comments {
		if group.Pos() >= f.Package {
			break
		}
		for _, c := range group.List {
			if constraint.IsGoBuild(c.Text) {
				expr, err := constraint.Parse(c.Text)
				return err == nil && !expr.Eval(func(tag string) bool { return tag != "livedriver" })
			}
		}
	}
	return false
}

// mainProblems checks the real driver's main.go: the refusal checks read the nonce and both opt-ins, and run
// calls them before the first FromEnvWith, the only way it builds a client; it imports no offline broker.
func mainProblems(d driverFile) []string {
	var problems []string
	refusal := d.funcDecl("startRefusal")
	run := d.funcDecl("run")
	if refusal == nil || run == nil {
		return []string{d.rel + ": no startRefusal or run function"}
	}
	literals := stringLiterals(refusal)
	for _, name := range driverOptIns {
		if !slices.Contains(literals, name) {
			problems = append(problems, d.rel+": startRefusal does not check "+name)
		}
	}
	if firstCall(refusal, "FromEnvWith") != token.NoPos || firstCall(refusal, "FromEnv") != token.NoPos {
		problems = append(problems, d.rel+": startRefusal builds a client")
	}
	checked, built := firstCall(run, "startRefusal"), firstCall(run, "FromEnvWith")
	if checked == token.NoPos || built == token.NoPos || checked > built {
		problems = append(problems, d.rel+": run does not call startRefusal before FromEnvWith")
	}
	ast.Inspect(d.file, func(x ast.Node) bool {
		if call, ok := x.(*ast.CallExpr); ok {
			switch name := calledName(call); {
			case name == "FromEnv":
				problems = append(problems, d.pos(call.Pos())+": calls FromEnv (the driver builds with FromEnvWith)")
			case name == "FromEnvWith" && (call.Pos() < run.Pos() || call.End() > run.End()):
				problems = append(problems, d.pos(call.Pos())+": FromEnvWith outside run")
			}
		}
		return true
	})
	return problems
}

// importProblemsOf lists the offline-broker imports of a real driver file.
func brokerImport(d driverFile) []string {
	var problems []string
	for _, spec := range d.file.Imports {
		if path, _ := strconv.Unquote(spec.Path.Value); path == modulePath+"/tradesmarttest" {
			problems = append(problems, d.rel+": imports the offline broker (tradesmarttest)")
		}
	}
	return problems
}

// offlineProblems checks the offline twin: no opt-in or other TRADESMART_LIVE_ variable but the nonce and
// account its handshake echoes, and no client from the environment.
func offlineProblems(d driverFile) []string {
	var problems []string
	for _, lit := range stringLiterals(d.file) {
		if strings.Contains(lit, "TRADESMART_LIVE_") && !slices.Contains(offlineHarnessNames, lit) {
			problems = append(problems, d.rel+": names "+strconv.Quote(lit))
		}
	}
	ast.Inspect(d.file, func(x ast.Node) bool {
		if id, ok := x.(*ast.Ident); ok && (id.Name == "FromEnv" || id.Name == "FromEnvWith") {
			problems = append(problems, d.pos(id.Pos())+": names "+id.Name)
		}
		return true
	})
	return problems
}

// stdoutProblems lists the writes to stdout outside the protocol loop's one writer: fmt.Print*, print and
// println, any method of os.Stdout, a fmt.Fprint* or io.WriteString to os.Stdout, and in the protocol package
// any write to its stream (out) outside writeLine, or more than one inside it.
func stdoutProblems(d driverFile, protocolPackage bool) []string {
	var problems []string
	writes := 0
	ast.Inspect(d.file, func(x ast.Node) bool {
		call, ok := x.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.Ident:
			if fun.Name == "print" || fun.Name == "println" {
				problems = append(problems, d.pos(call.Pos())+": calls "+fun.Name)
			}
		case *ast.SelectorExpr:
			name := fun.Sel.Name
			if id, ok := fun.X.(*ast.Ident); ok && id.Name == "fmt" && strings.HasPrefix(name, "Print") {
				problems = append(problems, d.pos(call.Pos())+": calls fmt."+name)
			}
			if selectorOf(fun.X, "os", "Stdout") {
				problems = append(problems, d.pos(call.Pos())+": calls os.Stdout."+name)
			}
			pkg, _ := fun.X.(*ast.Ident)
			fprint := pkg != nil && pkg.Name == "fmt" && strings.HasPrefix(name, "Fprint")
			if (fprint || selectorOf(fun, "io", "WriteString")) && len(call.Args) > 0 &&
				selectorOf(call.Args[0], "os", "Stdout") {
				problems = append(problems, d.pos(call.Pos())+": writes to os.Stdout")
			}
		}
		if protocolPackage && usesStream(call) {
			writes++
			if fn := d.funcDecl("writeLine"); fn == nil || call.Pos() < fn.Pos() || call.End() > fn.End() {
				problems = append(problems, d.pos(call.Pos())+": uses the protocol stream outside writeLine")
			}
		}
		return true
	})
	if protocolPackage && d.funcDecl("writeLine") != nil && writes != 1 {
		problems = append(problems, d.rel+": writeLine writes the protocol stream "+strconv.Itoa(writes)+" times, want once")
	}
	if protocolPackage {
		ast.Inspect(d.file, func(x ast.Node) bool {
			if e, ok := x.(ast.Expr); ok && selectorOf(e, "os", "Stdout") {
				problems = append(problems, d.pos(e.Pos())+": the protocol package names os.Stdout")
			}
			return true
		})
	}
	return problems
}

// usesStream reports a call that writes to or hands over the protocol stream (the identifier out): a Write*
// method of out, or out as any argument (io.WriteString, fmt.Fprint*, json.NewEncoder, bufio.NewWriter,
// io.Copy, ...). A call of writeLine itself is how the stream reaches its one writer, so it is not one.
func usesStream(call *ast.CallExpr) bool {
	isOut := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "out" }
	if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "writeLine" {
		return false
	}
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok && isOut(sel.X) && strings.HasPrefix(sel.Sel.Name, "Write") {
		return true
	}
	return slices.ContainsFunc(call.Args, isOut)
}

// liveDriverProblems checks one file of the driver, rel relative to tests/livedriver.
func liveDriverProblems(rel string, src []byte) []string {
	d, err := parseDriverFile(rel, src)
	if err != nil {
		return []string{rel + ": does not parse: " + err.Error()}
	}
	var problems []string
	if !hasDriverConstraint(d.file) {
		problems = append(problems, rel+": no //go:build livedriver constraint")
	}
	test := strings.HasSuffix(rel, "_test.go")
	offline := strings.HasPrefix(rel, "offline/")
	switch rel {
	case "main.go":
		problems = append(problems, mainProblems(d)...)
	case "offline/main.go":
		problems = append(problems, offlineProblems(d)...)
	}
	if !test && !offline {
		problems = append(problems, brokerImport(d)...)
	}
	return append(problems, stdoutProblems(d, strings.HasPrefix(rel, "protocol/") && !test)...)
}

func TestLiveDriverScanKeepsTheDriverRules(t *testing.T) {
	root := filepath.Join(moduleRoot(t), filepath.FromSlash(liveDriverDir))
	// Files are read through an os.Root, so the scan never leaves the driver's folder.
	scope, err := os.OpenRoot(root)
	if err != nil {
		t.Fatalf("open %s: %v", liveDriverDir, err)
	}
	defer func() { _ = scope.Close() }()
	var seen []string
	err = fs.WalkDir(scope.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(rel, ".go") {
			return err
		}
		seen = append(seen, rel)
		src, err := scope.ReadFile(rel)
		if err != nil {
			return err
		}
		for _, problem := range liveDriverProblems(rel, src) {
			t.Error(problem)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"main.go", "offline/main.go", "protocol/serve.go", "protocol/values.go",
		"protocol/errors.go", "protocol/serve_test.go"} {
		if !slices.Contains(seen, want) {
			t.Errorf("%s/%s is missing", liveDriverDir, want)
		}
	}
}

// protocolWriter is a protocol file whose writeLine is the stream's one writer.
const protocolWriter = "//go:build livedriver\n\npackage protocol\n\nfunc writeLine(out W) { io.WriteString(out, \"\") }\n"

func TestLiveDriverScanCatchesEachKind(t *testing.T) {
	const tag = "//go:build livedriver\n\npackage main\n\n"
	goodMain := tag + `func startRefusal() string { _ = []string{"TRADESMART_LIVE_DRIVER_RUN", "TRADESMART_LIVE_TESTS",
"TRADESMART_LIVE_ORDER_TESTS"}; return "" }
func run() { startRefusal(); x.FromEnvWith(nil) }
`
	if got := liveDriverProblems("main.go", []byte(goodMain)); len(got) != 0 {
		t.Fatalf("a good main.go: %q", got)
	}
	bad := map[string]struct{ rel, src, want string }{
		"no tag":                         {"protocol/x.go", "package protocol\n", "constraint"},
		"a check missing":                {"main.go", strings.Replace(goodMain, `"TRADESMART_LIVE_TESTS",`, "", 1), "TRADESMART_LIVE_TESTS"},
		"build before checking":          {"main.go", strings.Replace(goodMain, "startRefusal(); x.FromEnvWith(nil)", "x.FromEnvWith(nil); startRefusal()", 1), "before FromEnvWith"},
		"FromEnv":                        {"main.go", goodMain + "func other() { x.FromEnv(nil) }\n", "FromEnv"},
		"the broker in main":             {"main.go", strings.Replace(goodMain, "package main\n", "package main\n\nimport _ \"github.com/trade-smart/TradeSmart-Go-SDK/v2/tradesmarttest\"\n", 1), "offline broker"},
		"an opt-in offline":              {"offline/main.go", tag + `const s = "TRADESMART_LIVE_ORDER_TESTS"` + "\n", "TRADESMART_LIVE_ORDER_TESTS"},
		"FromEnvWith offline":            {"offline/main.go", tag + "func f() { x.FromEnvWith(nil) }\n", "FromEnvWith"},
		"fmt.Println":                    {"offline/main.go", tag + "func f() { fmt.Println(1) }\n", "fmt.Println"},
		"println":                        {"protocol/x.go", "//go:build livedriver\n\npackage protocol\n\nfunc f() { println(1) }\n", "println"},
		"os.Stdout.Write":                {"main.go", goodMain + "func g() { os.Stdout.Write(nil) }\n", "os.Stdout.Write"},
		"Fprintln to stdout":             {"offline/main.go", tag + "func f() { fmt.Fprintln(os.Stdout, 1) }\n", "os.Stdout"},
		"a second writer":                {"protocol/x.go", "//go:build livedriver\n\npackage protocol\n\nfunc writeLine(out W) { io.WriteString(out, \"\") }\nfunc g(out W) { out.Write(nil) }\n", "outside writeLine"},
		"Fprintln to the stream":         {"protocol/x.go", protocolWriter + "func g(out W) { fmt.Fprintln(out, 1) }\n", "outside writeLine"},
		"an encoder on the stream":       {"protocol/x.go", protocolWriter + "func g(out W) { json.NewEncoder(out).Encode(1) }\n", "outside writeLine"},
		"a buffer on the stream":         {"protocol/x.go", protocolWriter + "func g(out W) { w := bufio.NewWriter(out); _ = w }\n", "outside writeLine"},
		"the stream as a later argument": {"protocol/x.go", protocolWriter + "func g(out W) { io.Copy(out, r) }\n", "outside writeLine"},
		"a second write in writeLine":    {"protocol/x.go", "//go:build livedriver\n\npackage protocol\n\nfunc writeLine(out W) { io.WriteString(out, \"\"); fmt.Fprint(out, \"\\n\") }\n", "2 times"},
	}
	for name, c := range bad {
		got := liveDriverProblems(c.rel, []byte(c.src))
		if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, c.want) }) {
			t.Errorf("%s: problems %q, want one naming %q", name, got, c.want)
		}
	}
	clean := protocolWriter + "func serve(out W) { writeLine(out, \"x\"); o := newObject(); o.set(\"k\", 1) }\n"
	if got := liveDriverProblems("protocol/x.go", []byte(clean)); len(got) != 0 {
		t.Errorf("the stream handed only to writeLine: %q, want none", got)
	}
	offline := tag + `const a, b = "TRADESMART_LIVE_DRIVER_RUN", "TRADESMART_LIVE_ORDER_ACCOUNT"` + "\n"
	if got := liveDriverProblems("offline/main.go", []byte(offline)); len(got) != 0 {
		t.Errorf("the nonce and account in the offline twin: %q, want none", got)
	}
}
