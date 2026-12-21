package tradesmart

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TradeSmart is the REST client of one account (contract section 2). It is safe for concurrent use by many
// goroutines: it keeps its own rate windows, connection pool, token and logger, so clients of several
// accounts in one process never share any of them. Every call takes a ctx and blocks until it has its
// result; cancelling ctx ends it (see Request). Close the client when done.
//
// Formatting a client (String, every fmt verb, slog) shows only its client id, never a token or key.
type TradeSmart struct {
	clientID  string
	cfg       ClientConfig
	appKey    Secret
	secretKey Secret
	env       environment

	transport transport
	limiter   *rateLimiter
	retry     retryPolicy
	log       sdkLog
	// logger is the user's logger (nil: none), shared with a stream from StreamFromClient.
	logger *slog.Logger
	shapes *unknownShapes
	// scripts is the script master: downloads, freshness and the parsed-row cache.
	scripts *scriptMaster

	// tokenMu guards the token fields.
	tokenMu sync.RWMutex
	// tokenText is a token set as text; token one set as an AccessToken (at most one of them is set).
	tokenText Secret
	token     *AccessToken
	// missingToken says why FromEnv found no token; its problem is "" otherwise.
	missingToken missingToken

	// mu guards closed and inflight.
	mu sync.Mutex
	// closed refuses every later call.
	closed bool
	// inflight cancels the calls in flight, by call number; nextCall numbers them.
	inflight map[uint64]context.CancelCauseFunc
	nextCall uint64
	// calls counts the calls in flight; Close waits for it.
	calls sync.WaitGroup
	// closeDone is closed when the first Close has finished.
	closeDone chan struct{}
}

// errClientClosed is the cancellation cause of a call in flight when its client is closed.
var errClientClosed = errors.New("tradesmart: client closed")

// New returns the client of clientID (the account's client id, sent as uid and actid). opts may be nil. An
// empty client id, an invalid configuration, both AccessToken and Token set, or a token that cannot be sent
// in a header is a *ConfigurationError that never shows a token.
func New(clientID string, opts *Options) (*TradeSmart, error) {
	return newWithDeps(clientID, opts, nil, processEnvironment{})
}

// FromEnv returns the client the environment and the saved login describe (contract section 6.4): the
// client id from TRADESMART_CLIENT_ID, else the saved login's; the token from TRADESMART_ACCESS_TOKEN (only
// with TRADESMART_CLIENT_ID), else the saved login of that client id while it has not expired; the keys from
// TRADESMART_APP_KEY and TRADESMART_SECRET_KEY. cfg may be nil (DefaultConfig). Without a usable token and
// without an app key the error names the login command (an *AuthenticationError when the saved login has
// expired, else a *ConfigurationError); with an app key the client is built without a token and its first
// authenticated call reports why.
//
// The environment is cfg.Environment when set, else TRADESMART_ENVIRONMENT, else production; in the sandbox
// the TRADESMART_SANDBOX_* variables and sandbox-token.json are read instead of the ones named above.
//
// A client from FromEnv logs nothing, not even the order outcome log; use FromEnvWith to give it a logger.
func FromEnv(cfg *ClientConfig) (*TradeSmart, error) {
	return FromEnvWith(&FromEnvOptions{Config: cfg})
}

// FromEnvOptions are the optional settings of FromEnvWith.
type FromEnvOptions struct {
	// Config is the client configuration; nil means DefaultConfig. The client keeps its own copy.
	Config *ClientConfig
	// Logger receives the SDK's log records (the order outcome log included); nil discards them.
	Logger *slog.Logger
}

// FromEnvWith is FromEnv with a logger: the client the environment and the saved login describe, built with
// opts.Config and logging to opts.Logger. A nil opts, or nil fields, mean DefaultConfig and no logging.
func FromEnvWith(opts *FromEnvOptions) (*TradeSmart, error) {
	return fromEnvWithDeps(opts, nil, processEnvironment{})
}

// fromEnvWithDeps is FromEnvWith over the transport t (nil: the HTTP transport) and the environment env.
func fromEnvWithDeps(opts *FromEnvOptions, t transport, env environment) (*TradeSmart, error) {
	if opts == nil {
		opts = &FromEnvOptions{}
	}
	config, err := clientConfig(opts.Config, env)
	if err != nil {
		return nil, err
	}
	found, err := resolveCredentialsWith(env, time.Now(),
		resolveOptions{ignoreExpiry: !config.CheckTokenExpiry, environment: config.Environment,
			source: environmentSourceOf(opts.Config, env)})
	if err != nil {
		return nil, err
	}
	clientOpts := &Options{AppKey: found.AppKey, SecretKey: found.SecretKey, Config: &config,
		Logger: opts.Logger}
	if found.EnvToken.Reveal() != "" {
		clientOpts.AccessToken = found.EnvToken
	} else if found.SavedToken != nil {
		clientOpts.Token = found.SavedToken
	}
	c, err := newWithDeps(found.ClientID, clientOpts, t, env)
	if err != nil {
		return nil, err
	}
	c.missingToken = missingToken{problem: found.MissingTokenReason, tail: found.MissingTokenTail, note: found.MissingTokenNote}
	return c, nil
}

// newWithDeps is New over the transport t (nil: the HTTP transport of the configuration) and the
// environment env.
func newWithDeps(clientID string, opts *Options, t transport, env environment) (*TradeSmart, error) {
	if clientID == "" {
		return nil, newConfigurationError("client_id must not be empty")
	}
	if opts == nil {
		opts = &Options{}
	}
	if opts.AccessToken.Reveal() != "" && opts.Token != nil {
		return nil, newConfigurationError("set either Options.AccessToken or Options.Token, not both")
	}
	cfg, err := clientConfig(opts.Config, nil) // the plain constructor never reads TRADESMART_ENVIRONMENT
	if err != nil {
		return nil, err
	}
	log := newSDKLog(opts.Logger)
	announceEnvironment(log, cfg)
	warnUnencrypted(log, logTransport, clientURLKinds(cfg))
	c := &TradeSmart{
		clientID:  clientID,
		cfg:       cfg,
		appKey:    opts.AppKey,
		secretKey: opts.SecretKey,
		env:       env,
		limiter:   newRateLimiter(cfg, log),
		retry:     newRetryPolicy(cfg),
		log:       log,
		logger:    opts.Logger,
		shapes:    newParseContext().shapes,
		inflight:  map[uint64]context.CancelCauseFunc{},
		closeDone: make(chan struct{}),
	}
	if opts.Token != nil {
		err = c.SetToken(*opts.Token)
	} else {
		err = c.SetAccessToken(opts.AccessToken.Reveal())
	}
	if err != nil {
		return nil, err
	}
	if t == nil {
		t = newHTTPTransport(cfg)
	}
	c.transport = t
	c.scripts = newScriptMaster(cfg, env, c.log)
	return c, nil
}

// clientConfig is the client's own copy of cfg (DefaultConfig when nil), validated: the reconnect budget is
// copied, so a later change of the caller's value changes nothing, and the base URL loses its trailing
// slashes. Then its environment is resolved (sandbox.go): vars is where TRADESMART_ENVIRONMENT is read (nil
// for the plain constructors, which never read it).
func clientConfig(cfg *ClientConfig, vars environment) (ClientConfig, error) {
	config := DefaultConfig()
	if cfg != nil {
		config = copyConfig(*cfg)
	}
	if err := config.validate(); err != nil {
		return ClientConfig{}, err
	}
	config.BaseURL = strings.TrimRight(config.BaseURL, "/")
	return resolveConfigEnvironment(config, vars)
}

// copyConfig returns cfg with its pointer fields copied.
func copyConfig(cfg ClientConfig) ClientConfig {
	if cfg.ReconnectMaxAttempts != nil {
		attempts := *cfg.ReconnectMaxAttempts
		cfg.ReconnectMaxAttempts = &attempts
	}
	return cfg
}

// ClientID returns the client id.
func (c *TradeSmart) ClientID() string { return c.clientID }

// Config returns a copy of the client's configuration; changing it changes nothing in the client.
func (c *TradeSmart) Config() ClientConfig { return copyConfig(c.cfg) }

// Environment returns the environment the client was built for, EnvironmentProduction or EnvironmentSandbox
// (never "not set"); it never changes.
func (c *TradeSmart) Environment() Environment { return c.cfg.Environment.orProduction() }

// AccessToken returns a copy of the token when it was set as an AccessToken (by Options.Token, SetToken,
// GenerateSession or a saved login), else nil (no token, or one set as text).
func (c *TradeSmart) AccessToken() *AccessToken {
	c.tokenMu.RLock()
	defer c.tokenMu.RUnlock()
	if c.token == nil {
		return nil
	}
	token := *c.token
	return &token
}

// SetAccessToken replaces the token by token as text (contract section 6.3): it is stripped of surrounding
// whitespace and a blank one means no token; it must then be visible ASCII only, else the error is a
// *ConfigurationError that never shows it and the old token is kept.
func (c *TradeSmart) SetAccessToken(token string) error {
	text := pyStrip(token)
	if text != "" && !isSendableToken(text) {
		return newConfigurationError(unsendableToken)
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	c.tokenText, c.token = NewSecret(text), nil
	return nil
}

// SetToken replaces the token by t, whose expiry is checked before every authenticated call while
// ClientConfig.CheckTokenExpiry is on. The zero AccessToken means no token. A token that cannot be sent in a
// header is a *ConfigurationError and the old token is kept.
func (c *TradeSmart) SetToken(t AccessToken) error {
	if text := t.Value().Reveal(); text != "" && !isSendableToken(text) {
		return newConfigurationError(unsendableToken)
	}
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	c.tokenText, c.token = Secret{}, &t
	return nil
}

// bearer returns the token for an authenticated call to endpoint, or the *AuthenticationError of a missing
// or expired one (nothing is sent then).
func (c *TradeSmart) bearer(endpoint string) (string, error) {
	c.tokenMu.RLock()
	text, token, missing := c.tokenText.Reveal(), c.token, c.missingToken
	c.tokenMu.RUnlock()
	if token != nil {
		value := token.Value().Reveal()
		if value != "" && c.cfg.CheckTokenExpiry && token.IsExpired(time.Now()) {
			return "", authenticationError("Access token expired at "+tokenTimeText(token.ExpiresAt())+
				" (tokens are valid until 06:00 IST); log in again: "+loginHintOf(c.cfg.Environment), endpoint)
		}
		text = value
	}
	if text != "" {
		return text, nil
	}
	if missing.problem != "" {
		// The notes come last, and the login command is named once (contract section 6.8).
		return "", authenticationError("No access token set: "+missing.problem+missing.tail+", or call GenerateSession"+
			missing.note, endpoint)
	}
	build := "FromEnv"
	if c.cfg.Environment == EnvironmentSandbox {
		build = "FromEnv and Config.Environment = EnvironmentSandbox (or TRADESMART_ENVIRONMENT=sandbox)"
	}
	return "", authenticationError("No access token set; call GenerateSession or SetAccessToken, or "+loginHintOf(c.cfg.Environment)+
		" and build the client with "+build, endpoint)
}

// authenticationError is a client-side *AuthenticationError (no HTTP status).
func authenticationError(message, endpoint string) *AuthenticationError {
	return &AuthenticationError{APIError: apiErrorOf(message, endpoint, nil, "", nil, nil)}
}

// LoginURL returns the login page address the user opens in a browser (contract section 6.1); it needs the
// app key (a *ConfigurationError without one).
func (c *TradeSmart) LoginURL() (string, error) {
	if c.appKey.Reveal() == "" {
		return "", newConfigurationError("app_key is required to build the authorize URL")
	}
	return BuildAuthorizeURL(c.cfg, c.appKey.Reveal())
}

// genAcsTok is the login endpoint.
const genAcsTok = "GenAcsTok"

// GenerateSession exchanges the single-use authorisation code of the login redirect for an access token
// (contract section 6.1), stores it on the client and returns it. It needs the app and secret keys and a
// non-empty code (*ConfigurationError, nothing sent). It is sent once, without an Authorization header, and
// never retried. A refusal by the server is an *AuthenticationError ("GenAcsTok failed: ..."), as is an
// unknown outcome or an unreadable answer (the code may be used up: restart the login); a failure that
// provably sent nothing (*NetworkError, *RequestTimeoutError) keeps its type, and a cancellation of ctx
// passes through.
func (c *TradeSmart) GenerateSession(ctx context.Context, code string) (AccessToken, error) {
	if c.appKey.Reveal() == "" || c.secretKey.Reveal() == "" {
		return AccessToken{}, newConfigurationError("app_key and secret_key are required to generate an access token")
	}
	checksum, err := ComputeChecksum(c.appKey.Reveal(), c.secretKey.Reveal(), code)
	if err != nil {
		return AccessToken{}, err
	}
	wire, err := toOrdered(Payload{{Key: "code", Value: code}, {Key: "checksum", Value: checksum}})
	if err != nil {
		return AccessToken{}, err
	}
	spec := callSpec[AccessToken]{
		endpoint:        genAcsTok,
		payload:         wire,
		stateChanging:   true,
		unauthenticated: true,
		decode: func(body any, resp rawResponse) (AccessToken, error) {
			return accessTokenFromResponse(body, resp, time.Now())
		},
	}
	token, err := call(ctx, c, spec)
	if err != nil {
		return AccessToken{}, sessionError(err, authNote(c.cfg, false))
	}
	if err := c.SetToken(token); err != nil {
		return AccessToken{}, err
	}
	return token, nil
}

// sessionError is the error of a failed GenerateSession (contract section 6.3); a refusal the server sent ends
// with note, the client's environment note (contract section 4.2).
func sessionError(err error, note string) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var api *APIError
	var unknown *OrderStatusUnknownError
	var parse *ResponseParseError
	switch {
	case errors.As(err, &api):
		message := genAcsTok + " failed (no error message from the server)"
		if pyStrip(api.Emsg) != "" {
			message = genAcsTok + " failed: " + api.Emsg
		}
		failed := authenticationError(message+note, api.Endpoint)
		failed.HTTPStatus, failed.Emsg, failed.RequestTime, failed.Raw = api.HTTPStatus, api.Emsg, api.RequestTime, api.Raw
		return failed
	case errors.As(err, &unknown):
		failed := authenticationError(genAcsTok+" outcome unknown: the authorisation code is single-use; restart the login",
			genAcsTok)
		failed.HTTPStatus = unknown.HTTPStatus
		return failed
	case errors.As(err, &parse):
		return authenticationError(genAcsTok+" response could not be parsed; the authorisation code is single-use; "+
			"restart the login", genAcsTok)
	default:
		return err
	}
}

// Close releases the client's connections and ends every call in flight: a call not yet sent, or a read,
// returns the closed-client *ConfigurationError; an order that may already have been sent returns an
// *OrderStatusUnknownError. Close returns once every call in flight has ended, and every later call returns
// the *ConfigurationError "client is closed; create a new client" with nothing sent. Calling Close again
// does nothing (it waits for the first Close to finish). The error is always nil.
func (c *TradeSmart) Close() error {
	c.mu.Lock()
	first := !c.closed
	c.closed = true
	if first {
		for _, cancel := range c.inflight {
			cancel(errClientClosed)
		}
	}
	c.mu.Unlock()
	if first {
		c.calls.Wait()
		c.transport.close()
		close(c.closeDone)
	}
	<-c.closeDone
	return nil
}

// begin registers a call: it returns the call's ctx (ctx, also cancelled by Close) and the function that
// ends the call, or the closed-client error.
func (c *TradeSmart) begin(ctx context.Context) (context.Context, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, nil, newConfigurationError(closedMessage)
	}
	callCtx, cancel := context.WithCancelCause(ctx)
	id := c.nextCall
	c.nextCall++
	c.inflight[id] = cancel
	c.calls.Add(1)
	return callCtx, func() {
		c.mu.Lock()
		delete(c.inflight, id)
		c.mu.Unlock()
		cancel(nil)
		c.calls.Done()
	}, nil
}

// parseContext is the parse context of one call to endpoint: the client's own unknown-shape registry, with
// the reports logged at WARNING on the root logger (never a value).
func (c *TradeSmart) parseContext(endpoint string) *parseContext {
	return &parseContext{
		endpoint: endpoint,
		shapes:   c.shapes,
		onUnknownShape: func(shape string) {
			c.log.log(context.Background(), logRoot, slog.LevelWarn,
				safe("Unrecognised timestamp format "+strconv.Quote(shape)+"; value left as nil"))
			if c.shapes.full() {
				c.log.log(context.Background(), logRoot, slog.LevelWarn,
					safe(strconv.Itoa(maxUnknownShapes)+" unrecognised timestamp formats logged; further ones are not logged"))
			}
		},
		onLenientFields: func(subject string, keys []string) {
			sorted := slices.Sorted(slices.Values(keys))
			c.log.log(context.Background(), logRoot, slog.LevelWarn,
				safe("Could not parse field(s) "+strings.Join(sorted, ", ")+" of a "+subject+
					" record; set to nil (original value kept in Raw)"))
		},
	}
}

// String shows the client id and the environment (in both environments) and nothing else.
func (c *TradeSmart) String() string {
	return "TradeSmart(client_id=" + c.clientID + ", environment=" + string(c.Environment()) + ")"
}

// GoString is String, so %#v never shows a token or key either.
func (c *TradeSmart) GoString() string { return c.String() }

// Format writes String for every verb, so no verb (%d included) shows a token, key, setting or URL.
func (c *TradeSmart) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(c.String()))
}

// LogValue logs the client id and the environment only.
func (c *TradeSmart) LogValue() slog.Value {
	return slog.GroupValue(slog.String("client_id", c.clientID), slog.String("environment", string(c.Environment())))
}

// missingToken is why a FromEnv client has no usable token (never secret), in three parts so the error of
// its first authenticated call keeps the rules of contract section 6.8: problem; tail, "; " and the login
// hint, or only the other SDKs' commands when problem already names this SDK's login command; note, the
// variable note or the sandbox login pointer (with its leading space) or "", always at the very end.
type missingToken struct {
	problem, tail, note string
}
