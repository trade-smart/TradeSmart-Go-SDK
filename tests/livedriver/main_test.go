//go:build livedriver

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tradesmart "github.com/trade-smart/TradeSmart-Go-SDK/v2"
)

// These tests read and write no real variable but TRADESMART_TOKEN_FILE and XDG_CONFIG_HOME (t.Setenv, in
// TestSDKTokenPathsUseTheSDKsRules); every other environment is a map.

func lookupOf(env map[string]string) lookupFunc {
	return func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}
}

var startOK = map[string]string{
	"TRADESMART_LIVE_DRIVER_RUN": "nonce-0001", "TRADESMART_LIVE_TESTS": "1", "TRADESMART_LIVE_ORDER_TESTS": "1",
}

func withEnv(base map[string]string, more map[string]string, drop ...string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range more {
		out[k] = v
	}
	for _, k := range drop {
		delete(out, k)
	}
	return out
}

func TestStartRefusalNeedsTheNonceAndBothOptIns(t *testing.T) {
	cases := map[string]struct {
		env  map[string]string
		want string // "" means the driver may start; else a word the refusal names
	}{
		"all set":                          {startOK, ""},
		"no nonce":                         {withEnv(startOK, nil, "TRADESMART_LIVE_DRIVER_RUN"), "TRADESMART_LIVE_DRIVER_RUN"},
		"a blank nonce":                    {withEnv(startOK, map[string]string{"TRADESMART_LIVE_DRIVER_RUN": "  "}), "TRADESMART_LIVE_DRIVER_RUN"},
		"no live opt-in":                   {withEnv(startOK, nil, "TRADESMART_LIVE_TESTS"), "TRADESMART_LIVE_TESTS"},
		"a live opt-in of true":            {withEnv(startOK, map[string]string{"TRADESMART_LIVE_TESTS": "true"}), "TRADESMART_LIVE_TESTS"},
		"no order opt-in":                  {withEnv(startOK, nil, "TRADESMART_LIVE_ORDER_TESTS"), "TRADESMART_LIVE_ORDER_TESTS"},
		"an order opt-in of 1 and a space": {withEnv(startOK, map[string]string{"TRADESMART_LIVE_ORDER_TESTS": "1 "}), "TRADESMART_LIVE_ORDER_TESTS"},
		"nothing at all":                   {map[string]string{}, "TRADESMART_LIVE_DRIVER_RUN"},
	}
	for name, rate := range map[string]bool{"10": true, "200": true, "600": true, "9": false, "601": false, "010": false,
		"+20": false, "20 ": false, " 20": false, "20\n": false, "1e2": false, "20.0": false, "": false,
		"99999999999999999999": false, "٢٠": false} {
		want := ""
		if !rate {
			want = "TRADESMART_LIVE_DRIVER_ORDER_RATE"
		}
		cases["order rate "+name] = struct {
			env  map[string]string
			want string
		}{withEnv(startOK, map[string]string{"TRADESMART_LIVE_DRIVER_ORDER_RATE": name}), want}
	}
	for name, c := range cases {
		got := startRefusal(lookupOf(c.env))
		switch {
		case c.want == "" && got != "":
			t.Errorf("%s: refused (%s), want a start", name, got)
		case c.want != "" && (!strings.HasPrefix(got, "refusing to start: ") || !strings.Contains(got, c.want)):
			t.Errorf("%s: %q, want a refusal naming %s", name, got, c.want)
		}
	}
}

// fakePaths resolve the token file as if the per-user folder were dir.
func fakePaths(dir string) tokenPaths {
	return tokenPaths{
		standard: func() (string, error) { return filepath.Join(dir, "token.json"), nil },
		of: func(value string) (string, error) {
			if filepath.IsAbs(value) {
				return value, nil
			}
			return filepath.Join(dir, value), nil
		},
	}
}

var uatEnv = map[string]string{
	"TRADESMART_ENV": "UAT", "TRADESMART_ENV_BASE_URL": "https://uat.example.invalid/api",
	"TRADESMART_ENV_WS_URL": "wss://uat.example.invalid/ws", "TRADESMART_ENV_AUTHORIZE_URL": "https://uat.example.invalid/auth",
}

func TestPlanEnvironmentForProduction(t *testing.T) {
	dir := t.TempDir()
	p, err := planEnvironment(lookupOf(map[string]string{}), fakePaths(dir))
	if err != nil {
		t.Fatal(err)
	}
	def := tradesmart.DefaultConfig()
	if p.name != "production" || p.tokenFile != "" || p.config.BaseURL != def.BaseURL ||
		p.config.OrderRateLimitPerMinute != 600 || p.config.ReadTimeout != def.ReadTimeout ||
		p.config.ConnectTimeout != def.ConnectTimeout || p.config.OrderRateLimitMaxWait != def.OrderRateLimitMaxWait {
		t.Fatalf("plan %+v: want production with the SDK defaults", p)
	}
	p, err = planEnvironment(lookupOf(map[string]string{"TRADESMART_ENV": "Production",
		"TRADESMART_BASE_URL": " http://127.0.0.1:9/api ", "TRADESMART_LIVE_DRIVER_ORDER_RATE": "300"}), fakePaths(dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.name != "production" || p.config.BaseURL != "http://127.0.0.1:9/api" || p.config.OrderRateLimitPerMinute != 300 ||
		p.config.OrderRateLimitPerSecond != 10 {
		t.Fatalf("plan %+v: want the base URL override and the harness's per-minute rate only", p)
	}
}

func TestPlanEnvironmentForUATKeepsItsOwnLoginAndURLs(t *testing.T) {
	dir := t.TempDir()
	p, err := planEnvironment(lookupOf(uatEnv), fakePaths(dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.name != "uat" || p.tokenFile != filepath.Join(dir, "uat-token.json") ||
		p.config.BaseURL != uatEnv["TRADESMART_ENV_BASE_URL"] || p.config.WsURL != uatEnv["TRADESMART_ENV_WS_URL"] ||
		p.config.AuthorizeURL != uatEnv["TRADESMART_ENV_AUTHORIZE_URL"] ||
		p.config.ScriptMasterBaseURL != tradesmart.DefaultConfig().ScriptMasterBaseURL {
		t.Fatalf("plan %+v", p)
	}
	p, err = planEnvironment(lookupOf(withEnv(uatEnv, map[string]string{ //nolint:gosec // a variable name, no credential
		"TRADESMART_ENV_SCRIPT_MASTER_URL": "https://sm.example.invalid", "TRADESMART_TOKEN_FILE": "other-uat.json",
		"TRADESMART_BASE_URL": "http://127.0.0.1:9/ignored"})), fakePaths(dir))
	if err != nil {
		t.Fatal(err)
	}
	if p.tokenFile != filepath.Join(dir, "other-uat.json") || p.config.ScriptMasterBaseURL != "https://sm.example.invalid" ||
		p.config.BaseURL != uatEnv["TRADESMART_ENV_BASE_URL"] {
		t.Fatalf("plan %+v", p)
	}
}

func TestPlanEnvironmentRefusesWhatCouldReachAnotherEnvironment(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]struct {
		env  map[string]string
		want string
	}{
		"a bad name":                {map[string]string{"TRADESMART_ENV": "uat!"}, "not a valid environment name"},
		"no base URL":               {withEnv(uatEnv, nil, "TRADESMART_ENV_BASE_URL"), "TRADESMART_ENV_BASE_URL"},
		"no stream URL":             {withEnv(uatEnv, map[string]string{"TRADESMART_ENV_WS_URL": " "}), "TRADESMART_ENV_WS_URL"},
		"no login URL":              {withEnv(uatEnv, nil, "TRADESMART_ENV_AUTHORIZE_URL"), "TRADESMART_ENV_AUTHORIZE_URL"},
		"the production token file": {withEnv(uatEnv, map[string]string{"TRADESMART_TOKEN_FILE": filepath.Join(dir, "token.json")}), "production token file"},
		"a file named token.json":   {withEnv(uatEnv, map[string]string{"TRADESMART_TOKEN_FILE": filepath.Join(dir, "sub", "Token.JSON")}), "named token.json"},
		"a token in the shell":      {withEnv(uatEnv, map[string]string{"TRADESMART_ACCESS_TOKEN": "synthetic-token-value"}), "TRADESMART_ACCESS_TOKEN"},
		"a bad order rate":          {withEnv(uatEnv, map[string]string{"TRADESMART_LIVE_DRIVER_ORDER_RATE": "5"}), "TRADESMART_LIVE_DRIVER_ORDER_RATE"},
	}
	for name, c := range cases {
		if _, err := planEnvironment(lookupOf(c.env), fakePaths(dir)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want an error naming %q", name, err, c.want)
		}
	}
}

func TestPlanEnvironmentFollowsALinkToTheProductionTokenFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need a privilege on Windows")
	}
	dir := t.TempDir()
	production := filepath.Join(dir, "token.json")
	if err := os.WriteFile(production, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "uat-login.json")
	if err := os.Symlink(production, link); err != nil {
		t.Fatal(err)
	}
	_, err := planEnvironment(lookupOf(withEnv(uatEnv, map[string]string{"TRADESMART_TOKEN_FILE": link})), fakePaths(dir))
	if err == nil || !strings.Contains(err.Error(), "production token file") {
		t.Fatalf("a link to the production token file: %v, want a refusal", err)
	}
}

func TestSDKTokenPathsUseTheSDKsRules(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the per-user folder comes from APPDATA on Windows")
	}
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	override := filepath.Join(t.TempDir(), "elsewhere.json")
	t.Setenv("TRADESMART_TOKEN_FILE", override)
	paths := sdkTokenPaths()
	standard, err := paths.standard()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(config, "tradesmart", "token.json"); standard != want {
		t.Errorf("standard() = %q, want %q (TRADESMART_TOKEN_FILE set aside)", standard, want)
	}
	if got := os.Getenv("TRADESMART_TOKEN_FILE"); got != override {
		t.Errorf("TRADESMART_TOKEN_FILE is %q after the lookup, want it restored", got)
	}
	got, err := paths.of(override)
	if err != nil || got != override {
		t.Errorf("of(%q) = %q, %v", override, got, err)
	}
}

// ---- the whole program, in a child process ----

// childVariable marks the child process of TestRunRefusesAClientIDThatIsNotTheSavedLogins: it runs run() and
// exits 100 + its status (an exit of 0 inside a test would be reported as a failure of the child).
const childVariable = "LIVEDRIVER_TEST_RUN_CHILD"

func TestRunChild(t *testing.T) {
	if os.Getenv(childVariable) != "1" {
		t.Skip("the child process of TestRunRefusesAClientIDThatIsNotTheSavedLogins")
	}
	os.Exit(100 + run())
}

// runChild runs the driver program (run) in a child process whose whole environment is env, with an empty
// stdin: its exit status, stdout and stderr. The child's opt-ins exist only in its own environment; it never
// reaches any host (the URLs are .invalid names and no request is ever read from the empty stdin).
func runChild(t *testing.T, env map[string]string) (int, string, string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRunChild$", "-test.count=1") //nolint:gosec // this test binary
	cmd.Env = []string{childVariable + "=1"}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("run the child: %v", err)
	}
	return cmd.ProcessState.ExitCode() - 100, stdout.String(), stderr.String()
}

// saveUATLogin writes a saved UAT login for clientID under config (the token file's own form and modes).
func saveUATLogin(t *testing.T, config, clientID string) {
	t.Helper()
	dir := filepath.Join(config, "tradesmart")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	ist := time.FixedZone("IST", 19800)
	now := time.Now().In(ist)
	body := `{"client_id":"` + clientID + `","access_token":"synthetic-uat-token-for-tests",` +
		`"issued_at":"` + now.Add(-time.Minute).Format("2006-01-02T15:04:05-07:00") + `",` +
		`"expires_at":"` + now.Add(10*time.Minute).Format("2006-01-02T15:04:05-07:00") + `"}`
	if err := os.WriteFile(filepath.Join(dir, "uat-token.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunRefusesAClientIDThatIsNotTheSavedLogins(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the token file's folder comes from APPDATA on Windows")
	}
	home := t.TempDir()
	config := filepath.Join(home, "config")
	saveUATLogin(t, config, "DRVX0001")
	base := withEnv(uatEnv, map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": config,
		"TRADESMART_LIVE_DRIVER_RUN": "nonce-for-the-child-0001",
		"TRADESMART_LIVE_TESTS":      "1", "TRADESMART_LIVE_ORDER_TESTS": "1",
	})

	// The control: the saved login's own client id starts (the hello, then the end of stdin).
	code, stdout, stderr := runChild(t, base)
	if code != 0 || !strings.HasPrefix(stdout, `{"hello":{"sdk":"go",`) || !strings.Contains(stdout, `"client_id":"DRVX0001"`) {
		t.Fatalf("the saved login's client id: exit %d, stdout %q, stderr %q; want the hello and exit 0", code, stdout, stderr)
	}
	for name, env := range map[string]map[string]string{
		"another client id with an app key": withEnv(base, map[string]string{"TRADESMART_CLIENT_ID": "DRVY0002",
			"TRADESMART_APP_KEY": "synthetic-app-key-for-tests"}),
		"another client id without an app key": withEnv(base, map[string]string{"TRADESMART_CLIENT_ID": "DRVY0002"}),
	} {
		code, stdout, stderr := runChild(t, env)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "refusing to start") {
			t.Errorf("%s: exit %d, stdout %q, stderr %q; want exit 2, nothing on stdout and a refusal", name, code,
				stdout, stderr)
		}
		if strings.Contains(stderr, "synthetic-uat-token-for-tests") || strings.Contains(stderr, "synthetic-app-key-for-tests") {
			t.Errorf("%s: stderr shows a secret: %q", name, stderr)
		}
	}
}
