package tradesmart

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// credNow is the clock of the resolution tests: 10 November 2026, 10:00 IST.
var credNow = time.Date(2026, 11, 10, 10, 0, 0, 0, IST)

// saveLoginAt writes a login for clientID issued at issued into env's token file.
func saveLoginAt(t *testing.T, env *fakeEnvironment, clientID string, issued time.Time) {
	t.Helper()
	path, err := resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	login := storedLogin{ClientID: clientID, AccessToken: NewSecret(tokenValue), IssuedAt: issued, ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(path, login, env.plat, EnvironmentProduction); err != nil {
		t.Fatal(err)
	}
}

// validIssue is an issue time whose token is still valid at credNow; expiredIssue's has expired.
var (
	validIssue   = time.Date(2026, 11, 10, 9, 15, 0, 0, IST)
	expiredIssue = time.Date(2026, 11, 9, 9, 15, 0, 0, IST)
)

func mustResolve(t *testing.T, env *fakeEnvironment, opts resolveOptions) resolvedCredentials {
	t.Helper()
	got, err := resolveCredentialsWith(env, credNow, opts)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	return got
}

func noSecretIn(t *testing.T, err error) {
	t.Helper()
	if out := fmt.Sprintf("%v %+v %#v", err, err, err); strings.Contains(out, tokenValue) || strings.Contains(out, "synthetic-") {
		t.Errorf("the error shows a secret: %s", out)
	}
}

func TestResolveTokenFromTheEnvironment(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = " SYNTH01 \n"
	env.vars["TRADESMART_ACCESS_TOKEN"] = "synthetic-env-token\n"
	// The token file is not read at all: an unusable one is no error.
	if err := os.WriteFile(env.vars["TRADESMART_TOKEN_FILE"], []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := mustResolve(t, env, resolveOptions{})
	if got.ClientID != "SYNTH01" || got.EnvToken.Reveal() != "synthetic-env-token" || got.SavedToken != nil ||
		got.MissingTokenReason != "" || !got.hasToken() {
		t.Errorf("got %+v", got)
	}
	if got.TokenFile != env.vars["TRADESMART_TOKEN_FILE"] {
		t.Errorf("TokenFile = %q", got.TokenFile)
	}
}

func TestResolveEnvironmentTokenWithoutAKnownHome(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH01"
	env.vars["TRADESMART_ACCESS_TOKEN"] = "synthetic-env-token"
	delete(env.vars, "TRADESMART_TOKEN_FILE")
	delete(env.vars, "XDG_CONFIG_HOME")
	delete(env.vars, "APPDATA")
	env.home = ""
	got := mustResolve(t, env, resolveOptions{})
	if got.TokenFile != "" || got.EnvToken.Reveal() != "synthetic-env-token" {
		t.Errorf("got %+v", got)
	}
}

func TestResolveEnvironmentTokenNeedsTheClientID(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, syntheticClientID, validIssue)
	env.vars["TRADESMART_ACCESS_TOKEN"] = "synthetic-env-token"
	env.vars["TRADESMART_CLIENT_ID"] = "  "
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{})
	var ce *ConfigurationError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "TRADESMART_ACCESS_TOKEN is set but TRADESMART_CLIENT_ID is not") {
		t.Fatalf("err = %v", err)
	}
	noSecretIn(t, err)
}

func TestResolveSavedLogin(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, syntheticClientID, validIssue)
	got := mustResolve(t, env, resolveOptions{})
	if got.ClientID != syntheticClientID || got.SavedToken == nil || got.EnvToken.Reveal() != "" || got.MissingTokenReason != "" {
		t.Fatalf("got %+v", got)
	}
	if got.SavedToken.Value().Reveal() != tokenValue || !got.SavedToken.IssuedAt().Equal(validIssue) ||
		!got.SavedToken.ExpiresAt().Equal(nextExpiry(validIssue)) {
		t.Errorf("saved token = %v", got.SavedToken)
	}
}

func TestResolveSavedLoginMatchesTheClientIDIgnoringCase(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, "synth01", validIssue)
	env.vars["TRADESMART_CLIENT_ID"] = "SYNTH01 "
	got := mustResolve(t, env, resolveOptions{})
	if got.ClientID != "SYNTH01" || got.SavedToken == nil {
		t.Errorf("got %+v", got)
	}
}

func TestResolveSavedLoginOfAnotherClient(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, "OTHER01", validIssue)
	env.vars["TRADESMART_CLIENT_ID"] = syntheticClientID
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{})
	var ce *ConfigurationError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "is for a different client id") ||
		!strings.Contains(err.Error(), "TRADESMART_ACCESS_TOKEN is not set") {
		t.Fatalf("err = %v", err)
	}
	noSecretIn(t, err)

	env.vars["TRADESMART_APP_KEY"] = "synthetic-app-key"
	got := mustResolve(t, env, resolveOptions{})
	if got.hasToken() || !strings.Contains(got.MissingTokenReason, "is for a different client id") {
		t.Errorf("with an app key: %+v", got)
	}
}

func TestResolveNoClientID(t *testing.T) {
	env := testEnv(t)
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{})
	var ce *ConfigurationError
	want := "TRADESMART_CLIENT_ID is not set and there is no saved login at " + env.vars["TRADESMART_TOKEN_FILE"] + "; " + loginHint
	if !errors.As(err, &ce) || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}

	if err := os.WriteFile(env.vars["TRADESMART_TOKEN_FILE"], []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = resolveCredentialsWith(env, credNow, resolveOptions{})
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "is not a JSON object") {
		t.Fatalf("unusable file: err = %v", err)
	}
}

func TestResolveNoToken(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = syntheticClientID
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{})
	var ce *ConfigurationError
	want := "No access token: TRADESMART_ACCESS_TOKEN is not set and there is no saved login at " +
		env.vars["TRADESMART_TOKEN_FILE"] + "; " + loginHint
	if !errors.As(err, &ce) || err.Error() != want {
		t.Fatalf("err = %v\nwant %s", err, want)
	}
}

func TestResolveExpiredSavedLogin(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, syntheticClientID, expiredIssue)
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{})
	var ae *AuthenticationError
	if !errors.As(err, &ae) || !strings.Contains(err.Error(), "expired at 2026-11-10T06:00:00+05:30") ||
		!strings.HasPrefix(err.Error(), "No usable access token: ") {
		t.Fatalf("err = %v, want *AuthenticationError", err)
	}
	noSecretIn(t, err)

	got := mustResolve(t, env, resolveOptions{ignoreExpiry: true})
	if got.SavedToken == nil || got.ClientID != syntheticClientID {
		t.Errorf("expiry check off: %+v", got)
	}

	env.vars["TRADESMART_APP_KEY"] = "synthetic-app-key"
	got = mustResolve(t, env, resolveOptions{})
	if got.hasToken() || !strings.Contains(got.MissingTokenReason, "expired at") {
		t.Errorf("with an app key: %+v", got)
	}
}

func TestResolveAppAndSecretKeys(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = syntheticClientID
	env.vars["TRADESMART_APP_KEY"] = " synthetic-app-key\n"
	env.vars["TRADESMART_SECRET_KEY"] = "\tsynthetic-secret-key "
	got := mustResolve(t, env, resolveOptions{})
	if got.AppKey.Reveal() != "synthetic-app-key" || got.SecretKey.Reveal() != "synthetic-secret-key" || got.hasToken() {
		t.Errorf("got %+v", got)
	}
	if !strings.Contains(got.MissingTokenReason, "there is no saved login at") {
		t.Errorf("reason = %q", got.MissingTokenReason)
	}
	if out := fmt.Sprintf("%v %+v %#v", got, got, got); strings.Contains(out, "synthetic-") {
		t.Errorf("formatting shows a key: %s", out)
	}

	env.vars["TRADESMART_APP_KEY"] = " "
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Errorf("a blank app key counts as set: %v", err)
	}
}

func TestResolveForAStreamIgnoresTheKeys(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_CLIENT_ID"] = syntheticClientID
	env.vars["TRADESMART_APP_KEY"] = "synthetic-app-key"
	env.vars["TRADESMART_SECRET_KEY"] = "synthetic-secret-key"
	_, err := resolveCredentialsWith(env, credNow, resolveOptions{stream: true})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
	saveLoginAt(t, env, syntheticClientID, validIssue)
	got := mustResolve(t, env, resolveOptions{stream: true})
	if got.AppKey.Reveal() != "" || got.SecretKey.Reveal() != "" || got.SavedToken == nil {
		t.Errorf("got %+v", got)
	}
}

func TestResolveCredentialsIsTheClientRule(t *testing.T) {
	env := testEnv(t)
	saveLoginAt(t, env, syntheticClientID, expiredIssue)
	_, err := resolveCredentials(env, credNow)
	var ae *AuthenticationError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want the expiry check on", err)
	}
	env.vars["TRADESMART_APP_KEY"] = "synthetic-app-key"
	got, err := resolveCredentials(env, credNow)
	if err != nil || got.AppKey.Reveal() != "synthetic-app-key" {
		t.Errorf("got %+v, %v; want the app key kept", got, err)
	}
}

func TestResolveUsesTheDefaultTokenFile(t *testing.T) {
	env := testEnv(t)
	env.plat = platformPosix
	delete(env.vars, "TRADESMART_TOKEN_FILE")
	saveLoginAt(t, env, syntheticClientID, validIssue)
	got := mustResolve(t, env, resolveOptions{})
	if got.SavedToken == nil || !strings.HasPrefix(got.TokenFile, env.home) {
		t.Errorf("got %+v", got)
	}
}
