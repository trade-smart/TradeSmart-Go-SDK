package tradesmart

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
)

// RateLimitMode says what a call does when the client-side rate limit is reached.
type RateLimitMode string

const (
	// RateLimitWait waits for a free slot (an order waits at most OrderRateLimitMaxWait).
	RateLimitWait RateLimitMode = "wait"
	// RateLimitRaise fails at once with a *RateLimitError; nothing is sent.
	RateLimitRaise RateLimitMode = "raise"
)

// ClientConfig holds the settings of a client and its streams. Start from DefaultConfig and change the
// fields you need: a zero ClientConfig is not valid (a zero duration or count is refused like any invalid
// value). The client validates the configuration when it is created and keeps its own copy.
type ClientConfig struct {
	// BaseURL is the REST base address (http:// or https://); ConfigFromMap and the client strip a trailing
	// slash (validate does not change the value).
	BaseURL string
	// WsURL is the stream address (ws:// or wss://).
	WsURL string
	// AuthorizeURL is the login page address (http:// or https://).
	AuthorizeURL string
	// ScriptMasterBaseURL is the script-master download host (http:// or https://).
	ScriptMasterBaseURL string
	// ConnectTimeout bounds opening a connection (> 0).
	ConnectTimeout time.Duration
	// ReadTimeout bounds waiting for a response (> 0).
	ReadTimeout time.Duration
	// MaxRetries is how often a safe read is retried (>= 0); state-changing calls are never retried.
	MaxRetries int
	// BackoffBase is the first retry delay (> 0).
	BackoffBase time.Duration
	// BackoffCap is the longest retry delay (> 0).
	BackoffCap time.Duration
	// RateLimitMode is RateLimitWait or RateLimitRaise.
	RateLimitMode RateLimitMode
	// OrderRateLimitMaxWait is the longest an order call (place, modify, cancel, exit) waits for the
	// client-side rate limit (>= 0); a longer wait fails with a *RateLimitError and nothing is sent.
	OrderRateLimitMaxWait time.Duration
	// OrderRateLimitPerSecond is the order calls (place, modify, cancel, exit) per second the client sends
	// (1 to 30; above 10 only with AlgoID set).
	OrderRateLimitPerSecond int
	// OrderRateLimitPerMinute is the order calls (place, modify, cancel, exit) per rolling 60 seconds (1 to
	// 600, at least OrderRateLimitPerSecond). TradeSmart allows 600 per user per minute, modifications and
	// cancellations included (2026-12-05); lower it for an account still on a lower limit.
	OrderRateLimitPerMinute int
	// AlgoID is the exchange-approved algo ID sent on every PlaceOrder and ModifyOrder unless the call
	// passes its own; "" for none. String never shows it.
	AlgoID string
	// UserAgent is the User-Agent text (printable ASCII only).
	UserAgent string
	// LogPayloads logs request and response bodies (redacted) at debug level.
	LogPayloads bool
	// CheckTokenExpiry refuses a call with an expired access token before sending it.
	CheckTokenExpiry bool
	// HeartbeatInterval is the stream heartbeat period (> 0).
	HeartbeatInterval time.Duration
	// WsAuthTimeout bounds the stream login answer (> 0).
	WsAuthTimeout time.Duration
	// ReconnectMaxAttempts is the stream's reconnect budget (>= 0); nil for unlimited.
	ReconnectMaxAttempts *int
	// ReconnectBackoffBase is the first reconnect delay (> 0).
	ReconnectBackoffBase time.Duration
	// ReconnectBackoffCap is the longest reconnect delay (> 0).
	ReconnectBackoffCap time.Duration
	// KeepaliveExpiry is how long an idle pooled connection is kept (> 0).
	KeepaliveExpiry time.Duration
	// MaxConnections is the most connections open at once (>= 1).
	MaxConnections int
	// MaxKeepaliveConnections is the most idle pooled connections (>= 1, <= MaxConnections).
	MaxKeepaliveConnections int
	// StreamBacklogLimit is the most stream messages waiting for the handler (>= 1).
	StreamBacklogLimit int
	// ScriptMasterRefreshTime is the daily script-master refresh time, "HH:MM" (24-hour, IST).
	ScriptMasterRefreshTime string
	// ScriptMasterRecheckMinutes is how often an unchanged cached script master is re-checked (>= 1).
	ScriptMasterRecheckMinutes int
	// InstrumentsDir is the script-master folder when no destination is given; "" for the user cache
	// folder. A leading ~ is expanded.
	InstrumentsDir string
	// Environment is the TradeSmart environment: EnvironmentProduction, EnvironmentSandbox, or "" (not set).
	// When not set, FromEnv and StreamFromEnv read TRADESMART_ENVIRONMENT and every other constructor means
	// production. In the sandbox every address left at its production default is replaced by the sandbox
	// address, and the production host is refused in BaseURL, WsURL and AuthorizeURL. Ask for the sandbox
	// with this field; never set the sandbox addresses by hand. A configuration read back from a client
	// (Config) has it set and keeps its addresses.
	Environment Environment
}

// DefaultConfig returns every default of the contract. Each call returns a fresh value.
func DefaultConfig() ClientConfig {
	attempts := 20
	return ClientConfig{
		BaseURL:                    "https://v2api.tradesmartonline.in/NorenWClientAPIv2",
		WsURL:                      "wss://v2api.tradesmartonline.in/NorenWSAPI/",
		AuthorizeURL:               "https://v2api.tradesmartonline.in/OAuthlogin/authorize/oauth",
		ScriptMasterBaseURL:        "https://v2api.tradesmartonline.in",
		ConnectTimeout:             5 * time.Second,
		ReadTimeout:                10 * time.Second,
		MaxRetries:                 2,
		BackoffBase:                500 * time.Millisecond,
		BackoffCap:                 8 * time.Second,
		RateLimitMode:              RateLimitWait,
		OrderRateLimitMaxWait:      time.Second,
		OrderRateLimitPerSecond:    10,
		OrderRateLimitPerMinute:    600,
		UserAgent:                  "tradesmart-go/" + Version,
		CheckTokenExpiry:           true,
		HeartbeatInterval:          30 * time.Second,
		WsAuthTimeout:              10 * time.Second,
		ReconnectMaxAttempts:       &attempts,
		ReconnectBackoffBase:       time.Second,
		ReconnectBackoffCap:        60 * time.Second,
		KeepaliveExpiry:            50 * time.Second,
		MaxConnections:             10,
		MaxKeepaliveConnections:    5,
		StreamBacklogLimit:         1000,
		ScriptMasterRefreshTime:    "07:00",
		ScriptMasterRecheckMinutes: 15,
	}
}

// newConfigurationError builds a *ConfigurationError whose stored text is already redacted, so every
// way of printing the error (also %#v) is safe. Callers pass fixed texts that never hold a value.
func newConfigurationError(message string) *ConfigurationError {
	return &ConfigurationError{TradeSmartError{Message: redact(message)}}
}

// validate checks every setting in the contract's order; the error names the setting, never the value.
func (c ClientConfig) validate() error {
	return c.check(nil)
}

// check validates c; bad names the settings ConfigFromMap could not read (wrong type), which fail at
// their place in the order like an out-of-range value.
func (c ClientConfig) check(bad map[string]bool) error {
	fail := newConfigurationError
	for _, name := range []string{
		"base_url", "ws_url", "authorize_url", "script_master_base_url", "user_agent", "script_master_refresh_time",
	} {
		if bad[name] {
			return fail(name + " must be a string")
		}
	}
	for _, name := range []string{"log_payloads", "check_token_expiry"} {
		if bad[name] {
			return fail(name + " must be true or false")
		}
	}
	for _, s := range []struct {
		name  string
		value string
	}{{"base_url", c.BaseURL}, {"authorize_url", c.AuthorizeURL}, {"script_master_base_url", c.ScriptMasterBaseURL}} {
		if !strings.HasPrefix(s.value, "http://") && !strings.HasPrefix(s.value, "https://") {
			return fail(s.name + " must start with http:// or https://")
		}
	}
	if !strings.HasPrefix(c.WsURL, "ws://") && !strings.HasPrefix(c.WsURL, "wss://") {
		return fail("ws_url must start with ws:// or wss://")
	}
	for _, d := range []struct {
		name  string
		value time.Duration
	}{
		{"connect_timeout", c.ConnectTimeout}, {"read_timeout", c.ReadTimeout}, {"backoff_base", c.BackoffBase},
		{"backoff_cap", c.BackoffCap}, {"heartbeat_interval", c.HeartbeatInterval},
		{"ws_auth_timeout", c.WsAuthTimeout}, {"reconnect_backoff_base", c.ReconnectBackoffBase},
		{"reconnect_backoff_cap", c.ReconnectBackoffCap}, {"keepalive_expiry", c.KeepaliveExpiry},
	} {
		if bad[d.name] || d.value <= 0 {
			return fail(d.name + " must be a finite positive number")
		}
	}
	for _, n := range []struct {
		name    string
		value   int
		minimum int
	}{
		{"max_connections", c.MaxConnections, 1}, {"max_keepalive_connections", c.MaxKeepaliveConnections, 1},
		{"stream_backlog_limit", c.StreamBacklogLimit, 1},
		{"script_master_recheck_minutes", c.ScriptMasterRecheckMinutes, 1}, {"max_retries", c.MaxRetries, 0},
	} {
		if bad[n.name] || n.value < n.minimum {
			return fail(n.name + " must be an integer >= " + strconv.Itoa(n.minimum))
		}
	}
	if bad["reconnect_max_attempts"] || (c.ReconnectMaxAttempts != nil && *c.ReconnectMaxAttempts < 0) {
		return fail("reconnect_max_attempts must be an integer >= 0 or nil")
	}
	if c.MaxKeepaliveConnections > c.MaxConnections {
		return fail("max_keepalive_connections must be <= max_connections")
	}
	if !isPrintableASCII(c.UserAgent) {
		return fail("user_agent must contain only printable ASCII characters (no control characters)")
	}
	if !isHHMM(c.ScriptMasterRefreshTime) {
		return fail("script_master_refresh_time must be HH:MM (24-hour, IST)")
	}
	if bad["order_rate_limit_max_wait"] || c.OrderRateLimitMaxWait < 0 {
		return fail("order_rate_limit_max_wait must be a finite number >= 0")
	}
	if bad["order_rate_limit_per_second"] || c.OrderRateLimitPerSecond < 1 || c.OrderRateLimitPerSecond > 30 {
		return fail("order_rate_limit_per_second must be an integer from 1 to 30")
	}
	if bad["order_rate_limit_per_minute"] || c.OrderRateLimitPerMinute < 1 || c.OrderRateLimitPerMinute > 600 {
		return fail("order_rate_limit_per_minute must be an integer from 1 to 600")
	}
	if c.OrderRateLimitPerMinute < c.OrderRateLimitPerSecond {
		return fail("order_rate_limit_per_minute must be at least order_rate_limit_per_second")
	}
	if bad["algo_id"] || (c.AlgoID != "" && isBlankText(c.AlgoID)) {
		return fail("algo_id must be a non-blank string or nil")
	}
	if c.OrderRateLimitPerSecond > 10 && c.AlgoID == "" {
		return fail("order_rate_limit_per_second above 10 needs algo_id (TradeSmart requires an algo ID for " +
			"more than 10 orders per second)")
	}
	if bad["rate_limit_mode"] || (c.RateLimitMode != RateLimitWait && c.RateLimitMode != RateLimitRaise) {
		return fail("rate_limit_mode must be 'wait' or 'raise'")
	}
	if bad["instruments_dir"] || (c.InstrumentsDir != "" && isBlankText(c.InstrumentsDir)) {
		return fail("instruments_dir must be a non-empty path or nil")
	}
	if bad["environment"] || !c.Environment.valid() {
		return fail("environment must be 'production' or 'sandbox'")
	}
	return nil
}

// isPrintableASCII reports whether every byte of s is in the space to tilde range.
func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// isHHMM reports whether s is a 24-hour time "HH:MM".
func isHHMM(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	for _, i := range []int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	hour := int(s[0]-'0')*10 + int(s[1]-'0')
	return hour <= 23 && s[3] <= '5'
}

// isBlankText reports whether s holds only white space (Python's str.strip() is empty).
func isBlankText(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// String shows every setting; the algo id is shown as *** when set.
func (c ClientConfig) String() string {
	var b strings.Builder
	b.WriteString("ClientConfig{")
	v := reflect.ValueOf(c)
	for i := 0; i < v.NumField(); i++ {
		if i > 0 {
			b.WriteString(", ")
		}
		name := v.Type().Field(i).Name
		b.WriteString(name)
		b.WriteString(": ")
		switch value := v.Field(i).Interface().(type) {
		case *int:
			if value == nil {
				b.WriteString("nil")
			} else {
				b.WriteString(strconv.Itoa(*value))
			}
		case Environment:
			b.WriteString(strconv.Quote(string(value)))
		case string:
			if name == "AlgoID" && value != "" {
				value = "***"
			}
			b.WriteString(strconv.Quote(value))
		default:
			fmt.Fprint(&b, value)
		}
	}
	b.WriteString("}")
	return b.String()
}

// GoString is String, so %#v never shows the algo id either.
func (c ClientConfig) GoString() string { return c.String() }

// Format writes String for every verb, so no verb (%d included) shows the algo id.
func (c ClientConfig) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(c.String()))
}

// LogValue is the String text, so slog (text or JSON handler) never shows the algo id.
func (c ClientConfig) LogValue() slog.Value { return slog.StringValue(c.String()) }

// configKind is how ConfigFromMap reads one setting.
type configKind int

const (
	kindText configKind = iota
	kindNullableText
	kindFlag
	kindSeconds
	kindCount
	kindNullableCount
	kindMode
	kindEnvironment
)

// configSettings maps each contract name to its kind and field (immutable table).
var configSettings = map[string]struct {
	kind  configKind
	field func(*ClientConfig) any
}{
	"base_url":                      {kindText, func(c *ClientConfig) any { return &c.BaseURL }},
	"ws_url":                        {kindText, func(c *ClientConfig) any { return &c.WsURL }},
	"authorize_url":                 {kindText, func(c *ClientConfig) any { return &c.AuthorizeURL }},
	"script_master_base_url":        {kindText, func(c *ClientConfig) any { return &c.ScriptMasterBaseURL }},
	"user_agent":                    {kindText, func(c *ClientConfig) any { return &c.UserAgent }},
	"script_master_refresh_time":    {kindText, func(c *ClientConfig) any { return &c.ScriptMasterRefreshTime }},
	"algo_id":                       {kindNullableText, func(c *ClientConfig) any { return &c.AlgoID }},
	"instruments_dir":               {kindNullableText, func(c *ClientConfig) any { return &c.InstrumentsDir }},
	"log_payloads":                  {kindFlag, func(c *ClientConfig) any { return &c.LogPayloads }},
	"check_token_expiry":            {kindFlag, func(c *ClientConfig) any { return &c.CheckTokenExpiry }},
	"connect_timeout":               {kindSeconds, func(c *ClientConfig) any { return &c.ConnectTimeout }},
	"read_timeout":                  {kindSeconds, func(c *ClientConfig) any { return &c.ReadTimeout }},
	"backoff_base":                  {kindSeconds, func(c *ClientConfig) any { return &c.BackoffBase }},
	"backoff_cap":                   {kindSeconds, func(c *ClientConfig) any { return &c.BackoffCap }},
	"order_rate_limit_max_wait":     {kindSeconds, func(c *ClientConfig) any { return &c.OrderRateLimitMaxWait }},
	"heartbeat_interval":            {kindSeconds, func(c *ClientConfig) any { return &c.HeartbeatInterval }},
	"ws_auth_timeout":               {kindSeconds, func(c *ClientConfig) any { return &c.WsAuthTimeout }},
	"reconnect_backoff_base":        {kindSeconds, func(c *ClientConfig) any { return &c.ReconnectBackoffBase }},
	"reconnect_backoff_cap":         {kindSeconds, func(c *ClientConfig) any { return &c.ReconnectBackoffCap }},
	"keepalive_expiry":              {kindSeconds, func(c *ClientConfig) any { return &c.KeepaliveExpiry }},
	"max_retries":                   {kindCount, func(c *ClientConfig) any { return &c.MaxRetries }},
	"order_rate_limit_per_second":   {kindCount, func(c *ClientConfig) any { return &c.OrderRateLimitPerSecond }},
	"order_rate_limit_per_minute":   {kindCount, func(c *ClientConfig) any { return &c.OrderRateLimitPerMinute }},
	"max_connections":               {kindCount, func(c *ClientConfig) any { return &c.MaxConnections }},
	"max_keepalive_connections":     {kindCount, func(c *ClientConfig) any { return &c.MaxKeepaliveConnections }},
	"stream_backlog_limit":          {kindCount, func(c *ClientConfig) any { return &c.StreamBacklogLimit }},
	"script_master_recheck_minutes": {kindCount, func(c *ClientConfig) any { return &c.ScriptMasterRecheckMinutes }},
	"reconnect_max_attempts":        {kindNullableCount, func(c *ClientConfig) any { return &c.ReconnectMaxAttempts }},
	"rate_limit_mode":               {kindMode, func(c *ClientConfig) any { return &c.RateLimitMode }},
	"environment":                   {kindEnvironment, func(c *ClientConfig) any { return &c.Environment }},
}

// ConfigFromMap builds a ClientConfig from DefaultConfig and untyped values keyed by the contract's
// setting names (for example "read_timeout" or "max_retries"), as read from a JSON or YAML file. Decode
// JSON with a json.Decoder after calling UseNumber, so numbers arrive as json.Number: json.Unmarshal into a
// map[string]any makes every number a float64, which an integer setting refuses. It checks
// types strictly: a duration is a number of seconds (an integer or float type, json.Number or a
// time.Duration; never a bool or a string), a count an integer (a float such as 2.0 is refused), text a
// string and a flag a bool; algo_id, instruments_dir and reconnect_max_attempts may be nil. An unknown
// name fails with "unknown setting <name>"; a wrong type or an invalid value fails with a
// *ConfigurationError that names the setting and never shows the value. A trailing slash of base_url is stripped.
// environment is text ("production" or "sandbox", exactly); nil means not set, and "" is refused.
func ConfigFromMap(values map[string]any) (ClientConfig, error) {
	cfg := DefaultConfig()
	bad := map[string]bool{}
	for name, value := range values {
		setting, ok := configSettings[name]
		if !ok {
			return ClientConfig{}, newConfigurationError("unknown setting " + redact(name))
		}
		if !setConfigValue(setting.kind, setting.field(&cfg), value) {
			bad[name] = true
		}
	}
	if err := cfg.check(bad); err != nil {
		return ClientConfig{}, err
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	return cfg, nil
}

// setConfigValue stores value in field (a pointer to the setting) and reports whether its type and form
// were acceptable; ranges are checked later by check.
func setConfigValue(kind configKind, field any, value any) bool {
	switch kind {
	case kindText:
		s, ok := value.(string)
		if ok {
			*field.(*string) = s
		}
		return ok
	case kindNullableText:
		if value == nil {
			*field.(*string) = ""
			return true
		}
		s, ok := value.(string)
		if !ok || isBlankText(s) {
			return false
		}
		*field.(*string) = s
		return true
	case kindFlag:
		b, ok := value.(bool)
		if ok {
			*field.(*bool) = b
		}
		return ok
	case kindSeconds:
		d, ok := secondsValue(value)
		if ok {
			*field.(*time.Duration) = d
		}
		return ok
	case kindCount:
		n, ok := countValue(value)
		if ok {
			*field.(*int) = n
		}
		return ok
	case kindNullableCount:
		if value == nil {
			*field.(**int) = nil
			return true
		}
		n, ok := countValue(value)
		if ok {
			*field.(**int) = &n
		}
		return ok
	case kindEnvironment:
		// nil is not set; a present "" is refused like any other bad value (only the struct's zero value means
		// not set); other text is kept as given so check refuses an unknown value.
		switch m := value.(type) {
		case nil:
			*field.(*Environment) = ""
			return true
		case string:
			*field.(*Environment) = Environment(m)
			return m != ""
		case Environment:
			*field.(*Environment) = m
			return m != ""
		}
		return false
	case kindMode:
		switch m := value.(type) {
		case string:
			*field.(*RateLimitMode) = RateLimitMode(m)
			return true
		case RateLimitMode:
			*field.(*RateLimitMode) = m
			return true
		}
		return false
	}
	return false
}

// secondsValue reads a number of seconds as a duration: finite, inside the duration range, never a
// bool or string. A time.Duration is taken as is.
func secondsValue(value any) (time.Duration, bool) {
	switch v := value.(type) {
	case time.Duration:
		return v, true
	case json.Number:
		d, ok := parseDecimalText(string(v))
		if !ok {
			return 0, false
		}
		return durationFromSeconds(d)
	case float64: //nolint:forbidigo // a seconds value from the caller's map, converted to a decimal at once
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return durationFromSeconds(decimal.NewFromFloat(v))
	case float32: //nolint:forbidigo // a seconds value from the caller's map, converted to a decimal at once
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) { //nolint:forbidigo // checked before converting
			return 0, false
		}
		return durationFromSeconds(decimal.NewFromFloat32(v))
	}
	n, ok := goInteger(value)
	if !ok {
		return 0, false
	}
	return durationFromSeconds(decimal.NewFromInt(n))
}

// durationFromSeconds converts seconds to a duration rounded to the nanosecond; a value outside the
// time.Duration range is refused.
func durationFromSeconds(seconds decimal.Decimal) (time.Duration, bool) {
	nanos := seconds.Shift(9).Round(0)
	if nanos.Cmp(decimal.NewFromInt(math.MaxInt64)) >= 0 || nanos.Cmp(decimal.NewFromInt(math.MinInt64)) <= 0 {
		return 0, false
	}
	return time.Duration(nanos.IntPart()), true
}

// countValue reads an integer setting: a Go integer type or a json.Number written as an integer; every
// float (also 2.0 and NaN), bool and string is refused, as is a value outside int.
func countValue(value any) (int, bool) {
	if v, ok := value.(json.Number); ok {
		if strings.ContainsAny(string(v), ".eE") {
			return 0, false
		}
		n, err := strconv.ParseInt(string(v), 10, strconv.IntSize)
		return int(n), err == nil
	}
	n, ok := goInteger(value)
	if !ok || int64(int(n)) != n {
		return 0, false
	}
	return int(n), true
}

// goInteger reads any Go integer type (not a time.Duration, which callers handle first) as int64.
func goInteger(value any) (int64, bool) {
	switch v := value.(type) {
	case int:
		return int64(v), true
	case int8:
		return int64(v), true
	case int16:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case uint:
		return uintValue(uint64(v))
	case uint8:
		return int64(v), true
	case uint16:
		return int64(v), true
	case uint32:
		return int64(v), true
	case uint64:
		return uintValue(v)
	}
	return 0, false
}

func uintValue(v uint64) (int64, bool) {
	if v > math.MaxInt64 {
		return 0, false
	}
	return int64(v), true
}
