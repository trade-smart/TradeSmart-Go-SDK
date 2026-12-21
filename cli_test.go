package tradesmart

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The login command (contract sections 6.6 and 6.7): arguments, token-path, logout and the rules that hold
// for every command. The login flow itself, against a loopback GenAcsTok server, is in
// integration_cli_login_test.go.

// Synthetic values of the command tests.
const (
	cliCode         = "synthetic-code-1"
	cliSessionToken = "synthetic-session-token"
	cliUname        = "SYNTH USER"
)

// syncBuffer is a bytes.Buffer safe for concurrent writes (the callback server writes while a test reads).
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// cliRunner runs the command in an isolated environment with fake surroundings: no browser opens (the URL
// is recorded), nothing listens unless a test says so, and no client reaches a server unless a test points
// it at one.
type cliRunner struct {
	t       *testing.T
	env     *fakeEnvironment
	stdout  *syncBuffer
	stderr  *syncBuffer
	io      cliIO
	mu      sync.Mutex
	opened  []string
	secrets []string
}

func newCLIRunner(t *testing.T, stdin string) *cliRunner {
	t.Helper()
	checkNoLeaks(t)
	env := testEnv(t)
	r := &cliRunner{t: t, env: env, stdout: &syncBuffer{}, stderr: &syncBuffer{}}
	r.secrets = []string{testSecretKey, cliSessionToken, cliCode, cliChecksum(t, cliCode)}
	r.io = cliIO{
		env:    env,
		stdin:  strings.NewReader(stdin),
		stdout: r.stdout,
		stderr: r.stderr,
		openBrowser: func(url string) bool {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.opened = append(r.opened, url)
			return false
		},
		newClient: func(string, *Options) (*TradeSmart, error) {
			return nil, errors.New("this test reaches no server")
		},
		listen: func(string, string) (net.Listener, error) {
			return nil, errors.New("this test listens nowhere")
		},
		wait: 5 * time.Second,
	}
	return r
}

// cliChecksum is the checksum of a login with the synthetic keys and code.
func cliChecksum(t *testing.T, code string) string {
	t.Helper()
	sum, err := ComputeChecksum(testAppKey, testSecretKey, code)
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// run runs the command and checks that no line of its output holds a secret.
func (r *cliRunner) run(args ...string) int {
	r.t.Helper()
	return r.runCtx(context.Background(), args...)
}

func (r *cliRunner) runCtx(ctx context.Context, args ...string) int {
	r.t.Helper()
	code := runCommand(ctx, args, r.io)
	r.assertNoSecrets()
	return code
}

func (r *cliRunner) assertNoSecrets() {
	r.t.Helper()
	for _, stream := range []string{r.stdout.String(), r.stderr.String()} {
		for _, line := range strings.Split(stream, "\n") {
			for _, secret := range r.secrets {
				if strings.Contains(line, secret) {
					r.t.Errorf("a line of the output holds a secret: %q", line)
				}
			}
		}
	}
}

func (r *cliRunner) out() string { return r.stdout.String() }
func (r *cliRunner) err() string { return r.stderr.String() }

func (r *cliRunner) tokenFile() string { return r.env.vars["TRADESMART_TOKEN_FILE"] }

func (r *cliRunner) keysFile() string { return keyFilePath(r.tokenFile(), EnvironmentProduction) }

func (r *cliRunner) wantExit(got, want int) {
	r.t.Helper()
	if got != want {
		r.t.Fatalf("exit %d, want %d\nstdout:\n%s\nstderr:\n%s", got, want, r.out(), r.err())
	}
}

func (r *cliRunner) wantOut(parts ...string) {
	r.t.Helper()
	for _, p := range parts {
		if !strings.Contains(r.out(), p) {
			r.t.Errorf("stdout lacks %q:\n%s", p, r.out())
		}
	}
}

func (r *cliRunner) wantErr(parts ...string) {
	r.t.Helper()
	for _, p := range parts {
		if !strings.Contains(r.err(), p) {
			r.t.Errorf("stderr lacks %q:\n%s", p, r.err())
		}
	}
}

// saveTestLogin writes a saved login for clientID at the runner's token file.
func (r *cliRunner) saveTestLogin(clientID string) {
	r.t.Helper()
	issued := time.Now().In(IST)
	login := storedLogin{ClientID: clientID, AccessToken: NewSecret("synthetic-saved-token"), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(r.tokenFile(), login, hostPlatform(), EnvironmentProduction); err != nil {
		r.t.Fatal(err)
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ---- token-path ----

func TestCliTokenPathPrintsTheTokenFile(t *testing.T) {
	r := newCLIRunner(t, "")
	r.wantExit(r.run("token-path"), cliExitOK)
	if got := strings.TrimSpace(r.out()); got != r.tokenFile() {
		t.Errorf("token-path printed %q, want %q", got, r.tokenFile())
	}
}

func TestCliTokenPathWithoutTheVariableIsThePerUserDefault(t *testing.T) {
	r := newCLIRunner(t, "")
	delete(r.env.vars, "TRADESMART_TOKEN_FILE")
	want, err := resolveTokenPath(r.env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	r.wantExit(r.run("token-path"), cliExitOK)
	if got := strings.TrimSpace(r.out()); got != want {
		t.Errorf("token-path printed %q, want %q", got, want)
	}
}

func TestCliTokenFileOptionExpandsHomeAndIsMadeAbsolute(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want func(r *cliRunner) string
	}{
		{[]string{"token-path", "--token-file", "~/logins/t.json"}, func(r *cliRunner) string {
			return filepath.Join(r.env.home, "logins", "t.json")
		}},
		{[]string{"token-path", "--token-file=rel/t.json"}, func(r *cliRunner) string {
			return filepath.Join(r.env.cwd, "rel", "t.json")
		}},
	} {
		r := newCLIRunner(t, "")
		r.wantExit(r.run(tc.args...), cliExitOK)
		if got, want := strings.TrimSpace(r.out()), tc.want(r); got != want {
			t.Errorf("%v printed %q, want %q", tc.args, got, want)
		}
	}
}

func TestCliTokenFileWithANulCharacterIsAUsageError(t *testing.T) {
	r := newCLIRunner(t, "")
	r.wantExit(r.run("token-path", "--token-file", "a\x00b"), cliExitUsage)
	r.wantErr("--token-file is not a valid path")
}

// ---- arguments ----

func TestCliHelpExitsZero(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"-h"}, {"logout", "--help"}} {
		r := newCLIRunner(t, "")
		r.wantExit(r.run(args...), cliExitOK)
		r.wantOut("Usage: tradesmart [login|token-path|logout]", "--listen-host", "--forget-keys")
	}
}

func TestCliWithoutACommandRunsLogin(t *testing.T) {
	for _, args := range [][]string{nil, {"--no-browser"}, {"--client-id", "TEST123", "--no-browser"}} {
		r := newCLIRunner(t, "") // stdin ends at once: the first prompt gets nothing
		got := r.run(args...)
		r.wantExit(got, cliExitUsage)
		if !strings.Contains(r.err(), "No client id given") && !strings.Contains(r.err(), "No app key given") {
			t.Errorf("%v did not run login:\n%s", args, r.err())
		}
	}
}

func TestCliUnexpectedArgumentsAreUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"bogus"}, "unexpected argument: bogus"},
		{[]string{"login", "--forget-keys"}, "unrecognised option for login: --forget-keys"},
		{[]string{"token-path", "--client-id", "X"}, "unrecognised option for token-path: --client-id"},
		{[]string{"login", "--client-id"}, "--client-id needs a value"},
		{[]string{"login", "--no-browser=yes"}, "--no-browser takes no value"},
	} {
		r := newCLIRunner(t, "")
		r.wantExit(r.run(tc.args...), cliExitUsage)
		r.wantErr("tradesmart: error: "+tc.want, "Run `tradesmart --help` for the options.")
	}
}

func TestCliPortMustBeOneTo65535(t *testing.T) {
	for _, tc := range []struct{ port, want string }{
		{"0", "--port: port must be 1-65535, not 0"},
		{"65536", "--port: port must be 1-65535, not 65536"},
		{"99999999999999999999", "--port: port must be 1-65535, not 99999999999999999999"},
		{"eighty", "--port: not a port number: 'eighty'"},
		{"-1", "--port: not a port number: '-1'"},
	} {
		r := newCLIRunner(t, "")
		r.wantExit(r.run("login", "--port="+tc.port), cliExitUsage)
		r.wantErr(tc.want)
	}
	args, err := parseCLIArgs([]string{"login", "--port", " +65535 "})
	if err != nil || args.port != 65535 {
		t.Errorf("--port +65535: %+v, %v", args, err)
	}
	args, err = parseCLIArgs([]string{"login"})
	if err != nil || args.port != 8080 || args.listenHost != "127.0.0.1" {
		t.Errorf("defaults: %+v, %v", args, err)
	}
}

func TestCliListenHostAcceptsIPv4LiteralsOnly(t *testing.T) {
	for _, tc := range []struct{ host, want string }{
		{"::1", "--listen-host: '::1' is an IPv6 address; --listen-host accepts IPv4 addresses only"},
		{"localhost", "--listen-host: 'localhost' is not an IPv4 address; --listen-host accepts IPv4 addresses only"},
		{"127.0.0.01", "accepts IPv4 addresses only"},
		{"256.0.0.1", "accepts IPv4 addresses only"},
	} {
		r := newCLIRunner(t, "")
		r.wantExit(r.run("login", "--listen-host", tc.host), cliExitUsage)
		r.wantErr(tc.want)
	}
	args, err := parseCLIArgs([]string{"login", "--listen-host", " 0.0.0.0 "})
	if err != nil || args.listenHost != "0.0.0.0" {
		t.Errorf("--listen-host 0.0.0.0: %+v, %v", args, err)
	}
}

func TestCliLastOptionWins(t *testing.T) {
	args, err := parseCLIArgs([]string{"--port", "1", "--port=2", "--client-id", "A", "--client-id=B"})
	if err != nil || args.command != "login" || args.port != 2 || args.clientID == nil || *args.clientID != "B" {
		t.Errorf("parse: %+v, %v", args, err)
	}
}

func TestCliArgsNeverShowTheAppKey(t *testing.T) {
	args, err := parseCLIArgs([]string{"login", "--app-key", testAppKey})
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{args.String()} {
		if strings.Contains(text, testAppKey) {
			t.Errorf("the parsed arguments show the app key: %s", text)
		}
	}
}

// ---- logout ----

func TestCliLogoutRemovesTheSavedLoginOnly(t *testing.T) {
	r := newCLIRunner(t, "")
	r.saveTestLogin(testClientID)
	if err := saveKeys(r.keysFile(), testClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	r.wantExit(r.run("logout"), cliExitOK)
	r.wantOut("Removed the saved login at " + r.tokenFile() + ".")
	if fileExists(r.tokenFile()) || !fileExists(r.keysFile()) {
		t.Errorf("token kept %v, keys kept %v", fileExists(r.tokenFile()), fileExists(r.keysFile()))
	}

	r2 := newCLIRunner(t, "")
	r2.wantExit(r2.run("logout"), cliExitOK)
	r2.wantOut("No saved login at " + r2.tokenFile() + ".")
}

func TestCliLogoutClientIDNeedsForgetKeysAndMustNotBeBlank(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"logout", "--client-id", "X"}, "--client-id is used only with --forget-keys (logout always removes the token file)"},
		{[]string{"logout", "--forget-keys", "--client-id", "  "}, "--client-id must not be blank; leave it out to forget the keys of every client id"},
		{[]string{"logout", "--forget-keys", "--client-id="}, "--client-id must not be blank"},
	} {
		r := newCLIRunner(t, "")
		r.saveTestLogin(testClientID)
		if err := saveKeys(r.keysFile(), testClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
			t.Fatal(err)
		}
		r.wantExit(r.run(tc.args...), cliExitUsage)
		r.wantErr(tc.want)
		if !fileExists(r.tokenFile()) || !fileExists(r.keysFile()) {
			t.Errorf("%v removed something", tc.args)
		}
	}
}

func TestCliLogoutForgetsTheKeysOfOneClientID(t *testing.T) {
	r := newCLIRunner(t, "")
	for _, id := range []string{testClientID, "OTHER9"} {
		if err := saveKeys(r.keysFile(), id, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
			t.Fatal(err)
		}
	}
	r.wantExit(r.run("logout", "--forget-keys", "--client-id", "test123"), cliExitOK)
	r.wantOut("No saved login at", "Forgot the saved keys for test123 in "+r.keysFile()+".")
	ids, err := savedClientIDs(r.keysFile(), hostPlatform())
	if err != nil || !slices.Equal(ids, []string{"OTHER9"}) {
		t.Errorf("left %v, %v", ids, err)
	}

	r.stdout.b.Reset()
	r.wantExit(r.run("logout", "--forget-keys", "--client-id", testClientID), cliExitOK)
	r.wantOut("No saved keys for TEST123 in " + r.keysFile() + ".")
}

func TestCliLogoutForgetsEveryClientID(t *testing.T) {
	r := newCLIRunner(t, "")
	for _, id := range []string{"OTHER9", testClientID} {
		if err := saveKeys(r.keysFile(), id, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
			t.Fatal(err)
		}
	}
	r.wantExit(r.run("logout", "--forget-keys"), cliExitOK)
	r.wantOut("Forgot the saved keys of every client id (OTHER9, TEST123): removed " + r.keysFile() + ".")
	if fileExists(r.keysFile()) {
		t.Error("the keys file is still there")
	}
	r.stdout.b.Reset()
	r.wantExit(r.run("logout", "--forget-keys"), cliExitOK)
	r.wantOut("No saved keys at " + r.keysFile() + ".")
}

func TestCliLogoutForgetKeysOfAnUnreadableFile(t *testing.T) {
	r := newCLIRunner(t, "")
	if err := os.MkdirAll(filepath.Dir(r.keysFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.keysFile(), []byte("not json synth-leak"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.wantExit(r.run("logout", "--forget-keys", "--client-id", testClientID), cliExitFailed)
	r.wantErr("Cannot forget the keys of TEST123: "+r.keysFile()+": the saved keys are not valid JSON.",
		"Run `tradesmart logout --forget-keys` (without --client-id) to remove the whole file.")
	if !fileExists(r.keysFile()) {
		t.Fatal("the unreadable file was removed by a forget of one client id")
	}
	r.wantExit(r.run("logout", "--forget-keys"), cliExitOK)
	r.wantOut("Removed the unreadable saved keys file " + r.keysFile() + ".")
	if fileExists(r.keysFile()) || strings.Contains(r.out()+r.err(), "synth-leak") {
		t.Error("the file is still there, or its content was shown")
	}
}

// A credentials.json that links to another environment's saved keys is never read or written through the
// link: forgetting one client id fails (exit 1); forgetting all removes the link only.
func TestCliLogoutWithALinkToAnotherEnvironmentsKeys(t *testing.T) {
	r := newCLIRunner(t, "")
	target := filepath.Join(r.env.dir, "uat-credentials.json")
	if err := saveKeys(target, testClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, r.keysFile()); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
	r.wantExit(r.run("logout", "--forget-keys", "--client-id", testClientID), cliExitFailed)
	r.wantErr("Cannot forget the keys of TEST123: " + r.keysFile() +
		" is a link to another environment's saved keys (uat-credentials.json); remove the link (each environment keeps its own keys).")
	r.wantExit(r.run("logout", "--forget-keys"), cliExitOK)
	r.wantOut("Removed " + r.keysFile() + ", a link to another environment's saved keys (uat-credentials.json); that file was not changed.")
	after, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(before, after) || fileExists(r.keysFile()) {
		t.Errorf("target changed %v (%v), link left %v", !bytes.Equal(before, after), err, fileExists(r.keysFile()))
	}
}

// ---- cancellation ----

func TestCliCancelledAtAPromptExitsOne(t *testing.T) {
	r := newCLIRunner(t, "")
	stdin, feed := io.Pipe()
	t.Cleanup(func() { _ = feed.Close() }) // runs before the leak check: the blocked read ends
	r.io.stdin = stdin
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	r.wantExit(r.runCtx(ctx, "login", "--no-browser"), cliExitFailed)
	r.wantErr("Cancelled.")
}

// ctrlCConsole is stdin as a Windows console sees Ctrl-C: the pending read ends at once with no input (Go
// reports io.EOF), and the interrupt reaches the program a moment later, from another thread.
type ctrlCConsole struct {
	pressed <-chan struct{}
}

func (c ctrlCConsole) Read([]byte) (int, error) {
	<-c.pressed
	return 0, io.EOF
}

// TestCliCtrlCAtAKeyPromptOnAConsoleIsCancelled: a Ctrl-C at the App key prompt is "Cancelled." with exit
// code 1, not a missing key, even though the console's read ends before the interrupt arrives.
func TestCliCtrlCAtAKeyPromptOnAConsoleIsCancelled(t *testing.T) {
	r := newCLIRunner(t, "")
	pressed := make(chan struct{})
	r.io.stdin = ctrlCConsole{pressed: pressed}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(pressed)
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	r.wantExit(r.runCtx(ctx, "login", "--no-browser", "--client-id", "C1"), cliExitFailed)
	r.wantErr("Cancelled.")
}

// ---- host platform ----

// TestCliWritesWithTheHostPlatform: the command writes the token and the keys through the host's rules (on
// Windows the owner-only access list), never a platform named in its code.
func TestCliWritesWithTheHostPlatform(t *testing.T) {
	root := moduleRoot(t)
	files, err := filepath.Glob(filepath.Join(root, "cli*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	writes := map[string]int{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				if n.Name == "platformPosix" || n.Name == "platformWindows" {
					t.Errorf("%s names %s", fset.Position(n.Pos()), n.Name)
				}
			case *ast.CallExpr:
				fn, ok := n.Fun.(*ast.Ident)
				if !ok || (fn.Name != "writeTokenFile" && fn.Name != "saveKeys" && fn.Name != "forgetKeys") {
					return true
				}
				writes[fn.Name]++
				var b strings.Builder
				platformArg := n.Args[len(n.Args)-1]
				if fn.Name == "writeTokenFile" {
					platformArg = n.Args[len(n.Args)-2] // the environment follows the platform
				}
				_ = printer.Fprint(&b, fset, platformArg)
				if !strings.HasSuffix(b.String(), "env.Platform()") {
					t.Errorf("%s: %s passes %s, not the environment's platform", fset.Position(n.Pos()), fn.Name, b.String())
				}
			}
			return true
		})
	}
	for _, name := range []string{"writeTokenFile", "saveKeys", "forgetKeys"} {
		if writes[name] == 0 {
			t.Errorf("no call of %s found in cli*.go", name)
		}
	}
}

// ---- texts ----

func TestCliExtractCode(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"  " + cliCode + "  \n", cliCode},
		{"http://127.0.0.1:8080/callback?code=" + cliCode + "&state=x", cliCode},
		{"?code=" + cliCode, cliCode},
		{"/callback?code=%20" + cliCode, cliCode},
		{"code=" + cliCode, cliCode},
		{"http://127.0.0.1:8080/callback?other=1", ""},
		{"http://127.0.0.1:8080/callback?code=", ""},
		{"   ", ""},
	} {
		if got := extractCode(tc.in); got != tc.want {
			t.Errorf("extractCode(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCliShellHints(t *testing.T) {
	if got := envHints("/tmp/it's here/t.json", platformPosix); !slices.Equal(got,
		[]string{`export TRADESMART_TOKEN_FILE='/tmp/it'\''s here/t.json'`}) {
		t.Errorf("posix hints %q", got)
	}
	if got := envHints(`C:\Users\a b\t.json`, platformWindows); !slices.Equal(got, []string{
		`PowerShell: $env:TRADESMART_TOKEN_FILE = 'C:\Users\a b\t.json'`,
		`cmd:        set "TRADESMART_TOKEN_FILE=C:\Users\a b\t.json"`,
	}) {
		t.Errorf("windows hints %q", got)
	}
	if got := envHints(`C:\100%\it's.json`, platformWindows); !slices.Equal(got, []string{
		`PowerShell: $env:TRADESMART_TOKEN_FILE = 'C:\100%\it''s.json'`,
		`cmd:        (this path cannot be quoted safely for cmd; use PowerShell)`,
	}) {
		t.Errorf("windows hints with %% %q", got)
	}
	for _, tc := range []struct {
		path      string
		plat      platform
		want      string
		psOnly    bool
		quotedArg string
	}{
		{"/a b/t.json", platformPosix, "'/a b/t.json'", false, ""},
		{`C:\a b\t.json`, platformWindows, `"C:\a b\t.json"`, false, ""},
		{`C:\$x\t.json`, platformWindows, `'C:\$x\t.json'`, true, ""},
	} {
		got, psOnly := commandArg(tc.path, tc.plat)
		if got != tc.want || psOnly != tc.psOnly {
			t.Errorf("commandArg(%q) = %q, %v; want %q, %v", tc.path, got, psOnly, tc.want, tc.psOnly)
		}
	}
	if got := quotedArg("TEST123", platformPosix); got != "TEST123" {
		t.Errorf("quotedArg plain = %q", got)
	}
	if got := quotedArg("a b", platformPosix); got != "'a b'" {
		t.Errorf("quotedArg spaced = %q", got)
	}
}

// TestLoginHintNamesTheGoCommand: the hint pins the command to the SDK's own version, as the guides do.
func TestLoginHintNamesTheGoCommand(t *testing.T) {
	want := "`go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v2.3.0 login`"
	if Version != "2.3.0" {
		t.Fatalf("Version = %s: update this test and the guides' go run line", Version)
	}
	if !strings.Contains(loginHint, want) {
		t.Errorf("loginHint does not name the Go SDK's command %s: %s", want, loginHint)
	}
}

func TestCliSignupLinkIsTaggedForTheCommand(t *testing.T) {
	if !strings.HasPrefix(signupCLIURL, signupURLPrefix) ||
		!strings.HasSuffix(signupCLIURL, "&utm_content=cli&channel=Organic&platform=web") ||
		!strings.Contains(signupCLIURL, "utm_source=GoSDK") {
		t.Errorf("signupCLIURL = %q", signupCLIURL)
	}
}

// ---- browser ----

// The opener runs a fixed program with the URL as one argument, never through a shell; on Linux and other
// Unix systems only when a display is set (a server without one gets the printed URL).
func TestBrowserCommandIsAFixedProgramWithTheURLAsOneArgument(t *testing.T) {
	const url = "https://v2api.tradesmartonline.in/OAuthlogin/authorize/oauth?client_id=a&b=c d"
	env := testEnv(t)
	for _, tc := range []struct {
		goos string
		vars map[string]string
		want []string
	}{
		{"windows", nil, []string{"rundll32", "url.dll,FileProtocolHandler", url}},
		{"darwin", nil, []string{"open", url}},
		{"linux", nil, nil},
		{"linux", map[string]string{"DISPLAY": ":0"}, []string{"xdg-open", url}},
		{"freebsd", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, []string{"xdg-open", url}},
		{"linux", map[string]string{"DISPLAY": ""}, nil},
	} {
		for k, v := range tc.vars {
			env.vars[k] = v
		}
		name, args := browserCommand(tc.goos, env, url)
		got := append([]string{name}, args...)
		if name == "" {
			got = nil
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s %v: %q, want %q", tc.goos, tc.vars, got, tc.want)
		}
		for k := range tc.vars {
			delete(env.vars, k)
		}
	}
}

// ---- the entry point and the guards ----

func TestRunCommandRunsTheCommandOnTheProcessSurroundings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.json")
	var stdout, stderr bytes.Buffer
	code := RunCommand(context.Background(), []string{"token-path", "--token-file", path}, strings.NewReader(""),
		&stdout, &stderr)
	if code != cliExitOK || strings.TrimSpace(stdout.String()) != path || stderr.Len() != 0 {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
}

// A nil stdin, stdout or stderr is no panic: nil output is discarded, nil input is empty.
func TestRunCommandTakesNilStreams(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"--help"}, cliExitOK},              // writes to stdout
		{[]string{"--no-such-option"}, cliExitUsage}, // writes to stderr
	} {
		if code := RunCommand(context.Background(), tc.args, nil, nil, nil); code != tc.want {
			t.Errorf("%v: exit %d, want %d", tc.args, code, tc.want)
		}
	}
}

func TestCliFormattingNeverShowsAKey(t *testing.T) {
	args, err := parseCLIArgs([]string{"login", "--app-key", testAppKey, "--client-id", testClientID})
	if err != nil {
		t.Fatal(err)
	}
	keys := loginKeys{appKey: testAppKey, secretKey: NewSecret(testSecretKey), appSource: keyTyped, secretSource: keySaved}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, value := range []any{args, &args, keys, &keys} {
			text := fmt.Sprintf(verb, value)
			if strings.Contains(text, testAppKey) || strings.Contains(text, testSecretKey) {
				t.Errorf("%s of %T shows a key: %s", verb, value, text)
			}
		}
	}
	if !strings.Contains(fmt.Sprint(args), `clientID: "TEST123"`) {
		t.Errorf("the arguments lost their other values: %v", args)
	}
}

func TestCliLogoutOfAFolderFails(t *testing.T) {
	r := newCLIRunner(t, "")
	if err := os.MkdirAll(r.tokenFile(), 0o700); err != nil {
		t.Fatal(err)
	}
	r.wantExit(r.run("logout"), cliExitFailed)
	r.wantErr("Could not remove the saved login at " + r.tokenFile() + " (is a folder, not a file).")
}

// A stdin that is a file but not a terminal: the key is read on the plain line after the warning.
func TestCliKeyPromptOnAFileThatIsNotATerminal(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(file, []byte(testClientID+"\n"+testAppKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, ok := echoOff(f); ok {
		t.Fatal("echoOff turned the echo off on a regular file")
	}
	r := newCLIRunner(t, "")
	r.io.stdin = f
	r.wantExit(r.run("--no-browser"), cliExitUsage)
	r.wantErr("Warning: the input is not a terminal", "No secret key given: set TRADESMART_SECRET_KEY.")
	r.wantOut("App key: ", "Secret key: ")
}

func TestCliWithoutStdinEveryPromptEnds(t *testing.T) {
	r := newCLIRunner(t, "")
	r.io.stdin = nil
	r.wantExit(r.run("--no-browser"), cliExitUsage)
	r.wantErr("No client id given: pass --client-id or set TRADESMART_CLIENT_ID.")
}
