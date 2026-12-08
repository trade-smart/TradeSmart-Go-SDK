package tradesmart

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// floatFreeFiles hold no float32 or float64 at all: the request body, the price, the field types that read
// wire values and the transport (price.go except PriceFloat; every *_gen.go file too).
var floatFreeFiles = []string{"jdata.go", "price.go", "fieldtypes.go", "transport.go"}

// floatEdges are the exported functions that take a float (a root-package name, or "analytics." and the name),
// each with its reason. Their parameters are exempt; their results are still checked.
var floatEdges = map[string]string{
	"PriceFloat": "the documented float conversion of a price at the API edge, turned into decimal text at once",
	"analytics.ClassifyBuildupFloat": "contract section 11.3 takes float changes; only their signs are read, " +
		"NaN and infinities are neutral",
}

// greeksFloatFiles are the root-package files exempt from the check by path, with the reason: they compute the
// inputs of the Greeks, which take and return float64 by design (design section 7.13).
var greeksFloatFiles = map[string]string{
	"carry.go":   "the cost-of-carry forward and year fractions are inputs of the Greeks (float64 by design)",
	"derived.go": "OptionGreeks turns its prices into the float64 inputs of the Greeks (float64 by design)",
}

// greeksFloatFields are the exported fields (type.field) that may be floats, with the reason: contract section
// 10.8 types the rate and the dividend yield of option_greeks() as floats, inputs of the Greeks.
var greeksFloatFields = map[string]string{
	"OptionGreeksOptions.Rate":          "the risk-free rate, a float input of the Greeks (contract section 10.8)",
	"OptionGreeksOptions.DividendYield": "the dividend yield, a float input of the Greeks (contract section 10.8)",
}

// exemptField reports whether every name of a field of typeName is in greeksFloatFields.
func exemptField(typeName string, field *ast.Field) bool {
	if len(field.Names) == 0 {
		return false
	}
	for _, n := range field.Names {
		if _, ok := greeksFloatFields[typeName+"."+n.Name]; !ok {
			return false
		}
	}
	return true
}

// isFloat reports whether n is the float32 or float64 type name.
func isFloat(n ast.Node) bool {
	id, ok := n.(*ast.Ident)
	return ok && (id.Name == "float32" || id.Name == "float64")
}

// floatsIn lists the float type names inside n, with their positions.
func floatsIn(fset *token.FileSet, n ast.Node, what string) []string {
	var found []string
	if n == nil {
		return nil
	}
	ast.Inspect(n, func(m ast.Node) bool {
		if isFloat(m) {
			found = append(found, fmt.Sprintf("%s: %s in %s", fset.Position(m.Pos()), m.(*ast.Ident).Name, what))
		}
		return true
	})
	return found
}

// floatProblems lists the floats of one library file: anywhere in a float-free file (PriceFloat excepted),
// and in every file in an exported struct field, an exported type, variable or constant, or a parameter or
// result of an exported function or method (PriceFloat's parameter excepted).
func floatProblems(fset *token.FileSet, qualifier, name string, f *ast.File) []string {
	var problems []string
	strict := slices.Contains(floatFreeFiles, name) || strings.HasSuffix(name, "_gen.go")
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			_, edge := floatEdges[qualifier+d.Name.Name]
			edge = edge && d.Recv == nil
			if strict && !edge {
				problems = append(problems, floatsIn(fset, d, "a float-free file")...)
				continue
			}
			if !exportedFunc(d) {
				continue
			}
			if !edge {
				problems = append(problems, floatsIn(fset, d.Type.Params, d.Name.Name+"'s parameters")...)
			}
			if d.Type.Results != nil {
				problems = append(problems, floatsIn(fset, d.Type.Results, d.Name.Name+"'s results")...)
			}
		case *ast.GenDecl:
			if strict {
				problems = append(problems, floatsIn(fset, d, "a float-free file")...)
				continue
			}
			for _, spec := range d.Specs {
				problems = append(problems, exportedSpecFloats(fset, spec)...)
			}
		}
	}
	return problems
}

// exportedFunc reports whether d is an exported function, or an exported method of an exported type.
func exportedFunc(d *ast.FuncDecl) bool {
	if !d.Name.IsExported() {
		return false
	}
	if d.Recv == nil || len(d.Recv.List) == 0 {
		return true
	}
	recv := d.Recv.List[0].Type
	if star, ok := recv.(*ast.StarExpr); ok {
		recv = star.X
	}
	if idx, ok := recv.(*ast.IndexExpr); ok {
		recv = idx.X
	}
	id, ok := recv.(*ast.Ident)
	return ok && id.IsExported()
}

// exportedSpecFloats lists the floats of an exported type (its exported fields for a struct) or of the
// declared type of an exported variable or constant.
func exportedSpecFloats(fset *token.FileSet, spec ast.Spec) []string {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		if !s.Name.IsExported() {
			return nil
		}
		st, ok := s.Type.(*ast.StructType)
		if !ok {
			return floatsIn(fset, s.Type, "type "+s.Name.Name)
		}
		var found []string
		for _, field := range st.Fields.List {
			exported := len(field.Names) == 0 // an embedded field is promoted
			for _, n := range field.Names {
				exported = exported || n.IsExported()
			}
			if exported && !exemptField(s.Name.Name, field) {
				found = append(found, floatsIn(fset, field.Type, "a field of "+s.Name.Name)...)
			}
		}
		return found
	case *ast.ValueSpec:
		for _, n := range s.Names {
			if n.IsExported() {
				return floatsIn(fset, s.Type, "the type of "+n.Name)
			}
		}
	}
	return nil
}

// TestNoFloatsOnTheMoneyPath checks the library packages that carry prices, money and volumes (the root
// package and analytics; the Greeks are floating-point maths by design and exempt).
func TestNoFloatsOnTheMoneyPath(t *testing.T) {
	root := moduleRoot(t)
	files := 0
	for _, dir := range []string{".", "analytics"} {
		paths, err := filepath.Glob(filepath.Join(root, dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range paths {
			name := filepath.Base(p)
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			if _, exempt := greeksFloatFiles[name]; exempt && dir == "." {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			files++
			for _, problem := range floatProblems(fset, qualifierOf(dir), name, f) {
				t.Error(problem)
			}
		}
	}
	if files < 50 {
		t.Fatalf("checked %d files, want the whole root package and analytics", files)
	}
	for name := range greeksFloatFiles {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Errorf("greeksFloatFiles lists %s: %v", name, err)
		}
	}
	for name := range greeksFloatFields {
		typeName, field, _ := strings.Cut(name, ".")
		if _, ok := reflect.TypeFor[OptionGreeksOptions]().FieldByName(field); typeName != "OptionGreeksOptions" || !ok {
			t.Errorf("greeksFloatFields lists %s, which is not a field of OptionGreeksOptions", name)
		}
	}
}

// TestNoFloatCheckCatchesFloats feeds the check source with a float in each place it guards.
func TestNoFloatCheckCatchesFloats(t *testing.T) {
	check := func(name, src string) []string {
		t.Helper()
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		return floatProblems(fset, "", name, f)
	}
	flagged := map[string]string{
		"exported field":        "package p\ntype Quote struct{ LTP *float64 }\n",
		"exported parameter":    "package p\nfunc Round(p float64) {}\n",
		"exported result":       "package p\nfunc Last() float32 { return 0 }\n",
		"exported method":       "package p\ntype C struct{}\nfunc (c *C) Price() []float64 { return nil }\n",
		"exported type":         "package p\ntype Amount float64\n",
		"exported variable":     "package p\nvar Tick float64\n",
		"PriceFloat result":     "package p\nfunc PriceFloat(f float64) float64 { return f }\n",
		"float-free file local": "package p\nfunc encode() { var x float64; _ = x }\n",
	}
	for what, src := range flagged {
		name := "models.go"
		if what == "float-free file local" {
			name = "jdata.go"
		}
		if got := check(name, src); len(got) != 1 {
			t.Errorf("%s: got %q, want one problem", what, got)
		}
	}
	if got := check("models_gen.go", "package p\ntype row struct{ price float64 }\n"); len(got) != 1 {
		t.Errorf("generated file: got %q, want one problem", got)
	}
	// Only the two exempt fields of OptionGreeksOptions may be floats; a field of the same name elsewhere, or
	// another field of OptionGreeksOptions, is still flagged.
	if got := check("derivedoptions.go",
		"package p\ntype OptionGreeksOptions struct{ Rate, DividendYield *float64; Spot *float64 }\n"); len(got) != 1 {
		t.Errorf("OptionGreeksOptions: got %q, want one problem (Spot)", got)
	}
	if got := check("config.go", "package p\ntype Quote struct{ Rate *float64 }\n"); len(got) != 1 {
		t.Errorf("a Rate field of another type: got %q, want one problem", got)
	}
	allowed := map[string]string{
		"PriceFloat parameter":    "package p\nfunc PriceFloat(f float64) int { return 0 }\n",
		"unexported function":     "package p\nfunc seconds(v float64) {}\n",
		"unexported field":        "package p\ntype T struct{ ratio float64 }\n",
		"unexported type":         "package p\ntype ratio float64\n",
		"exported, local float":   "package p\nfunc Load(v any) { if f, ok := v.(float64); ok { _ = f } }\n",
		"method of unexported tp": "package p\ntype t struct{}\nfunc (t) Get() float64 { return 0 }\n",
	}
	for what, src := range allowed {
		if got := check("config.go", src); len(got) != 0 {
			t.Errorf("%s: got %q, want none", what, got)
		}
	}
	if got := check("price.go", "package p\nfunc PriceFloat(f float64) int { var g float64 = f; _ = g; return 0 }\n"); len(got) != 0 {
		t.Errorf("PriceFloat in price.go: got %q, want none", got)
	}
	// The analytics edge is exempt only in analytics and only for its parameters.
	edge := "package p\nfunc ClassifyBuildupFloat(price, oi *float64) string { return \"\" }\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "analytics.go", edge, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	if got := floatProblems(fset, qualifierOf("analytics"), "analytics.go", f); len(got) != 0 {
		t.Errorf("ClassifyBuildupFloat in analytics: got %q, want none", got)
	}
	if got := floatProblems(fset, qualifierOf("."), "analytics.go", f); len(got) != 1 {
		t.Errorf("ClassifyBuildupFloat in the root package: got %q, want one problem", got)
	}
}

// qualifierOf is the floatEdges prefix of a package directory: "" for the root package, else "<dir>.".
func qualifierOf(dir string) string {
	if dir == "." {
		return ""
	}
	return dir + "."
}
