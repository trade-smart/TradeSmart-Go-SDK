package tradesmart

import (
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
)

// TestConformanceConfigDefaults runs every case of config_defaults.json through ConfigFromMap: the
// overrides arrive as the SDK's JSON reader gives them (json.Number for numbers, "NaN" and "Infinity" as
// strings), so a float for an integer setting, a boolean for a number and a string for a number are all
// refused as in the Python reference, and no case is skipped.
func TestConformanceConfigDefaults(t *testing.T) {
	vectors := loadVectors(t, "config_defaults.json")
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vectors.Cases {
		runVector(t, "config_defaults.json", c.Name, func(t *testing.T) {
			input := mustObject(t, c.Input)
			expected := mustObject(t, c.Expected)
			overridesValue, _ := input.Get("overrides")
			overrides := mustObject(t, overridesValue)
			values := map[string]any{}
			for _, key := range overrides.Keys() {
				values[key], _ = overrides.Get(key)
			}
			cfg, err := ConfigFromMap(values)
			if wantError, ok := expected.Get("error"); ok {
				var ce *ConfigurationError
				if wantError != "ConfigurationError" || !errors.As(err, &ce) {
					t.Fatalf("ConfigFromMap = %v; want %v", err, wantError)
				}
				message, _ := expected.Get("message")
				if want := goConfigWords(message.(string)); err.Error() != want {
					t.Fatalf("message = %q, want %q", err.Error(), want)
				}
				return
			}
			if err != nil {
				t.Fatalf("ConfigFromMap: %v", err)
			}
			fields := expected.Keys()
			if listed, _ := input.Get("fields"); listed != nil {
				fields = fields[:0]
				for _, name := range listed.([]any) {
					fields = append(fields, name.(string))
				}
			}
			for _, name := range fields {
				want, ok := expected.Get(name)
				if !ok {
					t.Fatalf("expected has no %s", name)
				}
				got := configSetting(t, cfg, name)
				if !sameSetting(got, want) {
					t.Errorf("%s = %#v, want %#v", name, got, want)
				}
			}
		})
	}
}

// goConfigWords turns the Python words of a vector message into Go's (true/false, nil).
func goConfigWords(message string) string {
	message = strings.ReplaceAll(message, "True or False", "true or false")
	return strings.ReplaceAll(message, "or None", "or nil")
}

// configSetting reads one setting by its contract name: durations in seconds (float64), counts as int,
// the null forms ("" text, nil pointer) as nil.
func configSetting(t *testing.T, c ClientConfig, name string) any {
	t.Helper()
	text := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	switch name {
	case "base_url":
		return c.BaseURL
	case "ws_url":
		return c.WsURL
	case "authorize_url":
		return c.AuthorizeURL
	case "script_master_base_url":
		return c.ScriptMasterBaseURL
	case "connect_timeout":
		return c.ConnectTimeout.Seconds()
	case "read_timeout":
		return c.ReadTimeout.Seconds()
	case "max_retries":
		return c.MaxRetries
	case "backoff_base":
		return c.BackoffBase.Seconds()
	case "backoff_cap":
		return c.BackoffCap.Seconds()
	case "rate_limit_mode":
		return string(c.RateLimitMode)
	case "order_rate_limit_max_wait":
		return c.OrderRateLimitMaxWait.Seconds()
	case "order_rate_limit_per_second":
		return c.OrderRateLimitPerSecond
	case "order_rate_limit_per_minute":
		return c.OrderRateLimitPerMinute
	case "algo_id":
		return text(c.AlgoID)
	case "user_agent":
		return c.UserAgent
	case "log_payloads":
		return c.LogPayloads
	case "check_token_expiry":
		return c.CheckTokenExpiry
	case "heartbeat_interval":
		return c.HeartbeatInterval.Seconds()
	case "ws_auth_timeout":
		return c.WsAuthTimeout.Seconds()
	case "reconnect_max_attempts":
		if c.ReconnectMaxAttempts == nil {
			return nil
		}
		return *c.ReconnectMaxAttempts
	case "reconnect_backoff_base":
		return c.ReconnectBackoffBase.Seconds()
	case "reconnect_backoff_cap":
		return c.ReconnectBackoffCap.Seconds()
	case "keepalive_expiry":
		return c.KeepaliveExpiry.Seconds()
	case "max_connections":
		return c.MaxConnections
	case "max_keepalive_connections":
		return c.MaxKeepaliveConnections
	case "stream_backlog_limit":
		return c.StreamBacklogLimit
	case "script_master_refresh_time":
		return c.ScriptMasterRefreshTime
	case "script_master_recheck_minutes":
		return c.ScriptMasterRecheckMinutes
	case "instruments_dir":
		return text(c.InstrumentsDir)
	}
	t.Fatalf("unknown setting %s", name)
	return nil
}

// sameSetting compares a read setting with a vector value; numbers within the file's tolerance (1e-12).
func sameSetting(got, want any) bool {
	switch w := want.(type) {
	case json.Number:
		expected, err := strconv.ParseFloat(string(w), 64)
		if err != nil {
			return false
		}
		switch g := got.(type) {
		case float64:
			return math.Abs(g-expected) <= 1e-12
		case int:
			return math.Abs(float64(g)-expected) <= 1e-12
		}
		return false
	case string:
		w = strings.ReplaceAll(w, "tradesmart-python/<version>", "tradesmart-go/"+Version)
		return got == w
	}
	return got == want
}
