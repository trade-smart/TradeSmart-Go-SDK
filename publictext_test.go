package tradesmart

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// Everything under the module folder is public. On top of the layout checks (no private folder or path),
// no file names another broker, a non-production TradeSmart host, a review-ruling id or a label of the plan
// the SDK was built by, or holds anything shaped like a token or key (long hex, a JWT, a private key, a long
// mixed-case base64 run, or a long letters-and-digits run on a line naming a credential). The words searched
// for are spelled in pieces, so that this file passes its own scan. The scan reuses the layout test's walker.

var (
	publicBrokerRE = regexp.MustCompile(`(?i)\b(` + strings.Join([]string{
		"zero" + "dha", "ki" + "te", "dh" + "an", "dh" + "anhq", "up" + "stox"}, "|") + `)\b`)
	publicPrivateHostRE = regexp.MustCompile(`(?i)kam` + `bala-u` + `at`)
	publicPrivateDocRE  = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`pl` + `ot\.md`, `master` + `_prompt`, `cla` + `ude\.md`, `\.cla` + `ude/`, `docs/` + `superpowers`}, "|"))
	publicRulingRE   = regexp.MustCompile(`(?i)\bru` + `lings?\s+[A-Z]\d+\b`)
	publicBareIDRE   = regexp.MustCompile(`\b` + `R` + `\d{1,2}\b`)
	publicPlanWordRE = regexp.MustCompile(strings.Join([]string{
		`\bTa` + `sk \d+\b`, `(?i:\bfix ` + `round)`, `(?i:\bRev` + `iew Focus \d)`}, "|"))

	publicKeywordRE = regexp.MustCompile(`(?i)bearer|authorization|susertoken|jkey|acc(?:ess)?[_-]?token|` +
		`refresh[_-]?token|auth[_-]?token|session[_-]?token|api[_-]?key|app[_-]?key|private[_-]?key|secret|` +
		`checksum|passw(?:or)?d|credential`)
	publicWeakKeywordRE = regexp.MustCompile(`(?i)token|key`)
	publicAlnumRunRE    = regexp.MustCompile(`[A-Za-z0-9]+`)
	publicB64RunRE      = regexp.MustCompile(`[A-Za-z0-9+/_-]+`)
	publicKeyedRunRE    = regexp.MustCompile(`[A-Za-z0-9+/]+`)
	publicJWTRE         = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)
	publicPrivateKeyRE  = regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE ` + `KEY-----`)
	publicIdentifierRE  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	publicLineBreakRE   = regexp.MustCompile(`[ \t]*\r?\n[ \t]*(?:(?:\*|//|#)[ \t]*)?`)

	// publicGoSumRE is a go.sum line: a module's public hash (h1: and 43 base64 characters and "=").
	publicGoSumRE = regexp.MustCompile(`^\S+ v\S+ h1:[A-Za-z0-9+/]{43}=$`)
	// publicActionPinRE is a workflow step's action pinned to its 40-hex commit with the tag in a comment
	// (`uses: owner/repo@<sha> # vX.Y.Z`), the same line shape the export allows.
	publicActionPinRE = regexp.MustCompile(
		`^\s*(?:-\s+)?uses:\s+[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+@[0-9a-f]{40}\s+#\s+v\d+(?:\.\d+)*\s*$`)
	// publicDockerFromRE is a Dockerfile base image pinned by digest.
	publicDockerFromRE = regexp.MustCompile(
		`^\s*FROM\s+[a-z0-9][a-z0-9._/-]*:[A-Za-z0-9._-]+@sha256:[0-9a-f]{64}(?:\s+AS\s+[A-Za-z0-9_.-]+)?\s*$`)
)

func TestNoPublicFileNamesPrivateMaterialOrHoldsASecret(t *testing.T) {
	files := 0
	verified := publicVerifiedChecksums(t)
	walkModule(t, func(rel string, data []byte) {
		files++
		for _, problem := range publicTextProblems(rel, rel, false) {
			t.Errorf("%s (file name): %s", rel, problem)
		}
		if rel == "coverage.out" || strings.HasSuffix(rel, ".test") {
			return // local, gitignored output of the gates
		}
		if !utf8.Valid(data) {
			t.Errorf("%s: not UTF-8 text (binary files are not allowed here)", rel)
			return
		}
		text := string(data)
		for i, line := range strings.Split(text, "\n") {
			for _, problem := range publicTextProblems(rel, withoutVerifiedChecksums(line, verified), true) {
				t.Errorf("%s line %d: %s", rel, i+1, problem) // the value itself is never shown
			}
		}
		if publicPlanWordRE.MatchString(publicLineBreakRE.ReplaceAllString(text, " ")) {
			t.Errorf("%s: uses a label of the build plan, cut by a line break", rel)
		}
	}, nil)
	if files < 100 {
		t.Errorf("files scanned: %d", files)
	}
}

func TestPublicTextScanCatchesEachKind(t *testing.T) {
	bad := []string{
		"see " + "Ki" + "te Connect",
		"https://" + "kam" + "bala-uat.example/",
		"token: " + strings.Repeat("0123456789abcdef", 4),
		"access_token=Abc123def456" + "Ghi789jkl0",
		"eyJhbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxIn0",
		"an enum keeps its spelling (ru" + "ling R" + "10)",
		"// on a state-changing call, never chained (R" + "11).",
		"the master plan, pl" + "ot.md",
		"// the read-only live suite (Ta" + "sk 19)",
		"see Rev" + "iew Focus 4",
		"a value " + "Abcdefghij0123456789" + "KLMNOPQRSTuvwxyz0123456789",
		"-----BEGIN RSA PRIVATE " + "KEY-----",
	}
	for _, line := range bad {
		if got := publicTextProblems("x.md", line, true); len(got) != 1 {
			t.Errorf("%q: %d problems %v, want 1", line, len(got), got)
		}
	}
	clean := []string{
		"client.PlaceOrder(ctx, params) // a test account only",
		`AccessToken: "test-access-token",`,
		"func TestAReadIsRetriedOnA503AndAStateChangingRequestIsNot(t *testing.T) {",
		"the internal state machine; an internal type",
		"R2D2 and AR15 and PR12 and R100; r11 in lower case",
		"github.com/trade-smart/TradeSmart-Go-SDK/v2/analytics/records_gen.go",
		"a task that is cancelled; the two phases of a call",
		"hex of text: " + hex.EncodeToString([]byte("jData={\"uid\":\"AB1234\"}")),
	}
	for _, line := range clean {
		if got := publicTextProblems("x.go", line, true); len(got) != 0 {
			t.Errorf("%q: unexpected problems %v", line, got)
		}
	}
}

func TestPublicTextScanAllowsOnlyThePublicHashes(t *testing.T) {
	sum := "github.com/shopspring/decimal v1.6.0 h1:" + strings.Repeat("Ab1+", 10) + "Ab1="
	if got := publicTextProblems("go.sum", sum, true); len(got) != 0 {
		t.Errorf("go.sum hash: %v", got)
	}
	if got := publicTextProblems("examples/go.sum", sum, true); len(got) != 1 {
		t.Errorf("a go.sum below the module root: %v, want one problem (the module has one go.sum)", got)
	}
	if got := publicTextProblems("docs/a.md", sum, true); len(got) != 1 {
		t.Errorf("go.sum hash outside go.sum: %v, want one problem", got)
	}
	from := "FROM golang:1.27.4@sha256:" + strings.Repeat("0123456789abcdef", 4) + " AS go1.27"
	if got := publicTextProblems("Dockerfile", from, true); len(got) != 0 {
		t.Errorf("Dockerfile digest: %v", got)
	}
	if got := publicTextProblems("docs/a.md", from, true); len(got) != 1 {
		t.Errorf("digest outside the Dockerfile: %v, want one problem", got)
	}
	// A workflow step's action pinned to its commit (the public repository holds the workflows).
	sha := strings.Repeat("0123456789", 4)
	pinned := "      - uses: actions/checkout@" + sha + " # v7.0.1"
	if got := publicTextProblems(".github/workflows/go-ci.yml", pinned, true); len(got) != 0 {
		t.Errorf("a pinned action: %v", got)
	}
	if got := publicTextProblems(".github/workflows/go-ci.yml", "        uses: a/b@"+sha+" # v1", true); len(got) != 0 {
		t.Errorf("a pinned action without the list dash: %v", got)
	}
	// Still a hex token: another value after the pin, a run line, a pin without its version comment, the
	// line anywhere but a workflow.
	for _, c := range []struct{ rel, line string }{
		{".github/workflows/go-ci.yml", pinned + " " + sha},
		{".github/workflows/go-ci.yml", "      - run: echo " + sha},
		{".github/workflows/go-ci.yml", "      - uses: actions/checkout@" + sha},
		{"docs/a.md", pinned},
		{".github/dependabot.yml", pinned},
	} {
		if got := publicTextProblems(c.rel, c.line, true); len(got) != 1 {
			t.Errorf("%s %q: %v, want one problem", c.rel, c.line, got)
		}
	}
	if got := publicTextProblems("x.md", "the plan of the Ta"+"sk\n// 19 suite", true); len(got) != 0 {
		t.Errorf("a single line never sees the next one: %v", got)
	}
	if !publicPlanWordRE.MatchString(publicLineBreakRE.ReplaceAllString("// kept from Ta"+"sk\n// 19's suite", " ")) {
		t.Error("a plan label cut by a line break is not found")
	}
}

// publicTextProblems returns the problems of one line (or file name) of the public file rel; secrets
// enables the token-shape checks.
func publicTextProblems(rel, text string, secrets bool) []string {
	var problems []string
	if publicBrokerRE.MatchString(text) {
		problems = append(problems, "names another broker")
	}
	if namesPrivateHost(text, secrets) {
		problems = append(problems, "names a non-production host")
	}
	if publicPrivateDocRE.MatchString(text) {
		problems = append(problems, "names a private path")
	}
	if publicRulingRE.MatchString(text) || publicBareIDRE.MatchString(text) {
		problems = append(problems, "names an internal process id")
	}
	if publicPlanWordRE.MatchString(text) {
		problems = append(problems, "uses a label of the build plan (say it in plain prose)")
	}
	if secrets {
		if kind := publicSecretShape(rel, text); kind != "" {
			problems = append(problems, kind)
		}
	}
	return problems
}

// publicSecretShape returns the kind of secret-shaped value in line, or "".
func publicSecretShape(rel, line string) string {
	line = strings.TrimRight(line, "\r")
	if publicPrivateKeyRE.MatchString(line) {
		return "private key"
	}
	if rel == "go.sum" && publicGoSumRE.MatchString(line) {
		return ""
	}
	if publicJWTRE.MatchString(line) {
		return "JWT"
	}
	digest := rel == "Dockerfile" && publicDockerFromRE.MatchString(line) || isWorkflow(rel) && publicActionPinRE.MatchString(line)
	for _, run := range publicAlnumRunRE.FindAllString(line, -1) {
		if len(run) >= 32 && isHexRun(run) && !digest && !isTextHex(run) {
			return "long hex token"
		}
	}
	for _, loc := range publicB64RunRE.FindAllStringIndex(line, -1) {
		run := line[loc[0]:loc[1]]
		if len(run) >= 40 && mixedCaseAndDigits(run) && !isHexRun(run) && !codeOrPath(line, loc[1], run) {
			return "long base64 token"
		}
	}
	minimum := 0
	switch {
	case publicKeywordRE.MatchString(line):
		minimum = 20
	case publicWeakKeywordRE.MatchString(line):
		minimum = 32
	}
	if minimum > 0 {
		for _, loc := range publicKeyedRunRE.FindAllStringIndex(line, -1) {
			run := line[loc[0]:loc[1]]
			if len(run) >= minimum && lettersAndDigits(run) && !isTextHex(run) && !codeOrPath(line, loc[1], run) {
				return "token or key value"
			}
		}
	}
	return ""
}

func isHexRun(run string) bool {
	for _, r := range run {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// isTextHex reports whether run is the hex of UTF-8 text (an encoded body): random bytes almost never are.
func isTextHex(run string) bool {
	if len(run)%2 != 0 || !isHexRun(run) {
		return false
	}
	b, err := hex.DecodeString(run)
	return err == nil && utf8.Valid(b) && !strings.ContainsRune(string(b), 0)
}

// codeOrPath reports whether a base64-shaped run is code or a path: an identifier called as a function (a
// long test name), an identifier of words without digits mixed in, or a path of short segments.
func codeOrPath(line string, end int, run string) bool {
	if publicIdentifierRE.MatchString(run) && end < len(line) && line[end] == '(' {
		return true
	}
	if strings.Contains(run, "/") {
		for _, segment := range strings.Split(run, "/") {
			if len(segment) >= 20 {
				return false
			}
		}
		return true
	}
	return false
}

func mixedCaseAndDigits(run string) bool {
	return strings.ContainsAny(run, "abcdefghijklmnopqrstuvwxyz") &&
		strings.ContainsAny(run, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") && strings.ContainsAny(run, "0123456789")
}

func lettersAndDigits(run string) bool {
	return strings.ContainsAny(run, "0123456789") &&
		strings.IndexFunc(run, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }) >= 0
}

// TestPublicTextScanNeverShowsTheValue keeps the scan's messages free of the text they found.
func TestPublicTextScanNeverShowsTheValue(t *testing.T) {
	value := "Abc123def456" + "Ghi789jkl0"
	for _, problem := range publicTextProblems("x.md", "access_token="+value, true) {
		if strings.Contains(problem, value) {
			t.Errorf("problem %s shows the value", strconv.Quote(problem))
		}
	}
}

// The API-access page shows the checksum of its own worked example (App Key, Secret Key and code), which is
// a vector of checksum.json: a SHA-256 value the scan recomputes from that vector's input is example data,
// not a secret. Any other long hex value on the same line still is.
func TestPublicScanAllowsOnlyAVerifiedChecksumVector(t *testing.T) {
	verified := publicVerifiedChecksums(t)
	example := sha256.Sum256([]byte("ABC" + "123" + "x1y2z3"))
	exampleHex := hex.EncodeToString(example[:])
	if !verified[exampleHex] {
		t.Fatalf("the worked example's checksum is not a verified vector")
	}
	line := "| SHA-256 hex | `" + exampleHex + "` |"
	if got := publicTextProblems("docs/a.md", withoutVerifiedChecksums(line, verified), true); len(got) != 0 {
		t.Errorf("a verified checksum vector: %v", got)
	}
	other := sha256.Sum256([]byte("not a vector"))
	line += " `" + hex.EncodeToString(other[:]) + "`"
	if got := publicTextProblems("docs/a.md", withoutVerifiedChecksums(line, verified), true); len(got) != 1 {
		t.Errorf("another hex value beside a verified one: %v, want one problem", got)
	}
}

// publicVerifiedChecksums is the set of expected checksums of checksum.json whose SHA-256 the test
// recomputes from the vector's own app key, secret key and code (lower-case hex).
func publicVerifiedChecksums(t *testing.T) map[string]bool {
	t.Helper()
	verified := map[string]bool{}
	for _, c := range loadVectors(t, "checksum.json").Cases {
		input, ok := c.Input.(*RawObject)
		expected, isObject := c.Expected.(*RawObject)
		if !ok || !isObject {
			continue
		}
		want, _ := expected.Get("checksum")
		appKey, _ := input.Get("app_key")
		secretKey, _ := input.Get("secret_key")
		code, _ := input.Get("code")
		wantText, okWant := want.(string)
		a, okA := appKey.(string)
		s, okS := secretKey.(string)
		k, okK := code.(string)
		if !okWant || !okA || !okS || !okK {
			continue
		}
		sum := sha256.Sum256([]byte(a + s + k))
		if got := hex.EncodeToString(sum[:]); got == strings.ToLower(wantText) {
			verified[got] = true
		}
	}
	return verified
}

// withoutVerifiedChecksums is line with every verified checksum vector set aside, so the token-shape scan
// checks everything else on the line as before.
func withoutVerifiedChecksums(line string, verified map[string]bool) string {
	return publicAlnumRunRE.ReplaceAllStringFunc(line, func(run string) string {
		if verified[strings.ToLower(run)] {
			return "checksum"
		}
		return run
	})
}

// isWorkflow reports whether rel is a GitHub Actions workflow file (present in the public repository).
func isWorkflow(rel string) bool {
	return strings.HasPrefix(rel, ".github/workflows/") && (strings.HasSuffix(rel, ".yml") || strings.HasSuffix(rel, ".yaml"))
}

// publicSandboxURLRE matches the three addresses of the sandbox switch (case ignored; the stream address
// with its trailing slash optional, then at most one more slash). The pattern is derived from the
// constants, so no file of the module writes the host on its own.
var publicSandboxURLRE = func() *regexp.Regexp {
	parts := make([]string, 0, 3)
	for _, address := range []string{SandboxBaseURL, SandboxWsURL, SandboxAuthorizeURL} {
		parts = append(parts, asciiCaseless(regexp.QuoteMeta(strings.TrimSuffix(address, "/"))))
	}
	return regexp.MustCompile(`(?:` + strings.Join(parts, "|") + `)/?`)
}()

// asciiCaseless turns each ASCII letter of pattern into a class of its two cases. RE2's (?i) folds Unicode too
// (U+017F matches s, U+212A matches k), so a look-alike would pass as a sandbox address.
func asciiCaseless(pattern string) string {
	var b strings.Builder
	for _, c := range pattern {
		lower, upper := unicode.ToLower(c), unicode.ToUpper(c)
		if c < 0x80 && lower != upper {
			b.WriteString("[" + string(lower) + string(upper) + "]")
		} else {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// endsTheURL reports whether tail, the text after a sandbox address and its optional slash, is an allowed
// ending: any run of marks (. , ; : ! ) ] ' a double quote, or an escaped double quote) followed by a stop
// (the end of the text, ASCII white space, a backtick, < or >). The same allow-list as the export's check.
func endsTheURL(tail string) bool {
	for i := 0; i < len(tail); {
		switch c := tail[i]; {
		case strings.IndexByte(".,;:!)]'\"", c) >= 0:
			i++
		case strings.HasPrefix(tail[i:], `\"`):
			i += 2
		default:
			return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\v' || c == '\f' || c == '`' || c == '<' || c == '>'
		}
	}
	return true
}

// namesPrivateHost reports whether text names the private test host anywhere but inside one of the three
// sandbox addresses (allowed in the text of a file, never in a file name). An address counts only when no
// letter, digit, +, . or - comes right before it and an allowed ending follows it.
func namesPrivateHost(text string, allowSandboxURLs bool) bool {
	if allowSandboxURLs {
		var kept strings.Builder
		last := 0
		for _, m := range publicSandboxURLRE.FindAllStringIndex(text, -1) {
			if m[0] > 0 && strings.IndexByte("+.-", text[m[0]-1]) < 0 && !isASCIIAlnum(text[m[0]-1]) || m[0] == 0 {
				if endsTheURL(text[m[1]:]) {
					kept.WriteString(text[last:m[0]])
					kept.WriteByte(' ')
					last = m[1]
				}
			}
		}
		kept.WriteString(text[last:])
		text = kept.String()
	}
	return publicPrivateHostRE.MatchString(text)
}

func isASCIIAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func TestPublicTextAllowsOnlyTheThreeSandboxAddressesWithAnEnding(t *testing.T) {
	host := sandboxHostName(t)
	allowed := []string{
		SandboxBaseURL, SandboxWsURL, SandboxAuthorizeURL,
		strings.ToUpper(SandboxBaseURL), strings.TrimSuffix(SandboxWsURL, "/"),
		"see " + SandboxBaseURL + ".", "(" + SandboxBaseURL + ")", SandboxBaseURL + ",", "'" + SandboxBaseURL + "'",
		`"` + SandboxBaseURL + `";`, `("` + SandboxAuthorizeURL + `")`, `\"` + SandboxWsURL + `\",`,
		"`" + SandboxBaseURL + "`", "<" + SandboxBaseURL + ">", "[" + SandboxBaseURL + "] " + SandboxBaseURL,
		SandboxBaseURL + " and " + SandboxWsURL, "x " + SandboxBaseURL + "\t", SandboxBaseURL + "\r", SandboxBaseURL + ".\f",
		"BaseURL = \"" + SandboxBaseURL + "\"",
	}
	for _, line := range allowed {
		if namesPrivateHost(line, true) {
			t.Errorf("%q is refused", line)
		}
		if !namesPrivateHost(line, false) {
			t.Errorf("%q is allowed in a file name", line)
		}
	}
	refused := []string{
		host, "https://" + host, "https://" + host + "/", "https://" + host + "/Other",
		SandboxBaseURL + "Other", SandboxBaseURL + "/Orders", SandboxBaseURL + "?x=1", SandboxBaseURL + ";x",
		SandboxBaseURL + ":x", SandboxBaseURL + "$x", SandboxBaseURL + "(x)", SandboxBaseURL + "!x",
		SandboxBaseURL + "..x", SandboxBaseURL + `\x`, SandboxWsURL + "*", SandboxAuthorizeURL + "'x",
		"'" + SandboxBaseURL + "'x", `"` + SandboxBaseURL + `".x`, `"` + SandboxBaseURL + `".to_string()`,
		`"` + SandboxBaseURL + `"/Orders`, `\"` + SandboxBaseURL + `\"/Orders`, SandboxBaseURL + `.\"x`,
		"x" + SandboxBaseURL, "a." + SandboxBaseURL, "a-" + SandboxBaseURL, "+" + SandboxBaseURL,
		"http://" + host + "/NorenWClientAPIV2", "https://" + host + ":8443/NorenWClientAPIV2",
		SandboxBaseURL + " " + host, SandboxBaseURL + " https://" + host + "/x", SandboxWsURL + "/",
		"[" + SandboxBaseURL + "](" + SandboxBaseURL + ")",
		// ASCII-only case: U+017F and U+212A are not "s" and "k"; ASCII-only white space ends a URL.
		strings.Replace(SandboxBaseURL, "https", "httpſ", 1), strings.Replace(SandboxWsURL, "://k", "://K", 1),
		SandboxBaseURL + " /PlaceOrder", SandboxBaseURL + "　/PlaceOrder", SandboxBaseURL + "\u0085/PlaceOrder",
		SandboxBaseURL + " /PlaceOrder",
	}
	for _, line := range refused {
		if !namesPrivateHost(line, true) {
			t.Errorf("%q is allowed", line)
		}
	}
}
