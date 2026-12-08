package tradesmart

import (
	"fmt"
	"log/slog"
	"strconv"
)

// Options are the optional settings of New. The zero Options (or a nil *Options) is a client with no token,
// no keys, DefaultConfig and no logging.
//
// An Options value prints masked: String, every fmt verb and slog show the access token, app key and secret
// key as *** ("" when unset), and json.Marshal leaves them out. The three are Secret values, so an Options
// held in an unexported field of another struct (where Go cannot call these methods) still never prints them.
type Options struct {
	// AccessToken is the access token as text (NewSecret(text)). It is stripped of surrounding whitespace (the line break of a
	// token read from a file) and a blank one counts as no token; it must then be visible ASCII only. Set
	// either AccessToken or Token, not both.
	AccessToken Secret `json:"-"`
	// Token is the access token with its issue and expiry times (from GenerateSession or a saved login); a
	// call with an expired Token fails before anything is sent while ClientConfig.CheckTokenExpiry is on.
	Token *AccessToken `json:"-"`
	// AppKey is the app key (the App ID of the API Dashboard), needed by LoginURL and GenerateSession.
	AppKey Secret `json:"-"`
	// SecretKey is the app's secret key, needed by GenerateSession.
	SecretKey Secret `json:"-"`
	// Config is the client configuration; nil means DefaultConfig. The client keeps its own copy.
	Config *ClientConfig
	// Logger receives the SDK's log records; nil discards them. The SDK never uses slog.Default.
	Logger *slog.Logger
}

// maskedText is "***" for a set secret and "" for an unset one.
func maskedText(s string) string {
	if s == "" {
		return ""
	}
	return redactMask
}

// optionsView is Options with every secret masked: the one source of String and LogValue.
type optionsView struct {
	AccessToken string
	Token       *string
	AppKey      string
	SecretKey   string
	Config      *string
	Logger      *string
}

func (o Options) view() optionsView {
	v := optionsView{
		AccessToken: maskedText(o.AccessToken.Reveal()),
		AppKey:      maskedText(o.AppKey.Reveal()),
		SecretKey:   maskedText(o.SecretKey.Reveal()),
	}
	if o.Token != nil {
		text := o.Token.String()
		v.Token = &text
	}
	if o.Config != nil {
		text := o.Config.String()
		v.Config = &text
	}
	if o.Logger != nil {
		text := "set"
		v.Logger = &text
	}
	return v
}

// orNil is *s, or "nil" when s is nil.
func orNil(s *string) string {
	if s == nil {
		return "nil"
	}
	return *s
}

// String shows every setting with the access token, app key and secret key as *** when set ("" when not),
// the token and configuration through their own masked String, and the logger as set or nil.
func (o Options) String() string {
	v := o.view()
	return "Options{AccessToken: " + strconv.Quote(v.AccessToken) + ", Token: " + orNil(v.Token) +
		", AppKey: " + strconv.Quote(v.AppKey) + ", SecretKey: " + strconv.Quote(v.SecretKey) +
		", Config: " + orNil(v.Config) + ", Logger: " + orNil(v.Logger) + "}"
}

// GoString is String, so %#v never shows a secret either.
func (o Options) GoString() string { return o.String() }

// Format writes String for every verb and flag.
func (o Options) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(o.String()))
}

// LogValue logs every setting masked as String shows it, so slog (text or JSON handler) never shows a secret.
func (o Options) LogValue() slog.Value {
	v := o.view()
	return slog.GroupValue(slog.String("AccessToken", v.AccessToken), slog.String("Token", orNil(v.Token)),
		slog.String("AppKey", v.AppKey), slog.String("SecretKey", v.SecretKey),
		slog.String("Config", orNil(v.Config)), slog.String("Logger", orNil(v.Logger)))
}

// RequestOptions are the options of Request; nil means a read that expects a JSON object.
type RequestOptions struct {
	// StateChanging marks a call that changes state: it is sent at most once, never retried, and an
	// ambiguous outcome is an *OrderStatusUnknownError. The order, GTT, OCO and iceberg writes and GenAcsTok
	// are state-changing whatever this says.
	StateChanging bool
	// ExpectList makes a JSON list the success shape instead of an object.
	ExpectList bool
}
