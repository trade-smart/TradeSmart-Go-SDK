package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
)

// The login of the tradesmart command (contract sections 6.6 and 6.7): the client id and keys, the code from
// the redirect or a paste, one exchange, the account check, then the token and the typed keys saved.

// keySource is where a key of the login came from.
type keySource int

const (
	// keyFromEnvironment: already stored there, never saved.
	keyFromEnvironment keySource = iota
	// keyTyped: a prompt answer or --app-key, saved after a successful login.
	keyTyped
	// keySaved: the saved-keys file.
	keySaved
)

// loginKeys are the App Key and Secret key of one login and where each came from. Formatting shows
// neither key.
type loginKeys struct {
	appKey                  string
	secretKey               Secret
	appSource, secretSource keySource
}

// String shows the sources only.
func (k loginKeys) String() string {
	return fmt.Sprintf("loginKeys{appKey: %s, secretKey: %s, sources: %d,%d}", redactMask, redactMask, k.appSource,
		k.secretSource)
}

// Format writes String for every verb.
func (k loginKeys) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(k.String())) }

func (k loginKeys) anySaved() bool { return k.appSource == keySaved || k.secretSource == keySaved }

// savedWhat names the keys that came from the saved file ("App Key and Secret key", ...).
func (k loginKeys) savedWhat() string {
	return joinNames(k.appSource == keySaved, k.secretSource == keySaved)
}

// joinNames returns "App Key", "Secret key" or both joined by "and".
func joinNames(app, secret bool) string {
	var names []string
	if app {
		names = append(names, "App Key")
	}
	if secret {
		names = append(names, "Secret key")
	}
	return strings.Join(names, " and ")
}

func (r *cliRun) login(a cliArgs) (int, error) {
	sandbox := r.environment == EnvironmentSandbox
	if sandbox {
		r.say(sandboxLoginFirstLine)
		r.variableNote(r.say)
	}
	path, err := r.tokenFilePath(a.tokenFile)
	if err != nil {
		return 0, err
	}
	// Never replace the other environment's login: checked before any prompt or request.
	if why := refuseSave(path, r.environment, r.io.env.Platform(), r.variableSet); why != "" {
		return 0, &cliUsageError{text: why}
	}
	keysPath := keyFilePath(path, r.environment)
	forget := r.forgetCommand(path)
	if problem := r.otherEnvironmentKeys(keysPath); problem != "" {
		return 0, &cliUsageError{text: "Cannot use the saved keys: " + problem}
	}
	// A newcomer may have no account yet; a returning user (a saved token or keys) is not told again.
	firstLogin := !pathExists(path) && !pathExists(keysPath)
	clientID, err := r.clientIDSetting(a.clientID, firstLogin)
	if err != nil {
		return 0, err
	}
	keys, err := r.resolveKeys(clientID, keysPath, a.appKey, forget)
	if err != nil {
		return 0, err
	}
	if keys.anySaved() {
		r.say("Using the " + keys.savedWhat() + " saved for " + clientID + " in " + keysPath + ".")
	}
	token, status, err := r.signIn(clientID, keys, a, keysPath, forget)
	if err != nil || status != cliExitOK {
		return status, err
	}

	// TradeSmart defines no OAuth state: any local process or page can deliver a code to the callback, so only
	// keep a token issued to the account the user asked for.
	for _, account := range []*string{token.UserID(), token.AccountID()} {
		if account != nil && *account != "" && foldCase(*account) != foldCase(clientID) {
			r.errln("This login belongs to account " + *account + ", not " + clientID + " - nothing was saved.")
			return cliExitFailed, nil
		}
	}
	clientID = firstNonEmpty(token.UserID(), token.AccountID(), clientID) // the server's spelling
	login := storedLogin{ClientID: clientID, AccessToken: token.Value(), IssuedAt: token.IssuedAt().In(IST),
		ExpiresAt: token.ExpiresAt().In(IST)}
	if err := writeTokenFile(path, login, r.io.env.Platform(), r.environment); err != nil {
		r.errln("Logged in, but the token could not be saved to " + path + " (" + reason(err) + "). Choose another " +
			"file with --token-file PATH and run `" + cliLoginCommand(r.environment) + "` again (the login code is single-use).")
		return cliExitFailed, nil
	}
	user := clientID
	if uname := token.Uname(); uname != nil && *uname != "" {
		user = *uname
	}
	logged := "Logged in as "
	if sandbox {
		logged = "Logged in to the SANDBOX as "
	}
	r.say(logged + user + " (" + firstNonEmpty(token.UserID(), nil, clientID) + ").")
	r.say("The token is valid until " + token.ExpiresAt().In(IST).Format("2006-01-02 15:04") +
		" IST (TradeSmart tokens expire daily at 06:00 IST).")
	logout, note, when := cliProg+" logout"+r.sandboxFlag(), "", ""
	if sandbox {
		// What makes FromEnv use the sandbox login (contract section 6.6).
		when = " when the config sets environment sandbox or " + environmentVar + "=sandbox"
	}
	variable := variablesFor(r.environment).tokenFile
	if r.isDefaultTokenFile(path) {
		r.say("Saved to " + path + "; tradesmart.FromEnv() uses it" + when + ".")
	} else {
		r.say("Saved to " + path + ". For tradesmart.FromEnv() to use this file" + when + ", set " + variable +
			" in the environment of your scripts:")
		for _, line := range envHintsFor(path, r.io.env.Platform(), variable) {
			r.say("  " + line)
		}
		arg, powerShellOnly := commandArg(path, r.io.env.Platform())
		logout += " --token-file " + arg
		if powerShellOnly {
			note = powerShellMark
		}
	}
	r.say("Remove the saved login with `" + logout + "`" + note + ".")
	if !a.noSaveKeys {
		r.rememberKeys(keys, clientID, keysPath, forget)
	}
	return cliExitOK, nil
}

// signIn gets the code and exchanges it once (never retried: the code is single-use). A failure is said
// here and returned as an exit code; a cancellation or a configuration problem is the error.
func (r *cliRun) signIn(clientID string, keys loginKeys, a cliArgs, keysPath string, forget shellCommand) (AccessToken, int, error) {
	clientOpts := &Options{AppKey: NewSecret(keys.appKey), SecretKey: keys.secretKey}
	if r.environment == EnvironmentSandbox {
		cfg := DefaultConfig()
		cfg.Environment = EnvironmentSandbox
		clientOpts.Config = &cfg
	}
	client, err := r.io.newClient(clientID, clientOpts)
	if err != nil {
		return AccessToken{}, 0, &cliUsageError{text: err.Error()}
	}
	defer func() { _ = client.Close() }()
	url, err := client.LoginURL()
	if err != nil { // a *ConfigurationError: its text never holds a key
		return AccessToken{}, 0, &cliUsageError{text: err.Error()}
	}
	code, err := r.receiveCode(url, a)
	if err != nil {
		return AccessToken{}, 0, err
	}
	if code == "" {
		r.errln("No authorisation code received; run `" + cliLoginCommand(r.environment) + "` again.")
		r.savedKeysHint(keys, clientID, keysPath, forget)
		return AccessToken{}, cliExitFailed, nil
	}
	token, err := client.GenerateSession(r.ctx, code)
	var config *ConfigurationError
	switch {
	case err == nil:
		return token, cliExitOK, nil
	case r.ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
		return AccessToken{}, 0, errCLICancelled
	case errors.As(err, &config): // nothing was sent (a key that is not valid text, say)
		return AccessToken{}, 0, &cliUsageError{text: err.Error()}
	}
	r.errln("Login failed: " + err.Error()) // SDK errors never hold a secret
	r.savedKeysHint(keys, clientID, keysPath, forget)
	return AccessToken{}, cliExitFailed, nil
}

// receiveCode gets the authorisation code: the browser and the local callback first, then a pasted code or
// redirect URL. The redirect URL is always http://127.0.0.1:PORT/callback; --listen-host only chooses the
// address the server binds (in a container: 0.0.0.0 with the port published to the host's loopback). ""
// when no code came.
func (r *cliRun) receiveCode(url string, a cliArgs) (string, error) {
	port := strconv.Itoa(a.port)
	if a.noBrowser {
		r.say("Open this URL in a browser and log in:")
		r.say(url)
		return r.pasteCode()
	}
	host := a.listenHost
	if !isLoopbackIPv4(host) {
		r.errln("Warning: listening on " + host + ":" + port + ". Anyone who can reach that address can deliver a " +
			"login code; use --listen-host only inside a container whose port is published to 127.0.0.1 (for " +
			"example -p 127.0.0.1:" + port + ":" + port + "). The account check still refuses a token issued to " +
			"another account.")
	}
	var server *callbackServer
	listener, err := r.io.listen("tcp4", net.JoinHostPort(host, port))
	if err != nil {
		r.errln("Cannot listen on " + host + ":" + port + " (" + reason(err) + "); paste the code instead.")
	} else {
		server = startCallbackServer(listener)
		defer server.close(r.ctx)
	}
	switch {
	case r.io.openBrowser(url):
		r.say("Your browser shows the TradeSmart login page; log in there. If no browser opened, open this URL:")
		r.say(url)
	case server != nil:
		r.say("Open this URL in your browser and log in; this window continues by itself after the redirect.")
		r.say(url)
	default:
		r.say("Open this URL in a browser and log in:")
		r.say(url)
	}
	if server != nil {
		seconds := int64(math.Round(r.io.wait.Seconds()))
		r.say(fmt.Sprintf("Waiting up to %d s for the redirect to http://%s:%s%s ...", seconds, cliLoopback, port,
			callbackPath))
		code, err := server.wait(r.ctx, r.io.wait)
		if err != nil || code != "" {
			return code, err
		}
		server.close(r.ctx)
		// A redirect answered "Login complete" just as the wait ended: its code is used, never dropped.
		if code := server.received(); code != "" {
			return code, nil
		}
		r.errln("No redirect received in time. If no browser opened, run `" + cliLoginCommand(r.environment) +
			" --no-browser`.")
	}
	return r.pasteCode()
}

// pasteCode asks for the code or the whole redirect URL; "" at the end of the input.
func (r *cliRun) pasteCode() (string, error) {
	r.say("Paste the `code` from the address bar after logging in (or the whole URL) and press Enter.")
	text, err := r.prompt("code or URL: ")
	if errors.Is(err, io.EOF) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return extractCode(text), nil
}

// ---- client id and keys ----

// clientIDSetting is --client-id, else TRADESMART_CLIENT_ID, else a prompt (with the signup link on a first
// login); trimmed and non-empty.
func (r *cliRun) clientIDSetting(option *string, firstLogin bool) (string, error) {
	names := variablesFor(r.environment)
	value, ok := "", false
	if option != nil {
		value, ok = *option, true
	} else {
		value, ok = setVariable(r.io.env, names.clientID)
	}
	if !ok {
		r.nameIgnored(func(v envVariables) string { return v.clientID })
		if firstLogin {
			if r.environment == EnvironmentSandbox {
				r.say(sandboxLoginAccessHint)
			} else {
				r.say("No TradeSmart account yet? Open one at " + signupCLIURL)
			}
		}
		answer, err := r.prompt(r.promptText("client id"))
		if errors.Is(err, io.EOF) {
			return "", &cliUsageError{text: "No client id given: pass --client-id or set " + names.clientID + "."}
		}
		if err != nil {
			return "", err
		}
		value = answer
	}
	if value = pyStrip(value); value == "" {
		return "", &cliUsageError{text: "The client id must not be empty."}
	}
	return value, nil
}

// resolveKeys takes each key from, in order: --app-key / TRADESMART_APP_KEY and TRADESMART_SECRET_KEY, the
// saved entry for clientID, a prompt without echo. The saved-keys file is read only when a key is still
// missing; an unusable file is a usage error (its content is never shown).
func (r *cliRun) resolveKeys(clientID, keysPath string, appKeyOption *string, forget shellCommand) (loginKeys, error) {
	names := variablesFor(r.environment)
	var keys loginKeys
	appKey, haveApp := "", false
	if appKeyOption != nil {
		appKey, haveApp, keys.appSource = *appKeyOption, true, keyTyped
	} else if appKey, haveApp = setVariable(r.io.env, names.appKey); haveApp {
		keys.appSource = keyFromEnvironment
	}
	secretKey, haveSecret := setVariable(r.io.env, names.secretKey)
	keys.secretSource = keyFromEnvironment
	if !haveApp || !haveSecret {
		saved, err := readSavedKeys(keysPath, clientID, r.io.env.Platform())
		if err != nil {
			return loginKeys{}, &cliUsageError{text: "Cannot log in with saved keys: " + err.Error() + ". Remove that " +
				"file with " + forget.backticked("") + " (it removes every saved key there and the saved login), or set " +
				names.appKey + " and " + names.secretKey + "."}
		}
		if saved != nil && !haveApp && saved.AppKey != nil {
			appKey, haveApp, keys.appSource = *saved.AppKey, true, keySaved
		}
		if saved != nil && !haveSecret && saved.SecretKey != nil {
			secretKey, haveSecret, keys.secretSource = saved.SecretKey.Reveal(), true, keySaved
		}
	}
	if !haveApp {
		r.nameIgnored(func(v envVariables) string { return v.appKey })
		answer, err := r.io.readSecret(r.promptText("app key"))
		if errors.Is(err, io.EOF) {
			return loginKeys{}, &cliUsageError{text: "No app key given: pass --app-key or set " + names.appKey + "."}
		}
		if err != nil {
			return loginKeys{}, err
		}
		appKey, keys.appSource = answer, keyTyped
	}
	if !haveSecret {
		r.nameIgnored(func(v envVariables) string { return v.secretKey })
		answer, err := r.io.readSecret(r.promptText("secret key"))
		if errors.Is(err, io.EOF) {
			return loginKeys{}, &cliUsageError{text: "No secret key given: set " + names.secretKey + "."}
		}
		if err != nil {
			return loginKeys{}, err
		}
		secretKey, keys.secretSource = answer, keyTyped
	}
	if keys.appKey = pyStrip(appKey); keys.appKey == "" {
		return loginKeys{}, &cliUsageError{text: "The app key must not be empty."}
	}
	secretKey = pyStrip(secretKey)
	if secretKey == "" {
		return loginKeys{}, &cliUsageError{text: "The secret key must not be empty."}
	}
	keys.secretKey = NewSecret(secretKey)
	return keys, nil
}

// savedKeysHint follows a failed login that used saved keys: they may be wrong; say how to forget them (no
// retry, no loop, the entry is kept).
func (r *cliRun) savedKeysHint(keys loginKeys, clientID, keysPath string, forget shellCommand) {
	if !keys.anySaved() {
		return
	}
	r.errln("The keys saved for " + clientID + " in " + keysPath + " were used. If they are wrong or were changed " +
		"on the API Dashboard, forget them with " + forget.backticked(clientID) + " and log in again.")
}

// rememberKeys saves the typed keys (never ones from the environment) after the token was saved; a failure
// only warns.
func (r *cliRun) rememberKeys(keys loginKeys, clientID, keysPath string, forget shellCommand) {
	var given savedKeys
	if keys.appSource == keyTyped {
		appKey := keys.appKey
		given.AppKey = &appKey
	}
	if keys.secretSource == keyTyped {
		secret := keys.secretKey
		given.SecretKey = &secret
	}
	if given.AppKey == nil && given.SecretKey == nil {
		return
	}
	if err := saveKeys(keysPath, clientID, given, r.io.env.Platform()); err != nil {
		r.errln("The keys could not be saved to " + keysPath + " (" + reason(err) + "); the next login asks for them " +
			"again.")
		return
	}
	r.say("Saved the " + joinNames(given.AppKey != nil, given.SecretKey != nil) + " for " + clientID + " to " +
		keysPath + " (readable only by you, not encrypted); the next login uses them.")
	r.say("Forget them with " + forget.backticked(clientID) + ".")
}

// setVariable returns the variable as set when it is set and not empty (a blank value is used, then refused
// as empty, as the Python command does).
func setVariable(env environment, name string) (string, bool) {
	value, ok := env.Get(name)
	return value, ok && value != ""
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// foldCase compares client ids ignoring case, as the account check of the other SDKs does.
func foldCase(text string) string { return strings.ToLower(strings.ToUpper(text)) }

func firstNonEmpty(first, second *string, fallback string) string {
	for _, v := range []*string{first, second} {
		if v != nil && *v != "" {
			return *v
		}
	}
	return fallback
}

// ---- shell texts ----

// The quote characters PowerShell also treats as quotes (typographic ones included).
const (
	psSingleQuotes = "'‘’‚‛"
	psDoubleQuotes = "\"“”„"
)

// posixQuote returns text single-quoted for sh, bash and zsh (nothing expands; ' becomes '\”).
func posixQuote(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }

// powerShellQuote returns text single-quoted for PowerShell (nothing expands; quotes are doubled).
func powerShellQuote(text string) string {
	for _, quote := range psSingleQuotes {
		q := string(quote)
		text = strings.ReplaceAll(text, q, q+q)
	}
	return "'" + text + "'"
}

// cmdSafe reports whether text survives double quotes in cmd.exe (% always expands there).
func cmdSafe(text string) bool { return !strings.ContainsAny(text, `%"`) }

// envHints returns the commands that set TRADESMART_TOKEN_FILE to path in each shell of the platform.
func envHints(path string, plat platform) []string { return envHintsFor(path, plat, tokenFileVar) }

// envHintsFor is envHints for the token file variable named variable.
func envHintsFor(path string, plat platform, variable string) []string {
	if !plat.windowsRules() {
		return []string{"export " + variable + "=" + posixQuote(path)}
	}
	cmd := "(this path cannot be quoted safely for cmd; use PowerShell)"
	if cmdSafe(path) {
		cmd = `set "` + variable + "=" + path + `"`
	}
	return []string{"PowerShell: $env:" + variable + " = " + powerShellQuote(path), "cmd:        " + cmd}
}

// commandArg returns path quoted for a command line of the platform, and whether the quoting works in
// PowerShell only. On Windows double quotes work in PowerShell and cmd unless the path holds a character one
// of them expands ($, a backtick, %) or a quote.
func commandArg(path string, plat platform) (string, bool) {
	if !plat.windowsRules() {
		return posixQuote(path), false
	}
	if cmdSafe(path) && !strings.ContainsAny(path, "$`"+psDoubleQuotes) {
		return `"` + path + `"`, false
	}
	return powerShellQuote(path), true
}

// quotedArg returns text as one command-line argument: as is when plain, else quoted for the platform.
func quotedArg(text string, plat platform) string {
	arg, _ := quotedArgument(text, plat)
	return arg
}

// quotedArgument is quotedArg, and whether its quoting works in PowerShell only.
func quotedArgument(text string, plat platform) (string, bool) {
	plain := func(c rune) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
	}
	if text != "" && strings.IndexFunc(text, func(c rune) bool { return !plain(c) }) < 0 {
		return text, false
	}
	return commandArg(text, plat)
}

// The two texts of a sandbox login pinned in every SDK (contract section 6.6): the first line, and the line
// that replaces the account-opening line at a first login.
const (
	sandboxLoginFirstLine  = "SANDBOX: logging in to the TradeSmart sandbox (UAT), not your live account."
	sandboxLoginAccessHint = "No sandbox access yet? Email support@tradesmartonline.in or call 022 6120 8000."
)
