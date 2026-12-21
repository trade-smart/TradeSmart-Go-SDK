package tradesmart

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The login command in the sandbox (contract sections 6.6 and 6.8): --sandbox, TRADESMART_ENVIRONMENT, the
// sandbox variables, token file and saved keys, and the refusals to save over or remove the other
// environment's login.

const (
	sandboxFirstLine  = "SANDBOX: logging in to the TradeSmart sandbox (UAT), not your live account."
	sandboxAccessHint = "No sandbox access yet? Email support@tradesmartonline.in or call 022 6120 8000."
)

// useSandboxServer points the command's client at s, keeping the configuration the command built (its
// environment) and replacing only the REST address.
func (r *cliRunner) useSandboxServer(s *sessionServer) {
	r.io.newClient = func(clientID string, opts *Options) (*TradeSmart, error) {
		cfg := DefaultConfig()
		if opts.Config != nil {
			cfg = *opts.Config
		}
		cfg.BaseURL = loopbackURL(r.t, s.srv.URL) + "/NorenWClientAPIv2"
		opts.Config = &cfg
		return newWithDeps(clientID, opts, nil, r.env)
	}
}

// sandboxTokenFile is the sandbox token file the command uses by default.
func (r *cliRunner) sandboxTokenFile() string {
	r.t.Helper()
	path, err := resolveTokenPath(r.env, EnvironmentSandbox)
	if err != nil {
		r.t.Fatal(err)
	}
	return path
}

// saveLoginIn writes a saved login of environment e for clientID at path.
func (r *cliRunner) saveLoginIn(path, clientID string, e Environment) {
	r.t.Helper()
	issued := time.Now().In(IST)
	login := storedLogin{ClientID: clientID, AccessToken: NewSecret("synthetic-saved-token"), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(path, login, hostPlatform(), e); err != nil {
		r.t.Fatal(err)
	}
}

// refusalText is the save refusal (logout false) or the logout refusal of path, a login of held: it names the
// logout command of held, with the path quoted as one argument.
func refusalText(path string, held Environment, logout bool) string {
	arg, _ := commandArg(path, hostPlatform())
	command := goCommand + " logout"
	if held == EnvironmentSandbox {
		command += " --sandbox"
	}
	what := "use another --token-file, or remove it with: "
	if logout {
		what = "not removed; remove it with: "
	}
	return path + " holds a " + string(held) + " login; " + what + command + " --token-file " + arg
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCliSandboxFlagOnEveryCommand(t *testing.T) {
	for _, command := range []string{"login", "token-path", "logout"} {
		args, err := parseCLIArgs([]string{command, "--sandbox"})
		if err != nil || !args.sandbox || args.command != command {
			t.Errorf("%s --sandbox: %+v, %v", command, args, err)
		}
	}
	if args, err := parseCLIArgs([]string{"--sandbox"}); err != nil || !args.sandbox || args.command != "login" {
		t.Errorf("--sandbox alone: %+v, %v", args, err)
	}
	if _, err := parseCLIArgs([]string{"login", "--sandbox=yes"}); err == nil || !strings.Contains(err.Error(), "--sandbox takes no value") {
		t.Errorf("--sandbox=yes: %v", err)
	}
	r := newCLIRunner(t, "")
	r.wantExit(r.run("--help"), cliExitOK)
	r.wantOut("--sandbox", "TRADESMART_SANDBOX_TOKEN_FILE", "TRADESMART_SANDBOX_CLIENT_ID", "TRADESMART_SANDBOX_SECRET_KEY",
		"TRADESMART_ENVIRONMENT=sandbox")
	// The --client-id and --app-key lines name the sandbox variables too.
	r.wantOut("(else TRADESMART_CLIENT_ID; with --sandbox\n                      TRADESMART_SANDBOX_CLIENT_ID)",
		"prefer TRADESMART_APP_KEY (with --sandbox\n                      TRADESMART_SANDBOX_APP_KEY) or the prompt",
		"TRADESMART_SECRET_KEY (with --sandbox TRADESMART_SANDBOX_SECRET_KEY)")
}

func TestCliTokenPathSandboxPrintsTheSandboxPathBesideTheProductionDefault(t *testing.T) {
	r := newCLIRunner(t, "")
	delete(r.env.vars, "TRADESMART_TOKEN_FILE")
	production, err := resolveTokenPath(r.env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	r.wantExit(r.run("token-path", "--sandbox"), cliExitOK)
	if got, want := strings.TrimSpace(r.out()), filepath.Join(filepath.Dir(production), "sandbox-token.json"); got != want {
		t.Errorf("token-path --sandbox printed %q, want %q", got, want)
	}
	if strings.Contains(r.out(), "SANDBOX:") {
		t.Error("token-path printed the login's first line")
	}
}

func TestCliTokenPathSandboxWithOnlyTheProductionFileVariableSet(t *testing.T) {
	r := newCLIRunner(t, "") // TRADESMART_TOKEN_FILE is set, the sandbox variable is not
	r.wantExit(r.run("token-path", "--sandbox"), cliExitOK)
	if got := strings.TrimSpace(r.out()); got != r.sandboxTokenFile() || got == r.tokenFile() {
		t.Errorf("printed %q, want the sandbox default %q (not the production variable's %q)", got, r.sandboxTokenFile(), r.tokenFile())
	}
	r = newCLIRunner(t, "")
	r.env.vars["TRADESMART_SANDBOX_TOKEN_FILE"] = filepath.Join(r.env.dir, "mine-sandbox.json")
	r.wantExit(r.run("token-path", "--sandbox"), cliExitOK)
	if got := strings.TrimSpace(r.out()); got != filepath.Join(r.env.dir, "mine-sandbox.json") {
		t.Errorf("printed %q", got)
	}
	r = newCLIRunner(t, "")
	r.wantExit(r.run("token-path", "--sandbox", "--token-file", "named.json"), cliExitOK)
	if got := strings.TrimSpace(r.out()); got != filepath.Join(r.env.cwd, "named.json") {
		t.Errorf("--token-file printed %q", got)
	}
}

func TestCliSandboxLoginPastePathPrintsTheSandboxTexts(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useSandboxServer(s)
	r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitOK)
	r.wantOneExchange(s)
	if first, _, _ := strings.Cut(r.out(), "\n"); first != sandboxFirstLine {
		t.Errorf("first line = %q", first)
	}
	r.wantOut(
		sandboxAccessHint+"\n", "Sandbox client id: ", "Sandbox app key: ", "Sandbox secret key: ",
		"Open this URL in a browser and log in:\n"+SandboxAuthorizeURL+"?client_id="+testAppKey+"\n",
		"Logged in to the SANDBOX as "+cliUname+" (TEST123).\n",
		"Saved to "+r.sandboxTokenFile()+"; tradesmart.FromEnv() uses it when the config sets environment sandbox or "+
			"TRADESMART_ENVIRONMENT=sandbox.\n",
		"Remove the saved login with `tradesmart logout --sandbox`.\n",
	)
	if strings.Contains(r.out(), "No TradeSmart account yet?") || strings.Contains(r.out(), "signup.") {
		t.Errorf("the account-opening line is shown in the sandbox:\n%s", r.out())
	}
	if strings.Contains(r.out(), "Logged in as") {
		t.Error("the production success line is shown in the sandbox")
	}
	login, err := readTokenFile(r.sandboxTokenFile(), time.Now(), hostPlatform(), EnvironmentSandbox)
	if err != nil || login.ClientID != testClientID || login.AccessToken.Reveal() != cliSessionToken {
		t.Errorf("saved login %+v, %v", login, err)
	}
	if !strings.Contains(readText(t, r.sandboxTokenFile()), `"environment": "sandbox"`) {
		t.Error("the sandbox token file lacks its environment field")
	}
	if fileExists(r.tokenFile()) {
		t.Error("the production token file was written")
	}
	keys, err := readSavedKeys(keyFilePath(r.sandboxTokenFile(), EnvironmentSandbox), testClientID, hostPlatform())
	if err != nil || keys == nil || keys.AppKey == nil || *keys.AppKey != testAppKey {
		t.Errorf("saved sandbox keys %v, %v", keys, err)
	}
	if filepath.Base(keyFilePath(r.sandboxTokenFile(), EnvironmentSandbox)) != "sandbox-credentials.json" ||
		fileExists(filepath.Join(filepath.Dir(r.sandboxTokenFile()), "credentials.json")) {
		t.Error("the keys went to the production file")
	}
}

func TestCliSandboxFirstLoginHintOnlyOnAFirstLogin(t *testing.T) {
	r := newCLIRunner(t, "") // stdin ends at the client id prompt
	r.wantExit(r.run("login", "--sandbox"), cliExitUsage)
	r.wantOut(sandboxFirstLine+"\n", sandboxAccessHint)
	r.wantErr("No client id given: pass --client-id or set TRADESMART_SANDBOX_CLIENT_ID.")
	if strings.Contains(r.err(), "TRADESMART_CLIENT_ID") {
		t.Errorf("the message names the production variable: %s", r.err())
	}

	again := newCLIRunner(t, "")
	again.saveLoginIn(again.sandboxTokenFile(), testClientID, EnvironmentSandbox)
	again.wantExit(again.run("login", "--sandbox"), cliExitUsage)
	if strings.Contains(again.out(), "No sandbox access yet?") {
		t.Errorf("a returning user is told again:\n%s", again.out())
	}
	if first, _, _ := strings.Cut(again.out(), "\n"); first != sandboxFirstLine {
		t.Errorf("first line = %q", first)
	}
}

func TestCliSandboxReadsOnlySandboxVariables(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, cliCode+"\n")
	setAll(r.env, map[string]string{
		"TRADESMART_CLIENT_ID": "PRODID1", "TRADESMART_APP_KEY": "production-app-key-1", "TRADESMART_SECRET_KEY": "production-secret-1",
		"TRADESMART_SANDBOX_CLIENT_ID": testClientID, "TRADESMART_SANDBOX_APP_KEY": testAppKey,
		"TRADESMART_SANDBOX_SECRET_KEY": testSecretKey,
	})
	r.secrets = append(r.secrets, "production-secret-1")
	r.useSandboxServer(s)
	r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitOK)
	r.wantOneExchange(s) // its checksum is that of the sandbox keys
	r.wantOut("Open this URL in a browser and log in:\n" + SandboxAuthorizeURL + "?client_id=" + testAppKey + "\n")
	if strings.Contains(r.out()+r.err(), "production-app-key-1") {
		t.Error("the production App Key reached the sandbox login URL")
	}
	if fileExists(keyFilePath(r.sandboxTokenFile(), EnvironmentSandbox)) {
		t.Error("keys from the environment were saved")
	}
}

func TestCliVariableSelectsTheSandboxAndABadOneIsAUsageError(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.env.vars[environmentVar] = " Sandbox "
	r.useSandboxServer(s)
	r.wantExit(r.run("login", "--no-browser"), cliExitOK)
	r.wantOut(sandboxFirstLine+"\n", "Logged in to the SANDBOX as ", SandboxAuthorizeURL)

	for _, command := range []string{"login", "token-path", "logout"} {
		bad := newCLIRunner(t, "")
		bad.env.vars[environmentVar] = "uat"
		bad.wantExit(bad.run(command), cliExitUsage)
		bad.wantErr("TRADESMART_ENVIRONMENT must be 'production' or 'sandbox'")
		if bad.out() != "" {
			t.Errorf("%s printed to stdout: %q", command, bad.out())
		}
	}
	other := newCLIRunner(t, "")
	other.env.vars[environmentVar] = "production"
	other.wantExit(other.run("token-path"), cliExitOK)
	if strings.TrimSpace(other.out()) != other.tokenFile() {
		t.Errorf("production token-path printed %q", other.out())
	}
}

func TestCliSandboxFlagConflictsWithTheProductionVariable(t *testing.T) {
	for _, command := range []string{"login", "token-path", "logout"} {
		s := newSessionServer(t, http.StatusOK, okSession)
		r := newCLIRunner(t, loginInput(cliCode))
		r.env.vars[environmentVar] = "production"
		r.useSandboxServer(s)
		r.wantExit(r.run(command, "--sandbox"), cliExitUsage)
		if got := strings.TrimSpace(r.err()); got != "--sandbox conflicts with TRADESMART_ENVIRONMENT=production; remove one" {
			t.Errorf("%s: stderr = %q", command, got)
		}
		if r.out() != "" || len(s.requests()) != 0 {
			t.Errorf("%s: stdout %q, %d requests", command, r.out(), len(s.requests()))
		}
	}
}

func TestLoginSandboxRefusesProductionFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		args func(r *cliRunner) ([]string, string)
	}{
		{"the default sandbox file", func(r *cliRunner) ([]string, string) {
			return []string{"login", "--sandbox", "--no-browser"}, r.sandboxTokenFile()
		}},
		{"--token-file copied.json", func(r *cliRunner) ([]string, string) {
			path := filepath.Join(r.env.cwd, "copied.json")
			return []string{"login", "--sandbox", "--no-browser", "--token-file", "copied.json"}, path
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSessionServer(t, http.StatusOK, okSession)
			r := newCLIRunner(t, loginInput(cliCode))
			r.useSandboxServer(s)
			args, path := tc.args(r)
			// A copy of the production login: no environment field.
			r.saveLoginIn(path, "PRODID1", EnvironmentProduction)
			before := readText(t, path)
			r.secrets = append(r.secrets, "synthetic-saved-token")

			r.wantExit(r.run(args...), cliExitUsage)
			if r.out() != sandboxFirstLine+"\n" {
				t.Errorf("stdout = %q, want exactly the SANDBOX first line", r.out())
			}
			if got, want := strings.TrimSpace(r.err()), refusalText(path, EnvironmentProduction, false); got != want {
				t.Errorf("stderr = %q, want %q", got, want)
			}
			if got := len(s.requests()); got != 0 {
				t.Errorf("%d requests were sent", got)
			}
			if readText(t, path) != before {
				t.Error("the production login was overwritten")
			}
		})
	}
}

func TestLoginProductionRefusesASandboxFile(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useServer(s)
	r.saveLoginIn(r.tokenFile(), "SANDID1", EnvironmentSandbox)
	before := readText(t, r.tokenFile())
	r.wantExit(r.run("login", "--no-browser"), cliExitUsage)
	r.wantErr(refusalText(r.tokenFile(), EnvironmentSandbox, false))
	if len(s.requests()) != 0 || readText(t, r.tokenFile()) != before {
		t.Errorf("%d requests; file changed: %v", len(s.requests()), readText(t, r.tokenFile()) != before)
	}
}

func TestLoginSandboxSavesOverAnUnreadableEnvironment(t *testing.T) {
	for name, content := range map[string]string{"not JSON": "{nope", "unknown environment": `{"client_id": "X", "environment": "uat"}`} {
		s := newSessionServer(t, http.StatusOK, okSession)
		r := newCLIRunner(t, loginInput(cliCode))
		r.useSandboxServer(s)
		path := r.sandboxTokenFile()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitOK)
		if login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentSandbox); err != nil || login == nil {
			t.Errorf("%s: the login was not saved: %v", name, err)
		}
	}
}

func TestCliLogoutSandboxRemovesOnlyTheSandboxFile(t *testing.T) {
	r := newCLIRunner(t, "")
	r.saveTestLogin(testClientID)
	r.saveLoginIn(r.sandboxTokenFile(), testClientID, EnvironmentSandbox)
	r.wantExit(r.run("logout", "--sandbox"), cliExitOK)
	r.wantOut("Removed the saved login at " + r.sandboxTokenFile())
	if fileExists(r.sandboxTokenFile()) || !fileExists(r.tokenFile()) {
		t.Error("logout --sandbox did not remove exactly the sandbox file")
	}
}

func TestCliProductionLogoutRemovesACopiedProductionLoginAtTheSandboxPath(t *testing.T) {
	// The way out the sandbox guide gives for a copied token.json.
	r := newCLIRunner(t, "")
	r.saveTestLogin(testClientID)
	before := readText(t, r.tokenFile())
	r.saveLoginIn(r.sandboxTokenFile(), testClientID, EnvironmentProduction)
	r.wantExit(r.run("logout", "--token-file", r.sandboxTokenFile()), cliExitOK)
	if fileExists(r.sandboxTokenFile()) || readText(t, r.tokenFile()) != before {
		t.Error("the production logout did not remove exactly the copy")
	}
}

func TestCliLogoutRefusesTheOtherEnvironmentsFileAndRemovesNothing(t *testing.T) {
	for _, c := range []struct {
		args []string
		file Environment
		path func(r *cliRunner) string
	}{
		{[]string{"logout", "--sandbox", "--forget-keys"}, EnvironmentProduction, func(r *cliRunner) string { return r.sandboxTokenFile() }},
		{[]string{"logout", "--forget-keys"}, EnvironmentSandbox, func(r *cliRunner) string { return r.tokenFile() }},
	} {
		r := newCLIRunner(t, "")
		path := c.path(r)
		r.saveLoginIn(path, testClientID, c.file)
		keys := keyFilePath(path, EnvironmentProduction)
		if c.file == EnvironmentProduction {
			keys = keyFilePath(path, EnvironmentSandbox)
		}
		if err := saveKeys(keys, testClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
			t.Fatal(err)
		}
		r.wantExit(r.run(c.args...), cliExitFailed)
		if got := strings.TrimSpace(r.err()); got != refusalText(path, c.file, true) {
			t.Errorf("%v: stderr = %q", c.args, got)
		}
		if !fileExists(path) || !fileExists(keys) {
			t.Errorf("%v removed a file (login %v, keys %v)", c.args, fileExists(path), fileExists(keys))
		}
	}
}

func TestCliSandboxTokenFileHintNamesTheSandboxVariableAndCommand(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useSandboxServer(s)
	path := filepath.Join(r.env.dir, "elsewhere", "box.json")
	r.wantExit(r.run("login", "--sandbox", "--no-browser", "--token-file", path), cliExitOK)
	r.wantOut(
		"set TRADESMART_SANDBOX_TOKEN_FILE in the environment of your scripts:",
		"Remove the saved login with `tradesmart logout --sandbox --token-file ",
	)
	if strings.Contains(r.out(), "set TRADESMART_TOKEN_FILE") || strings.Contains(r.out(), "export TRADESMART_TOKEN_FILE") {
		t.Errorf("the hints name the production variable:\n%s", r.out())
	}
	// The hint is the host shell's: export on POSIX, PowerShell and cmd lines on Windows.
	for _, line := range envHintsFor(path, hostPlatform(), "TRADESMART_SANDBOX_TOKEN_FILE") {
		r.wantOut(line)
	}
	r.wantOut("Forget them with `tradesmart logout --sandbox --token-file ")
	if want := filepath.Join(filepath.Dir(path), "sandbox-credentials.json"); !fileExists(want) {
		t.Errorf("the keys are not beside the token file in sandbox-credentials.json")
	}
}

func TestCliSandboxFailureHintsNameTheSandboxCommand(t *testing.T) {
	// No code received.
	idle := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput("")) // the paste prompt gets an empty line
	r.useSandboxServer(idle)
	r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitFailed)
	r.wantErr("run `tradesmart login --sandbox` again.")

	// An unwritable token file: the code is single-use.
	s := newSessionServer(t, http.StatusOK, okSession)
	blocked := newCLIRunner(t, cliCode+"\n")
	blocked.env.vars["TRADESMART_SANDBOX_APP_KEY"] = testAppKey
	blocked.env.vars["TRADESMART_SANDBOX_SECRET_KEY"] = testSecretKey
	blocked.useSandboxServer(s)
	file := filepath.Join(blocked.env.dir, "blocker")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked.wantExit(blocked.run("login", "--sandbox", "--no-browser", "--client-id", testClientID, "--token-file", filepath.Join(file, "t.json")), cliExitFailed)
	blocked.wantErr("run `tradesmart login --sandbox` again (the login code is single-use).")
}

func TestCliSandboxRefusesASandboxCredentialsLinkToProductionKeys(t *testing.T) {
	r := newCLIRunner(t, loginInput(cliCode))
	dir := filepath.Dir(r.sandboxTokenFile())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "credentials.json")
	if err := saveKeys(target, testClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "sandbox-credentials.json")); err != nil {
		t.Skipf("symbolic links are not available: %v", err)
	}
	before := readText(t, target)
	r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitUsage)
	r.wantErr("Cannot use the saved keys: ")
	if readText(t, target) != before {
		t.Error("the production keys were changed through the link")
	}
}

func TestOtherEnvironmentsFileWithOpenPermissionsIsStillRefused(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not used on Windows")
	}
	open := func(r *cliRunner, path, clientID string, e Environment) {
		r.saveLoginIn(path, clientID, e)
		if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the point of the test
			t.Fatal(err)
		}
	}
	// login --sandbox over a world-readable production file: refused, exit 2, nothing sent, file unchanged.
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useSandboxServer(s)
	path := filepath.Join(r.env.cwd, "copied.json")
	open(r, path, "PRODID1", EnvironmentProduction)
	before := readText(t, path)
	r.wantExit(r.run("login", "--sandbox", "--no-browser", "--token-file", "copied.json"), cliExitUsage)
	r.wantErr(refusalText(path, EnvironmentProduction, false))
	if len(s.requests()) != 0 || readText(t, path) != before {
		t.Errorf("%d requests; file changed: %v", len(s.requests()), readText(t, path) != before)
	}
	// logout --sandbox of it: refused, exit 1, the file stays.
	out := newCLIRunner(t, "")
	open(out, path, "PRODID1", EnvironmentProduction)
	out.wantExit(out.run("logout", "--sandbox", "--token-file", path), cliExitFailed)
	out.wantErr(refusalText(path, EnvironmentProduction, true))
	if !fileExists(path) {
		t.Error("the production file was removed")
	}
	// And the other way: a world-readable sandbox file in production.
	prod := newCLIRunner(t, "")
	open(prod, prod.tokenFile(), "SANDID1", EnvironmentSandbox)
	prod.wantExit(prod.run("logout"), cliExitFailed)
	prod.wantErr(refusalText(prod.tokenFile(), EnvironmentSandbox, true))
	if !fileExists(prod.tokenFile()) {
		t.Error("the sandbox file was removed")
	}
}
