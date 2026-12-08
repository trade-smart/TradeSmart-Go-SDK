package tradesmart

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

// secretValue is a synthetic secret; no output may contain it.
const secretValue = "synthetic-secret-0001"

func TestSecretRevealAndEqual(t *testing.T) {
	s := NewSecret(secretValue)
	if s.Reveal() != secretValue {
		t.Fatalf("Reveal = %q", s.Reveal())
	}
	if !s.Equal(NewSecret(secretValue)) {
		t.Error("equal secrets compare unequal")
	}
	if s.Equal(NewSecret(secretValue+"x")) || s.Equal(NewSecret("")) || s.Equal(Secret{}) {
		t.Error("different secrets compare equal")
	}
	if !(Secret{}).Equal(NewSecret("")) || (Secret{}).Reveal() != "" {
		t.Error("the zero Secret is not the empty secret")
	}
}

func TestSecretFormatsAsMask(t *testing.T) {
	s := NewSecret(secretValue)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10v", "%-10s"} {
		if got := fmt.Sprintf(verb, s); strings.Contains(got, secretValue) || !strings.Contains(got, "***") {
			t.Errorf("Sprintf(%q) = %q", verb, got)
		}
	}
	if s.String() != "***" || s.GoString() != "***" {
		t.Errorf("String = %q, GoString = %q", s.String(), s.GoString())
	}
	if fmt.Sprint(s) != "***" || fmt.Sprintf("%v", &s) != "***" {
		t.Errorf("Sprint = %q, pointer = %q", fmt.Sprint(s), fmt.Sprintf("%v", &s))
	}
}

// holder has a Secret in an exported and in an unexported field; fmt cannot call methods on an
// unexported field, so the value must not be reachable by reflection either.
type holder struct {
	Exported Secret
	hidden   Secret
	Name     string
}

func TestSecretInsideAStructIsMasked(t *testing.T) {
	h := holder{Exported: NewSecret(secretValue), hidden: NewSecret(secretValue), Name: "n"}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, value := range []any{h, &h, []holder{h}, map[string]holder{"k": h}} {
			if got := fmt.Sprintf(verb, value); strings.Contains(got, secretValue) {
				t.Errorf("Sprintf(%q, %T) = %q", verb, value, got)
			}
		}
	}
}

func TestSecretJSONAndText(t *testing.T) {
	data, err := json.Marshal(holder{Exported: NewSecret(secretValue), hidden: NewSecret(secretValue), Name: "n"})
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"Exported":"***","Name":"n"}` {
		t.Errorf("json = %s", data)
	}
	data, err = json.Marshal(map[string]Secret{"k": NewSecret(secretValue)})
	if err != nil || string(data) != `{"k":"***"}` {
		t.Errorf("json map = %s, %v", data, err)
	}
	text, err := NewSecret(secretValue).MarshalText()
	if err != nil || string(text) != "***" {
		t.Errorf("MarshalText = %q, %v", text, err)
	}
}

func TestSecretInSlogOutput(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	s := NewSecret(secretValue)
	logger.Info("login", "secret", s, "holder", holder{Exported: s, hidden: s}, slog.Any("ptr", &s))
	textLogger := slog.New(slog.NewTextHandler(&buf, nil))
	textLogger.Info("login", "secret", s, "holder", holder{Exported: s, hidden: s})
	if out := buf.String(); strings.Contains(out, secretValue) || !strings.Contains(out, `"secret":"***"`) {
		t.Errorf("slog output = %s", out)
	}
	if v := s.LogValue(); v.Kind() != slog.KindString || v.String() != "***" {
		t.Errorf("LogValue = %v", v)
	}
}
