package tradesmart

import (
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
	clientID, _ := envValue(env, "TRADESMART_CLIENT_ID")
	envToken, _ := envValue(env, "TRADESMART_ACCESS_TOKEN")
	var appKey, secretKey Secret
	if !opts.stream {
		appKey = optionalSecret(env, "TRADESMART_APP_KEY")
		secretKey = optionalSecret(env, "TRADESMART_SECRET_KEY")
	}
	if envToken != "" && clientID == "" {
		// Never pair a token from the environment with the saved login's client id.
		return resolvedCredentials{}, newConfigurationError("TRADESMART_ACCESS_TOKEN is set but " +
			"TRADESMART_CLIENT_ID is not; set both, or unset TRADESMART_ACCESS_TOKEN and " + loginHint +
			" to use the saved login")
	}
	if envToken != "" {
		// Everything comes from the environment: the token file is not read, so its location is only
		// informative and an unknown home folder is not an error.
		location, _ := resolveTokenPath(env)
		return resolvedCredentials{ClientID: clientID, EnvToken: NewSecret(envToken), AppKey: appKey,
			SecretKey: secretKey, TokenFile: location}, nil
	}

	tokenFile, err := resolveTokenPath(env)
	if err != nil {
		return resolvedCredentials{}, err
	}
	problem := "there is no saved login at " + tokenFile
	saved, err := readTokenFile(tokenFile, now, env.Platform())
	if err != nil {
		// The token file's own message: it names the file and the problem, never the contents.
		problem = err.Error()
	}
	if clientID == "" {
		if saved == nil {
			return resolvedCredentials{}, newConfigurationError("TRADESMART_CLIENT_ID is not set and " + problem +
				"; " + loginHint)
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
				APIError: apiErrorOf("No usable access token: "+problem+"; "+loginHint, "", nil, "", nil, nil),
			}
		}
		return resolvedCredentials{}, newConfigurationError("No access token: TRADESMART_ACCESS_TOKEN is not set and " +
			problem + "; " + loginHint)
	}
	creds := resolvedCredentials{ClientID: clientID, SavedToken: savedToken, AppKey: appKey, SecretKey: secretKey,
		TokenFile: tokenFile}
	if savedToken == nil {
		creds.MissingTokenReason = problem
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
