package tradesmarttest

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// conformancePath returns specifications/conformance/<file>, walking up from the package folder to the first
// parent holding it (the monorepo and the flattened public repository).
func conformancePath(t *testing.T, file string) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if info, err := os.Stat(filepath.Join(dir, "specifications", "conformance")); err == nil && info.IsDir() {
			return filepath.Join(dir, "specifications", "conformance", file)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no specifications/conformance folder above the package folder")
		}
		dir = parent
	}
}

// pairsToValue turns a vector payload ([[key, value], ...], values nested) into what the decoder returns.
func pairsToValue(t *testing.T, raw any) map[string]any {
	t.Helper()
	pairs, ok := raw.([]any)
	if !ok {
		t.Fatalf("payload is %T, want a list of pairs", raw)
	}
	out := map[string]any{}
	for _, p := range pairs {
		pair, ok := p.([]any)
		if !ok || len(pair) != 2 {
			t.Fatalf("payload pair %v is not [key, value]", p)
		}
		key, _ := pair[0].(string)
		out[key] = pair[1]
	}
	return out
}

// TestDecodeJDataInvertsTheSDKsEncoding: for every success case of jdata_encoding.json, the broker's decoder
// turns the expected body back into the case's input.
func TestDecodeJDataInvertsTheSDKsEncoding(t *testing.T) {
	data, err := os.ReadFile(conformancePath(t, "jdata_encoding.json"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name     string
			Input    struct{ Payload any }
			Expected struct {
				Body    *string
				UTF8Hex string `json:"utf8_hex"`
				Error   string
			}
		}
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, c := range file.Cases {
		if c.Expected.Error != "" {
			continue
		}
		body, err := hex.DecodeString(c.Expected.UTF8Hex)
		if err != nil || c.Expected.Body == nil || !bytes.Equal(body, []byte(*c.Expected.Body)) {
			t.Fatalf("%s: the case's body and hex disagree", c.Name)
		}
		got, ok := decodeJData(body)
		if !ok {
			t.Errorf("%s: decodeJData refused %q", c.Name, body)
			continue
		}
		if want := pairsToValue(t, c.Input.Payload); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: decodeJData = %#v, want %#v", c.Name, got, want)
		}
		checked++
	}
	if checked < 20 {
		t.Errorf("only %d success cases checked", checked)
	}
}

func TestDecodeJDataRefusesAnythingButAJSONObject(t *testing.T) {
	for _, body := range []string{"", "jKey=x", "jData=[1]", "jData={", "jData=%zz", "jData=null", "x=1&jData=\"a\""} {
		if got, ok := decodeJData([]byte(body)); ok {
			t.Errorf("decodeJData(%q) = %v, want a refusal", body, got)
		}
	}
	got, ok := decodeJData([]byte(`jKey=x&jData={"qty":10,"uid":"A"}`))
	if !ok || got["qty"] != json.Number("10") || got["uid"] != "A" {
		t.Errorf("decodeJData with another field first = %#v, %v", got, ok)
	}
}
