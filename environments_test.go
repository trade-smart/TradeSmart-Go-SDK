package tradesmart

import (
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The environment switch (contract section 6.8): production and the sandbox. The sandbox host is never
// written in this file: it is read from the constants.

// sandboxHostName is the host of the sandbox REST address.
func sandboxHostName(t testing.TB) string {
	t.Helper()
	u, err := url.Parse(SandboxBaseURL)
	if err != nil {
		t.Fatal(err)
	}
	return u.Hostname()
}

// inProductionHost returns raw (a production default address) with its host replaced by host.
func inProductionHost(raw, host string) string {
	return strings.Replace(raw, productionHost, host, 1)
}

// sandboxConfig is a configuration that asks for the sandbox.
func sandboxConfig() *ClientConfig {
	cfg := DefaultConfig()
	cfg.Environment = EnvironmentSandbox
	return &cfg
}

// addressesOf lists the four addresses of a configuration.
func addressesOf(c ClientConfig) [4]string {
	return [4]string{c.BaseURL, c.WsURL, c.AuthorizeURL, c.ScriptMasterBaseURL}
}

// newTestClientIn builds a client with the plain constructor in an isolated environment.
func newTestClientIn(t *testing.T, cfg *ClientConfig) *TradeSmart {
	t.Helper()
	c, err := newWithDeps("X", &Options{Config: cfg, AccessToken: NewSecret("tok")}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// wantConfigurationError fails the test unless err is a *ConfigurationError with exactly the text.
func wantConfigurationError(t *testing.T, err error, text string) {
	t.Helper()
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v (%T), want a *ConfigurationError", err, err)
	}
	if err.Error() != text {
		t.Errorf("message = %q, want %q", err.Error(), text)
	}
}

// ---- constants and configuration ----

func TestSandboxConstantsAreThePublishedAddresses(t *testing.T) {
	defaults := DefaultConfig()
	for _, c := range []struct{ name, raw, scheme, path string }{
		{"SandboxBaseURL", SandboxBaseURL, "https", "/NorenWClientAPIV2"},
		{"SandboxWsURL", SandboxWsURL, "wss", "/NorenWSAPIExtra/"},
		{"SandboxAuthorizeURL", SandboxAuthorizeURL, "https", "/OAuthlogin/authorize/oauth"},
	} {
		u, err := url.Parse(c.raw)
		if err != nil {
			t.Fatal(err)
		}
		if u.Scheme != c.scheme || u.Path != c.path || u.Hostname() != sandboxHostName(t) || u.Port() != "" {
			t.Errorf("%s = %q", c.name, c.raw)
		}
	}
	if sandboxHostName(t) == productionHost {
		t.Error("the sandbox host is the production host")
	}
	if SandboxScriptMasterBaseURL != defaults.ScriptMasterBaseURL {
		t.Errorf("SandboxScriptMasterBaseURL = %q, want production's %q", SandboxScriptMasterBaseURL, defaults.ScriptMasterBaseURL)
	}
	// The capital V of the REST path differs from production's.
	if SandboxBaseURL == inProductionHost(defaults.BaseURL, sandboxHostName(t)) {
		t.Error("the sandbox REST path equals production's")
	}
}

func TestDefaultConfigLeavesTheEnvironmentNotSet(t *testing.T) {
	if got := DefaultConfig().Environment; got != "" {
		t.Errorf("DefaultConfig().Environment = %q, want not set", got)
	}
	if EnvironmentProduction != "production" || EnvironmentSandbox != "sandbox" {
		t.Errorf("the environment names are %q and %q", EnvironmentProduction, EnvironmentSandbox)
	}
}

func TestNotSetResolvesToProductionAndKeepsTheDefaults(t *testing.T) {
	c := newTestClientIn(t, nil)
	if c.Environment() != EnvironmentProduction {
		t.Errorf("Environment() = %q", c.Environment())
	}
	got, want := c.Config(), DefaultConfig()
	want.Environment = EnvironmentProduction
	if addressesOf(got) != addressesOf(want) || got.Environment != EnvironmentProduction {
		t.Errorf("config = %v", got)
	}
	explicit := DefaultConfig()
	explicit.Environment = EnvironmentProduction
	if c := newTestClientIn(t, &explicit); addressesOf(c.Config()) != addressesOf(want) {
		t.Errorf("an explicit production keeps the defaults: %v", c.Config())
	}
}

func TestSandboxReplacesEveryAddressLeftAtItsDefault(t *testing.T) {
	c := newTestClientIn(t, sandboxConfig())
	got := c.Config()
	if got.BaseURL != SandboxBaseURL || got.WsURL != SandboxWsURL || got.AuthorizeURL != SandboxAuthorizeURL ||
		got.ScriptMasterBaseURL != SandboxScriptMasterBaseURL || got.Environment != EnvironmentSandbox {
		t.Errorf("config = %v", got)
	}
	if c.Environment() != EnvironmentSandbox {
		t.Errorf("Environment() = %q", c.Environment())
	}
}

func TestSandboxBaseURLWithATrailingSlashCountsAsTheDefault(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL += "/"
	if got := newTestClientIn(t, cfg).Config().BaseURL; got != SandboxBaseURL {
		t.Errorf("BaseURL = %q, want the sandbox address", got)
	}
}

func TestSandboxKeepsAHandSetAddress(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL = "https://proxy.example/api"
	cfg.WsURL = "ws://127.0.0.1:8765/"
	got := newTestClientIn(t, cfg).Config()
	if got.BaseURL != "https://proxy.example/api" || got.WsURL != "ws://127.0.0.1:8765/" ||
		got.AuthorizeURL != SandboxAuthorizeURL {
		t.Errorf("config = %v", got)
	}
}

func TestSandboxAddressesSetByHandDoNotMakeTheClientASandboxOne(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL, cfg.WsURL, cfg.AuthorizeURL = SandboxBaseURL, SandboxWsURL, SandboxAuthorizeURL
	c := newTestClientIn(t, &cfg)
	if c.Environment() != EnvironmentProduction || c.Config().BaseURL != SandboxBaseURL {
		t.Errorf("environment %q, config %v", c.Environment(), c.Config())
	}
}

func TestSandboxRefusesTheProductionHost(t *testing.T) {
	d := DefaultConfig()
	cases := []struct{ field, value string }{
		{"base_url", d.BaseURL + "/other"},
		{"base_url", inProductionHost(d.BaseURL, "V2API.TradesmartOnline.in")},
		{"base_url", inProductionHost(d.BaseURL, productionHost+".")},
		{"base_url", inProductionHost(d.BaseURL, productionHost+":8443")},
		{"base_url", inProductionHost(d.BaseURL, "user:pw@"+productionHost)},
		{"ws_url", "wss://V2API.tradesmartonline.in/x/"},
		{"ws_url", strings.TrimSuffix(d.WsURL, "/")},
		{"authorize_url", "https://" + productionHost + ":443/OAuthlogin/x"},
	}
	for _, c := range cases {
		cfg := sandboxConfig()
		switch c.field {
		case "base_url":
			cfg.BaseURL = c.value
		case "ws_url":
			cfg.WsURL = c.value
		default:
			cfg.AuthorizeURL = c.value
		}
		_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
		wantConfigurationError(t, err, "environment 'sandbox' cannot use the production host in "+c.field)
	}
}

func TestSandboxRefusesAUnicodeFullStopHostInEveryAddress(t *testing.T) {
	for _, dot := range []string{"。", "．", "｡"} {
		for _, field := range []string{"base_url", "ws_url", "authorize_url"} {
			cfg := sandboxConfig()
			host := "v2api" + dot + "tradesmartonline.in"
			switch field {
			case "base_url":
				cfg.BaseURL = inProductionHost(DefaultConfig().BaseURL, host)
			case "ws_url":
				cfg.WsURL = inProductionHost(DefaultConfig().WsURL, host)
			default:
				cfg.AuthorizeURL = inProductionHost(DefaultConfig().AuthorizeURL, host)
			}
			_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
			wantConfigurationError(t, err, "environment 'sandbox' cannot use a non-ASCII host in "+field)
			_, err = NewStream("X", "tok", &StreamOptions{Config: cfg})
			wantConfigurationError(t, err, "environment 'sandbox' cannot use a non-ASCII host in "+field)
		}
	}
}

func TestSandboxRefusesANonASCIIProxyHost(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL = "https://prøxy.example/api"
	_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
	wantConfigurationError(t, err, "environment 'sandbox' cannot use a non-ASCII host in base_url")
}

func TestNonASCIICheckComesBeforeTheProductionHostCheck(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL = DefaultConfig().BaseURL + "/other" // the production host, in the first field
	cfg.WsURL = "wss://v2api。tradesmartonline.in/x/"
	_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
	wantConfigurationError(t, err, "environment 'sandbox' cannot use a non-ASCII host in ws_url")
}

// withField returns cfg with the snake_case address field set to value.
func withField(cfg *ClientConfig, field, value string) *ClientConfig {
	switch field {
	case "base_url":
		cfg.BaseURL = value
	case "ws_url":
		cfg.WsURL = value
	default:
		cfg.AuthorizeURL = value
	}
	return cfg
}

func schemeOf(field string) string {
	if field == "ws_url" {
		return "wss"
	}
	return "https"
}

func TestSandboxRefusesAKelvinSignHost(t *testing.T) {
	// U+212A lower-cases to an ASCII "k"; the raw host is tested before any lower-casing.
	for _, field := range []string{"base_url", "ws_url", "authorize_url"} {
		cfg := withField(sandboxConfig(), field, schemeOf(field)+"://proKy.example/x")
		_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
		wantConfigurationError(t, err, "environment 'sandbox' cannot use a non-ASCII host in "+field)
	}
}

func TestSandboxRefusesAnEncodedHost(t *testing.T) {
	// A "%" or "\" anywhere in the authority.
	for _, form := range []string{
		"://v2api%2Etradesmartonline.in/x",
		`://v2api.tradesmartonline.in\@x.example/x`,
		"://proxy%2Dsandbox.example/x",
		"://user%40@proxy.example/x",
		`://proxy.example\x/y`,
	} {
		for _, field := range []string{"base_url", "ws_url", "authorize_url"} {
			cfg := withField(sandboxConfig(), field, schemeOf(field)+form)
			_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
			wantConfigurationError(t, err, "environment 'sandbox' cannot use an encoded host in "+field)
			_, err = NewStream("X", "tok", &StreamOptions{Config: cfg})
			wantConfigurationError(t, err, "environment 'sandbox' cannot use an encoded host in "+field)
		}
	}
}

func TestEncodedHostCheckComesBetweenTheNonASCIIAndProductionHostChecks(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL = "https://v2api%2Etradesmartonline.in/x"
	cfg.WsURL = "wss://v2api。tradesmartonline.in/x/"
	_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
	wantConfigurationError(t, err, "environment 'sandbox' cannot use a non-ASCII host in ws_url")
	cfg = sandboxConfig()
	cfg.BaseURL = DefaultConfig().BaseURL + "/other"
	cfg.AuthorizeURL = "https://v2api%2Etradesmartonline.in/x"
	_, err = newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
	wantConfigurationError(t, err, "environment 'sandbox' cannot use an encoded host in authorize_url")
}

func TestPercentOutsideTheAuthorityIsNotJudged(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL = "https://proxy.example/a%20b?c=%2E#%25"
	if c := newTestClientIn(t, cfg); c.Config().BaseURL != cfg.BaseURL {
		t.Errorf("BaseURL = %q", c.Config().BaseURL)
	}
	cfg = sandboxConfig()
	cfg.BaseURL = "https://v2api.tradesmartonline.in/a%2Eb"
	_, err := newWithDeps("X", &Options{Config: cfg}, nil, testEnv(t))
	wantConfigurationError(t, err, "environment 'sandbox' cannot use the production host in base_url")
}

func TestNonASCIIHostStaysAllowedInProductionAndOutsideTheHost(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL = "https://prøxy.example/api"
	if c := newTestClientIn(t, &cfg); c.Config().BaseURL != cfg.BaseURL {
		t.Errorf("BaseURL = %q", c.Config().BaseURL)
	}
	cfg = *sandboxConfig()
	cfg.BaseURL = "https://proxy.example/prøxy"
	if c := newTestClientIn(t, &cfg); c.Config().BaseURL != cfg.BaseURL {
		t.Errorf("a non-ASCII path is not judged: %q", c.Config().BaseURL)
	}
}

func TestSandboxJudgesTheHostOnly(t *testing.T) {
	cfg := sandboxConfig()
	cfg.BaseURL = "https://" + productionHost + ".example/api"
	cfg.ScriptMasterBaseURL = "https://" + productionHost + "/other"
	cfg.AuthorizeURL = "https://proxy.example/" + productionHost
	got := newTestClientIn(t, cfg).Config()
	if got.BaseURL != cfg.BaseURL || got.AuthorizeURL != cfg.AuthorizeURL || got.ScriptMasterBaseURL != cfg.ScriptMasterBaseURL {
		t.Errorf("config = %v", got)
	}
}

func TestSandboxMayUseTheProductionScriptMaster(t *testing.T) {
	cfg := sandboxConfig()
	cfg.ScriptMasterBaseURL = "https://" + productionHost
	if got := newTestClientIn(t, cfg).Config().ScriptMasterBaseURL; got != "https://"+productionHost {
		t.Errorf("ScriptMasterBaseURL = %q", got)
	}
}

func TestEnvironmentValueOfTheConfigIsExact(t *testing.T) {
	for _, value := range []Environment{"uat", "Sandbox", " sandbox", "PRODUCTION", "sandbox1", "ſandbox"} {
		cfg := DefaultConfig()
		cfg.Environment = value
		for name, build := range map[string]func() error{
			"validate":  cfg.validate,
			"client":    func() error { _, err := newWithDeps("X", &Options{Config: &cfg}, nil, testEnv(t)); return err },
			"stream":    func() error { _, err := NewStream("X", "tok", &StreamOptions{Config: &cfg}); return err },
			"from_env":  func() error { _, err := fromEnvWithDeps(&FromEnvOptions{Config: &cfg}, nil, testEnv(t)); return err },
			"stream_fe": func() error { _, err := streamFromEnvWithDeps(&StreamOptions{Config: &cfg}, testEnv(t)); return err },
		} {
			if err := build(); err == nil {
				t.Errorf("%s accepted environment %q", name, value)
			} else {
				wantConfigurationError(t, err, "environment must be 'production' or 'sandbox'")
			}
		}
	}
}

func TestConfigFromMapReadsTheEnvironment(t *testing.T) {
	for _, c := range []struct {
		value any
		want  Environment
	}{
		{"production", EnvironmentProduction}, {"sandbox", EnvironmentSandbox},
		{EnvironmentSandbox, EnvironmentSandbox}, {nil, ""},
	} {
		cfg, err := ConfigFromMap(map[string]any{"environment": c.value})
		if err != nil || cfg.Environment != c.want {
			t.Errorf("environment %v: %q, %v; want %q", c.value, cfg.Environment, err, c.want)
		}
	}
	cfg, err := ConfigFromMap(map[string]any{})
	if err != nil || cfg.Environment != "" {
		t.Errorf("an absent environment: %q, %v", cfg.Environment, err)
	}
	// A present blank text is refused (only nil, or no key, is not set), typed or not.
	for _, value := range []any{"uat", "Sandbox", " sandbox", "", Environment(""), true, 1, 1.5} {
		_, err := ConfigFromMap(map[string]any{"environment": value})
		wantConfigurationError(t, err, "environment must be 'production' or 'sandbox'")
	}
}

func TestConfigStringShowsTheEnvironment(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Environment = EnvironmentSandbox
	if !strings.Contains(cfg.String(), `Environment: "sandbox"`) {
		t.Errorf("String() = %s", cfg.String())
	}
	if !strings.Contains(DefaultConfig().String(), `Environment: ""`) {
		t.Errorf("a config with no environment: %s", DefaultConfig().String())
	}
}

// ---- TRADESMART_ENVIRONMENT ----

func TestPlainConstructorIgnoresTheVariable(t *testing.T) {
	env := testEnv(t)
	for _, value := range []string{"sandbox", "uat"} {
		env.vars[environmentVar] = value
		c, err := newWithDeps("X", &Options{AccessToken: NewSecret("tok")}, nil, env)
		if err != nil {
			t.Fatalf("variable %q: %v", value, err)
		}
		if c.Environment() != EnvironmentProduction || c.Config().BaseURL != DefaultConfig().BaseURL {
			t.Errorf("variable %q: environment %q", value, c.Environment())
		}
		_ = c.Close()
	}
}

// sandboxVariables are the sandbox's variables, with synthetic values.
func sandboxVariables() map[string]string {
	return map[string]string{
		"TRADESMART_SANDBOX_CLIENT_ID": "SANDID1", "TRADESMART_SANDBOX_ACCESS_TOKEN": "sandbox-token-1",
		"TRADESMART_SANDBOX_APP_KEY": "sandbox-app-key-1", "TRADESMART_SANDBOX_SECRET_KEY": "sandbox-secret-1",
	}
}

// productionVariables are the production variables, with synthetic values.
func productionVariables() map[string]string {
	return map[string]string{
		"TRADESMART_CLIENT_ID": "PRODID1", "TRADESMART_ACCESS_TOKEN": "production-token-1",
		"TRADESMART_APP_KEY": "production-app-key-1", "TRADESMART_SECRET_KEY": "production-secret-1",
	}
}

func setAll(env *fakeEnvironment, groups ...map[string]string) {
	for _, group := range groups {
		for name, value := range group {
			env.vars[name] = value
		}
	}
}

func TestFromEnvTheVariableSelectsTheSandbox(t *testing.T) {
	env := testEnv(t)
	setAll(env, sandboxVariables())
	env.vars[environmentVar] = " Sandbox "
	c, err := fromEnvWithDeps(nil, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.Environment() != EnvironmentSandbox || c.Config().BaseURL != SandboxBaseURL {
		t.Errorf("environment %q, base URL %q", c.Environment(), c.Config().BaseURL)
	}
	s, err := streamFromEnvWithDeps(nil, env)
	if err != nil {
		t.Fatal(err)
	}
	if s.Environment() != EnvironmentSandbox || s.engine.cfg.WsURL != SandboxWsURL {
		t.Errorf("stream environment %q, ws URL %q", s.Environment(), s.engine.cfg.WsURL)
	}
}

func TestABadVariableIsRefusedNeverFallingBackToProduction(t *testing.T) {
	for _, value := range []string{"uat", "sandbox1", "prod", "ſandbox", "product\u0131on", "sand box"} {
		env := testEnv(t)
		setAll(env, productionVariables())
		env.vars[environmentVar] = value
		_, err := fromEnvWithDeps(nil, nil, env)
		wantConfigurationError(t, err, "TRADESMART_ENVIRONMENT must be 'production' or 'sandbox'")
		_, err = streamFromEnvWithDeps(nil, env)
		wantConfigurationError(t, err, "TRADESMART_ENVIRONMENT must be 'production' or 'sandbox'")
		// Also when the configuration sets the environment: a bad value is never ignored.
		cfg := sandboxConfig()
		_, err = fromEnvWithDeps(&FromEnvOptions{Config: cfg}, nil, env)
		wantConfigurationError(t, err, "TRADESMART_ENVIRONMENT must be 'production' or 'sandbox'")
	}
}

func TestABlankVariableIsUnsetAndProductionIsFine(t *testing.T) {
	for _, value := range []string{" \t", "", "PRODUCTION", " production\n"} {
		env := testEnv(t)
		setAll(env, productionVariables())
		env.vars[environmentVar] = value
		c, err := fromEnvWithDeps(nil, nil, env)
		if err != nil {
			t.Fatalf("variable %q: %v", value, err)
		}
		if c.Environment() != EnvironmentProduction {
			t.Errorf("variable %q: environment %q", value, c.Environment())
		}
		_ = c.Close()
	}
}

func TestAVariableNamingTheOtherEnvironmentThanTheConfigIsAConflict(t *testing.T) {
	for _, c := range []struct {
		config   Environment
		variable string
		message  string
	}{
		{EnvironmentProduction, " SANDBOX ", "TRADESMART_ENVIRONMENT=sandbox conflicts with the config's environment 'production'; remove one"},
		{EnvironmentSandbox, "Production", "TRADESMART_ENVIRONMENT=production conflicts with the config's environment 'sandbox'; remove one"},
	} {
		env := testEnv(t)
		setAll(env, productionVariables(), sandboxVariables())
		env.vars[environmentVar] = c.variable
		cfg := DefaultConfig()
		cfg.Environment = c.config
		_, err := fromEnvWithDeps(&FromEnvOptions{Config: &cfg}, nil, env)
		wantConfigurationError(t, err, c.message)
		_, err = streamFromEnvWithDeps(&StreamOptions{Config: &cfg}, env)
		wantConfigurationError(t, err, c.message)
	}
}

func TestAMatchingVariableIsFineAndANotSetConfigTakesTheVariable(t *testing.T) {
	env := testEnv(t)
	setAll(env, sandboxVariables())
	env.vars[environmentVar] = "sandbox"
	cfg := sandboxConfig()
	c, err := fromEnvWithDeps(&FromEnvOptions{Config: cfg}, nil, env)
	if err != nil || c.Environment() != EnvironmentSandbox {
		t.Fatalf("a matching variable: %v", err)
	}
	_ = c.Close()
	plain := DefaultConfig()
	plain.ReadTimeout = 20 * time.Second
	c, err = fromEnvWithDeps(&FromEnvOptions{Config: &plain}, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.Environment() != EnvironmentSandbox || c.Config().ReadTimeout != 20*time.Second || c.Config().WsURL != SandboxWsURL {
		t.Errorf("config = %v", c.Config())
	}
}

func TestAReusedProductionConfigConflictsWithTheSandboxVariable(t *testing.T) {
	resolved := newTestClientIn(t, nil).Config() // resolved: environment 'production'
	env := testEnv(t)
	setAll(env, sandboxVariables())
	env.vars[environmentVar] = "sandbox"
	_, err := fromEnvWithDeps(&FromEnvOptions{Config: &resolved}, nil, env)
	wantConfigurationError(t, err,
		"TRADESMART_ENVIRONMENT=sandbox conflicts with the config's environment 'production'; remove one")
}

func TestEnvironmentFromVariable(t *testing.T) {
	for _, c := range []struct {
		value string
		set   bool
		want  Environment
		ok    bool
	}{
		{"", false, "", true}, {"  ", true, "", true}, {"sandbox", true, EnvironmentSandbox, true},
		{" SaNdBoX\n", true, EnvironmentSandbox, true}, {"Production", true, EnvironmentProduction, true},
		{"uat", true, "", false}, {"ſandbox", true, "", false}, {"prodıuction", true, "", false},
	} {
		env := testEnv(t)
		if c.set {
			env.vars[environmentVar] = c.value
		}
		got, err := environmentFromVariable(env)
		if got != c.want || (err == nil) != c.ok {
			t.Errorf("%q: %q, %v; want %q, ok %v", c.value, got, err, c.want, c.ok)
		}
	}
}

func TestResolvingAResolvedConfigChangesNothing(t *testing.T) {
	for _, cfg := range []*ClientConfig{nil, sandboxConfig()} {
		first := newTestClientIn(t, cfg).Config()
		again, err := resolveConfigEnvironment(first, nil)
		if err != nil || again.String() != first.String() {
			t.Errorf("resolved twice: %v, %v", again, err)
		}
	}
}

// ---- variables and saved logins per environment ----

func TestSandboxIgnoresProductionVariables(t *testing.T) {
	prodFile := filepath.Join(t.TempDir(), "prod-token.json")
	env := testEnv(t)
	setAll(env, productionVariables(), sandboxVariables())
	env.vars["TRADESMART_TOKEN_FILE"] = prodFile
	env.vars[environmentVar] = "sandbox"
	issued := time.Now().Add(-time.Minute)
	saved := storedLogin{ClientID: "PRODID1", AccessToken: NewSecret("production-saved-1"), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(prodFile, saved, hostPlatform(), EnvironmentProduction); err != nil {
		t.Fatal(err)
	}

	c, err := fromEnvWithDeps(nil, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.ClientID() != "SANDID1" || c.Environment() != EnvironmentSandbox {
		t.Errorf("client id %q, environment %q", c.ClientID(), c.Environment())
	}
	if token, err := c.bearer("Test"); err != nil || token != "sandbox-token-1" {
		t.Errorf("token %q, %v", token, err)
	}
	if c.appKey.Reveal() != "sandbox-app-key-1" || c.secretKey.Reveal() != "sandbox-secret-1" {
		t.Error("the sandbox keys are not the sandbox variables")
	}
	if c.Config().BaseURL != SandboxBaseURL {
		t.Errorf("base URL = %q", c.Config().BaseURL)
	}
	s, err := streamFromEnvWithDeps(nil, env)
	if err != nil {
		t.Fatal(err)
	}
	if s.clientID != "SANDID1" || s.engine.creds.token.Reveal() != "sandbox-token-1" || s.engine.cfg.WsURL != SandboxWsURL {
		t.Errorf("stream: client id %q, ws URL %q", s.clientID, s.engine.cfg.WsURL)
	}

	// Without the sandbox variables nothing falls back to the production ones: the error names the
	// sandbox variable and the sandbox login command, no production variable, value or token file.
	for name := range sandboxVariables() {
		delete(env.vars, name)
	}
	for _, build := range map[string]func() error{
		"client": func() error { _, err := fromEnvWithDeps(nil, nil, env); return err },
		"stream": func() error { _, err := streamFromEnvWithDeps(nil, env); return err },
	} {
		err := build()
		var ce *ConfigurationError
		if !errors.As(err, &ce) {
			t.Fatalf("error = %v, want a *ConfigurationError", err)
		}
		message := err.Error()
		if !strings.Contains(message, "TRADESMART_SANDBOX_CLIENT_ID") || !strings.Contains(message, loginCommand(EnvironmentSandbox)) {
			t.Errorf("the message does not name the sandbox variable and login: %s", message)
		}
		for name, value := range productionVariables() {
			if strings.Contains(message, name) || strings.Contains(message, value) {
				t.Errorf("the message names production's %s: %s", name, message)
			}
		}
		if strings.Contains(strings.ReplaceAll(message, "sandbox-token.json", ""), "token.json") ||
			strings.Contains(message, prodFile) || strings.Contains(message, "production-saved-1") {
			t.Errorf("the message names the production token file: %s", message)
		}
	}
}

func TestSandboxUsesItsOwnSavedLogin(t *testing.T) {
	env := testEnv(t)
	delete(env.vars, tokenFileVar)
	env.vars[environmentVar] = "sandbox"
	path, err := resolveTokenPath(env, EnvironmentSandbox)
	if err != nil || filepath.Base(path) != "sandbox-token.json" {
		t.Fatalf("path %q, %v", path, err)
	}
	issued := time.Now().Add(-time.Minute)
	login := storedLogin{ClientID: "SANDID1", AccessToken: NewSecret("sandbox-saved-1"), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(path, login, hostPlatform(), EnvironmentSandbox); err != nil {
		t.Fatal(err)
	}
	c, err := fromEnvWithDeps(nil, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if token, err := c.bearer("Test"); c.ClientID() != "SANDID1" || err != nil || token != "sandbox-saved-1" {
		t.Errorf("client id %q, token %q, %v", c.ClientID(), token, err)
	}
}

func TestASandboxTokenNeedsTheSandboxClientID(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "PRODID1"
	env.vars["TRADESMART_SANDBOX_ACCESS_TOKEN"] = "sandbox-token-1"
	env.vars[environmentVar] = "sandbox"
	_, err := fromEnvWithDeps(nil, nil, env)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "TRADESMART_SANDBOX_ACCESS_TOKEN is set but TRADESMART_SANDBOX_CLIENT_ID is not") {
		t.Fatalf("error = %v", err)
	}
	if strings.Contains(err.Error(), "TRADESMART_CLIENT_ID") || strings.Contains(err.Error(), "TRADESMART_ACCESS_TOKEN") {
		t.Errorf("the message names production's variables: %v", err)
	}
}

func TestProductionIgnoresTheSandboxVariablesAndFile(t *testing.T) {
	env := testEnv(t)
	setAll(env, sandboxVariables())
	env.vars["TRADESMART_SANDBOX_TOKEN_FILE"] = filepath.Join(env.dir, "sandbox.json")
	_, err := fromEnvWithDeps(nil, nil, env)
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v", err)
	}
	message := err.Error()
	if !strings.Contains(message, "TRADESMART_CLIENT_ID is not set") ||
		strings.Contains(message, "TRADESMART_SANDBOX") || strings.Contains(message, "--sandbox") {
		t.Errorf("message = %s", message)
	}
}

func TestASandboxAppKeyWithoutATokenBuildsAClientWhoseFirstCallNamesTheSandboxLogin(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_SANDBOX_CLIENT_ID"] = "SANDID1"
	env.vars["TRADESMART_SANDBOX_APP_KEY"] = "sandbox-app-key-1"
	env.vars["TRADESMART_APP_KEY"] = "production-app-key-1"
	env.vars[environmentVar] = "sandbox"
	c, err := fromEnvWithDeps(nil, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if c.appKey.Reveal() != "sandbox-app-key-1" {
		t.Error("the app key is not the sandbox one")
	}
	_, err = c.bearer("Test")
	var auth *AuthenticationError
	if !errors.As(err, &auth) || !strings.Contains(err.Error(), loginCommand(EnvironmentSandbox)) ||
		strings.Contains(err.Error(), "TRADESMART_CLIENT_ID") {
		t.Errorf("the first call's error = %v", err)
	}
}

func TestTheSandboxTokenFileSitsBesideTheProductionOneAndIgnoresItsVariable(t *testing.T) {
	env := testEnv(t)
	delete(env.vars, tokenFileVar)
	production, err := resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	sandbox, err := resolveTokenPath(env, EnvironmentSandbox)
	if err != nil || sandbox != filepath.Join(filepath.Dir(production), "sandbox-token.json") {
		t.Errorf("sandbox path %q, production %q, %v", sandbox, production, err)
	}
	env.vars[tokenFileVar] = filepath.Join(env.dir, "mine.json")
	if again, err := resolveTokenPath(env, EnvironmentSandbox); err != nil || again != sandbox {
		t.Errorf("TRADESMART_TOKEN_FILE moved the sandbox file: %q, %v", again, err)
	}
	env.vars["TRADESMART_SANDBOX_TOKEN_FILE"] = filepath.Join(env.dir, "my-sandbox.json")
	if own, err := resolveTokenPath(env, EnvironmentSandbox); err != nil || own != filepath.Join(env.dir, "my-sandbox.json") {
		t.Errorf("the sandbox variable: %q, %v", own, err)
	}
	if prod, err := resolveTokenPath(env, EnvironmentProduction); err != nil || prod != filepath.Join(env.dir, "mine.json") {
		t.Errorf("the production path read the sandbox variable: %q, %v", prod, err)
	}
}

func TestASandboxTokenFileVariableNamesItsOwnVariableInItsError(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_SANDBOX_TOKEN_FILE"] = "bad\x00path"
	_, err := resolveTokenPath(env, EnvironmentSandbox)
	wantConfigurationError(t, err, "TRADESMART_SANDBOX_TOKEN_FILE is not a valid path; set it to the token file's path")
	delete(env.vars, "TRADESMART_SANDBOX_TOKEN_FILE")
	env.home = ""
	env.vars["XDG_CONFIG_HOME"], env.vars["APPDATA"] = "", ""
	_, err = resolveTokenPath(env, EnvironmentSandbox)
	if err == nil || !strings.Contains(err.Error(), "TRADESMART_SANDBOX_TOKEN_FILE") || strings.Contains(err.Error(), "TRADESMART_TOKEN_FILE") {
		t.Errorf("home folder error = %v", err)
	}
}

func TestCopiedProductionFileRefusedInSandbox(t *testing.T) {
	dir := t.TempDir()
	production := filepath.Join(dir, "prod", "token.json")
	issued := time.Now().Add(-time.Minute)
	saved := storedLogin{ClientID: "PRODID1", AccessToken: NewSecret("production-saved-1"), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(production, saved, hostPlatform(), EnvironmentProduction); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(production)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "environment") {
		t.Fatalf("a production file holds an environment field: %s", data)
	}
	copied := filepath.Join(dir, "sand", "sandbox-token.json")
	if err := os.MkdirAll(filepath.Dir(copied), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied, data, 0o600); err != nil { //nolint:gosec // a test file in a temp folder
		t.Fatal(err)
	}
	env := testEnv(t)
	env.vars["TRADESMART_SANDBOX_TOKEN_FILE"] = copied
	env.vars[environmentVar] = "sandbox"
	want := "the saved login at " + copied + " is for production; log in with: " + loginCommand(EnvironmentSandbox)
	for name, build := range map[string]func() error{
		"client": func() error { _, err := fromEnvWithDeps(nil, nil, env); return err },
		"stream": func() error { _, err := streamFromEnvWithDeps(nil, env); return err },
	} {
		err := build()
		var ce *ConfigurationError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error = %v, want it to hold %q", name, err, want)
			continue
		}
		if strings.Contains(err.Error(), "production-saved-1") {
			t.Errorf("%s: the message shows the saved token: %v", name, err)
		}
	}
}

func TestASandboxFileIsRefusedInProduction(t *testing.T) {
	env := testEnv(t)
	issued := time.Now().Add(-time.Minute)
	saved := storedLogin{ClientID: "SANDID1", AccessToken: NewSecret("sandbox-saved-1"), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(env.vars[tokenFileVar], saved, hostPlatform(), EnvironmentSandbox); err != nil {
		t.Fatal(err)
	}
	_, err := fromEnvWithDeps(nil, nil, env)
	want := "the saved login at " + env.vars[tokenFileVar] + " is for the sandbox; log in with: " + loginCommand(EnvironmentProduction)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error = %v, want it to hold %q", err, want)
	}
}

func TestTheSandboxTokenFileCarriesTheEnvironmentLastAndProductionNone(t *testing.T) {
	issued := time.Now().Add(-time.Minute)
	login := storedLogin{ClientID: "SANDID1", AccessToken: NewSecret("tok"), IssuedAt: issued, ExpiresAt: nextExpiry(issued)}
	dir := t.TempDir()
	for _, c := range []struct {
		environment Environment
		want        string
	}{{EnvironmentSandbox, `, "environment": "sandbox"}`}, {EnvironmentProduction, `"}`}} {
		path := filepath.Join(dir, string(c.environment)+".json")
		if err := writeTokenFile(path, login, hostPlatform(), c.environment); err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(path)
		if !strings.HasSuffix(string(data), c.want) || strings.Count(string(data), "environment") != strings.Count(c.want, "environment") {
			t.Errorf("%s file = %s", c.environment, data)
		}
	}
}

func TestAnInvalidEnvironmentFieldMakesTheSavedLoginUnusable(t *testing.T) {
	for _, value := range []any{"uat", " ", nil, 1, true, "ſandbox"} {
		path := filepath.Join(t.TempDir(), "token.json")
		issued := time.Now().Add(-time.Minute)
		writeRawTokenFile(t, path, map[string]any{"client_id": "X1", "access_token": tokenValue,
			"issued_at": tokenTimeText(issued), "expires_at": tokenTimeText(nextExpiry(issued)), "environment": value})
		for _, e := range []Environment{EnvironmentProduction, EnvironmentSandbox} {
			_, err := readTokenFile(path, time.Now(), hostPlatform(), e)
			wantConfigurationError(t, err, "the saved login at "+path+" has an invalid 'environment'")
		}
	}
	// The field is trimmed and its case ignored.
	path := filepath.Join(t.TempDir(), "token.json")
	issued := time.Now().Add(-time.Minute)
	writeRawTokenFile(t, path, map[string]any{"client_id": "X1", "access_token": tokenValue,
		"issued_at": tokenTimeText(issued), "expires_at": tokenTimeText(nextExpiry(issued)), "environment": " Sandbox\n"})
	if login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentSandbox); err != nil || login == nil {
		t.Errorf("a padded field: %v", err)
	}
}

func TestSaveAndLogoutJudgeOnlyAFileWhoseEnvironmentIsKnown(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	production := write("p.json", `{"client_id": "X1"}`)
	sandbox := write("s.json", `{"client_id": "X1", "environment": "Sandbox"}`)
	unknown := write("u.json", `{"client_id": "X1", "environment": "uat"}`)
	notJSON := write("n.json", `{nope`)
	missing := filepath.Join(dir, "none.json")
	arg := func(path string) string { a, _ := commandArg(path, hostPlatform()); return a }
	if got := refuseSave(production, EnvironmentSandbox, hostPlatform(), false); got != production+" holds a production login; use another --token-file, or remove it with: "+goCommand+" logout --token-file "+arg(production) {
		t.Errorf("save over production: %q", got)
	}
	if got := refuseSave(sandbox, EnvironmentProduction, hostPlatform(), true); got != sandbox+" holds a sandbox login; use another --token-file, or remove it with: "+goCommand+" logout --sandbox --token-file "+arg(sandbox)+" (unset TRADESMART_ENVIRONMENT first)" {
		t.Errorf("save over the sandbox: %q", got)
	}
	if got := refuseLogout(production, EnvironmentSandbox, hostPlatform(), true); got != production+" holds a production login; not removed; remove it with: "+goCommand+" logout --token-file "+arg(production)+" (unset TRADESMART_ENVIRONMENT first)" {
		t.Errorf("logout of production: %q", got)
	}
	if got := refuseLogout(sandbox, EnvironmentProduction, hostPlatform(), false); got != sandbox+" holds a sandbox login; not removed; remove it with: "+goCommand+" logout --sandbox --token-file "+arg(sandbox) {
		t.Errorf("logout of the sandbox: %q", got)
	}
	for _, path := range []string{unknown, notJSON, missing} {
		for _, e := range []Environment{EnvironmentProduction, EnvironmentSandbox} {
			if got := refuseSave(path, e, hostPlatform(), false) + refuseLogout(path, e, hostPlatform(), false); got != "" {
				t.Errorf("%s in %s: %q", filepath.Base(path), e, got)
			}
		}
	}
	for _, c := range []struct {
		path string
		e    Environment
	}{{production, EnvironmentProduction}, {sandbox, EnvironmentSandbox}} {
		if got := refuseSave(c.path, c.e, hostPlatform(), false) + refuseLogout(c.path, c.e, hostPlatform(), false); got != "" {
			t.Errorf("the same environment: %q", got)
		}
	}
}

func TestTheVariablesLoginCommandsAndWordsOfEachEnvironment(t *testing.T) {
	p, s := variablesFor(EnvironmentProduction), variablesFor(EnvironmentSandbox)
	if p.clientID != "TRADESMART_CLIENT_ID" || p.accessToken != "TRADESMART_ACCESS_TOKEN" || p.appKey != "TRADESMART_APP_KEY" ||
		p.secretKey != "TRADESMART_SECRET_KEY" || p.tokenFile != "TRADESMART_TOKEN_FILE" {
		t.Errorf("production variables = %+v", p)
	}
	if s.clientID != "TRADESMART_SANDBOX_CLIENT_ID" || s.accessToken != "TRADESMART_SANDBOX_ACCESS_TOKEN" ||
		s.appKey != "TRADESMART_SANDBOX_APP_KEY" || s.secretKey != "TRADESMART_SANDBOX_SECRET_KEY" ||
		s.tokenFile != "TRADESMART_SANDBOX_TOKEN_FILE" {
		t.Errorf("sandbox variables = %+v", s)
	}
	if !strings.HasSuffix(loginCommand(EnvironmentSandbox), " login --sandbox") ||
		!strings.HasSuffix(loginCommand(EnvironmentProduction), " login") ||
		cliLoginCommand(EnvironmentSandbox) != "tradesmart login --sandbox" || cliLoginCommand(EnvironmentProduction) != "tradesmart login" {
		t.Errorf("login commands: %q, %q", loginCommand(EnvironmentProduction), loginCommand(EnvironmentSandbox))
	}
	if strings.Contains(loginHintOf(EnvironmentProduction), "--sandbox") {
		t.Errorf("the production hint names --sandbox: %s", loginHintOf(EnvironmentProduction))
	}
	for _, want := range []string{loginCommand(EnvironmentSandbox), "python -m tradesmart login --sandbox", "npx tradesmart login --sandbox"} {
		if !strings.Contains(loginHintOf(EnvironmentSandbox), want) {
			t.Errorf("the sandbox hint lacks %q: %s", want, loginHintOf(EnvironmentSandbox))
		}
	}
	if loginHintOf(EnvironmentProduction) != loginHint {
		t.Error("loginHint is not the production hint")
	}
}

// ---- streams ----

func TestStreamFromSandboxClientUsesSandboxWs(t *testing.T) {
	client, err := newWithDeps("SANDID1", &Options{AccessToken: NewSecret("sandbox-token-1"), Config: sandboxConfig()}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	stream, err := StreamFromClient(client, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stream.Environment() != EnvironmentSandbox {
		t.Errorf("Environment() = %q", stream.Environment())
	}
	if got := stream.engine.cfg.WsURL; got != SandboxWsURL {
		t.Errorf("the stream's ws URL = %q, want the sandbox's", got)
	}
	if got := stream.engine.creds.token.Reveal(); got != "sandbox-token-1" {
		t.Errorf("the stream logs in with the token %q, want the client's", got)
	}
	if got, want := stream.String(), "TradeSmartStream(client_id=SANDID1, environment=sandbox, state=DISCONNECTED)"; got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestStreamFromClientResolvesAPassedConfigInTheClientEnvironment(t *testing.T) {
	client, err := newWithDeps("SANDID1", &Options{AccessToken: NewSecret("tok"), Config: sandboxConfig()}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	passed := DefaultConfig()
	passed.HeartbeatInterval = 3 * time.Second
	stream, err := StreamFromClient(client, &StreamOptions{Config: &passed})
	if err != nil {
		t.Fatal(err)
	}
	if stream.Environment() != EnvironmentSandbox || stream.engine.cfg.WsURL != SandboxWsURL ||
		stream.engine.cfg.HeartbeatInterval != 3*time.Second {
		t.Errorf("environment %q, ws URL %q, heartbeat %v", stream.Environment(), stream.engine.cfg.WsURL, stream.engine.cfg.HeartbeatInterval)
	}
}

func TestStreamFromClientRefusesTheOtherEnvironment(t *testing.T) {
	client, err := newWithDeps("SANDID1", &Options{AccessToken: NewSecret("tok"), Config: sandboxConfig()}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	passed := DefaultConfig()
	passed.Environment = EnvironmentProduction
	_, err = StreamFromClient(client, &StreamOptions{Config: &passed})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %v, want a *ConfigurationError", err)
	}
	production := newTestClientIn(t, nil)
	other := DefaultConfig()
	other.Environment = EnvironmentSandbox
	if _, err = StreamFromClient(production, &StreamOptions{Config: &other}); !errors.As(err, &ce) {
		t.Errorf("a production client's stream in the sandbox: %v", err)
	}
}

func TestStreamConstructorAndFromEnvInSandbox(t *testing.T) {
	plain, err := NewStream("SANDID1", "tok", &StreamOptions{Config: sandboxConfig()})
	if err != nil {
		t.Fatal(err)
	}
	if plain.Environment() != EnvironmentSandbox || plain.engine.cfg.WsURL != SandboxWsURL {
		t.Errorf("NewStream: %q, %q", plain.Environment(), plain.engine.cfg.WsURL)
	}
	production, err := NewStream("X", "tok", nil)
	if err != nil || production.Environment() != EnvironmentProduction || production.engine.cfg.WsURL != DefaultConfig().WsURL {
		t.Errorf("a production stream: %v", err)
	}
	if got := production.String(); got != "TradeSmartStream(client_id=X, environment=production, state=DISCONNECTED)" {
		t.Errorf("String() = %q", got)
	}
	withToken, err := NewStreamWithToken("X", mustAccessToken(t, "tok"), &StreamOptions{Config: sandboxConfig()})
	if err != nil || withToken.Environment() != EnvironmentSandbox {
		t.Errorf("NewStreamWithToken: %v", err)
	}
}

func TestAStreamRefusesTheProductionHostInTheSandbox(t *testing.T) {
	cfg := sandboxConfig()
	// An address equal to its default is replaced; a production host kept by hand is refused.
	cfg.WsURL = "wss://" + productionHost + "/NorenWSAPI"
	_, err := NewStream("X", "tok", &StreamOptions{Config: cfg})
	wantConfigurationError(t, err, "environment 'sandbox' cannot use the production host in ws_url")
}

// ---- reuse and logging ----

func TestResolvedConfigReusedStaysSandbox(t *testing.T) {
	first := newTestClientIn(t, sandboxConfig())
	reused := first.Config() // a struct copy of the resolved configuration
	reused.ReadTimeout = 20 * time.Second
	second := newTestClientIn(t, &reused)
	if second.Environment() != EnvironmentSandbox {
		t.Errorf("the second client's environment is %q", second.Environment())
	}
	if addressesOf(second.Config()) != addressesOf(first.Config()) {
		t.Errorf("addresses: %v, want %v", addressesOf(second.Config()), addressesOf(first.Config()))
	}
	want := [4]string{SandboxBaseURL, SandboxWsURL, SandboxAuthorizeURL, SandboxScriptMasterBaseURL}
	if addressesOf(second.Config()) != want {
		t.Errorf("addresses: %v, want the sandbox's %v", addressesOf(second.Config()), want)
	}
	if second.Config().ReadTimeout != 20*time.Second {
		t.Errorf("ReadTimeout = %v", second.Config().ReadTimeout)
	}
	// Through FromEnv and a stream too.
	env := testEnv(t)
	setAll(env, sandboxVariables())
	third, err := fromEnvWithDeps(&FromEnvOptions{Config: &reused}, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = third.Close() }()
	if third.Environment() != EnvironmentSandbox || addressesOf(third.Config()) != want {
		t.Errorf("FromEnv: %q, %v", third.Environment(), addressesOf(third.Config()))
	}
	stream, err := NewStream("X", "tok", &StreamOptions{Config: &reused})
	if err != nil || stream.Environment() != EnvironmentSandbox || stream.engine.cfg.WsURL != SandboxWsURL {
		t.Errorf("NewStream: %v", err)
	}
}

func TestClientsShowTheirEnvironmentInString(t *testing.T) {
	sandbox := newTestClientIn(t, sandboxConfig())
	if got := sandbox.String(); got != "TradeSmart(client_id=X, environment=sandbox)" {
		t.Errorf("String() = %q", got)
	}
	production := newTestClientIn(t, nil)
	if got := production.String(); got != "TradeSmart(client_id=X, environment=production)" {
		t.Errorf("String() = %q", got)
	}
	if got := sandbox.GoString(); got != sandbox.String() {
		t.Errorf("GoString() = %q", got)
	}
}

func TestASandboxClientAndStreamEachLogOneInfoLine(t *testing.T) {
	logs := newLogRecorder()
	logger := slog.New(logs)
	cfg := sandboxConfig()
	line := "sandbox environment: REST host " + sandboxHostName(t)
	count := func() int { return len(logs.of(logRoot, slog.LevelInfo)) }

	c, err := newWithDeps("X", &Options{Config: cfg, AccessToken: NewSecret("tok"), Logger: logger}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if got := logs.of(logRoot, slog.LevelInfo); len(got) != 1 || got[0] != line {
		t.Fatalf("client: %q, want [%q]", got, line)
	}
	if _, err := NewStream("X", "tok", &StreamOptions{Config: cfg, Logger: logger}); err != nil || count() != 2 {
		t.Errorf("NewStream: %v, %d lines", err, count())
	}
	if _, err := StreamFromClient(c, nil); err != nil || count() != 3 {
		t.Errorf("StreamFromClient: %v, %d lines", err, count())
	}
	env := testEnv(t)
	setAll(env, sandboxVariables())
	env.vars[environmentVar] = "sandbox"
	fromEnv, err := fromEnvWithDeps(&FromEnvOptions{Logger: logger}, nil, env)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fromEnv.Close() }()
	if count() != 4 {
		t.Errorf("FromEnv: %d lines, want one more", count())
	}
	if _, err := streamFromEnvWithDeps(&StreamOptions{Logger: logger}, env); err != nil || count() != 5 {
		t.Errorf("StreamFromEnv: %v, %d lines", err, count())
	}
}

func TestAProductionClientLogsNoEnvironmentLine(t *testing.T) {
	logs := newLogRecorder()
	c, err := newWithDeps("X", &Options{AccessToken: NewSecret("tok"), Logger: slog.New(logs)}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if _, err := NewStream("X", "tok", &StreamOptions{Logger: slog.New(logs)}); err != nil {
		t.Fatal(err)
	}
	if got := logs.all(); len(got) != 0 {
		t.Errorf("a production client or stream logged %v", got)
	}
}

func TestTheLoggedHostIsLowerCaseWithoutPortOrUser(t *testing.T) {
	logs := newLogRecorder()
	cfg := sandboxConfig()
	cfg.BaseURL = "https://user:pw@Proxy.Example:8443/api"
	c, err := newWithDeps("X", &Options{Config: cfg, AccessToken: NewSecret("tok"), Logger: slog.New(logs)}, nil, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if got := logs.of(logRoot, slog.LevelInfo); len(got) != 1 || got[0] != "sandbox environment: REST host proxy.example" {
		t.Errorf("lines = %q", got)
	}
}

func TestTheRefusalTexts(t *testing.T) {
	if got := saveRefusal("/p", EnvironmentSandbox, "'/p'", false); got != "/p holds a sandbox login; use another --token-file, or remove it with: "+goCommand+" logout --sandbox --token-file '/p'" {
		t.Errorf("saveRefusal = %q", got)
	}
	if got := logoutRefusal("/p", EnvironmentProduction, "'/p'", true); got != "/p holds a production login; not removed; remove it with: "+goCommand+" logout --token-file '/p' (unset TRADESMART_ENVIRONMENT first)" {
		t.Errorf("logoutRefusal = %q", got)
	}
	// A path only PowerShell can take as quoted is marked so, before the suffix.
	if got := refusalPathArg(`C:\Users\a$b\token.json`, platformWindows); got != `'C:\Users\a$b\token.json' (PowerShell)` {
		t.Errorf("refusalPathArg = %q", got)
	}
	if got := refusalPathArg(`C:\Users\A B\token.json`, platformWindows); got != `"C:\Users\A B\token.json"` {
		t.Errorf("refusalPathArg = %q", got)
	}
	if describeEnvironment(EnvironmentSandbox) != "the sandbox" || describeEnvironment(EnvironmentProduction) != "production" {
		t.Error("describeEnvironment")
	}
}

// mustAccessToken is an access token issued now with the synthetic text.
func mustAccessToken(t *testing.T, text string) AccessToken {
	t.Helper()
	token, err := NewAccessToken(text, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestBuildAuthorizeURLFollowsTheEnvironment(t *testing.T) {
	// A sandbox config left at the production default gets the sandbox login page, never the production one.
	cfg := *sandboxConfig()
	got, err := BuildAuthorizeURL(cfg, "app-key-1")
	if err != nil || got != SandboxAuthorizeURL+"?client_id=app-key-1" {
		t.Errorf("sandbox default: %q, %v", got, err)
	}
	// Production and not set keep the production address.
	for _, e := range []Environment{"", EnvironmentProduction} {
		plain := DefaultConfig()
		plain.Environment = e
		got, err := BuildAuthorizeURL(plain, "app-key-1")
		if err != nil || got != DefaultConfig().AuthorizeURL+"?client_id=app-key-1" {
			t.Errorf("environment %q: %q, %v", e, got, err)
		}
	}
	// A hand-set address in the sandbox is kept.
	cfg.AuthorizeURL = "https://proxy.example/login"
	if got, err := BuildAuthorizeURL(cfg, "k"); err != nil || got != "https://proxy.example/login?client_id=k" {
		t.Errorf("hand-set address: %q, %v", got, err)
	}
	// The production host in the sandbox is refused, in the login address and in the other fields.
	for _, field := range []string{"base_url", "ws_url", "authorize_url"} {
		bad := *sandboxConfig()
		switch field {
		case "base_url":
			bad.BaseURL = DefaultConfig().BaseURL + "/x"
		case "ws_url":
			bad.WsURL = "wss://" + productionHost + "/x"
		default:
			bad.AuthorizeURL = DefaultConfig().AuthorizeURL + "/x"
		}
		_, err := BuildAuthorizeURL(bad, "k")
		wantConfigurationError(t, err, "environment 'sandbox' cannot use the production host in "+field)
	}
	// An unknown environment is refused with the pinned text.
	unknown := DefaultConfig()
	unknown.Environment = "uat"
	if _, err := BuildAuthorizeURL(unknown, "k"); err == nil {
		t.Error("an unknown environment was accepted")
	} else {
		wantConfigurationError(t, err, "environment must be 'production' or 'sandbox'")
	}
}
