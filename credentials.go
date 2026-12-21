package tradesmart

import (
	"os"
	"strings"
	"time"
)

// loginHint names the login commands; every TradeSmart SDK's command saves the same login (contract
// section 6.5). The Go command is pinned to this SDK's own version, as in the guides.
const loginHint = "log in with a TradeSmart SDK's login command (all save the same login): the Go SDK's " +
	"`go run github.com/trade-smart/TradeSmart-Go-SDK/v2/cmd/tradesmart@v" + Version + " login`, the Python SDK's " +
	"`python -m tradesmart login`, the JavaScript SDK's `npx tradesmart login`, the Java SDK's " +
	"`java -jar tradesmart-<version>.jar login` or the .NET SDK's `dnx TradeSmart.Tool login`"

// resolvedCredentials are the credentials FromEnv found (contract section 6.4).
type resolvedCredentials struct {
	// ClientID is TRADESMART_CLIENT_ID, else the saved login's client id.
	ClientID string
	// EnvToken is TRADESMART_ACCESS_TOKEN (stripped); the zero Secret when not set.
	EnvToken Secret
	// SavedToken is the saved login's token when it is for ClientID and usable, else nil.
	SavedToken *AccessToken
	// AppKey and SecretKey are TRADESMART_APP_KEY and TRADESMART_SECRET_KEY; zero for a stream.
	AppKey, SecretKey Secret
	// TokenFile is the token file's location; "" when only the environment was used and the location is
	// unknown.
	TokenFile string
	// MissingTokenReason says why there is no token (the client is built with an app key and the first
	// authenticated call reports it); "" when there is a token.
	MissingTokenReason string
	// MissingTokenTail follows MissingTokenReason: "; " and the login hint, or only the other SDKs' commands
	// when the reason already names this SDK's login command.
	MissingTokenTail string
	// MissingTokenNote ends that error: the variable note or the sandbox login pointer (with its leading
	// space), or "".
	MissingTokenNote string
}

// hasToken reports whether a token was found.
func (r resolvedCredentials) hasToken() bool {
	return r.EnvToken.Reveal() != "" || r.SavedToken != nil
}

// resolveOptions say whose rules resolveCredentialsWith applies. The zero value is a client's with the
// token expiry checked.
type resolveOptions struct {
	// stream: the app and secret keys are ignored (a stream logs in with the token only).
	stream bool
	// ignoreExpiry: check_token_expiry is off, so an expired saved login is used.
	ignoreExpiry bool
	// environment: whose variables and saved login are read; "" is production. The other environment's are
	// never read, and no message names them.
	environment Environment
	// source is what decided the environment; the notes an error ends with depend on it.
	source environmentSource
}

// environmentSource is what decided a FromEnv environment (contract section 6.8).
type environmentSource int

const (
	// sourceDefault: neither the configuration nor the variable; production.
	sourceDefault environmentSource = iota
	// sourceConfig: the configuration's Environment.
	sourceConfig
	// sourceVariable: TRADESMART_ENVIRONMENT, the configuration leaving Environment unset.
	sourceVariable
)

// environmentSourceOf is what decided the environment of a FromEnv built with cfg (nil: none) in env; the
// variable has already been validated.
func environmentSourceOf(cfg *ClientConfig, env environment) environmentSource {
	if cfg != nil && cfg.Environment != "" {
		return sourceConfig
	}
	if variable, err := environmentFromVariable(env); err == nil && variable != "" {
		return sourceVariable
	}
	return sourceDefault
}

// sandboxLoginNote is the pointer a production FromEnv that found no saved login adds when the per-user
// default sandbox token file exists: only its existence is checked (it is never opened), and never a file
// named by TRADESMART_SANDBOX_TOKEN_FILE, which production does not read; "" otherwise. inConfig: the
// configuration set production, so only the configuration can choose the sandbox.
func sandboxLoginNote(env environment, inConfig bool) string {
	path, err := defaultTokenPath(env, EnvironmentSandbox)
	if err != nil {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	how := "or " + environmentVar + "=sandbox"
	if inConfig {
		how = "in the config"
	}
	return " (a sandbox login exists at " + path + "; for the sandbox set environment sandbox " + how + ")"
}

// resolveCredentials resolves a client's credentials from env at now, with the token expiry checked.
func resolveCredentials(env environment, now time.Time) (resolvedCredentials, error) {
	return resolveCredentialsWith(env, now, resolveOptions{})
}

// resolveCredentialsWith resolves the credentials of contract section 6.4. Every TRADESMART_* value is
// stripped and a blank one counts as unset. Client id: TRADESMART_CLIENT_ID, else the saved login's. Token:
// TRADESMART_ACCESS_TOKEN (only together with TRADESMART_CLIENT_ID, else a *ConfigurationError), else the
// saved login when its client id matches ignoring case and it has not expired. Without a token and without
// an app key: a *ConfigurationError naming the login commands, or an *AuthenticationError when the saved
// login has expired; with an app key the reason is kept in MissingTokenReason. An unreadable or unsafe token
// file is reported as the reason, never with its contents.
func resolveCredentialsWith(env environment, now time.Time, opts resolveOptions) (resolvedCredentials, error) {
	names := variablesFor(opts.environment)
	hint := loginHintOf(opts.environment)
	// Every error ends with note: the variable note when TRADESMART_ENVIRONMENT chose the sandbox (contract
	// section 6.8), or, in production, the pointer to an existing sandbox login (set below).
	note := ""
	if opts.source == sourceVariable && opts.environment == EnvironmentSandbox {
		note = " " + variableNote
	}
	clientID, _ := envValue(env, names.clientID)
	envToken, _ := envValue(env, names.accessToken)
	var appKey, secretKey Secret
	if !opts.stream {
		appKey = optionalSecret(env, names.appKey)
		secretKey = optionalSecret(env, names.secretKey)
	}
	if envToken != "" && clientID == "" {
		// Never pair a token from the environment with the saved login's client id.
		return resolvedCredentials{}, newConfigurationError(names.accessToken + " is set but " +
			names.clientID + " is not; set both, or unset " + names.accessToken + " and " + hint +
			" to use the saved login" + note)
	}
	if envToken != "" {
		// Everything comes from the environment: the token file is not read, so its location is only
		// informative and an unknown home folder is not an error.
		location, _ := resolveTokenPath(env, opts.environment)
		return resolvedCredentials{ClientID: clientID, EnvToken: NewSecret(envToken), AppKey: appKey,
			SecretKey: secretKey, TokenFile: location}, nil
	}

	tokenFile, err := resolveTokenPath(env, opts.environment)
	if err != nil {
		return resolvedCredentials{}, err
	}
	problem := "there is no saved login at " + tokenFile
	// "; <hint>", or only the other SDKs' commands when the problem already names this SDK's login command.
	tail := "; " + hint
	saved, err := readTokenFile(tokenFile, now, env.Platform(), opts.environment)
	switch {
	case err != nil:
		// The token file's own message: it names the file and the problem, never the contents.
		problem = err.Error()
		if strings.HasSuffix(problem, otherEnvironmentLogin(opts.environment)) {
			tail = otherLoginHint(opts.environment)
		}
	case saved == nil && opts.environment != EnvironmentSandbox:
		note = sandboxLoginNote(env, opts.source == sourceConfig)
	}
	if clientID == "" {
		if saved == nil {
			return resolvedCredentials{}, newConfigurationError(names.clientID + " is not set and " + problem +
				tail + note)
		}
		clientID = saved.ClientID
	}

	var savedToken *AccessToken
	expired := false
	if saved != nil {
		token := saved.token()
		switch {
		case !strings.EqualFold(saved.ClientID, clientID):
			problem = "the saved login at " + tokenFile + " is for a different client id"
		case !opts.ignoreExpiry && token.IsExpired(now):
			expired = true
			problem = "the saved login at " + tokenFile + " expired at " + tokenTimeText(token.ExpiresAt()) +
				" (tokens are valid until 06:00 IST)"
		default:
			savedToken = &token
		}
	}
	if savedToken == nil && appKey.Reveal() == "" {
		if expired {
			return resolvedCredentials{}, &AuthenticationError{
				APIError: apiErrorOf("No usable access token: "+problem+tail+note, "", nil, "", nil, nil),
			}
		}
		return resolvedCredentials{}, newConfigurationError("No access token: " + names.accessToken + " is not set and " +
			problem + tail + note)
	}
	creds := resolvedCredentials{ClientID: clientID, SavedToken: savedToken, AppKey: appKey, SecretKey: secretKey,
		TokenFile: tokenFile}
	if savedToken == nil {
		creds.MissingTokenReason, creds.MissingTokenTail, creds.MissingTokenNote = problem, tail, note
	}
	return creds, nil
}

// optionalSecret returns the stripped variable as a Secret; the zero Secret when it is unset or blank.
func optionalSecret(env environment, name string) Secret {
	if value, ok := envValue(env, name); ok {
		return NewSecret(value)
	}
	return Secret{}
}
