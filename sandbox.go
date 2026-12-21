package tradesmart

import (
	"context"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
)

// Environments: production and the sandbox, TradeSmart's UAT server (contract section 6.8).
//
// The effective environment is decided when a client or stream is built: the configuration's Environment
// when set; else, in FromEnv and StreamFromEnv only, TRADESMART_ENVIRONMENT; else production. In the sandbox
// every address left at its production default is replaced by the sandbox address, and the production host is
// refused in the three other addresses. Each environment reads only its own variables and its own token and
// saved-keys files, so a production value never reaches the sandbox and a sandbox value never reaches
// production. environment.go is the process-environment seam (variables, home folder); this file is about
// the TradeSmart environments.

// Environment is the TradeSmart environment a client or stream talks to.
type Environment string

const (
	// EnvironmentProduction is the live TradeSmart service.
	EnvironmentProduction Environment = "production"
	// EnvironmentSandbox is TradeSmart's sandbox (UAT): its own login page, addresses and user id, not your
	// live account.
	EnvironmentSandbox Environment = "sandbox"
)

// The addresses of the sandbox. Ask for the sandbox with ClientConfig.Environment rather than setting them
// by hand.
const (
	// SandboxBaseURL is the sandbox REST address.
	SandboxBaseURL = "https://kambala-uat.tradesmartonline.in/NorenWClientAPIV2"
	// SandboxWsURL is the sandbox stream address.
	SandboxWsURL = "wss://kambala-uat.tradesmartonline.in/NorenWSAPIExtra/"
	// SandboxAuthorizeURL is the sandbox login page address.
	SandboxAuthorizeURL = "https://kambala-uat.tradesmartonline.in/OAuthlogin/authorize/oauth"
	// SandboxScriptMasterBaseURL is the script-master host of the sandbox: production's, which the sandbox
	// shares.
	SandboxScriptMasterBaseURL = "https://v2api.tradesmartonline.in"
)

const (
	// productionHost is the host the sandbox refuses in its REST, stream and login addresses.
	productionHost = "v2api.tradesmartonline.in"
	// environmentVar selects the environment for FromEnv, StreamFromEnv and the login command.
	environmentVar = "TRADESMART_ENVIRONMENT"
	// goCommand is how the Go SDK's login command is run without installing it, pinned to this version.
	goCommand = "go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v" + Version
)

// The texts of contract section 6.8 that name how the environment was chosen.
const (
	// variableNote follows a sandbox message when TRADESMART_ENVIRONMENT, not the config or --sandbox, chose the
	// sandbox.
	variableNote = "(selected by " + environmentVar + "=sandbox; unset it, or set it to production, for your live " +
		"account)"
	// powerShellMark follows a printed command whose quoting works only in PowerShell.
	powerShellMark = " (PowerShell)"
)

// sandboxHost is the host of SandboxBaseURL, lower case: a production client warns when an address is on it.
var sandboxHost = func() string {
	host, _ := rawHost(SandboxBaseURL)
	return strings.ToLower(host)
}()

// envVariables are the names of the variables one environment reads (never the other's).
type envVariables struct {
	clientID, accessToken, appKey, secretKey, tokenFile string
}

var (
	productionNames = envVariables{"TRADESMART_CLIENT_ID", "TRADESMART_ACCESS_TOKEN", "TRADESMART_APP_KEY",
		"TRADESMART_SECRET_KEY", "TRADESMART_TOKEN_FILE"}
	sandboxNames = envVariables{"TRADESMART_SANDBOX_CLIENT_ID", "TRADESMART_SANDBOX_ACCESS_TOKEN",
		"TRADESMART_SANDBOX_APP_KEY", "TRADESMART_SANDBOX_SECRET_KEY", "TRADESMART_SANDBOX_TOKEN_FILE"}
)

// variablesFor returns the variable names of e; "" is production.
func variablesFor(e Environment) envVariables {
	if e == EnvironmentSandbox {
		return sandboxNames
	}
	return productionNames
}

// orProduction is e, or production when e is not set.
func (e Environment) orProduction() Environment {
	if e == "" {
		return EnvironmentProduction
	}
	return e
}

// valid reports whether e is not set, production or sandbox.
func (e Environment) valid() bool {
	return e == "" || e == EnvironmentProduction || e == EnvironmentSandbox
}

// loginCommand is the Go SDK's login command of e, as library messages name it; the command of every other
// SDK saves the same login (contract section 6.5).
func loginCommand(e Environment) string {
	if e == EnvironmentSandbox {
		return goCommand + " login --sandbox"
	}
	return goCommand + " login"
}

// logoutCommand is the Go SDK's logout command of e, built like loginCommand: the command the save and logout
// refusals name for removing a login of e.
func logoutCommand(e Environment) string {
	if e == EnvironmentSandbox {
		return goCommand + " logout --sandbox"
	}
	return goCommand + " logout"
}

// cliLoginCommand is the login command of e as the installed command names itself.
func cliLoginCommand(e Environment) string {
	if e == EnvironmentSandbox {
		return cliProg + " login --sandbox"
	}
	return cliProg + " login"
}

// loginHintOf names the login commands of e: this SDK's first, then the other SDKs'.
func loginHintOf(e Environment) string {
	return "log in with a TradeSmart SDK's login command (all save the same login): the Go SDK's `" +
		loginCommand(e) + "`, " + otherLoginCommands(e)
}

// otherLoginCommands names the other SDKs' login commands of e (each saves the same login).
func otherLoginCommands(e Environment) string {
	flag := ""
	if e == EnvironmentSandbox {
		flag = " --sandbox"
	}
	return "the Python SDK's `python -m tradesmart login" + flag + "`, the JavaScript SDK's `npx tradesmart login" +
		flag + "`, the Java SDK's `java -jar tradesmart-<version>.jar login" + flag + "` or the .NET SDK's " +
		"`dnx TradeSmart.Tool login" + flag + "`"
}

// otherLoginHint follows a problem that already names this SDK's login command of e (the other-environment
// refusal of a saved login): only the other SDKs' commands, never this SDK's again.
func otherLoginHint(e Environment) string {
	return "; or log in with another TradeSmart SDK's login command (all save the same login): " +
		otherLoginCommands(e)
}

// describeEnvironment is "the sandbox" or "production", as the token file refusals name an environment.
func describeEnvironment(e Environment) string {
	if e == EnvironmentSandbox {
		return "the sandbox"
	}
	return "production"
}

// parseEnvironment is the environment a text names exactly (lower case), and whether it names one.
func parseEnvironment(text string) (Environment, bool) {
	switch Environment(text) {
	case EnvironmentProduction:
		return EnvironmentProduction, true
	case EnvironmentSandbox:
		return EnvironmentSandbox, true
	}
	return "", false
}

// foldASCII lower-cases ASCII text only; text holding any other character is returned as it is, so a
// look-alike (the long s of U+017F, the dotless i of U+0131) is never folded into a valid word.
func foldASCII(text string) string {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return text
		}
	}
	return strings.ToLower(text)
}

// environmentFromVariable reads TRADESMART_ENVIRONMENT: stripped, ASCII letter case ignored, blank is unset
// ("" and no error). Any other value is a *ConfigurationError, never a fall-back to production.
func environmentFromVariable(env environment) (Environment, error) {
	value, ok := envValue(env, environmentVar)
	if !ok {
		return "", nil
	}
	if e, ok := parseEnvironment(foldASCII(value)); ok {
		return e, nil
	}
	return "", newConfigurationError(environmentVar + " must be 'production' or 'sandbox'")
}

// resolveConfigEnvironment returns the validated configuration cfg with its effective environment set and its
// final addresses. vars is where TRADESMART_ENVIRONMENT is read (validated even when cfg sets the
// environment; a value naming the other environment is a conflict); nil reads nothing, as the plain
// constructors do. A resolved configuration resolves to itself.
func resolveConfigEnvironment(cfg ClientConfig, vars environment) (ClientConfig, error) {
	var variable Environment
	if vars != nil {
		var err error
		if variable, err = environmentFromVariable(vars); err != nil {
			return ClientConfig{}, err
		}
	}
	effective := cfg.Environment
	switch {
	case effective == "":
		effective = variable.orProduction()
	case variable != "" && variable != effective:
		return ClientConfig{}, newConfigurationError(environmentVar + "=" + string(variable) +
			" conflicts with the config's environment '" + string(effective) + "'; remove one")
	}
	cfg.Environment = effective
	if effective != EnvironmentSandbox {
		return cfg, nil
	}
	defaults := DefaultConfig()
	if cfg.BaseURL == defaults.BaseURL {
		cfg.BaseURL = SandboxBaseURL
	}
	if cfg.WsURL == defaults.WsURL {
		cfg.WsURL = SandboxWsURL
	}
	if cfg.AuthorizeURL == defaults.AuthorizeURL {
		cfg.AuthorizeURL = SandboxAuthorizeURL
	}
	// The script master keeps production's address, which the sandbox shares.
	guarded := []struct{ name, value string }{
		{"base_url", cfg.BaseURL}, {"ws_url", cfg.WsURL}, {"authorize_url", cfg.AuthorizeURL},
	}
	// Every field's non-ASCII test comes first: a look-alike full stop must not hide the host.
	for _, g := range guarded {
		if host, ok := rawHost(g.value); ok && !isASCII(host) {
			return ClientConfig{}, newConfigurationError("environment 'sandbox' cannot use a non-ASCII host in " + g.name)
		}
	}
	// Then every field's encoded-host test: a browser decodes "%2E" and reads "\" as "/".
	for _, g := range guarded {
		if hasEncodedHost(g.value) {
			return ClientConfig{}, newConfigurationError("environment 'sandbox' cannot use an encoded host in " + g.name)
		}
	}
	for _, g := range guarded {
		if isProductionHost(g.value) {
			return ClientConfig{}, newConfigurationError("environment 'sandbox' cannot use the production host in " + g.name)
		}
	}
	return cfg, nil
}

func isASCII(text string) bool {
	for i := 0; i < len(text); i++ {
		if text[i] >= 0x80 {
			return false
		}
	}
	return true
}

// rawHost is the host of rawURL as written: the text between "://" and the next /, \, ? or #, without user
// information, port and the brackets of an IPv6 address; not lower-cased. It reads the text, not net/url,
// which refuses some hosts, so the non-ASCII test still sees them.
func rawHost(rawURL string) (string, bool) {
	_, rest, ok := strings.Cut(rawURL, "://")
	if !ok {
		return "", false
	}
	if end := strings.IndexAny(rest, `/\?#`); end >= 0 {
		rest = rest[:end]
	}
	rest = rest[strings.LastIndex(rest, "@")+1:]
	host := rest
	if strings.HasPrefix(rest, "[") {
		if closing := strings.Index(rest, "]"); closing > 0 {
			host = rest[1:closing]
		}
	} else if colon := strings.Index(rest, ":"); colon >= 0 {
		host = rest[:colon]
	}
	return host, host != ""
}

// hasEncodedHost reports whether the authority of rawURL holds a "%" or a "\": the raw text between the
// first "//" and the next /, ? or # (the whole value when it has no "//").
func hasEncodedHost(rawURL string) bool {
	authority := rawURL
	if at := strings.Index(rawURL, "//"); at >= 0 {
		authority = rawURL[at+2:]
	}
	if end := strings.IndexAny(authority, "/?#"); end >= 0 {
		authority = authority[:end]
	}
	return strings.ContainsAny(authority, `%\`)
}

// stripDot lower-cases host and removes one trailing dot.
func stripDot(host string) string {
	return strings.TrimSuffix(strings.ToLower(host), ".")
}

// isProductionHost reports whether the host of rawURL is the production host (case and one trailing dot
// ignored; never a host that merely contains it).
func isProductionHost(rawURL string) bool { return isHost(rawURL, productionHost) }

// isHost reports whether the host of rawURL is expected (lower case), judged as isProductionHost judges.
func isHost(rawURL, expected string) bool {
	if host, ok := rawHost(rawURL); ok && stripDot(host) == expected {
		return true
	}
	// Fail safe: what the standard library's own parser connects to.
	parsed, err := url.Parse(rawURL)
	return err == nil && parsed.Hostname() != "" && stripDot(parsed.Hostname()) == expected
}

// announceEnvironment logs what a client or stream built from the resolved cfg says once: in the sandbox one
// INFO line; in production one WARN on the root logger for each of base_url, ws_url and authorize_url, in that
// order, on the sandbox host (a sandbox client's configuration reused for production keeps the sandbox
// addresses). A warning, never a refusal.
//
//nolint:contextcheck // a constructor has no context; the line is not part of any call
func announceEnvironment(log sdkLog, cfg ClientConfig) {
	if cfg.Environment != EnvironmentSandbox {
		for _, field := range []struct{ name, value string }{
			{"base_url", cfg.BaseURL}, {"ws_url", cfg.WsURL}, {"authorize_url", cfg.AuthorizeURL},
		} {
			if isHost(field.value, sandboxHost) {
				log.log(context.Background(), logRoot, slog.LevelWarn, safe("environment 'production' uses the sandbox host in "+
					field.name+"; for the sandbox set environment sandbox; for production build the client from a "+
					"default config, not from a sandbox client's config"))
			}
		}
		return
	}
	host, _ := rawHost(cfg.BaseURL)
	log.log(context.Background(), logRoot, slog.LevelInfo, safe("sandbox environment: REST host "+strings.ToLower(host)))
}

// saveRefusal is why the login command does not save over path, a login of fileEnvironment: it names the
// logout command that removes that login, with path as pathArg (one command-line argument). variableSet:
// TRADESMART_ENVIRONMENT is set (not blank), so the command named, the other environment's, cannot run until
// it is unset.
func saveRefusal(path string, fileEnvironment Environment, pathArg string, variableSet bool) string {
	return path + " holds a " + string(fileEnvironment) + " login; use another --token-file, or remove it with: " +
		logoutCommand(fileEnvironment) + " --token-file " + pathArg + unsetVariableSuffix(variableSet)
}

// logoutRefusal is why logout does not remove path, a login of fileEnvironment (arguments as for
// saveRefusal).
func logoutRefusal(path string, fileEnvironment Environment, pathArg string, variableSet bool) string {
	return path + " holds a " + string(fileEnvironment) + " login; not removed; remove it with: " +
		logoutCommand(fileEnvironment) + " --token-file " + pathArg + unsetVariableSuffix(variableSet)
}

// unsetVariableSuffix is " (unset TRADESMART_ENVIRONMENT first)" when the variable is set, else "".
func unsetVariableSuffix(variableSet bool) string {
	if variableSet {
		return " (unset " + environmentVar + " first)"
	}
	return ""
}

// refusalPathArg is path as the last argument of a printed command: quoted for the platform's shells, and
// followed by " (PowerShell)" when that quoting works only in PowerShell.
func refusalPathArg(path string, plat platform) string {
	arg, powerShellOnly := commandArg(path, plat)
	if powerShellOnly {
		arg += powerShellMark
	}
	return arg
}

// refuseSave is the reason a login of environment must not be saved over the token file at path, or "". Only
// a file whose environment is known is judged. variableSet: TRADESMART_ENVIRONMENT is set (not blank).
func refuseSave(path string, environment Environment, plat platform, variableSet bool) string {
	if held, ok := tokenFileEnvironment(path, plat); ok && held != environment {
		return saveRefusal(path, held, refusalPathArg(path, plat), variableSet)
	}
	return ""
}

// refuseLogout is the reason a logout in environment must not remove the token file at path, or "".
func refuseLogout(path string, environment Environment, plat platform, variableSet bool) string {
	if held, ok := tokenFileEnvironment(path, plat); ok && held != environment {
		return logoutRefusal(path, held, refusalPathArg(path, plat), variableSet)
	}
	return ""
}

// authNote is the note an authentication refusal the server sent ends with (contract section 4.2):
// " (this client: <environment>, <REST host>)", or for a stream " (this stream: <environment>, <WebSocket
// host>)", from the resolved configuration cfg.
func authNote(cfg ClientConfig, stream bool) string {
	side, address := "client", cfg.BaseURL
	if stream {
		side, address = "stream", cfg.WsURL
	}
	return " (this " + side + ": " + string(cfg.Environment.orProduction()) + ", " + displayHost(address) + ")"
}

// displayHost is the host of rawURL as the authentication note names it: lower case, without scheme, user
// information, path, query or fragment, with ":<port>" only when the URL names a port other than its
// scheme's default (443 for https and wss, 80 for http and ws), an IPv6 address in brackets.
func displayHost(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		// Not a URL net/url reads: the authority as written, without user information.
		_, rest, _ := strings.Cut(rawURL, "://")
		if end := strings.IndexAny(rest, "/?#"); end >= 0 {
			rest = rest[:end]
		}
		return strings.ToLower(rest[strings.LastIndex(rest, "@")+1:])
	}
	host := strings.ToLower(parsed.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := parsed.Port(); port != "" {
		defaults := map[string]int{"https": 443, "wss": 443, "http": 80, "ws": 80}
		number, convErr := strconv.Atoi(port)
		if def, known := defaults[strings.ToLower(parsed.Scheme)]; convErr != nil || !known || number != def {
			host += ":" + port
		}
	}
	return host
}
