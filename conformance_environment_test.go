package tradesmart

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestConformanceEnvironment runs every case of environment.json (contract sections 6.8 and 4.2), the
// environment switch. The kinds of case: resolve (a configuration, optionally TRADESMART_ENVIRONMENT, built by
// the plain constructor or by FromEnv, for a client or a stream, with the warnings logged while it was
// built), variables (which variables each environment reads, for a client and a stream, and the notes a
// FromEnv error ends with), token_file (the default file names, and the token file's environment on read,
// save and logout), auth_note, server_auth and generate_session (the environment note on an authentication
// refusal the server sent). The vectors' messages name the Python login and logout commands; this SDK's
// commands are mapped back to them. The environment is always an injected fake, never the process's.
func TestConformanceEnvironment(t *testing.T) {
	vectors := loadVectors(t, "environment.json")
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vectors.Cases {
		runVector(t, "environment.json", c.Name, func(t *testing.T) {
			input := mustObject(t, c.Input)
			function, _ := input.Get("function")
			var got map[string]any
			switch function {
			case "resolve":
				got = vectorResolve(t, input)
			case "variables":
				got = vectorVariables(t, input)
			case "token_file":
				got = vectorTokenFile(t, input)
			case "auth_note":
				got = vectorAuthNote(t, input)
			case "server_auth":
				got = vectorServerAuth(t, input)
			case "generate_session":
				got = vectorGenerateSession(t, input)
			default:
				t.Fatalf("unknown function %v", function)
			}
			want := unmarkHosts(vectorExpected(t, mustObject(t, c.Expected))).(map[string]any)
			if !sameVectorValue(want, got) {
				t.Errorf("expected %s, got %s", showVectorValue(want), showVectorValue(got))
			}
		})
	}
}

// vectorSandboxHost is the sandbox host, the host of SandboxBaseURL: the vectors write it <sandbox-host>
// (<SANDBOX-HOST> in upper case), since published material names it only inside the three sandbox URLs.
func vectorSandboxHost() string {
	u, err := url.Parse(SandboxBaseURL)
	if err != nil {
		panic(err)
	}
	return u.Hostname()
}

// unmarkHosts replaces the sandbox-host placeholders in every string of v (maps and lists included).
func unmarkHosts(v any) any {
	switch value := v.(type) {
	case string:
		host := vectorSandboxHost()
		return strings.NewReplacer("<sandbox-host>", host, "<SANDBOX-HOST>", strings.ToUpper(host)).Replace(value)
	case map[string]any:
		out := make(map[string]any, len(value))
		for key, item := range value {
			out[key] = unmarkHosts(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = unmarkHosts(item)
		}
		return out
	default:
		return v
	}
}

// vectorExpected turns an expected object into plain maps and lists.
func vectorExpected(t *testing.T, o *RawObject) map[string]any {
	t.Helper()
	out := map[string]any{}
	for _, key := range o.Keys() {
		value, _ := o.Get(key)
		out[key] = plainVectorValue(value)
	}
	return out
}

// plainVectorValue turns a parsed value into plain maps and lists.
func plainVectorValue(v any) any {
	switch value := v.(type) {
	case *RawObject:
		out := map[string]any{}
		for _, key := range value.Keys() {
			item, _ := value.Get(key)
			out[key] = plainVectorValue(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = plainVectorValue(item)
		}
		return out
	default:
		return v
	}
}

// sameVectorValue compares an expected value with a plain one. Numbers compare by value (the vectors' are
// json.Number or float64, the runner's int).
func sameVectorValue(want, got any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok || len(g) != len(w) {
			return false
		}
		for key, value := range w {
			other, present := g[key]
			if !present || !sameVectorValue(value, other) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		return ok && slices.EqualFunc(w, g, sameVectorValue)
	case string, bool, nil:
		return want == got
	default:
		return fmt.Sprint(want) == fmt.Sprint(got)
	}
}

func showVectorValue(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return err.Error()
	}
	return string(data)
}

// vectorSyntheticCredentials are the values both environments' variables hold in every resolve case.
func vectorSyntheticCredentials() map[string]string {
	return map[string]string{
		"TRADESMART_CLIENT_ID":            "PRODID1",
		"TRADESMART_ACCESS_TOKEN":         "production-token-1",
		"TRADESMART_SANDBOX_CLIENT_ID":    "SANDID1",
		"TRADESMART_SANDBOX_ACCESS_TOKEN": "sandbox-token-1",
	}
}

// vectorConfig is the configuration of input.config (its sandbox-host placeholders replaced), or the
// *ConfigurationError ConfigFromMap returns.
func vectorConfig(t *testing.T, input *RawObject) (ClientConfig, error) {
	t.Helper()
	configValue, _ := input.Get("config")
	values := map[string]any{}
	configObject := mustObject(t, configValue)
	for _, key := range configObject.Keys() {
		value, _ := configObject.Get(key)
		values[key] = unmarkHosts(value)
	}
	return ConfigFromMap(values)
}

// configurationFailure is the expected form of a *ConfigurationError.
func configurationFailure(t *testing.T, err error) map[string]any {
	t.Helper()
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("error %v is not a *ConfigurationError", err)
	}
	return map[string]any{"error": "ConfigurationError", "message": err.Error()}
}

// ---- resolve ----

func vectorResolve(t *testing.T, input *RawObject) map[string]any {
	t.Helper()
	env := testEnv(t)
	for name, value := range vectorSyntheticCredentials() {
		env.vars[name] = value
	}
	if variable, _ := input.Get("variable"); variable != nil {
		// The plain constructor never reads it, even a bad one: it is in the injected environment too.
		env.vars[environmentVar] = variable.(string)
	}
	fromEnv, _ := input.Get("from_env")
	stream, _ := input.Get("stream")
	config, err := vectorConfig(t, input)
	if err != nil {
		return configurationFailure(t, err)
	}
	rec := newLogRecorder()
	logger := slog.New(rec)
	var resolved ClientConfig
	var environment Environment
	if stream == true {
		var s *TradeSmartStream
		if fromEnv == true {
			s, err = streamFromEnvWithDeps(&StreamOptions{Config: &config, Logger: logger}, env)
		} else {
			s, err = NewStream("X", "tok", &StreamOptions{Config: &config, Logger: logger})
		}
		if err != nil {
			return configurationFailure(t, err)
		}
		resolved, environment = s.engine.cfg, s.Environment()
	} else {
		var client *TradeSmart
		if fromEnv == true {
			client, err = fromEnvWithDeps(&FromEnvOptions{Config: &config, Logger: logger}, nil, env)
		} else {
			client, err = newWithDeps("X", &Options{Config: &config, Logger: logger}, nil, env)
		}
		if err != nil {
			return configurationFailure(t, err)
		}
		defer func() { _ = client.Close() }()
		resolved, environment = client.Config(), client.Environment()
	}
	// The records at WARNING or above on the main logger while it was built, in order.
	warnings := []any{}
	for _, r := range rec.all() {
		if r.logger == logRoot && r.level >= slog.LevelWarn {
			warnings = append(warnings, r.msg)
		}
	}
	return map[string]any{
		"base_url": resolved.BaseURL, "ws_url": resolved.WsURL, "authorize_url": resolved.AuthorizeURL,
		"script_master_base_url": resolved.ScriptMasterBaseURL, "environment": string(environment),
		"warnings": warnings,
	}
}

// ---- variables ----

// vectorFromEnvNotes are the pinned notes a FromEnv error may end with, as the vectors write them.
var vectorFromEnvNotes = []string{
	" (selected by TRADESMART_ENVIRONMENT=sandbox; unset it, or set it to production, for your live account)",
	" (a sandbox login exists at <path>; for the sandbox set environment sandbox or TRADESMART_ENVIRONMENT=sandbox)",
	" (a sandbox login exists at <path>; for the sandbox set environment sandbox in the config)",
}

func vectorVariables(t *testing.T, input *RawObject) map[string]any {
	t.Helper()
	env := testEnv(t)
	delete(env.vars, tokenFileVar) // no production token file variable: the defaults lie in the temp folders
	defaultFile, err := resolveTokenPath(&hidingTokenFiles{environment: env}, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	// <token-folder>: the per-user default token folder, where the saved files are written.
	tokenFolder := filepath.Dir(defaultFile)
	set, _ := input.Get("set")
	setObject := mustObject(t, set)
	for _, key := range setObject.Keys() {
		value, _ := setObject.Get(key)
		env.vars[key] = strings.ReplaceAll(value.(string), "<token-folder>", tokenFolder)
	}
	if variable, _ := input.Get("variable"); variable != nil {
		env.vars[environmentVar] = variable.(string)
	}
	if saved, present := input.Get("saved"); present {
		savedObject := mustObject(t, saved)
		for _, name := range savedObject.Keys() {
			existing, _ := savedObject.Get(name)
			vectorWriteExisting(t, filepath.Join(tokenFolder, name), existing)
		}
	}
	config, err := vectorConfig(t, input)
	if err != nil {
		t.Fatal(err)
	}
	stream, _ := input.Get("stream")
	got := map[string]any{}
	if stream == true {
		var s *TradeSmartStream
		s, err = streamFromEnvWithDeps(&StreamOptions{Config: &config}, env)
		if err == nil {
			got["environment"] = string(s.Environment())
			got["client_id"] = s.clientID
			got["access_token"] = s.engine.creds.token.Reveal()
		}
	} else {
		var c *TradeSmart
		c, err = fromEnvWithDeps(&FromEnvOptions{Config: &config}, nil, env)
		if err == nil {
			defer func() { _ = c.Close() }()
			got["environment"] = string(c.Environment())
			got["client_id"] = c.ClientID()
			token, tokenErr := c.bearer("Test")
			if tokenErr != nil {
				got["access_token"] = nil // an App Key without a token builds a client; its first call names why
			} else {
				got["access_token"] = token
			}
			got["app_key"] = nilIfEmpty(c.appKey.Reveal())
			got["secret_key"] = nilIfEmpty(c.secretKey.Reveal())
		}
	}
	if err == nil {
		return got
	}
	kind := "ConfigurationError"
	var ae *AuthenticationError
	var ce *ConfigurationError
	switch {
	case errors.As(err, &ae):
		kind = "AuthenticationError"
	case !errors.As(err, &ce):
		t.Fatalf("error %v is neither a *ConfigurationError nor an *AuthenticationError", err)
	}
	message := err.Error()
	login := loginFor(message)
	text := strings.ReplaceAll(message, filepath.Join(tokenFolder, "sandbox-token.json"), "<path>")
	var endsWith any
	for _, note := range vectorFromEnvNotes {
		if strings.HasSuffix(text, note) {
			endsWith = note
		}
	}
	return map[string]any{"error": kind, "names": variableNamesIn(message), "login_for": login,
		"login_count": loginCount(message, login), "ends_with": endsWith}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// variableNamesIn lists, sorted, the TRADESMART_* variables a message names.
func variableNamesIn(message string) []any {
	names := []string{environmentVar}
	for _, e := range []Environment{EnvironmentProduction, EnvironmentSandbox} {
		v := variablesFor(e)
		names = append(names, v.clientID, v.accessToken, v.appKey, v.secretKey, v.tokenFile)
	}
	found := []any{}
	for _, name := range slices.Sorted(slices.Values(names)) {
		if strings.Contains(message, name) {
			found = append(found, name)
		}
	}
	return found
}

// loginFor says whose login command a message names: the sandbox's (checked first, it holds the other as a
// prefix), production's, or none.
func loginFor(message string) any {
	switch {
	case strings.Contains(message, loginCommand(EnvironmentSandbox)):
		return "sandbox"
	case strings.Contains(message, loginCommand(EnvironmentProduction)):
		return "production"
	}
	return nil
}

// loginCount is how many times a message names this SDK's login command of login (never a second login
// hint); 0 when it names none.
func loginCount(message string, login any) int {
	switch login {
	case "sandbox":
		return strings.Count(message, loginCommand(EnvironmentSandbox))
	case "production":
		return strings.Count(message, loginCommand(EnvironmentProduction)) -
			strings.Count(message, loginCommand(EnvironmentSandbox))
	}
	return 0
}

// ---- token_file ----

// inPythonWords maps this SDK's login and logout commands to the Python ones the vectors name.
func inPythonWords(text string) string {
	// One pass: a replaced text is not scanned again.
	return strings.NewReplacer(goCommand+" login", "python -m tradesmart login",
		goCommand+" logout", "python -m tradesmart logout",
		cliProg+" login", "python -m tradesmart login", cliProg+" logout", "python -m tradesmart logout").Replace(text)
}

func vectorEnvironment(input *RawObject) Environment {
	if value, _ := input.Get("environment"); value == "sandbox" {
		return EnvironmentSandbox
	}
	return EnvironmentProduction
}

// vectorLoginContent is a valid login with the case's extra fields.
func vectorLoginContent(t *testing.T, extra *RawObject) []byte {
	t.Helper()
	content := map[string]any{
		"client_id": "TEST123", "access_token": "synthetic-token",
		"issued_at": "2026-11-10T09:15:30+05:30", "expires_at": "2026-11-11T06:00:00+05:30",
	}
	for _, key := range extra.Keys() {
		content[key], _ = extra.Get(key)
	}
	data, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// vectorWriteExisting writes existing at path, owner-only: nil no file, "not_json" a file that is not JSON,
// else the extra fields of a login ({} a production login of released versions).
func vectorWriteExisting(t *testing.T, path string, existing any) {
	t.Helper()
	var data []byte
	switch value := existing.(type) {
	case nil:
		return
	case string:
		if value != "not_json" {
			t.Fatalf("unknown existing %q", value)
		}
		data = []byte("{not json")
	case *RawObject:
		data = vectorLoginContent(t, value)
	default:
		t.Fatalf("unknown existing %v", existing)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func vectorTokenFile(t *testing.T, input *RawObject) map[string]any {
	t.Helper()
	operation, _ := input.Get("operation")
	environment := vectorEnvironment(input)
	env := testEnv(t)
	got := map[string]any{}
	if operation == "default_path" {
		delete(env.vars, tokenFileVar)
		set, _ := input.Get("set")
		setObject := mustObject(t, set)
		for _, key := range setObject.Keys() {
			value, _ := setObject.Get(key)
			env.vars[key] = value.(string)
		}
		file, err := resolveTokenPath(env, environment)
		if err != nil {
			t.Fatal(err)
		}
		// The default lies in the production default's folder; a variable names its own file.
		defaultFile, err := resolveTokenPath(&hidingTokenFiles{environment: env}, EnvironmentProduction)
		if err != nil {
			t.Fatal(err)
		}
		got["name"] = filepath.Base(file)
		got["from"] = "variable"
		if filepath.Dir(file) == filepath.Dir(defaultFile) {
			got["from"] = "default"
		}
		return got
	}
	tokenFile := filepath.Join(t.TempDir(), "vectors", "token-file.json")
	if operation == "keys_file_name" {
		got["name"] = filepath.Base(keyFilePath(tokenFile, environment))
		return got
	}
	if operation == "write" {
		issued := mustTime(t, "2026-11-10T09:15:30+05:30")
		login := storedLogin{ClientID: "TEST123", AccessToken: NewSecret("synthetic-token"), IssuedAt: issued,
			ExpiresAt: nextExpiry(issued)}
		if err := writeTokenFile(tokenFile, login, hostPlatform(), environment); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(tokenFile)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := parseJSON(data)
		if err != nil {
			t.Fatal(err)
		}
		object := mustObject(t, tree)
		keys := []any{}
		for _, key := range object.Keys() {
			keys = append(keys, key)
		}
		got["keys"] = keys
		got["environment"], _ = object.Get("environment")
		return got
	}
	existing, _ := input.Get("existing")
	vectorWriteExisting(t, tokenFile, existing)
	// The path as one command-line argument, as the login command quotes it: replaced first.
	pathArg, _ := commandArg(tokenFile, hostPlatform())
	say := func(text string) string {
		return inPythonWords(strings.ReplaceAll(strings.ReplaceAll(text, pathArg, "<path-arg>"), tokenFile, "<path>"))
	}
	switch operation {
	case "read":
		login, err := readTokenFile(tokenFile, time.Date(2026, 11, 10, 4, 0, 0, 0, time.UTC), hostPlatform(), environment)
		if err != nil {
			var ce *ConfigurationError
			if !errors.As(err, &ce) {
				t.Fatalf("error %v is not a *ConfigurationError", err)
			}
			return map[string]any{"error": "invalid", "message": say(err.Error())}
		}
		got["client_id"] = login.ClientID
	case "save", "logout":
		// The refusal ends with the suffix exactly when TRADESMART_ENVIRONMENT is set and not blank, whatever
		// --sandbox (input.sandbox_flag) says.
		variable, _ := input.Get("variable")
		text, isText := variable.(string)
		variableSet := isText && pyStrip(text) != ""
		refusal := refuseSave(tokenFile, environment, hostPlatform(), variableSet)
		if operation == "logout" {
			refusal = refuseLogout(tokenFile, environment, hostPlatform(), variableSet)
		}
		if refusal == "" {
			got["allowed"] = true
		} else {
			got["error"] = "refused"
			got["message"] = say(refusal)
		}
	default:
		t.Fatalf("unknown operation %v", operation)
	}
	return got
}

// hidingTokenFiles is an environment without the two token file variables: where the default file lives.
type hidingTokenFiles struct{ environment }

func (e *hidingTokenFiles) Get(name string) (string, bool) {
	if name == "TRADESMART_TOKEN_FILE" || name == "TRADESMART_SANDBOX_TOKEN_FILE" {
		return "", false
	}
	return e.environment.Get(name)
}

// ---- the environment note on an authentication refusal ----

func vectorAuthNote(t *testing.T, input *RawObject) map[string]any {
	t.Helper()
	config, err := vectorConfig(t, input)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := clientConfig(&config, nil)
	if err != nil {
		t.Fatal(err)
	}
	side, _ := input.Get("side")
	return map[string]any{"note": authNote(resolved, side == "stream")}
}

// vectorReply is the scripted reply of input.status and input.body.
func vectorReply(t *testing.T, input *RawObject) memReply {
	t.Helper()
	status, _ := input.Get("status")
	body, _ := input.Get("body")
	code := 0
	if _, err := fmt.Sscan(fmt.Sprint(status), &code); err != nil {
		t.Fatalf("status %v: %v", status, err)
	}
	return memReply{status: code, body: body.(string)}
}

// vectorFailure is {error, message} of an SDK error: the contract name of its type and its text.
func vectorFailure(t *testing.T, err error) map[string]any {
	t.Helper()
	if err == nil {
		t.Fatal("the reply was expected to fail")
	}
	return map[string]any{"error": strings.TrimPrefix(fmt.Sprintf("%T", err), "*tradesmart."), "message": err.Error()}
}

// vectorFastConfig is input.config with read retries that back off for a millisecond or two.
func vectorFastConfig(t *testing.T, input *RawObject) ClientConfig {
	t.Helper()
	config, err := vectorConfig(t, input)
	if err != nil {
		t.Fatal(err)
	}
	config.BackoffBase = time.Millisecond
	config.BackoffCap = 2 * time.Millisecond
	return config
}

func vectorServerAuth(t *testing.T, input *RawObject) map[string]any {
	t.Helper()
	config := vectorFastConfig(t, input)
	c, err := newWithDeps(testClientID, &Options{AccessToken: NewSecret(testToken), Config: &config},
		newMemTransport(vectorReply(t, input)), testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, err = c.Margins(context.Background())
	return vectorFailure(t, err)
}

func vectorGenerateSession(t *testing.T, input *RawObject) map[string]any {
	t.Helper()
	config := vectorFastConfig(t, input)
	c, err := newWithDeps(testClientID, &Options{AppKey: NewSecret("APPKEY-SYNTH"), SecretKey: NewSecret("SECRET-SYNTH"),
		Config: &config}, newMemTransport(vectorReply(t, input)), testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	_, err = c.GenerateSession(context.Background(), "synthetic-code")
	var ae *AuthenticationError
	if !errors.As(err, &ae) {
		t.Fatalf("GenerateSession: %T %v, want an *AuthenticationError", err, err)
	}
	return vectorFailure(t, err)
}
