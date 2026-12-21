package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The login command `tradesmart [login|token-path|logout]` (contract sections 6.6 and 6.7): log in once a day
// and save the token for FromEnv, shared with the other TradeSmart SDKs' login commands (same token file,
// same saved keys). cmd/tradesmart calls RunCommand; everything else is here, in clilogin.go (the login),
// clicallback.go (the local redirect server), cliprompt*.go (prompts) and browser.go. The command never
// prints the access token, the secret key, the checksum or the login code.

const (
	// cliProg is how the command is run (the binary of go install .../cmd/tradesmart).
	cliProg = "tradesmart"
	// cliExitOK: success.
	cliExitOK = 0
	// cliExitFailed: the login failed or was cancelled.
	cliExitFailed = 1
	// cliExitUsage: a usage or configuration error.
	cliExitUsage = 2
	// cliLoopback is the default listening address and the host of the redirect URL.
	cliLoopback = "127.0.0.1"
	// cliDefaultPort is the port of the registered redirect URL http://127.0.0.1:8080/callback.
	cliDefaultPort = 8080
	// callbackPath is the path of the redirect URL.
	callbackPath = "/callback"
	// callbackWait is how long the command waits for the redirect.
	callbackWait = 120 * time.Second
)

// errCLICancelled is a prompt or wait ended by the cancellation of the command's context.
var errCLICancelled = errors.New("cancelled")

// cliUsageError is a command line or setting the command refuses (exit 2); its text names the problem, never
// a value the command hides.
type cliUsageError struct{ text string }

func (e *cliUsageError) Error() string { return e.text }

func usageErrorf(format string, args ...any) error {
	return &cliUsageError{text: fmt.Sprintf(format, args...)}
}

// cliIO is what the command works with; tests replace each part. A nil readSecret, openBrowser, newClient
// or listen, or a zero wait, takes the real one (see withDefaults).
type cliIO struct {
	env            environment
	stdin          io.Reader
	stdout, stderr io.Writer
	// readSecret asks for a key without echo when stdin is a terminal (nil: on stdin).
	readSecret func(prompt string) (string, error)
	// openBrowser opens the login page; false when no browser could be opened.
	openBrowser func(url string) bool
	// newClient builds the client of the login (tests point it at loopback).
	newClient func(clientID string, opts *Options) (*TradeSmart, error)
	// listen opens the callback server's listener.
	listen func(network, address string) (net.Listener, error)
	// wait is how long the callback server waits for the redirect (120 s).
	wait time.Duration
}

// RunCommand runs the tradesmart command (the program cmd/tradesmart) with args, the arguments after the
// program name, and returns its exit code: 0 success, 1 login failed or cancelled, 2 usage or configuration
// error. Commands: login (the default), token-path and logout; run with --help for the options. Cancelling
// ctx (cmd/tradesmart cancels it on an interrupt) ends a prompt or the wait for the redirect with
// "Cancelled." and exit code 1. It never writes the access token, the secret key, the checksum or the login
// code to stdout or stderr, and nothing it starts runs on after it returns (a read of stdin cut short by a
// cancellation ends when stdin yields). A nil stdin is an empty input (every prompt ends); a nil stdout or
// stderr discards what would be written there.
func RunCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runCommand(ctx, args, cliIO{env: processEnvironment{}, stdin: stdin, stdout: stdout, stderr: stderr})
}

// runCommand is RunCommand over io.
func runCommand(ctx context.Context, args []string, io cliIO) int {
	r := newCLIRun(ctx, io)
	parsed, err := parseCLIArgs(args)
	if err != nil {
		r.errln(cliProg + ": error: " + err.Error())
		r.errln("Run `" + cliProg + " --help` for the options.")
		return cliExitUsage
	}
	if parsed.command != cliHelp {
		if text := r.chooseEnvironment(parsed); text != "" {
			r.errln(text)
			return cliExitUsage
		}
	}
	var status int
	switch parsed.command {
	case cliHelp:
		r.say(cliHelpText())
		return cliExitOK
	case "token-path":
		status, err = r.tokenPath(parsed)
	case "logout":
		status, err = r.logout(parsed)
	default:
		status, err = r.login(parsed)
	}
	var usage *cliUsageError
	switch {
	case errors.Is(err, errCLICancelled):
		r.errln("Cancelled.")
		return cliExitFailed
	case errors.As(err, &usage):
		r.errln(usage.text)
		return cliExitUsage
	case err != nil:
		r.errln("Unexpected error: " + reason(err))
		return cliExitFailed
	}
	return status
}

// cliRun is one run of the command.
type cliRun struct {
	ctx   context.Context
	io    cliIO
	lines *lineReader
	// echoWarned is set once the warning that a key prompt will echo was shown.
	echoWarned bool
	// environment is the environment of the command: the sandbox with --sandbox or TRADESMART_ENVIRONMENT, else
	// production.
	environment Environment
	// byVariable: TRADESMART_ENVIRONMENT, not --sandbox, chose the sandbox (the variable note is printed).
	byVariable bool
	// variableSet: TRADESMART_ENVIRONMENT is set (not blank), with or without --sandbox: the save and logout
	// refusals say to unset it, since the command they name is the other environment's.
	variableSet bool
}

func newCLIRun(ctx context.Context, io cliIO) *cliRun {
	r := &cliRun{ctx: ctx, io: io, lines: newLineReader(io.stdin), environment: EnvironmentProduction}
	r.withDefaults(ctx)
	return r
}

// withDefaults fills the parts a caller left out with the real ones.
func (r *cliRun) withDefaults(ctx context.Context) {
	if r.io.stdout == nil {
		r.io.stdout = io.Discard
	}
	if r.io.stderr == nil {
		r.io.stderr = io.Discard
	}
	if r.io.readSecret == nil {
		r.io.readSecret = r.readSecretOnStdin
	}
	if r.io.openBrowser == nil {
		r.io.openBrowser = systemBrowser(ctx, r.io.env)
	}
	if r.io.newClient == nil {
		r.io.newClient = New
	}
	if r.io.listen == nil {
		r.io.listen = func(network, address string) (net.Listener, error) {
			var lc net.ListenConfig
			return lc.Listen(ctx, network, address)
		}
	}
	if r.io.wait <= 0 {
		r.io.wait = callbackWait
	}
}

// say writes a line to stdout; errln to stderr. A failed write is ignored (nothing better can be done).
func (r *cliRun) say(line string)   { _, _ = fmt.Fprintln(r.io.stdout, line) }
func (r *cliRun) errln(line string) { _, _ = fmt.Fprintln(r.io.stderr, line) }

// reason is the short cause of a file or network error, without its path or address: the system's text
// ("address already in use", "permission denied", ...), or a *keyFileError's problem.
func reason(err error) string {
	var keys *keyFileError
	var errno syscall.Errno
	var pathErr *fs.PathError
	switch {
	case errors.As(err, &keys):
		return keys.why
	case errors.As(err, &errno):
		return errno.Error()
	case errors.As(err, &pathErr):
		return pathErr.Err.Error()
	}
	return err.Error()
}

// ---- arguments ----

// cliHelp is the command of -h / --help.
const cliHelp = "help"

// cliCommands are the commands; any other first argument means login.
var cliCommands = []string{"login", "token-path", "logout"}

// cliArgs is a parsed command line. Options take their value as --opt VALUE or --opt=VALUE; the last one
// given wins.
type cliArgs struct {
	command                           string
	tokenFile, clientID, appKey       *string
	port                              int
	listenHost                        string
	noBrowser, noSaveKeys, forgetKeys bool
	// sandbox is --sandbox: the command works in the sandbox environment.
	sandbox bool
}

// String shows the arguments with the app key as "***".
func (a cliArgs) String() string {
	text := func(s *string) string {
		if s == nil {
			return "<nil>"
		}
		return strconv.Quote(*s)
	}
	appKey := "<nil>"
	if a.appKey != nil {
		appKey = redactMask
	}
	return fmt.Sprintf("cliArgs{command: %s, tokenFile: %s, clientID: %s, appKey: %s, port: %d, listenHost: %s, "+
		"noBrowser: %t, noSaveKeys: %t, forgetKeys: %t, sandbox: %t}", a.command, text(a.tokenFile), text(a.clientID),
		appKey, a.port, a.listenHost, a.noBrowser, a.noSaveKeys, a.forgetKeys, a.sandbox)
}

// Format writes String for every verb, so no verb shows the app key.
func (a cliArgs) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(a.String())) }

// cliValued and cliFlags are the options of each command.
var (
	cliValued = map[string][]string{
		"login":      {"--token-file", "--client-id", "--app-key", "--port", "--listen-host"},
		"token-path": {"--token-file"},
		"logout":     {"--token-file", "--client-id"},
	}
	cliFlags = map[string][]string{
		"login":      {"--no-browser", "--no-save-keys", "--sandbox"},
		"token-path": {"--sandbox"},
		"logout":     {"--forget-keys", "--sandbox"},
	}
)

// Accepted --port and --listen-host texts (after trimming): digits with an optional +, and a dotted IPv4
// literal without leading zeros, never a name (a name is refused, not looked up).
var (
	portPattern = regexp.MustCompile(`\A\+?[0-9]+\z`)
	ipv4Pattern = regexp.MustCompile(`\A(?:25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])` +
		`(?:\.(?:25[0-5]|2[0-4][0-9]|1[0-9][0-9]|[1-9]?[0-9])){3}\z`)
)

// parseCLIArgs parses a command line without running anything. An unknown option, a missing value, a bad
// port or listening address, or a logout --client-id without --forget-keys or blank is a *cliUsageError.
func parseCLIArgs(argv []string) (cliArgs, error) {
	a := cliArgs{command: "login", port: cliDefaultPort, listenHost: cliLoopback}
	start := 0
	if len(argv) > 0 && slices.Contains(cliCommands, argv[0]) {
		a.command, start = argv[0], 1
	}
	if slices.Contains(argv, "-h") || slices.Contains(argv, "--help") {
		return cliArgs{command: cliHelp, port: cliDefaultPort, listenHost: cliLoopback}, nil
	}
	var portText, hostText *string
	for i := start; i < len(argv); i++ {
		arg := argv[i]
		if !strings.HasPrefix(arg, "--") || arg == "--" {
			return cliArgs{}, usageErrorf("unexpected argument: %s", arg)
		}
		name, value, hasValue := strings.Cut(arg, "=")
		if slices.Contains(cliFlags[a.command], name) {
			if hasValue {
				return cliArgs{}, usageErrorf("%s takes no value", name)
			}
			switch name {
			case "--no-browser":
				a.noBrowser = true
			case "--no-save-keys":
				a.noSaveKeys = true
			case "--sandbox":
				a.sandbox = true
			default:
				a.forgetKeys = true
			}
			continue
		}
		if !slices.Contains(cliValued[a.command], name) {
			return cliArgs{}, usageErrorf("unrecognised option for %s: %s", a.command, name)
		}
		if !hasValue {
			if i+1 >= len(argv) || strings.HasPrefix(argv[i+1], "--") {
				return cliArgs{}, usageErrorf("%s needs a value", name)
			}
			i++
			value = argv[i]
		}
		switch name {
		case "--token-file":
			a.tokenFile = &value
		case "--client-id":
			a.clientID = &value
		case "--app-key":
			a.appKey = &value
		case "--port":
			portText = &value
		default:
			hostText = &value
		}
	}
	if a.command == "logout" && a.clientID != nil {
		if !a.forgetKeys {
			return cliArgs{}, usageErrorf("--client-id is used only with --forget-keys (logout always removes the token file)")
		}
		if pyStrip(*a.clientID) == "" {
			return cliArgs{}, usageErrorf("--client-id must not be blank; leave it out to forget the keys of every client id")
		}
	}
	if portText != nil {
		port, err := parsePort(*portText)
		if err != nil {
			return cliArgs{}, err
		}
		a.port = port
	}
	if hostText != nil {
		host, err := parseIPv4(*hostText)
		if err != nil {
			return cliArgs{}, err
		}
		a.listenHost = host
	}
	return a, nil
}

func parsePort(text string) (int, error) {
	value := pyStrip(text)
	if !portPattern.MatchString(value) {
		return 0, usageErrorf("--port: not a port number: '%s'", text)
	}
	number, _ := new(big.Int).SetString(strings.TrimPrefix(value, "+"), 10) // only digits match
	if number.Sign() <= 0 || number.Cmp(big.NewInt(65535)) > 0 {
		return 0, usageErrorf("--port: port must be 1-65535, not %s", number)
	}
	return int(number.Int64()), nil
}

func parseIPv4(text string) (string, error) {
	value := pyStrip(text)
	if ipv4Pattern.MatchString(value) {
		return value, nil
	}
	kind := "not an IPv4 address"
	if strings.Contains(value, ":") {
		kind = "an IPv6 address"
	}
	return "", usageErrorf("--listen-host: '%s' is %s; --listen-host accepts IPv4 addresses only", text, kind)
}

// isLoopbackIPv4 reports whether an accepted --listen-host is a loopback address (127.0.0.0/8).
func isLoopbackIPv4(host string) bool { return strings.HasPrefix(host, "127.") }

// cliHelpText is the text of --help.
func cliHelpText() string {
	port := strconv.Itoa(cliDefaultPort)
	return strings.Join([]string{
		"Usage: " + cliProg + " [login|token-path|logout] [options]",
		"",
		"Log in to TradeSmart and save the day's access token for tradesmart.FromEnv().",
		"Without a command, runs `login`.",
		"",
		"Commands:",
		"  login        log in in the browser and save the access token (default)",
		"  token-path   print the token file path",
		"  logout       delete the saved token file (and, with --forget-keys, the saved keys)",
		"",
		"All commands:",
		"  --token-file PATH   token file to use instead of TRADESMART_TOKEN_FILE (with --sandbox",
		"                      TRADESMART_SANDBOX_TOKEN_FILE) or the per-user default",
		"  --sandbox           work in the TradeSmart sandbox (UAT): its login page, sandbox-token.json and",
		"                      sandbox-credentials.json, and only the TRADESMART_SANDBOX_* variables",
		"                      (TRADESMART_SANDBOX_TOKEN_FILE, TRADESMART_SANDBOX_CLIENT_ID,",
		"                      TRADESMART_SANDBOX_APP_KEY, TRADESMART_SANDBOX_SECRET_KEY); TRADESMART_ENVIRONMENT=sandbox",
		"                      does the same; the sandbox never touches the production files",
		"",
		"login:",
		"  --client-id ID      your TradeSmart client id (else TRADESMART_CLIENT_ID; with --sandbox",
		"                      TRADESMART_SANDBOX_CLIENT_ID)",
		"  --app-key KEY       your app's App Key; prefer TRADESMART_APP_KEY (with --sandbox",
		"                      TRADESMART_SANDBOX_APP_KEY) or the prompt",
		"                      (command-line arguments are visible to other local users)",
		"  --port PORT         local port of the redirect URL http://" + cliLoopback + ":PORT" + callbackPath + "; must",
		"                      match the Redirect URL registered with TradeSmart (default " + port + ")",
		"  --listen-host IP    IPv4 address the local redirect server binds (default " + cliLoopback + "). In a",
		"                      container use 0.0.0.0 with the port published to the host's loopback only",
		"                      (-p 127.0.0.1:" + port + ":" + port + "); the redirect URL stays",
		"                      http://" + cliLoopback + ":PORT" + callbackPath,
		"  --no-browser        do not open a browser or listen; print the URL and ask for the code",
		"  --no-save-keys      do not save the App Key and Secret key typed at the prompt (or given with",
		"                      --app-key); keys from environment variables are never saved",
		"",
		"logout:",
		"  --forget-keys       also remove the saved App Key and Secret key: of --client-id only, or of",
		"                      every client id when --client-id is not given",
		"  --client-id ID      with --forget-keys: forget only the keys of this client id",
		"",
		"The secret key is read from TRADESMART_SECRET_KEY (with --sandbox TRADESMART_SANDBOX_SECRET_KEY), the saved keys",
		"or a prompt without echo.",
		"Exit codes: 0 success, 1 login failed or cancelled, 2 usage or configuration error.",
	}, "\n")
}

// ---- token-path ----

func (r *cliRun) tokenPath(a cliArgs) (int, error) {
	r.variableNote(r.errln) // stdout stays the bare path
	path, err := r.tokenFilePath(a.tokenFile)
	if err != nil {
		return 0, err
	}
	r.say(path)
	return cliExitOK, nil
}

// tokenFilePath is the token file of the command: --token-file (a leading ~ expanded, made absolute), else
// TRADESMART_TOKEN_FILE, else the per-user default. A path that cannot be used is a *cliUsageError.
func (r *cliRun) tokenFilePath(option *string) (string, error) {
	env := r.io.env
	names := variablesFor(r.environment)
	if option != nil && *option != "" {
		env = tokenFileOption{environment: r.io.env, name: names.tokenFile, value: *option}
	}
	path, err := resolveTokenPath(env, r.environment)
	if err == nil {
		return path, nil
	}
	text := err.Error()
	if option != nil && strings.HasPrefix(text, names.tokenFile+" is not a valid path") {
		text = "--token-file is not a valid path; give the token file's path"
	}
	return "", &cliUsageError{text: text}
}

// tokenFileOption is an environment whose token file variable (name) is --token-file's value.
type tokenFileOption struct {
	environment
	name, value string
}

// Get returns the option's value for the token file variable (the name ignoring case under Windows rules).
func (e tokenFileOption) Get(name string) (string, bool) {
	if name == e.name || (e.Platform().windowsRules() && strings.EqualFold(name, e.name)) {
		return e.value, true
	}
	return e.environment.Get(name)
}

// isDefaultTokenFile reports whether path is the token file FromEnv reads (letter case ignored under Windows
// rules).
func (r *cliRun) isDefaultTokenFile(path string) bool {
	def, err := resolveTokenPath(r.io.env, r.environment)
	if err != nil {
		return false
	}
	if r.io.env.Platform().windowsRules() {
		return strings.EqualFold(def, path)
	}
	return def == path
}

// ---- logout ----

func (r *cliRun) logout(a cliArgs) (int, error) {
	r.variableNote(r.errln)
	path, err := r.tokenFilePath(a.tokenFile)
	if err != nil {
		return 0, err
	}
	// Never remove the other environment's login, nor its keys (--forget-keys included).
	if why := refuseLogout(path, r.environment, r.io.env.Platform(), r.variableSet); why != "" {
		r.errln(why)
		return cliExitFailed, nil
	}
	status := r.removeLogin(path)
	if !a.forgetKeys {
		return status, nil
	}
	keysPath := keyFilePath(path, r.environment)
	forget := r.forgetCommand(path)
	if a.clientID != nil {
		clientID := pyStrip(*a.clientID) // never blank: refused by parseCLIArgs
		if problem := r.otherEnvironmentKeys(keysPath); problem != "" {
			// Forgetting one id would rewrite that file under this name.
			r.errln("Cannot forget the keys of " + clientID + ": " + problem)
			return cliExitFailed, nil
		}
		return max(status, r.forgetClientKeys(keysPath, clientID, forget)), nil
	}
	return max(status, r.forgetAllKeys(keysPath)), nil
}

// removeLogin deletes the token file (a link is removed, not its target) and says so.
func (r *cliRun) removeLogin(path string) int {
	removed, err := deleteFile(path)
	if err != nil {
		r.errln("Could not remove the saved login at " + path + " (" + reason(err) + ").")
		return cliExitFailed
	}
	if removed {
		r.say("Removed the saved login at " + path + ".")
	} else {
		r.say("No saved login at " + path + ".")
	}
	return cliExitOK
}

// deleteFile removes the file or link at path; false when there is none. A folder is refused.
func deleteFile(path string) (bool, error) {
	removed, err := deleteKeyFile(path) // the same rules: a link itself, never a folder
	var folder *keyFileError
	if errors.As(err, &folder) {
		return false, errors.New("is a folder, not a file")
	}
	return removed, err
}

// forgetClientKeys removes the saved keys of one client id.
func (r *cliRun) forgetClientKeys(keysPath, clientID string, forget shellCommand) int {
	forgotten, err := forgetKeys(keysPath, clientID, r.io.env.Platform())
	var unusable *keyFileError
	switch {
	case errors.As(err, &unusable):
		r.errln("Cannot forget the keys of " + clientID + ": " + err.Error() + ". Run " + forget.backticked("") +
			" (without --client-id) to remove the whole file.")
		return cliExitFailed
	case err != nil:
		r.errln("Could not update the saved keys at " + keysPath + " (" + reason(err) + ").")
		return cliExitFailed
	case forgotten:
		r.say("Forgot the saved keys for " + clientID + " in " + keysPath + ".")
	default:
		r.say("No saved keys for " + clientID + " in " + keysPath + ".")
	}
	return cliExitOK
}

// forgetAllKeys removes the whole saved-keys file and says whose keys went: the client ids, or that the file
// was unreadable, or that it was a link to another environment's keys (removed, its target untouched).
func (r *cliRun) forgetAllKeys(keysPath string) int {
	linked := r.otherEnvironmentKeys(keysPath) != ""
	var ids []string
	readable := false
	if !linked {
		var err error
		ids, err = savedClientIDs(keysPath, r.io.env.Platform())
		readable = err == nil // unusable: removed below without reading or showing it
	}
	target := linkedFileName(keysPath)
	removed, err := deleteKeyFile(keysPath)
	switch {
	case err != nil:
		r.errln("Could not remove the saved keys at " + keysPath + " (" + reason(err) + ").")
		return cliExitFailed
	case !removed:
		r.say("No saved keys at " + keysPath + ".")
	case linked:
		r.say("Removed " + keysPath + ", a link to another environment's saved keys (" + target +
			"); that file was not changed.")
	case !readable:
		r.say("Removed the unreadable saved keys file " + keysPath + ".")
	default:
		r.say("Forgot the saved keys of every client id (" + strings.Join(ids, ", ") + "): removed " + keysPath + ".")
	}
	return cliExitOK
}

// otherEnvironmentKeys says why the saved-keys file is refused: it links (links followed) to another
// environment's saved keys (credentials.json or <env>-credentials.json other than this environment's own
// name); "" when it does not.
func (r *cliRun) otherEnvironmentKeys(keysPath string) string {
	if name := foreignKeyLink(keysPath, r.environment); name != "" {
		return keysPath + " is a link to another environment's saved keys (" + name +
			"); remove the link (each environment keeps its own keys)."
	}
	return ""
}

// forgetCommand is `tradesmart logout --forget-keys`, naming path when it is not the default token file.
func (r *cliRun) forgetCommand(path string) shellCommand {
	command := shellCommand{text: cliProg + " logout" + r.sandboxFlag(), plat: r.io.env.Platform()}
	if !r.isDefaultTokenFile(path) {
		arg, powerShellOnly := commandArg(path, command.plat)
		command.text += " --token-file " + arg
		command.powerShellOnly = powerShellOnly
	}
	command.text += " --forget-keys"
	return command
}

// shellCommand is a command the login command prints, and whether an argument in it is quoted for PowerShell
// only (contract section 6.8: such a command is marked " (PowerShell)").
type shellCommand struct {
	text           string
	powerShellOnly bool
	plat           platform
}

// backticked is the command in backticks, with " --client-id <clientID>" when clientID is not "", followed by
// " (PowerShell)" when an argument in it (the client id included) is quoted for PowerShell only.
func (c shellCommand) backticked(clientID string) string {
	text, powerShellOnly := c.text, c.powerShellOnly
	if clientID != "" {
		arg, only := quotedArgument(clientID, c.plat)
		text += " --client-id " + arg
		powerShellOnly = powerShellOnly || only
	}
	if powerShellOnly {
		return "`" + text + "`" + powerShellMark
	}
	return "`" + text + "`"
}

// promptText is a prompt of the login: "Client id: ", and in the sandbox "Sandbox client id: " (label in lower
// case).
func (r *cliRun) promptText(label string) string {
	if r.environment == EnvironmentSandbox {
		return "Sandbox " + label + ": "
	}
	return strings.ToUpper(label[:1]) + label[1:] + ": "
}

// nameIgnored says on stderr, in a sandbox login, right before a value is asked for, that its production
// variable (chosen by name from the variable names) is ignored, when that variable is set (not blank). Only its
// presence is checked; its value is never read into anything or shown.
func (r *cliRun) nameIgnored(name func(envVariables) string) {
	if r.environment != EnvironmentSandbox {
		return
	}
	production := name(productionNames)
	if _, set := envValue(r.io.env, production); set {
		r.errln(production + " is ignored in the sandbox; set " + name(sandboxNames))
	}
}

// ---- environment ----

// chooseEnvironment decides the environment of the command: --sandbox, else TRADESMART_ENVIRONMENT, else
// production, and returns "" or the usage error text (exit 2, before any request): a bad variable is refused
// even with --sandbox, and --sandbox with TRADESMART_ENVIRONMENT=production is a conflict.
func (r *cliRun) chooseEnvironment(a cliArgs) string {
	variable, err := environmentFromVariable(r.io.env)
	if err != nil {
		return err.Error()
	}
	r.variableSet = variable != "" // blank is unset
	switch {
	case a.sandbox && variable == EnvironmentProduction:
		return "--sandbox conflicts with " + environmentVar + "=production; remove one"
	case a.sandbox:
		r.environment = EnvironmentSandbox
	case variable == EnvironmentSandbox:
		r.environment, r.byVariable = EnvironmentSandbox, true
	default:
		r.environment = EnvironmentProduction
	}
	return ""
}

// variableNote writes, with say, the note that TRADESMART_ENVIRONMENT chose the sandbox; nothing when it did
// not (production, or --sandbox given).
func (r *cliRun) variableNote(say func(string)) {
	if r.environment == EnvironmentSandbox && r.byVariable {
		say(variableNote)
	}
}

// sandboxFlag is " --sandbox" in the sandbox and "" in production, for the commands the messages name.
func (r *cliRun) sandboxFlag() string {
	if r.environment == EnvironmentSandbox {
		return " --sandbox"
	}
	return ""
}
