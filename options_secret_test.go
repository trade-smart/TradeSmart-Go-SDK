package tradesmart

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Synthetic values only: none of them is a real credential.
const (
	syntheticTokenText  = "synthetic-access-token-text-0001"
	syntheticAppKeyText = "synthetic-app-key-text-0002"
	syntheticSecretText = "synthetic-secret-key-text-0003"
	syntheticAlgoIDText = "synthetic-algo-id-0004"
	syntheticBaseURL    = "https://options-mask.example.test/api"
)

// slogText logs v under the key "opts" with the text or (useJSON) the JSON handler and returns the output.
func slogText(t *testing.T, useJSON bool, v any) string {
	t.Helper()
	var buf bytes.Buffer
	var h slog.Handler
	if useJSON {
		h = slog.NewJSONHandler(&buf, nil)
	} else {
		h = slog.NewTextHandler(&buf, nil)
	}
	slog.New(h).Info("client options", slog.Any("opts", v))
	return buf.String()
}

// printings returns every fmt and slog rendering of v (and its pointer ptr), by name.
func printings(t *testing.T, v any, ptr any) map[string]string {
	t.Helper()
	return map[string]string{
		"%v":                fmt.Sprintf("%v", v),
		"%+v":               fmt.Sprintf("%+v", v),
		"%#v":               fmt.Sprintf("%#v", v),
		"%s":                fmt.Sprintf("%s", v),
		"%q":                fmt.Sprintf("%q", v),
		"%d":                fmt.Sprintf("%d", v),
		"%v pointer":        fmt.Sprintf("%v", ptr),
		"%+v pointer":       fmt.Sprintf("%+v", ptr),
		"Sprint":            fmt.Sprint(v),
		"slog text":         slogText(t, false, v),
		"slog json":         slogText(t, true, v),
		"slog text pointer": slogText(t, false, ptr),
		"slog json pointer": slogText(t, true, ptr),
	}
}

// marshalText is json.Marshal(v) as text.
func marshalText(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(raw)
}

// syntheticOptions is an Options with every field set to a synthetic value.
func syntheticOptions(t *testing.T) Options {
	t.Helper()
	cfg := DefaultConfig()
	cfg.BaseURL = syntheticBaseURL
	cfg.AlgoID = syntheticAlgoIDText
	token, err := NewAccessToken(syntheticTokenText, time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("NewAccessToken: %v", err)
	}
	return Options{
		AccessToken: NewSecret(syntheticTokenText),
		Token:       &token,
		AppKey:      NewSecret(syntheticAppKeyText),
		SecretKey:   NewSecret(syntheticSecretText),
		Config:      &cfg,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

var syntheticSecrets = []string{syntheticTokenText, syntheticAppKeyText, syntheticSecretText}

func TestOptionsNeverPrintsSecrets(t *testing.T) {
	opts := syntheticOptions(t)
	for name, out := range printings(t, opts, &opts) {
		t.Run(name, func(t *testing.T) {
			for _, secret := range append(syntheticSecrets, syntheticAlgoIDText) {
				if strings.Contains(out, secret) {
					t.Fatalf("output shows a secret: %s", out)
				}
			}
			if !strings.Contains(out, redactMask) {
				t.Errorf("output has no mask %q: %s", redactMask, out)
			}
			if !strings.Contains(out, "options-mask.example.test") {
				t.Errorf("output has no base URL: %s", out)
			}
		})
	}
}

func TestOptionsJSONLeavesSecretsOut(t *testing.T) {
	opts := syntheticOptions(t)
	for name, out := range map[string]string{
		"json.Marshal(o)":  marshalText(t, opts),
		"json.Marshal(&o)": marshalText(t, &opts),
	} {
		t.Run(name, func(t *testing.T) {
			for _, secret := range syntheticSecrets {
				if strings.Contains(out, secret) {
					t.Fatalf("JSON shows a secret: %s", out)
				}
			}
			var obj map[string]json.RawMessage
			if err := json.Unmarshal([]byte(out), &obj); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			for _, key := range []string{"AccessToken", "Token", "AppKey", "SecretKey"} {
				if _, ok := obj[key]; ok {
					t.Errorf("JSON has the secret-bearing key %q: %s", key, out)
				}
			}
			for _, key := range []string{"Config", "Logger"} {
				if _, ok := obj[key]; !ok {
					t.Errorf("JSON lacks the non-secret key %q: %s", key, out)
				}
			}
			if !strings.Contains(out, "options-mask.example.test") {
				t.Errorf("JSON has no base URL: %s", out)
			}
		})
	}
}

func TestStructEmbeddingOptionsKeepsItsFieldsInJSON(t *testing.T) {
	type appConfig struct {
		Options
		Extra int
	}
	out := marshalText(t, appConfig{Options: syntheticOptions(t), Extra: 42})
	for _, secret := range syntheticSecrets {
		if strings.Contains(out, secret) {
			t.Fatalf("JSON shows a secret: %s", out)
		}
	}
	if !strings.Contains(out, `"Extra":42`) {
		t.Errorf("JSON lost the outer struct's own field: %s", out)
	}
}

// TestOptionsInUnexportedFieldPrintsMasked: fmt cannot call a method on a value in an unexported field, so it
// prints an Options held there field by field. Every secret field is a Secret (its text behind a pointer), so
// even then no verb shows the access token, app key or secret key.
func TestOptionsInUnexportedFieldPrintsMasked(t *testing.T) {
	type service struct {
		opts Options
	}
	s := service{opts: syntheticOptions(t)}
	for _, verb := range []string{"%v", "%+v", "%#v"} {
		for name, v := range map[string]any{"value": s, "pointer": &s} {
			out := fmt.Sprintf(verb, v)
			for _, secret := range syntheticSecrets {
				if strings.Contains(out, secret) {
					t.Errorf("%s of the %s shows a secret: %s", verb, name, out)
				}
			}
		}
	}
}

func TestOptionsEmptySecretsPrintEmpty(t *testing.T) {
	var opts Options
	got := opts.String()
	if strings.Contains(got, redactMask) {
		t.Errorf("zero Options shows a mask for an unset value: %s", got)
	}
	for _, want := range []string{`AccessToken: ""`, "Token: nil", `AppKey: ""`, `SecretKey: ""`, "Config: nil",
		"Logger: nil"} {
		if !strings.Contains(got, want) {
			t.Errorf("zero Options String lacks %q: %s", want, got)
		}
	}
	set := Options{AccessToken: NewSecret(syntheticTokenText), AppKey: NewSecret(syntheticAppKeyText)}.String()
	for _, want := range []string{`AccessToken: "***"`, `AppKey: "***"`} {
		if !strings.Contains(set, want) {
			t.Errorf("Options String lacks %q: %s", want, set)
		}
	}
}

func TestClientConfigLogValueMatchesString(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL = syntheticBaseURL
	cfg.AlgoID = syntheticAlgoIDText
	want := cfg.String()
	if got := cfg.LogValue(); got.Kind() != slog.KindString || got.String() != want {
		t.Errorf("LogValue = %v, want the String text %q", got, want)
	}
	for name, out := range printings(t, cfg, &cfg) {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(out, syntheticAlgoIDText) {
				t.Fatalf("output shows the algo id: %s", out)
			}
			if !strings.Contains(out, "options-mask.example.test") {
				t.Errorf("output has no base URL: %s", out)
			}
		})
	}
}

func TestClientConfigJSONRoundTrips(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL = syntheticBaseURL
	cfg.AlgoID = syntheticAlgoIDText
	attempts := 7
	cfg.ReconnectMaxAttempts = &attempts
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("{")) {
		t.Fatalf("ClientConfig JSON is not an object: %s", raw)
	}
	var back ClientConfig
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(back, cfg) {
		t.Errorf("round trip changed the config:\n got %v\nwant %v", back, cfg)
	}
}
