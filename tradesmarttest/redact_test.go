package tradesmarttest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestRedactCases runs the SDK's redaction cases (testdata/redaction_cases.json, also run by the SDK's own
// redact_test.go) through the broker's copy of the redaction, so the two cannot drift.
func TestRedactCases(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "testdata", "redaction_cases.json"))
	if err != nil {
		t.Fatalf("read the redaction cases: %v", err)
	}
	var file struct {
		Cases []struct{ Name, Input, Expected string }
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("decode the redaction cases: %v", err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("no redaction cases")
	}
	for _, c := range file.Cases {
		if got := redactText(c.Input); got != c.Expected {
			t.Errorf("%s: redactText(%q) = %q, want %q", c.Name, c.Input, got, c.Expected)
		}
	}
}

func TestMaskPayloadHidesSecretKeysAtAnyDepth(t *testing.T) {
	payload := map[string]any{
		"uid":      "OFFLINE01",
		"checksum": "9f86d081884c7d65",
		"Code":     "c1",
		"nested":   map[string]any{"password": "p1", "note": "Bearer abc123"},
		"list":     []any{"susertoken=abc123", map[string]any{"app_key": "k1"}, json.Number("5")},
		"qty":      json.Number("10"),
	}
	got := maskPayload(payload)
	text, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"Code":"***","checksum":"***","list":["susertoken=***",{"app_key":"***"},5],` +
		`"nested":{"note":"Bearer ***","password":"***"},"qty":10,"uid":"OFFLINE01"}`
	if string(text) != want {
		t.Errorf("maskPayload = %s\nwant %s", text, want)
	}
	if payload["checksum"] != "9f86d081884c7d65" {
		t.Error("maskPayload changed its input")
	}
}
