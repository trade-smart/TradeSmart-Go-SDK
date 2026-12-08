package tradesmart

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// redactionCase is one case of testdata/redaction_cases.json, shared with the offline broker's copy of the
// redaction (tradesmarttest/redact_test.go), so the two cannot drift.
type redactionCase struct {
	Name, Input, Expected string
}

// loadRedactionCases reads testdata/redaction_cases.json.
func loadRedactionCases(t *testing.T) []redactionCase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(moduleRoot(t), "testdata", "redaction_cases.json"))
	if err != nil {
		t.Fatalf("read the redaction cases: %v", err)
	}
	var file struct{ Cases []redactionCase }
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("decode the redaction cases: %v", err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("testdata/redaction_cases.json has no cases")
	}
	return file.Cases
}

func TestRedactCases(t *testing.T) {
	for _, c := range loadRedactionCases(t) {
		if got := redact(c.Input); got != c.Expected {
			t.Errorf("%s: redact(%q) = %q, want %q", c.Name, c.Input, got, c.Expected)
		}
	}
}

func TestRedactedKeysAreTheContractList(t *testing.T) {
	for _, key := range []string{"authorization", "access_token", "accesstoken", "susertoken", "refresh_token",
		"checksum", "code", "secret_key", "app_key", "password"} {
		if !isRedactedKey(key) || !isRedactedKey(strings.ToUpper(key)) {
			t.Errorf("%s is not redacted", key)
		}
	}
	for _, key := range []string{"jKey", "uid", "token", "norenordno"} {
		if isRedactedKey(key) {
			t.Errorf("%s is redacted, but it is not on the contract's list", key)
		}
	}
}

func TestRedactObject(t *testing.T) {
	tree, err := parseJSON([]byte(`{"susertoken":null,"nested":{"Password":"p1","note":"Bearer abc"},` +
		`"list":["code=abc",{"checksum":"c1"},5],"num":101.10,"ok":true}`))
	if err != nil {
		t.Fatal(err)
	}
	obj := tree.(*RawObject)
	before := obj.String()
	out := redactObject(obj)
	want := `{"susertoken":"***","nested":{"Password":"***","note":"Bearer ***"},` +
		`"list":["code=***",{"checksum":"***"},5],"num":101.10,"ok":true}`
	if got := out.String(); got != want {
		t.Errorf("redactObject = %s\nwant %s", got, want)
	}
	if obj.String() != before {
		t.Error("redactObject changed its input")
	}
	if n, _ := out.Get("num"); n != json.Number("101.10") {
		t.Errorf("num = %#v, want the exact number text", n)
	}
	if redactObject(nil) != nil {
		t.Error("redactObject(nil) is not nil")
	}
	// A value of a type the JSON reader never makes is hidden, not passed on.
	odd := newRawObject()
	odd.set("bytes", []byte("abc"))
	odd.set("none", (*RawObject)(nil))
	got := redactObject(odd)
	if v, _ := got.Get("bytes"); v != redactMask {
		t.Errorf("an unknown value type = %#v, want the mask", v)
	}
	if v, _ := got.Get("none"); v != nil {
		t.Errorf("a nil object = %#v, want nil", v)
	}
}
