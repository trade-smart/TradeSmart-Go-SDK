package tradesmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func wantConfigError(t *testing.T, err error, message string) {
	t.Helper()
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
	if err.Error() != message {
		t.Fatalf("message = %q, want %q", err.Error(), message)
	}
}

func TestDefaultConfigIsValid(t *testing.T) {
	cfg := DefaultConfig()
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if cfg.UserAgent != "tradesmart-go/"+Version {
		t.Fatalf("UserAgent = %q", cfg.UserAgent)
	}
	if cfg.ConnectTimeout != 5*time.Second || cfg.BackoffBase != 500*time.Millisecond {
		t.Fatalf("durations = %v, %v", cfg.ConnectTimeout, cfg.BackoffBase)
	}
	if cfg.ReconnectMaxAttempts == nil || *cfg.ReconnectMaxAttempts != 20 {
		t.Fatal("ReconnectMaxAttempts is not 20")
	}
	if cfg.RateLimitMode != RateLimitWait {
		t.Fatalf("RateLimitMode = %q", cfg.RateLimitMode)
	}
}

func TestDefaultConfigReturnsAFreshReconnectBudget(t *testing.T) {
	a := DefaultConfig()
	*a.ReconnectMaxAttempts = 3
	if b := DefaultConfig(); *b.ReconnectMaxAttempts != 20 {
		t.Fatal("DefaultConfig shares its reconnect budget pointer")
	}
}

func TestValidateRefusesZeroMaxConnections(t *testing.T) {
	cfg := DefaultConfig()
	cfg.MaxConnections = 0
	wantConfigError(t, cfg.validate(), "max_connections must be an integer >= 1")
}

func TestValidateRefusesZeroDuration(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ReadTimeout = 0
	wantConfigError(t, cfg.validate(), "read_timeout must be a finite positive number")
}

func TestValidateAllowsZeroMaxWaitButNotNegative(t *testing.T) {
	cfg := DefaultConfig()
	cfg.OrderRateLimitMaxWait = 0
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	cfg.OrderRateLimitMaxWait = -time.Second
	wantConfigError(t, cfg.validate(), "order_rate_limit_max_wait must be a finite number >= 0")
}

func TestValidateRefusesElevenOrdersPerSecondWithoutAlgoID(t *testing.T) {
	cfg := DefaultConfig()
	cfg.OrderRateLimitPerSecond = 11
	wantConfigError(t, cfg.validate(), "order_rate_limit_per_second above 10 needs algo_id (TradeSmart "+
		"requires an algo ID for more than 10 orders per second)")
	cfg.AlgoID = "123456"
	if err := cfg.validate(); err != nil {
		t.Fatalf("validate with algo id: %v", err)
	}
}

func TestValidateRefusesBlankAlgoIDAndInstrumentsDir(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AlgoID = "  "
	wantConfigError(t, cfg.validate(), "algo_id must be a non-blank string or nil")
	cfg = DefaultConfig()
	cfg.InstrumentsDir = " "
	wantConfigError(t, cfg.validate(), "instruments_dir must be a non-empty path or nil")
}

func TestValidateRefusesUnknownRateLimitMode(t *testing.T) {
	cfg := DefaultConfig()
	cfg.RateLimitMode = "drop"
	wantConfigError(t, cfg.validate(), "rate_limit_mode must be 'wait' or 'raise'")
}

func TestValidateNeverEchoesTheUserAgent(t *testing.T) {
	cfg := DefaultConfig()
	cfg.UserAgent = "app\r\nX-Evil: 1"
	err := cfg.validate()
	wantConfigError(t, err, "user_agent must contain only printable ASCII characters (no control characters)")
	if strings.Contains(fmt.Sprintf("%#v", err), "Evil") {
		t.Fatal("the error holds the value")
	}
}

func TestConfigFromMapStripsTrailingSlashes(t *testing.T) {
	cfg, err := ConfigFromMap(map[string]any{"base_url": "https://x/"})
	if err != nil {
		t.Fatalf("ConfigFromMap: %v", err)
	}
	if cfg.BaseURL != "https://x" {
		t.Fatalf("BaseURL = %q", cfg.BaseURL)
	}
}

func TestConfigFromMapAcceptsGoNumbers(t *testing.T) {
	cfg, err := ConfigFromMap(map[string]any{
		"connect_timeout":           1.5,
		"read_timeout":              3,
		"backoff_cap":               2 * time.Second,
		"max_retries":               int64(4),
		"heartbeat_interval":        float32(0.5),
		"ws_auth_timeout":           uint8(7),
		"max_connections":           uint32(8),
		"max_keepalive_connections": int32(2),
		"stream_backlog_limit":      uint(50),
		"keepalive_expiry":          json.Number("2.5e1"),
		"order_rate_limit_max_wait": json.Number("0.25"),
		"rate_limit_mode":           RateLimitRaise,
		"reconnect_max_attempts":    nil,
	})
	if err != nil {
		t.Fatalf("ConfigFromMap: %v", err)
	}
	if cfg.ConnectTimeout != 1500*time.Millisecond || cfg.ReadTimeout != 3*time.Second ||
		cfg.BackoffCap != 2*time.Second || cfg.OrderRateLimitMaxWait != 250*time.Millisecond {
		t.Fatalf("durations = %v %v %v %v", cfg.ConnectTimeout, cfg.ReadTimeout, cfg.BackoffCap,
			cfg.OrderRateLimitMaxWait)
	}
	if cfg.HeartbeatInterval != 500*time.Millisecond || cfg.WsAuthTimeout != 7*time.Second ||
		cfg.KeepaliveExpiry != 25*time.Second || cfg.MaxConnections != 8 || cfg.MaxKeepaliveConnections != 2 ||
		cfg.StreamBacklogLimit != 50 {
		t.Fatalf("got %v %v %v %d %d %d", cfg.HeartbeatInterval, cfg.WsAuthTimeout, cfg.KeepaliveExpiry,
			cfg.MaxConnections, cfg.MaxKeepaliveConnections, cfg.StreamBacklogLimit)
	}
	if cfg.MaxRetries != 4 || cfg.RateLimitMode != RateLimitRaise || cfg.ReconnectMaxAttempts != nil {
		t.Fatalf("got %d %q %v", cfg.MaxRetries, cfg.RateLimitMode, cfg.ReconnectMaxAttempts)
	}
}

func TestConfigFromMapRefusesBadGoValues(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"connect_timeout", math.NaN(), "connect_timeout must be a finite positive number"},
		{"connect_timeout", math.Inf(1), "connect_timeout must be a finite positive number"},
		{"connect_timeout", 1e300, "connect_timeout must be a finite positive number"},
		{"connect_timeout", 1e-12, "connect_timeout must be a finite positive number"},
		{"connect_timeout", float32(math.NaN()), "connect_timeout must be a finite positive number"},
		{"connect_timeout", json.Number("1e999"), "connect_timeout must be a finite positive number"},
		{"connect_timeout", int8(-1), "connect_timeout must be a finite positive number"},
		{"max_connections", uint16(0), "max_connections must be an integer >= 1"},
		{"max_retries", int16(-1), "max_retries must be an integer >= 0"},
		{"max_retries", float64(2), "max_retries must be an integer >= 0"},
		{"max_retries", json.Number("1e2"), "max_retries must be an integer >= 0"},
		{"max_retries", uint64(math.MaxUint64), "max_retries must be an integer >= 0"},
		{"stream_backlog_limit", json.Number("99999999999999999999999"), "stream_backlog_limit must be an integer >= 1"},
		{"log_payloads", nil, "log_payloads must be true or false"},
		{"user_agent", nil, "user_agent must be a string"},
		{"rate_limit_mode", 1, "rate_limit_mode must be 'wait' or 'raise'"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := ConfigFromMap(map[string]any{c.name: c.value})
			wantConfigError(t, err, c.want)
		})
	}
}

func TestConfigFromMapNamesAnUnknownSetting(t *testing.T) {
	_, err := ConfigFromMap(map[string]any{"max_retry": 1})
	wantConfigError(t, err, "unknown setting max_retry")
}

func TestConfigFromMapAcceptsJSONDecodedWithUseNumber(t *testing.T) {
	decoder := json.NewDecoder(strings.NewReader(`{"max_retries": 3, "read_timeout": 2.5, "algo_id": null}`))
	decoder.UseNumber()
	var values map[string]any
	if err := decoder.Decode(&values); err != nil {
		t.Fatalf("decode: %v", err)
	}
	cfg, err := ConfigFromMap(values)
	if err != nil {
		t.Fatalf("ConfigFromMap: %v", err)
	}
	if cfg.MaxRetries != 3 || cfg.ReadTimeout != 2500*time.Millisecond || cfg.AlgoID != "" {
		t.Fatalf("got %d %v %q", cfg.MaxRetries, cfg.ReadTimeout, cfg.AlgoID)
	}
	// Without UseNumber every JSON number is a float64, which an integer setting refuses.
	var floats map[string]any
	if err := json.Unmarshal([]byte(`{"max_retries": 3}`), &floats); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	_, err = ConfigFromMap(floats)
	wantConfigError(t, err, "max_retries must be an integer >= 0")
}

func TestConfigStringHidesAlgoID(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AlgoID = "987654"
	for _, format := range []string{"%v", "%+v", "%#v", "%s", "%d", "%x", "%t"} {
		if text := fmt.Sprintf(format, cfg); strings.Contains(text, "987654") {
			t.Fatalf("%s shows the algo id: %s", format, text)
		}
	}
	if text := fmt.Sprint(cfg); !strings.Contains(text, "AlgoID") || !strings.Contains(text, "BaseURL") {
		t.Fatalf("String() = %s", text)
	}
}
