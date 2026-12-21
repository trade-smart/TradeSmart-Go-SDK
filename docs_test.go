package tradesmart

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	gotypes "go/types"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The documentation's code is checked against the real API: every fenced go block of README.md and
// docs/guide/*.md type-checks against the module (offline: export data from the build cache), and every
// program under examples/ builds and passes go vet. A block marked <!-- no-check --> on the line before its
// fence is skipped; the number of skipped blocks is pinned.

// wantSkippedGoBlocks is the number of go blocks marked <!-- no-check -->.
const wantSkippedGoBlocks = 0

// docsNoCheck marks a go block that is not type-checked.
const docsNoCheck = "<!-- no-check -->"

// guidePages are the pages of docs/guide, in reading order.
var guidePages = []string{
	"README.md",
	"getting-started.md",
	"configuration.md",
	"orders.md",
	"streaming.md",
	"instruments.md",
	"greeks.md",
	"analytics.md",
	"errors.md",
	"logging.md",
	"contexts-goroutines-and-shutdown.md",
	"login.md",
	"sandbox.md",
	"testing.md",
	"reference.md",
	"versioning.md",
	"deviations.md",
	"architecture.md",
}

// wantExamples are the programs of examples/, one folder each.
var wantExamples = []string{
	"account",
	"analytics",
	"graceful-shutdown",
	"greeks",
	"gtt",
	"live-option-chain",
	"login",
	"oco",
	"offlinebroker",
	"place-and-cancel",
	"sandbox",
	"several-accounts",
	"sliced-order",
	"stream-handlers",
	"stream-range",
}

// fragmentPrelude opens the file a go block without a package clause is checked in: the block is the body
// of a function that has ctx, client and stream, with these imports.
const fragmentPrelude = `package fragment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"math"
	"os"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/greeks"
)

var (
	_ = context.Background
	_ = errors.As
	_ = fmt.Sprint
	_ = log.Print
	_ = slog.Info
	_ = math.NaN
	_ = os.Exit
	_ = json.NewDecoder
	_ = strings.NewReader
	_ = time.Second
	_ = decimal.Zero
	_ = tradesmart.Version
	_ = analytics.BuildupNeutral
	_ = greeks.DefaultRate
)

func _(ctx context.Context, client *tradesmart.TradeSmart, stream *tradesmart.TradeSmartStream) error {
	_, _, _ = ctx, client, stream
`

// goBlock is one fenced go block of a page.
type goBlock struct {
	page string // module-relative path
	line int    // line of the first code line
	code string
	skip bool
}

// goBlocks returns the fenced go blocks of the page text.
func goBlocks(page, text string) []goBlock {
	var blocks []goBlock
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	previous := ""
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed != "```go" {
			if trimmed != "" {
				previous = trimmed
			}
			if strings.HasPrefix(trimmed, "```") {
				// Skip any other fenced block whole, so its content is never read as a fence.
				for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "```"; i++ {
				}
				previous = ""
			}
			continue
		}
		start := i + 1
		var code []string
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "```"; i++ {
			code = append(code, lines[i])
		}
		blocks = append(blocks, goBlock{page: page, line: start + 1, code: strings.Join(code, "\n"),
			skip: previous == docsNoCheck})
		previous = ""
	}
	return blocks
}

// docPages returns README.md and the guide pages (module-relative), failing when one is missing.
func docPages(t *testing.T) []string {
	t.Helper()
	pages := []string{"README.md"}
	for _, page := range guidePages {
		pages = append(pages, "docs/guide/"+page)
	}
	for _, page := range pages {
		if _, err := os.Stat(filepath.Join(moduleRoot(t), filepath.FromSlash(page))); err != nil {
			t.Errorf("missing page %s", page)
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	return pages
}

func TestGuideHasExactlyThePageSet(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(moduleRoot(t), "docs", "guide"))
	if err != nil {
		t.Fatalf("read docs/guide: %v", err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	want := slices.Sorted(slices.Values(guidePages))
	if !slices.Equal(got, want) {
		t.Errorf("docs/guide holds %v, want %v", got, want)
	}
}

func TestDocsGoBlocksTypeCheck(t *testing.T) {
	root := moduleRoot(t)
	var blocks []goBlock
	for _, page := range docPages(t) {
		blocks = append(blocks, goBlocks(page, readModuleFile(t, page))...)
	}
	skipped := 0
	var checked []goBlock
	for _, b := range blocks {
		if b.skip {
			skipped++
			continue
		}
		checked = append(checked, b)
	}
	if skipped != wantSkippedGoBlocks {
		t.Errorf("%d go blocks are marked %s, pinned %d", skipped, docsNoCheck, wantSkippedGoBlocks)
	}
	if len(checked) < 30 {
		t.Errorf("only %d go blocks are checked", len(checked))
	}
	for _, problem := range typeCheckBlocks(t, root, checked) {
		t.Error(problem)
	}
}

// TestTypeCheckBlocksFindsErrors is the negative control: the checker reports a wrong type, an unknown
// name and an unused variable, at the page line of the block.
func TestTypeCheckBlocksFindsErrors(t *testing.T) {
	blocks := []goBlock{
		{page: "a.md", line: 10, code: "var n int = client.ClientID()\n_ = n"},
		{page: "b.md", line: 20, code: "_ = tradesmart.NoSuchName"},
		{page: "c.md", line: 30, code: "unused := 1"},
		{page: "d.md", line: 40, code: "_, err := client.Orders(ctx)\nreturn err"},
	}
	problems := typeCheckBlocks(t, moduleRoot(t), blocks)
	for _, want := range []string{"a.md:10:", "b.md:20:", "c.md:30:"} {
		if !slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, want) }) {
			t.Errorf("no problem reported at %s; got %v", want, problems)
		}
	}
	if slices.ContainsFunc(problems, func(p string) bool { return strings.HasPrefix(p, "d.md") }) {
		t.Errorf("a correct block was reported: %v", problems)
	}
}

// typeCheckBlocks type-checks each block against the module and returns the problems, each prefixed with
// the page and line it is on. A block without a package clause is wrapped in fragmentPrelude.
func typeCheckBlocks(t *testing.T, root string, blocks []goBlock) []string {
	t.Helper()
	var problems []string
	fset := token.NewFileSet()
	type unit struct {
		block  goBlock
		file   *ast.File
		offset int // lines added before the block's first line
	}
	var units []unit
	imports := map[string]bool{}
	for _, b := range blocks {
		src, offset := b.code, 0
		if !strings.HasPrefix(strings.TrimSpace(b.code), "package ") {
			src = fragmentPrelude + b.code + "\n\treturn nil\n}\n"
			offset = strings.Count(fragmentPrelude, "\n")
		}
		name := fmt.Sprintf("%s:%d.go", b.page, b.line)
		f, err := parser.ParseFile(fset, name, src, parser.AllErrors)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s:%d: go block does not parse: %v", b.page, b.line, err))
			continue
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			imports[path] = true
		}
		units = append(units, unit{block: b, file: f, offset: offset})
	}
	if len(units) == 0 {
		return problems
	}
	exports := exportData(t, root, slices.Sorted(maps.Keys(imports)))
	imp := importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) {
		file, ok := exports[path]
		if !ok {
			return nil, fmt.Errorf("no export data for %s", path)
		}
		return os.Open(file) //nolint:gosec // a build-cache file go list named
	})
	for _, u := range units {
		conf := gotypes.Config{Importer: imp, Error: func(err error) {
			if te, ok := err.(gotypes.Error); ok {
				line := u.block.line + fset.Position(te.Pos).Line - 1 - u.offset
				problems = append(problems, fmt.Sprintf("%s:%d: %s", u.block.page, line, te.Msg))
				return
			}
			problems = append(problems, fmt.Sprintf("%s:%d: %v", u.block.page, u.block.line, err))
		}}
		_, _ = conf.Check(u.file.Name.Name, fset, []*ast.File{u.file}, nil)
	}
	return problems
}

// exportData returns the export data file of each package in paths and their dependencies, from
// "go list -export" (which builds them into the build cache; offline, from the module cache).
func exportData(t *testing.T, dir string, paths []string) map[string]string {
	t.Helper()
	args := append([]string{"list", "-export", "-deps", "-f", "{{.ImportPath}}\t{{.Export}}"}, paths...)
	cmd := exec.CommandContext(t.Context(), "go", args...) //nolint:gosec // the go command with import paths of the docs
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -export: %v\n%s", err, stderr.String())
	}
	exports := map[string]string{}
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		path, file, ok := strings.Cut(scanner.Text(), "\t")
		if ok && file != "" {
			exports[path] = file
		}
	}
	return exports
}

func TestGoBlocksFindsFencesAndMarkers(t *testing.T) {
	text := "# T\n\n```go\nx := 1\n_ = x\n```\n\n" + docsNoCheck + "\n```go\nnot go\n```\n\n```text\n```go\n```\n"
	blocks := goBlocks("p.md", text)
	if len(blocks) != 2 {
		t.Fatalf("blocks = %+v, want 2", blocks)
	}
	if blocks[0].line != 4 || blocks[0].code != "x := 1\n_ = x" || blocks[0].skip {
		t.Errorf("first block = %+v", blocks[0])
	}
	if !blocks[1].skip || blocks[1].code != "not go" {
		t.Errorf("second block = %+v", blocks[1])
	}
}

func TestExamplesBuildAndVet(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), "examples")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read examples: %v", err)
	}
	var got []string
	for _, e := range entries {
		if e.IsDir() {
			got = append(got, e.Name())
		} else {
			// No examples/go.mod: the examples are packages of this module, so that
			// "go run <module>/examples/<name>@<version>" works and they are linted with the library.
			t.Errorf("examples/%s: only one folder per example belongs here", e.Name())
		}
	}
	sort.Strings(got)
	if !slices.Equal(got, wantExamples) {
		t.Errorf("examples = %v, want %v", got, wantExamples)
	}
	for _, args := range [][]string{{"build", "./examples/..."}, {"vet", "./examples/..."}} {
		cmd := exec.CommandContext(t.Context(), "go", args...) //nolint:gosec // fixed go command arguments
		cmd.Dir = moduleRoot(t)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("go %s in examples: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

// offlineExamples need no account, keys or network: the test runs them and expects success.
var offlineExamples = []string{"analytics", "greeks", "offlinebroker"}

// TestOfflineExamplesRun runs the examples that work offline (the test containers have no network).
func TestOfflineExamplesRun(t *testing.T) {
	for _, name := range offlineExamples {
		t.Run(name, func(t *testing.T) {
			// Bounded: a hung example (or a child it left running) fails the test instead of blocking the run.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "go", "run", "./examples/"+name) //nolint:gosec // a fixed example folder
			cmd.WaitDelay = 5 * time.Second
			cmd.Dir = moduleRoot(t)
			cmd.Env = append(os.Environ(), "TRADESMART_CLIENT_ID=", "TRADESMART_ACCESS_TOKEN=")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("go run ./examples/%s: %v\n%s", name, err, out)
			}
			if len(bytes.TrimSpace(out)) == 0 {
				t.Errorf("examples/%s printed nothing", name)
			}
		})
	}
}

// TestOfflineBrokerExampleHasOutput: the offline broker's godoc example runs and checks its output.
func TestOfflineBrokerExampleHasOutput(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(moduleRoot(t), "tradesmarttest", "example_test.go"), nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse tradesmarttest/example_test.go: %v", err)
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "ExampleOfflineBroker" {
			continue
		}
		for _, group := range f.Comments {
			if group.Pos() > fn.Body.Lbrace && group.End() < fn.Body.Rbrace &&
				strings.HasPrefix(strings.TrimSpace(group.Text()), "Output:") {
				return
			}
		}
		t.Fatal("ExampleOfflineBroker has no Output comment")
	}
	t.Fatal("tradesmarttest/example_test.go lacks ExampleOfflineBroker")
}

// TestExamplesThatPlaceOrdersAreMarkedForATestAccount: every example that sends a state-changing call says
// so at the top and uses a limit price far from the market.
func TestExamplesThatPlaceOrdersAreMarkedForATestAccount(t *testing.T) {
	writes := []string{"PlaceOrder(", "PlaceSlicedOrder(", "PlaceGtt(", "PlaceOco("}
	for _, name := range wantExamples {
		text := readModuleFile(t, "examples/"+name+"/main.go")
		if slices.Contains(offlineExamples, name) {
			// An offline example sends its orders to a local offline broker only, never to TradeSmart.
			// "FromEnv" also matches FromEnvWith and StreamFromEnv; "tradesmart.New" also NewStream and
			// NewStreamWithToken.
			if strings.Contains(text, "FromEnv") || strings.Contains(text, "tradesmart.New") {
				t.Errorf("examples/%s is an offline example but builds a client of TradeSmart", name)
			}
			continue
		}
		places := slices.ContainsFunc(writes, func(w string) bool { return strings.Contains(text, w) })
		marked := strings.Contains(text, "TEST ACCOUNT ONLY")
		if places && (!marked || !strings.Contains(text, "far from the market")) {
			t.Errorf("examples/%s places an order without the test-account and far-price marks", name)
		}
		if !places {
			continue
		}
		if !strings.Contains(text, "TRADESMART_ENVIRONMENT=sandbox") || !strings.Contains(text, "docs/guide/sandbox.md") {
			t.Errorf("examples/%s does not say how to run it in the sandbox", name)
		}
		shown := strings.Index(text, "\"Environment: %s (REST %s)\\n\"")
		first := len(text)
		for _, w := range writes {
			if i := strings.Index(text, "client."+w); i >= 0 && i < first {
				first = i
			}
		}
		if shown < 0 || shown > first {
			t.Errorf("examples/%s does not print the environment before it places an order", name)
		}
		if strings.Index(text, "fmt.Print") != strings.Index(text, "fmt.Printf(\"Environment: ") {
			t.Errorf("examples/%s prints something before the environment line (a dry run included)", name)
		}
	}
}

// TestExampleFunctionsHaveOutput: every godoc Example function runs and checks its output, except the ones
// that need a TradeSmart server (they are compiled only).
func TestExampleFunctionsHaveOutput(t *testing.T) {
	needsServer := []string{
		"Example",
		"ExampleFromEnv",
		"ExampleTradeSmart_PlaceOrder",
		"ExampleTradeSmart_PlaceSlicedOrder",
		"ExampleTradeSmartStream_Messages",
		"ExampleTradeSmartStream_OptionChain",
		"ExampleOrderStatusUnknownError",
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(moduleRoot(t), "example_test.go"), nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parse example_test.go: %v", err)
	}
	var found []string
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !strings.HasPrefix(fn.Name.Name, "Example") {
			continue
		}
		found = append(found, fn.Name.Name)
		hasOutput := false
		for _, group := range f.Comments {
			if group.Pos() > fn.Body.Lbrace && group.End() < fn.Body.Rbrace &&
				strings.HasPrefix(strings.TrimSpace(group.Text()), "Output:") {
				hasOutput = true
			}
		}
		if hasOutput == slices.Contains(needsServer, fn.Name.Name) {
			t.Errorf("%s: has an Output comment = %v, want %v", fn.Name.Name, hasOutput, !hasOutput)
		}
	}
	for _, name := range needsServer {
		if !slices.Contains(found, name) {
			t.Errorf("example_test.go lacks %s", name)
		}
	}
	if len(found) < len(needsServer)+6 {
		t.Errorf("example_test.go has %d examples, want at least %d", len(found), len(needsServer)+6)
	}
}

func TestReadmeLinksAreAbsoluteAndNameTheModule(t *testing.T) {
	text := readModuleFile(t, "README.md")
	if !strings.HasPrefix(text, "# TradeSmart SDK for Go\n") {
		t.Error(`README.md does not start with "# TradeSmart SDK for Go"`)
	}
	for _, line := range []string{
		"go get github.com/trade-smart/TradeSmart-Go-SDK/v2",
		"go install github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@latest",
		"go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login",
		"greeks.BlackScholes(",
		"tradesmarttest.NewOfflineBrokerForTest(",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("README.md lacks %q", line)
		}
	}
	for _, link := range markdownLinkTargets(text) {
		if !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "mailto:") {
			t.Errorf("README.md links %q: pkg.go.dev shows it away from the repository, use an absolute link", link)
		}
	}
}

// TestDocLinksPointAtThePublicRepositoryLayout: the public repository holds this module at its root, so no
// link of the README, the guide or CONTRIBUTING may name the monorepo folder (it would not resolve there).
func TestDocLinksPointAtThePublicRepositoryLayout(t *testing.T) {
	pages := append(docPages(t), "CONTRIBUTING.md", "CHANGELOG.md")
	folder := "/sdk-" + "go/"
	for _, page := range pages {
		for _, link := range markdownLinkTargets(readModuleFile(t, page)) {
			if strings.Contains(link, folder) {
				t.Errorf("%s links %q: the public repository has the module at its root", page, link)
			}
		}
	}
}

// TestDocsDescribeTheWholeSDK: the SDK implements the whole behaviour contract, so no page says that a part
// comes later or names a development phase.
func TestDocsDescribeTheWholeSDK(t *testing.T) {
	stale := regexp.MustCompile(`(?i)later version|phase 2|phase two|of its own yet|behaviour 2\.0 \x{2014} required\b`)
	for _, page := range append(docPages(t), "CHANGELOG.md") {
		for i, line := range strings.Split(readModuleFile(t, page), "\n") {
			if stale.MatchString(line) {
				t.Errorf("%s:%d: %s", page, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// markdownLinkTargets returns the targets of the inline links ](target) of text, outside code.
func markdownLinkTargets(text string) []string {
	var targets []string
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for rest := line; ; {
			i := strings.Index(rest, "](")
			if i < 0 {
				break
			}
			rest = rest[i+2:]
			j := strings.IndexByte(rest, ')')
			if j < 0 {
				break
			}
			targets = append(targets, rest[:j])
			rest = rest[j+1:]
		}
	}
	return targets
}

// TestArchitectureAreasListEveryFile keeps the architecture page's map of the package's files current: every
// non-test Go file of the module root is in it, and every file it names exists.
func TestArchitectureAreasListEveryFile(t *testing.T) {
	root := moduleRoot(t)
	text := readModuleFile(t, "docs/guide/architecture.md")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("read the module folder: %v", err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if !strings.Contains(text, "`"+name+"`") {
			t.Errorf("architecture.md does not place %s in an area", name)
		}
	}
	for _, m := range regexp.MustCompile("`([a-z0-9_]+[.]go)`").FindAllStringSubmatch(text, -1) {
		if _, err := os.Stat(filepath.Join(root, m[1])); err != nil {
			t.Errorf("architecture.md names %s, which does not exist", m[1])
		}
	}
}
