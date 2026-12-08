package tradesmart

import (
	"bytes"
	"flag"
	"go/ast"
	"go/build"
	"go/doc"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// update rewrites the golden files (api/v2.txt) instead of comparing with them.
var update = flag.Bool("update", false, "rewrite the golden files instead of comparing with them")

const modulePath = "github.com/trade-smart/TradeSmart-Go-SDK/v2"

// apiSkippedDirs hold no library package: commands, programs, scripts, the live suites and test data.
var apiSkippedDirs = []string{"api", "cmd", "docs", "examples", "scripts", "testdata", "tests"}

// TestAPI renders the exported API of every library package and compares it with api/v2.txt, so an
// accidental export (or a removal) fails the build. Run with -update after an intended change.
func TestAPI(t *testing.T) {
	root := moduleRoot(t)
	got := renderAPI(t, root)
	golden := filepath.Join(root, "api", "v2.txt")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil { //nolint:gosec // a committed text file
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read api/v2.txt: %v", err)
	}
	if got != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("the exported API differs from api/v2.txt (run with -update after an intended change)\n--- got\n%s--- want\n%s", got, want)
	}
}

// renderAPI returns one sorted line per exported declaration of every library package under root.
func renderAPI(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		name := d.Name()
		if dir != root && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || slices.Contains(apiSkippedDirs, name)) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return err
		}
		pkgLines, err := packageAPI(root, filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		lines = append(lines, pkgLines...)
		return nil
	})
	if err != nil {
		t.Fatalf("render API: %v", err)
	}
	slices.Sort(lines)
	return strings.Join(lines, "\n") + "\n"
}

// packageAPI renders the library package in folder rel (none for a folder without Go files or a main package).
func packageAPI(root, rel string) ([]string, error) {
	importPath := modulePath
	if rel != "." {
		importPath = path.Join(modulePath, rel)
	}
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = "linux", "amd64", false
	bp, err := ctx.ImportDir(filepath.Join(root, filepath.FromSlash(rel)), 0)
	if _, ok := err.(*build.NoGoError); ok {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if bp.Name == "main" || len(bp.GoFiles) == 0 {
		return nil, nil
	}
	fset := token.NewFileSet()
	files := make([]*ast.File, 0, len(bp.GoFiles))
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(bp.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	pkg, err := doc.NewFromFiles(fset, files, importPath)
	if err != nil {
		return nil, err
	}
	r := apiRenderer{fset: fset, prefix: "pkg " + importPath + ", "}
	r.values("const", pkg.Consts)
	r.values("var", pkg.Vars)
	r.funcs(pkg.Funcs)
	for _, typ := range pkg.Types {
		r.typ(typ)
		r.values("const", typ.Consts)
		r.values("var", typ.Vars)
		r.funcs(typ.Funcs)
		r.funcs(typ.Methods)
	}
	return r.lines, nil
}

type apiRenderer struct {
	fset   *token.FileSet
	prefix string
	lines  []string
}

func (r *apiRenderer) add(text string) { r.lines = append(r.lines, r.prefix+text) }

// node prints an AST node on one line.
func (r *apiRenderer) node(n any) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, r.fset, n); err != nil {
		return "<" + err.Error() + ">"
	}
	return strings.Join(strings.Fields(buf.String()), " ")
}

func (r *apiRenderer) values(kind string, values []*doc.Value) {
	for _, v := range values {
		for _, spec := range v.Decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if !name.IsExported() {
					continue
				}
				line := kind + " " + name.Name
				if vs.Type != nil {
					line += " " + r.node(vs.Type)
				}
				if i < len(vs.Values) {
					line += " = " + r.node(vs.Values[i])
				}
				r.add(line)
			}
		}
	}
}

func (r *apiRenderer) funcs(funcs []*doc.Func) {
	for _, f := range funcs {
		decl := *f.Decl
		decl.Doc, decl.Body = nil, nil
		if decl.Recv != nil {
			r.add("method " + strings.TrimPrefix(r.node(&decl), "func "))
		} else {
			r.add(r.node(&decl))
		}
	}
}

func (r *apiRenderer) typ(typ *doc.Type) {
	for _, spec := range typ.Decl.Specs {
		ts, ok := spec.(*ast.TypeSpec)
		if !ok || !ts.Name.IsExported() {
			continue
		}
		header := "type " + ts.Name.Name
		if ts.TypeParams != nil {
			header += r.node(ts.TypeParams)
		}
		if ts.Assign.IsValid() {
			header += " ="
		}
		switch t := ts.Type.(type) {
		case *ast.StructType:
			r.add(header + " struct")
			r.fields(header, t.Fields)
		case *ast.InterfaceType:
			r.add(header + " interface")
			r.fields(header, t.Methods)
			if t.Incomplete {
				r.add(header + ", unexported methods")
			}
		default:
			r.add(header + " " + r.node(ts.Type))
		}
	}
}

func (r *apiRenderer) fields(header string, list *ast.FieldList) {
	if list == nil {
		return
	}
	for _, field := range list.List {
		typeText := r.node(field.Type)
		if len(field.Names) == 0 {
			r.add(header + ", embedded " + typeText)
			continue
		}
		for _, name := range field.Names {
			if !name.IsExported() {
				continue
			}
			if ft, ok := field.Type.(*ast.FuncType); ok {
				r.add(header + ", " + name.Name + strings.TrimPrefix(r.node(ft), "func"))
			} else {
				r.add(header + ", " + name.Name + " " + typeText)
			}
		}
	}
}

// libraryPackages are exactly the packages whose exported API api/v2.txt pins: the root package, greeks,
// analytics and tradesmarttest. Program folders (scripts, examples) and the build-tagged live suites are not
// among them.
var libraryPackages = []string{modulePath, modulePath + "/analytics", modulePath + "/greeks",
	modulePath + "/tradesmarttest"}

// TestAPICoversTheLibraryPackages checks that the API listing holds exactly the library packages.
func TestAPICoversTheLibraryPackages(t *testing.T) {
	seen := map[string]bool{}
	for line := range strings.Lines(renderAPI(t, moduleRoot(t))) {
		pkg, _, ok := strings.Cut(strings.TrimPrefix(line, "pkg "), ", ")
		if !ok {
			t.Fatalf("unexpected API line %q", line)
		}
		seen[pkg] = true
	}
	got := slices.Sorted(maps.Keys(seen))
	if !slices.Equal(got, libraryPackages) {
		t.Errorf("exported packages = %q, want exactly %q", got, libraryPackages)
	}
}
