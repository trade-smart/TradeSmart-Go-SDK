package tradesmart

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The guidance that keeps the two environments apart (contract sections 2.6, 6.6 and 6.8): the variable
// note, the refusals' suffix, the saved line, the sandbox prompts and the production variables a sandbox
// login ignores, the token file messages, the stream's from-client refusal and the FromEnv notes of a client
// built without a token.

// variableNoteText is the pinned note of a sandbox chosen by TRADESMART_ENVIRONMENT.
const variableNoteText = "(selected by TRADESMART_ENVIRONMENT=sandbox; unset it, or set it to production, for your live account)"

// unsetFirst is the pinned suffix of the save and logout refusals while TRADESMART_ENVIRONMENT is set.
const unsetFirst = " (unset TRADESMART_ENVIRONMENT first)"

func TestCliRefusalsWhileTheVariableIsSetSayToUnsetIt(t *testing.T) {
	// The variable chose the sandbox: login refuses a production file, and the production logout it names
	// cannot run while the variable says sandbox.
	r := newCLIRunner(t, loginInput(cliCode))
	r.env.vars[environmentVar] = "sandbox"
	r.saveLoginIn(r.sandboxTokenFile(), "PRODID1", EnvironmentProduction)
	r.secrets = append(r.secrets, "synthetic-saved-token")
	r.wantExit(r.run("login", "--no-browser"), cliExitUsage)
	if got, want := strings.TrimSpace(r.err()), refusalText(r.sandboxTokenFile(), EnvironmentProduction, false)+unsetFirst; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}

	// --sandbox decided, but the variable is set too: the suffix still, and no variable note.
	flag := newCLIRunner(t, loginInput(cliCode))
	flag.env.vars[environmentVar] = " Sandbox "
	flag.saveLoginIn(flag.sandboxTokenFile(), "PRODID1", EnvironmentProduction)
	flag.secrets = append(flag.secrets, "synthetic-saved-token")
	flag.wantExit(flag.run("login", "--sandbox", "--no-browser"), cliExitUsage)
	if got, want := strings.TrimSpace(flag.err()), refusalText(flag.sandboxTokenFile(), EnvironmentProduction, false)+unsetFirst; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if flag.out() != sandboxFirstLine+"\n" {
		t.Errorf("stdout = %q, want only the first line (no variable note after --sandbox)", flag.out())
	}

	// Logout in production by the variable of a sandbox file: refused with the suffix, nothing removed.
	logout := newCLIRunner(t, "")
	logout.env.vars[environmentVar] = "production"
	logout.saveLoginIn(logout.tokenFile(), "SANDID1", EnvironmentSandbox)
	logout.wantExit(logout.run("logout"), cliExitFailed)
	if got, want := strings.TrimSpace(logout.err()), refusalText(logout.tokenFile(), EnvironmentSandbox, true)+unsetFirst; got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
	if !fileExists(logout.tokenFile()) {
		t.Error("the sandbox login was removed")
	}

	// A blank variable is unset: no suffix.
	blank := newCLIRunner(t, "")
	blank.env.vars[environmentVar] = "  "
	blank.saveLoginIn(blank.tokenFile(), "SANDID1", EnvironmentSandbox)
	blank.wantExit(blank.run("logout"), cliExitFailed)
	if got, want := strings.TrimSpace(blank.err()), refusalText(blank.tokenFile(), EnvironmentSandbox, true); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestCliVariableNoteOnlyWhenTheVariableChoseTheSandbox(t *testing.T) {
	// login: its own line right after the first line, on stdout.
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.env.vars[environmentVar] = "sandbox"
	r.useSandboxServer(s)
	r.wantExit(r.run("login", "--no-browser"), cliExitOK)
	if !strings.HasPrefix(r.out(), sandboxFirstLine+"\n"+variableNoteText+"\n") {
		t.Errorf("stdout does not start with the first line and the note:\n%s", r.out())
	}

	// --sandbox given, even with the variable also sandbox: no note.
	both := newSessionServer(t, http.StatusOK, okSession)
	flag := newCLIRunner(t, loginInput(cliCode))
	flag.env.vars[environmentVar] = "sandbox"
	flag.useSandboxServer(both)
	flag.wantExit(flag.run("login", "--sandbox", "--no-browser"), cliExitOK)
	if strings.Contains(flag.out()+flag.err(), variableNoteText) {
		t.Errorf("the note is printed after --sandbox:\n%s", flag.out())
	}

	// token-path: the note first on stderr; stdout stays the bare path.
	path := newCLIRunner(t, "")
	path.env.vars[environmentVar] = "sandbox"
	path.wantExit(path.run("token-path"), cliExitOK)
	if path.out() != path.sandboxTokenFile()+"\n" || path.err() != variableNoteText+"\n" {
		t.Errorf("stdout %q, stderr %q", path.out(), path.err())
	}

	// logout: the note first on stderr; the removal line unchanged.
	logout := newCLIRunner(t, "")
	logout.env.vars[environmentVar] = "sandbox"
	logout.wantExit(logout.run("logout"), cliExitOK)
	if !strings.HasPrefix(logout.err(), variableNoteText+"\n") || logout.out() != "No saved login at "+logout.sandboxTokenFile()+".\n" {
		t.Errorf("stdout %q, stderr %q", logout.out(), logout.err())
	}

	// Production by the variable, and token-path --sandbox: no note.
	for _, c := range []struct {
		variable string
		args     []string
	}{{"production", []string{"token-path"}}, {"sandbox", []string{"token-path", "--sandbox"}}, {"", []string{"logout", "--sandbox"}}} {
		quiet := newCLIRunner(t, "")
		if c.variable != "" {
			quiet.env.vars[environmentVar] = c.variable
		}
		quiet.wantExit(quiet.run(c.args...), cliExitOK)
		if strings.Contains(quiet.out()+quiet.err(), "selected by") {
			t.Errorf("%s %v: the note is printed", c.variable, c.args)
		}
	}
}

func TestCliSandboxSavedLineSaysWhenFromEnvUsesIt(t *testing.T) {
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.useSandboxServer(s)
	r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitOK)
	r.wantOut("Saved to " + r.sandboxTokenFile() + "; tradesmart.FromEnv() uses it when the config sets environment " +
		"sandbox or TRADESMART_ENVIRONMENT=sandbox.\n")

	other := newSessionServer(t, http.StatusOK, okSession)
	named := newCLIRunner(t, loginInput(cliCode))
	named.useSandboxServer(other)
	file := filepath.Join(named.env.dir, "elsewhere", "box.json")
	named.wantExit(named.run("login", "--sandbox", "--no-browser", "--token-file", file), cliExitOK)
	named.wantOut("Saved to " + file + ". For tradesmart.FromEnv() to use this file when the config sets environment " +
		"sandbox or TRADESMART_ENVIRONMENT=sandbox, set TRADESMART_SANDBOX_TOKEN_FILE in the environment of your scripts:\n")

	// Production keeps its line.
	prod := newSessionServer(t, http.StatusOK, okSession)
	p := newCLIRunner(t, loginInput(cliCode))
	p.useServer(prod)
	p.wantExit(p.run("login", "--no-browser"), cliExitOK)
	p.wantOut("Saved to " + p.tokenFile() + "; tradesmart.FromEnv() uses it.\n")
	if strings.Contains(p.out(), "environment sandbox") {
		t.Errorf("the production saved line names the sandbox:\n%s", p.out())
	}
}

func TestCliSandboxPromptsAndTheIgnoredProductionVariables(t *testing.T) {
	production := map[string]string{"TRADESMART_CLIENT_ID": "PRODID9", "TRADESMART_APP_KEY": "production-app-key-9",
		"TRADESMART_SECRET_KEY": "production-secret-9"}
	lines := []string{
		"TRADESMART_CLIENT_ID is ignored in the sandbox; set TRADESMART_SANDBOX_CLIENT_ID\n",
		"TRADESMART_APP_KEY is ignored in the sandbox; set TRADESMART_SANDBOX_APP_KEY\n",
		"TRADESMART_SECRET_KEY is ignored in the sandbox; set TRADESMART_SANDBOX_SECRET_KEY\n",
	}
	prompts := []string{"Sandbox client id: ", "Sandbox app key: ", "Sandbox secret key: "}

	// Every value is asked for: each line comes right before its prompt (one stream for both, to see the
	// order), and no production value is shown.
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	setAll(r.env, production)
	r.secrets = append(r.secrets, "PRODID9", "production-app-key-9", "production-secret-9")
	r.io.stderr = r.stdout
	r.useSandboxServer(s)
	r.wantExit(r.run("login", "--sandbox", "--no-browser"), cliExitOK)
	at := 0
	for i := range lines {
		line, prompt := strings.Index(r.out()[at:], lines[i]), strings.Index(r.out()[at:], prompts[i])
		if line < 0 || prompt < 0 || line > prompt {
			t.Fatalf("%q does not come right before %q:\n%s", lines[i], prompts[i], r.out())
		}
		at += prompt + len(prompts[i])
	}

	// The client id from --client-id and the keys saved for the sandbox: nothing is asked, no line.
	saved := newSessionServer(t, http.StatusOK, okSession)
	quiet := newCLIRunner(t, cliCode+"\n")
	setAll(quiet.env, production)
	quiet.secrets = append(quiet.secrets, "production-app-key-9", "production-secret-9")
	if err := saveKeys(keyFilePath(quiet.sandboxTokenFile(), EnvironmentSandbox), testClientID,
		savedKeys{AppKey: strPtr(testAppKey), SecretKey: secretPtr(testSecretKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	quiet.useSandboxServer(saved)
	quiet.wantExit(quiet.run("login", "--sandbox", "--no-browser", "--client-id", testClientID), cliExitOK)
	if strings.Contains(quiet.err(), "is ignored in the sandbox") || strings.Contains(quiet.out(), "Sandbox app key") {
		t.Errorf("a value not asked for is named:\nstdout:\n%s\nstderr:\n%s", quiet.out(), quiet.err())
	}

	// The sandbox twins set: no line either.
	twins := newSessionServer(t, http.StatusOK, okSession)
	set := newCLIRunner(t, cliCode+"\n")
	setAll(set.env, production, map[string]string{"TRADESMART_SANDBOX_CLIENT_ID": testClientID,
		"TRADESMART_SANDBOX_APP_KEY": testAppKey, "TRADESMART_SANDBOX_SECRET_KEY": testSecretKey})
	set.secrets = append(set.secrets, "production-app-key-9", "production-secret-9")
	set.useSandboxServer(twins)
	set.wantExit(set.run("login", "--sandbox", "--no-browser"), cliExitOK)
	if strings.Contains(set.err(), "is ignored in the sandbox") {
		t.Errorf("a line is printed although the sandbox variables are set:\n%s", set.err())
	}

	// Production prompts are unchanged.
	prod := newSessionServer(t, http.StatusOK, okSession)
	p := newCLIRunner(t, loginInput(cliCode))
	p.useServer(prod)
	p.wantExit(p.run("login", "--no-browser"), cliExitOK)
	p.wantOut("Client id: ", "App key: ", "Secret key: ")
	if strings.Contains(p.out(), "Sandbox client id") || strings.Contains(p.out(), "Sandbox app key") ||
		strings.Contains(p.out(), "Sandbox secret key") {
		t.Errorf("production prompts name the sandbox:\n%s", p.out())
	}
}

func TestSandboxTokenFileMessagesNameOnlyTheSandboxVariable(t *testing.T) {
	env := testEnv(t)
	env.cwd = "" // a relative path cannot be completed
	env.vars["TRADESMART_SANDBOX_TOKEN_FILE"] = "relative.json"
	_, err := resolveTokenPath(env, EnvironmentSandbox)
	if err == nil || !strings.Contains(err.Error(), "TRADESMART_SANDBOX_TOKEN_FILE") || strings.Contains(err.Error(), "TRADESMART_TOKEN_FILE") {
		t.Errorf("sandbox: %v", err)
	}
	env.vars["TRADESMART_TOKEN_FILE"] = "relative.json"
	if _, err := resolveTokenPath(env, EnvironmentProduction); err == nil || !strings.Contains(err.Error(), "TRADESMART_TOKEN_FILE") {
		t.Errorf("production: %v", err)
	}
	for _, args := range [][]string{{"token-path", "--sandbox"}, {"logout", "--sandbox"}, {"login", "--sandbox"}} {
		r := newCLIRunner(t, "")
		r.env.cwd = ""
		r.wantExit(r.run(append(args, "--token-file", "relative.json")...), cliExitUsage)
		if !strings.Contains(r.err(), "TRADESMART_SANDBOX_TOKEN_FILE") || strings.Contains(r.err(), "TRADESMART_TOKEN_FILE") {
			t.Errorf("%v: stderr %q", args, r.err())
		}
	}
}

func TestStreamFromClientRefusalSaysHowToTakeTheClientsEnvironment(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Environment = EnvironmentSandbox
	c, err := newWithDeps("X", &Options{Config: &cfg, AccessToken: NewSecret("tok")}, newMemTransport(), testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	other := DefaultConfig()
	other.Environment = EnvironmentProduction
	_, err = StreamFromClient(c, &StreamOptions{Config: &other})
	if err == nil || !strings.HasSuffix(err.Error(), "; leave Environment unset in the stream's config (or pass no Config) "+
		"and the stream takes the client's") {
		t.Errorf("other environment: %v", err)
	}
	// A bad value is named as such, before the comparison.
	bad := DefaultConfig()
	bad.Environment = "Sandbox"
	if _, err = StreamFromClient(c, &StreamOptions{Config: &bad}); err == nil || err.Error() != "environment must be 'production' or 'sandbox'" {
		t.Errorf("bad value: %v", err)
	}
}

func TestFromEnvNamesItsLoginCommandOnceAndTheNotesLast(t *testing.T) {
	env := testEnv(t)
	delete(env.vars, tokenFileVar)
	env.vars[environmentVar] = "sandbox"
	sandboxFile, err := resolveTokenPath(env, EnvironmentSandbox)
	if err != nil {
		t.Fatal(err)
	}
	vectorWriteExisting(t, sandboxFile, mustObject(t, mustParseJSON(t, `{}`))) // a production login at the sandbox path
	_, err = fromEnvWithDeps(nil, nil, env)
	if err == nil || strings.Count(err.Error(), loginCommand(EnvironmentSandbox)) != 1 ||
		!strings.Contains(err.Error(), "python -m tradesmart login --sandbox") || !strings.HasSuffix(err.Error(), " "+variableNoteText) {
		t.Errorf("immediate error: %v", err)
	}

	// With an app key the client is built; its first call says the same, the login command once and the
	// note at the very end.
	env.vars["TRADESMART_SANDBOX_CLIENT_ID"] = "SANDID1"
	env.vars["TRADESMART_SANDBOX_APP_KEY"] = "synth-app-key"
	c, err := fromEnvWithDeps(nil, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, err = c.bearer("Limits")
	if err == nil || !strings.HasPrefix(err.Error(), "No access token set: the saved login at "+sandboxFile+" is for production") ||
		strings.Count(err.Error(), loginCommand(EnvironmentSandbox)) != 1 ||
		!strings.HasSuffix(err.Error(), ", or call GenerateSession "+variableNoteText) {
		t.Errorf("delayed error: %v", err)
	}

	// Production without a login, the default sandbox login present: the pointer ends the delayed error too.
	prod := testEnv(t)
	delete(prod.vars, tokenFileVar)
	prod.vars["TRADESMART_CLIENT_ID"] = "PRODID1"
	prod.vars["TRADESMART_APP_KEY"] = "synth-app-key"
	pointerFile, err := resolveTokenPath(prod, EnvironmentSandbox)
	if err != nil {
		t.Fatal(err)
	}
	vectorWriteExisting(t, pointerFile, "not_json")
	pc, err := fromEnvWithDeps(nil, nil, prod)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pc.Close() }()
	_, err = pc.bearer("Limits")
	want := ", or call GenerateSession (a sandbox login exists at " + pointerFile +
		"; for the sandbox set environment sandbox or TRADESMART_ENVIRONMENT=sandbox)"
	if err == nil || !strings.HasSuffix(err.Error(), want) || strings.Count(err.Error(), loginCommand(EnvironmentProduction)) != 1 {
		t.Errorf("delayed production error: %v", err)
	}
	if _, statErr := os.Stat(pointerFile); statErr != nil {
		t.Fatal(statErr)
	}
}

func TestCliCommandsQuotedForPowerShellOnlyAreMarked(t *testing.T) {
	// Under Windows rules a path holding $ is quoted for PowerShell only: the refusal marks it before the
	// suffix, and the forget-keys hint after its closing backtick.
	s := newSessionServer(t, http.StatusOK, okSession)
	r := newCLIRunner(t, loginInput(cliCode))
	r.env.plat = platformWindows
	r.useServer(s)
	path := filepath.Join(r.env.dir, "a$b", "token.json")
	r.wantExit(r.run("login", "--no-browser", "--token-file", path), cliExitOK)
	arg, powerShellOnly := commandArg(path, platformWindows)
	if !powerShellOnly {
		t.Fatalf("%q is not quoted for PowerShell only", path)
	}
	r.wantOut("Forget them with `tradesmart logout --token-file " + arg + " --forget-keys --client-id TEST123` (PowerShell).\n")

	refused := newCLIRunner(t, "")
	refused.env.plat = platformWindows
	refused.env.vars[environmentVar] = "sandbox"
	refused.saveLoginIn(path, "PRODID1", EnvironmentProduction)
	refused.secrets = append(refused.secrets, "synthetic-saved-token")
	refused.wantExit(refused.run("logout", "--token-file", path), cliExitFailed)
	refused.wantErr(path + " holds a production login; not removed; remove it with: " + goCommand + " logout --token-file " +
		arg + " (PowerShell) (unset TRADESMART_ENVIRONMENT first)\n")
}

func TestCliForgetKeysHintMarksAClientIDQuotedForPowerShellOnly(t *testing.T) {
	// Under Windows rules, with the default token file, a client id holding $ is quoted for PowerShell only:
	// the forget-keys hint carries the mark after its closing backtick although no path is in it.
	const clientID = "A$B"
	reply := strings.ReplaceAll(okSession, testClientID, clientID)
	s := newSessionServer(t, http.StatusOK, reply)
	r := newCLIRunner(t, clientID+"\n"+testAppKey+"\n"+testSecretKey+"\n"+cliCode+"\n")
	r.env.plat = platformWindows
	r.useServer(s)
	r.wantExit(r.run("login", "--no-browser"), cliExitOK)
	arg, powerShellOnly := quotedArgument(clientID, platformWindows)
	if !powerShellOnly {
		t.Fatalf("%q is not quoted for PowerShell only", clientID)
	}
	r.wantOut("Forget them with `tradesmart logout --forget-keys --client-id " + arg + "` (PowerShell).\n")

	// The hint after a failed login that used the saved keys is marked the same way.
	failed := newSessionServer(t, http.StatusOK, `{"stat":"Not_Ok","emsg":"Invalid code"}`)
	again := newCLIRunner(t, cliCode+"\n")
	again.env.plat = platformWindows
	if err := saveKeys(again.keysFile(), clientID, savedKeys{AppKey: strPtr(testAppKey), SecretKey: secretPtr(testSecretKey)},
		platformWindows); err != nil {
		t.Fatal(err)
	}
	again.useServer(failed)
	again.wantExit(again.run("--no-browser", "--client-id", clientID), cliExitFailed)
	again.wantErr("forget them with `tradesmart logout --forget-keys --client-id " + arg + "` (PowerShell) and log in again.\n")
}

func TestAClientWithoutATokenNamesHowToBuildOneForItsEnvironment(t *testing.T) {
	want := map[Environment]string{
		EnvironmentProduction: " and build the client with FromEnv",
		EnvironmentSandbox: " and build the client with FromEnv and Config.Environment = EnvironmentSandbox " +
			"(or TRADESMART_ENVIRONMENT=sandbox)",
	}
	for e, suffix := range want {
		cfg := DefaultConfig()
		cfg.Environment = e
		c, err := New("X1", &Options{Config: &cfg})
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.bearer("Limits")
		_ = c.Close()
		if err == nil || !strings.HasPrefix(err.Error(), "No access token set; call GenerateSession or SetAccessToken, or "+
			loginHintOf(e)) || !strings.HasSuffix(err.Error(), suffix) {
			t.Errorf("%s: %v", e, err)
		}
	}
}
