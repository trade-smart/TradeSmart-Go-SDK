package tradesmart

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// tokenValue is a synthetic access token; no output may contain it.
const tokenValue = "synthetic-token-0001"

func mustTime(t *testing.T, text string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestNewAccessTokenExpiresAtTheNext0600IST(t *testing.T) {
	issued := mustTime(t, "2026-11-10T09:15:00+05:30")
	tok, err := NewAccessToken(tokenValue, issued)
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value().Reveal() != tokenValue || !tok.IssuedAt().Equal(issued) {
		t.Errorf("Value/IssuedAt = %v / %v", tok.Value().Reveal(), tok.IssuedAt())
	}
	want := mustTime(t, "2026-11-11T06:00:00+05:30")
	if !tok.ExpiresAt().Equal(want) || tok.ExpiresAt().Location() != IST {
		t.Errorf("ExpiresAt = %v, want %v in IST", tok.ExpiresAt(), want)
	}
	if tok.IsExpired(want.Add(-time.Microsecond)) || !tok.IsExpired(want) || !tok.IsExpired(want.Add(time.Hour)) {
		t.Error("IsExpired is not now >= expires_at")
	}
}

func TestNewAccessTokenStripsTheToken(t *testing.T) {
	tok, err := NewAccessToken(" \t"+tokenValue+"\r\n", mustTime(t, "2026-11-10T09:15:00+05:30"))
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value().Reveal() != tokenValue {
		t.Errorf("Value = %q", tok.Value().Reveal())
	}
}

func TestNewAccessTokenRefusesBadTokens(t *testing.T) {
	issued := mustTime(t, "2026-11-10T09:15:00+05:30")
	for name, token := range map[string]string{
		"empty":         "",
		"blank":         " \n",
		"inner space":   "synthetic token",
		"control":       "synthetic\x01token",
		"non-ASCII":     "synthetic-tökén",
		"inner newline": "synthetic\ntoken",
		"DEL":           "synthetic\x7ftoken",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewAccessToken(token, issued)
			var ce *ConfigurationError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want *ConfigurationError", err)
			}
			for _, out := range []string{fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
				if strings.TrimSpace(token) != "" && strings.Contains(out, strings.TrimSpace(token)) {
					t.Errorf("the error shows the token: %s", out)
				}
			}
			if name != "empty" && name != "blank" && !strings.Contains(err.Error(), "printable ASCII") {
				t.Errorf("message = %q", err.Error())
			}
		})
	}
}

func TestNewAccessTokenRefusesAZeroIssueTime(t *testing.T) {
	_, err := NewAccessToken(tokenValue, time.Time{})
	var ce *ConfigurationError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *ConfigurationError", err)
	}
}

func TestAccessTokenFormattingHidesTheToken(t *testing.T) {
	tok, err := NewAccessToken(tokenValue, mustTime(t, "2026-11-10T09:15:00+05:30"))
	if err != nil {
		t.Fatal(err)
	}
	outputs := []string{tok.String(), tok.GoString()}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x"} {
		outputs = append(outputs, fmt.Sprintf(verb, tok), fmt.Sprintf(verb, &tok), fmt.Sprintf(verb, struct{ T AccessToken }{tok}),
			fmt.Sprintf(verb, struct{ t AccessToken }{tok}))
	}
	var buf bytes.Buffer
	slog.New(slog.NewJSONHandler(&buf, nil)).Info("x", "token", tok)
	slog.New(slog.NewTextHandler(&buf, nil)).Info("x", "token", tok, "ptr", &tok)
	data, err := json.Marshal(struct{ T AccessToken }{tok})
	if err != nil {
		t.Fatal(err)
	}
	outputs = append(outputs, buf.String(), string(data))
	for _, out := range outputs {
		if strings.Contains(out, tokenValue) {
			t.Errorf("output shows the token: %s", out)
		}
	}
	if !strings.Contains(tok.String(), "2026-11-11T06:00:00+05:30") {
		t.Errorf("String = %q, want the expiry", tok.String())
	}
}
