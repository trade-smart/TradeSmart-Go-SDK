//go:build livedriver

// Command livedriver is the Go SDK's live-order driver (specifications/live-driver.md, protocol 2): a child
// process the shared live-order harness starts to make the matrix's state-changing calls with this SDK. JSON
// lines in on stdin, JSON lines out on stdout (nothing else is ever written there), masked logs on stderr.
//
// It refuses to start, exit status 2, before any client exists, unless the harness's per-run nonce
// (TRADESMART_LIVE_DRIVER_RUN) and both order opt-ins are set; it never holds a gate of its own beyond that
// (every gate stays in the harness), never logs in, and never sends a call it was not asked for. The client
// is built by tradesmart.FromEnvWith for the environment the harness selected, with the SDK's own timeouts.
//
// Build (from sdk-go/): docker compose run --rm dev sh -c "CGO_ENABLED=0 go build -tags livedriver -trimpath
// -o bin/livedriver ./tests/livedriver"
package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
	"github.com/trade-smart/TradeSmart-Go-SDK/v2/tests/livedriver/protocol"
)

const (
	nonceEnv     = "TRADESMART_LIVE_DRIVER_RUN"
	orderRateEnv = "TRADESMART_LIVE_DRIVER_ORDER_RATE"
	tokenFileEnv = "TRADESMART_TOKEN_FILE"
	production   = "production"
	minOrderRate = 10
	maxOrderRate = 600
)

var (
	// orderRateRE: ASCII digits only, no sign, no leading zero, nothing around it.
	orderRateRE = regexp.MustCompile(`^[1-9][0-9]*$`)
	envNameRE   = regexp.MustCompile(`^[a-z0-9-]+$`)
)

// lookupFunc reads one environment variable.
type lookupFunc func(name string) (string, bool)

// startRefusal is why the driver must not start (live-driver.md, "Start-up refusal"), or "": the nonce, both
// order opt-ins, and the order rate when it is set.
func startRefusal(lookup lookupFunc) string {
	if nonce, _ := lookup("TRADESMART_LIVE_DRIVER_RUN"); strings.TrimSpace(nonce) == "" {
		return "refusing to start: TRADESMART_LIVE_DRIVER_RUN is not set (the live-order harness gives each run a " +
			"nonce; a driver started by hand has none)"
	}
	for _, name := range []string{"TRADESMART_LIVE_TESTS", "TRADESMART_LIVE_ORDER_TESTS"} {
		if value, _ := lookup(name); value != "1" {
			return "refusing to start: " + name + " must be 1 (both order opt-ins)"
		}
	}
	if text, set := lookup("TRADESMART_LIVE_DRIVER_ORDER_RATE"); set {
		if _, ok := orderRate(text); !ok {
			return "refusing to start: TRADESMART_LIVE_DRIVER_ORDER_RATE must be a plain integer from 10 to 600 " +
				"(the harness sets it only with the mock-only rate switch on)"
		}
	}
	return ""
}

// orderRate is the harness's per-minute order limit: a plain integer from 10 to 600.
func orderRate(text string) (int, bool) {
	if !orderRateRE.MatchString(text) {
		return 0, false
	}
	n, err := strconv.Atoi(text)
	if err != nil || n < minOrderRate || n > maxOrderRate {
		return 0, false
	}
	return n, true
}

// plan is the environment the harness selected.
type plan struct {
	// name is "production" or the lower-case TRADESMART_ENV name.
	name string
	// config is the client configuration for it (its URLs, the order rate; the SDK's default timeouts).
	config tradesmart.ClientConfig
	// tokenFile is the environment's own token file, set as TRADESMART_TOKEN_FILE before the client is built
	// ("" for production: the SDK's own resolution).
	tokenFile string
}

// tokenPaths resolve token file locations with the SDK's own rules.
type tokenPaths struct {
	// standard is the per-user default token file (TRADESMART_TOKEN_FILE ignored).
	standard func() (string, error)
	// of is the absolute path of a TRADESMART_TOKEN_FILE value.
	of func(value string) (string, error)
}

// planEnvironment plans the environment as the live-order harness plans its own client: TRADESMART_ENV unset
// or production keeps the TRADESMART_BASE_URL override; any other name needs TRADESMART_ENV_BASE_URL,
// TRADESMART_ENV_WS_URL and TRADESMART_ENV_AUTHORIZE_URL (TRADESMART_ENV_SCRIPT_MASTER_URL optional), never a
// fallback to production, and keeps its login in <token folder>/<env>-token.json. Outside production a
// TRADESMART_TOKEN_FILE that is the production token file (links followed) or is named token.json (any case)
// is refused, and so is TRADESMART_ACCESS_TOKEN. Nothing is built here.
func planEnvironment(lookup lookupFunc, paths tokenPaths) (plan, error) {
	value := func(name string) string {
		v, _ := lookup(name)
		return strings.TrimSpace(v)
	}
	name := strings.ToLower(value("TRADESMART_ENV"))
	if name == "" {
		name = production
	}
	if !envNameRE.MatchString(name) {
		return plan{}, errors.New("TRADESMART_ENV=" + strconv.Quote(name) + " is not a valid environment name " +
			"(use lower-case letters, digits and hyphens only)")
	}
	cfg := tradesmart.DefaultConfig()
	if text, set := lookup(orderRateEnv); set {
		rate, ok := orderRate(text)
		if !ok {
			return plan{}, errors.New(orderRateEnv + " must be a plain integer from 10 to 600")
		}
		cfg.OrderRateLimitPerMinute = rate
	}
	if name == production {
		if base := value("TRADESMART_BASE_URL"); base != "" {
			cfg.BaseURL = base
		}
		return plan{name: name, config: cfg}, nil
	}
	var missing []string
	for _, variable := range []string{"TRADESMART_ENV_BASE_URL", "TRADESMART_ENV_WS_URL", "TRADESMART_ENV_AUTHORIZE_URL"} {
		if value(variable) == "" {
			missing = append(missing, variable)
		}
	}
	if len(missing) > 0 {
		return plan{}, errors.New("TRADESMART_ENV=" + name + " needs: " + strings.Join(missing, ", "))
	}
	productionFile, err := paths.standard()
	if err != nil {
		return plan{}, err
	}
	tokenFile := filepath.Join(filepath.Dir(productionFile), name+"-token.json")
	if override := value(tokenFileEnv); override != "" {
		if tokenFile, err = paths.of(override); err != nil {
			return plan{}, err
		}
		if sameFile(tokenFile, productionFile) {
			return plan{}, errors.New("TRADESMART_ENV=" + name + ": TRADESMART_TOKEN_FILE is the production token " +
				"file; unset it (each environment keeps its own login)")
		}
		if strings.EqualFold(filepath.Base(tokenFile), "token.json") {
			return plan{}, errors.New("TRADESMART_ENV=" + name + ": TRADESMART_TOKEN_FILE is named token.json (the " +
				"production login's name); unset it")
		}
	}
	if value("TRADESMART_ACCESS_TOKEN") != "" {
		return plan{}, errors.New("TRADESMART_ENV=" + name + ": TRADESMART_ACCESS_TOKEN is set in the shell; it would " +
			"bypass " + filepath.Base(tokenFile) + " and could send another environment's token; unset it")
	}
	cfg.BaseURL = value("TRADESMART_ENV_BASE_URL")
	cfg.WsURL = value("TRADESMART_ENV_WS_URL")
	cfg.AuthorizeURL = value("TRADESMART_ENV_AUTHORIZE_URL")
	if master := value("TRADESMART_ENV_SCRIPT_MASTER_URL"); master != "" {
		cfg.ScriptMasterBaseURL = master
	}
	return plan{name: name, config: cfg, tokenFile: tokenFile}, nil
}

// sameFile reports whether two paths name the same file: links followed, letter case ignored on Windows.
func sameFile(a, b string) bool {
	x, y := realPath(a), realPath(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(x, y)
	}
	return x == y
}

// realPath is path made absolute with the links of its existing part resolved.
func realPath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return resolved
	}
	if dir, err := filepath.EvalSymlinks(filepath.Dir(abs)); err == nil {
		return filepath.Join(dir, filepath.Base(abs))
	}
	return filepath.Clean(abs)
}

// sdkTokenPaths are the SDK's own token-file rules, through its command's token-path (its output goes to a
// buffer, never to stdout).
func sdkTokenPaths() tokenPaths {
	run := func(args ...string) (string, error) {
		var out, errs bytes.Buffer
		if code := tradesmart.RunCommand(context.Background(), append([]string{"token-path"}, args...),
			strings.NewReader(""), &out, &errs); code != 0 {
			return "", errors.New("the token file cannot be located: " + strings.TrimSpace(errs.String()))
		}
		return strings.TrimSpace(out.String()), nil
	}
	return tokenPaths{
		standard: func() (string, error) {
			// The default location: TRADESMART_TOKEN_FILE set aside for the lookup only.
			saved, set := os.LookupEnv(tokenFileEnv)
			if err := os.Unsetenv(tokenFileEnv); err != nil {
				return "", err
			}
			defer func() {
				if set {
					_ = os.Setenv(tokenFileEnv, saved)
				}
			}()
			return run()
		},
		of: func(value string) (string, error) { return run("--token-file", value) },
	}
}

func main() { os.Exit(run()) }

// run is the program: the refusal checks first, then the client, then the protocol loop; its exit status.
func run() int {
	// The protocol stream is taken first; from here on anything in this process that writes to os.Stdout
	// writes to stderr instead.
	protocolOut := os.Stdout
	os.Stdout = os.Stderr
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	stderr := protocol.NewMaskingWriter(os.Stderr, protocol.EnvSecrets(env)...)
	logger := slog.New(slog.NewTextHandler(stderr, nil))
	lookup := lookupFunc(os.LookupEnv)
	if why := startRefusal(lookup); why != "" {
		logger.Error(why)
		return protocol.ExitRefused
	}
	nonce, _ := lookup(nonceEnv)
	stderr.Add(nonce)

	p, err := planEnvironment(lookup, sdkTokenPaths())
	if err != nil {
		logger.Error("refusing to start: " + err.Error())
		return protocol.ExitRefused
	}
	if p.tokenFile != "" {
		if err := os.Setenv(tokenFileEnv, p.tokenFile); err != nil {
			logger.Error("refusing to start: " + err.Error())
			return protocol.ExitRefused
		}
	}
	cfg := p.config
	client, err := tradesmart.FromEnvWith(&tradesmart.FromEnvOptions{Config: &cfg, Logger: logger})
	if err != nil {
		logger.Error("refusing to start: no usable client (" + err.Error() + "); log in first: the driver never logs in")
		return protocol.ExitRefused
	}
	defer func() { _ = client.Close() }()
	stderr.Add(client.ClientID())
	token := client.AccessToken()
	if token != nil {
		stderr.Add(token.Value().Reveal())
	}
	envToken, _ := lookup("TRADESMART_ACCESS_TOKEN")
	if token == nil && (p.name != production || strings.TrimSpace(envToken) == "") {
		logger.Error("refusing to start: no usable login for " + p.name + "; log in first: the driver never logs in")
		return protocol.ExitRefused
	}
	if err := tradesmart.TapResponses(client, protocol.Tap(client)); err != nil {
		logger.Error("refusing to start: " + err.Error())
		return protocol.ExitRefused
	}
	return protocol.Serve(os.Stdin, protocolOut, client, protocol.NewHello(p.name, client.ClientID(), nonce), logger)
}
