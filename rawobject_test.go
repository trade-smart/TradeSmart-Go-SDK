package tradesmart

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestJSONRawObjectKeepsInsertionOrder(t *testing.T) {
	o := newRawObject()
	o.set("z", "1")
	o.set("a", json.Number("2"))
	o.set("m", nil)
	o.set("z", "3")
	if got := o.Keys(); !slices.Equal(got, []string{"z", "a", "m"}) {
		t.Fatalf("keys = %q", got)
	}
	if o.Len() != 3 {
		t.Fatalf("len = %d", o.Len())
	}
	if v, ok := o.Get("z"); !ok || v != "3" {
		t.Fatalf("z = %#v, %v", v, ok)
	}
	if v, ok := o.Get("missing"); ok || v != nil {
		t.Fatalf("missing = %#v, %v", v, ok)
	}
}

func TestJSONRawObjectKeysIsACopy(t *testing.T) {
	o := newRawObject()
	o.set("a", "1")
	keys := o.Keys()
	keys[0] = "changed"
	if got := o.Keys(); got[0] != "a" {
		t.Fatalf("Keys() exposed the internal slice: %q", got)
	}
}

func TestJSONRawObjectZeroAndNilValues(t *testing.T) {
	var zero RawObject
	if zero.Len() != 0 || len(zero.Keys()) != 0 || zero.String() != "{}" {
		t.Fatalf("zero RawObject: len %d keys %q text %q", zero.Len(), zero.Keys(), zero.String())
	}
	if _, ok := zero.Get("a"); ok {
		t.Fatal("zero RawObject has a key")
	}
	var nilObject *RawObject
	if nilObject.Len() != 0 || len(nilObject.Keys()) != 0 || nilObject.String() != "{}" {
		t.Fatal("nil *RawObject is not empty")
	}
	if _, ok := nilObject.Get("a"); ok {
		t.Fatal("nil *RawObject has a key")
	}
}

func TestJSONRawObjectString(t *testing.T) {
	// Escaped in the input: U+0001, U+001F, U+00E9, U+2028. Python's json.dumps(ensure_ascii=False) writes
	// the two control characters escaped and the other two as UTF-8.
	escaped := jsonEscape("0001") + jsonEscape("001f") + "<>&" + jsonEscape("00e9") + jsonEscape("2028")
	text := `{"b":1.10,"a":[true,false,null,"x\"y\\z\n\t` + escaped + `"],"c":{"d":{}},"e":[],"f":-0,"g":1E+2}`
	o := mustObject(t, mustParseJSON(t, text))
	written := jsonEscape("0001") + jsonEscape("001f") + "<>&" + string([]rune{0xe9, 0x2028})
	want := `{"b":1.10,"a":[true,false,null,"x\"y\\z\n\t` + written + `"],"c":{"d":{}},"e":[],"f":-0,"g":1E+2}`
	if got := o.String(); got != want {
		t.Fatalf("String() =\n%s\nwant\n%s", got, want)
	}
	// The text parses back to the same tree.
	again := mustObject(t, mustParseJSON(t, o.String()))
	if again.String() != want {
		t.Fatalf("round trip changed the text: %s", again.String())
	}
}

func TestJSONRawObjectStringEscapesControlCharacters(t *testing.T) {
	o := newRawObject()
	o.set("k", "\b\f\r\x00\x7f")
	o.set("bad", "a\xffb")
	// Invalid UTF-8 becomes U+FFFD, written as UTF-8 (EF BF BD).
	want := `{"k":"\b\f\r` + jsonEscape("0000") + "\x7f" + `","bad":"a` + "\xef\xbf\xbd" + `b"}`
	if got := o.String(); got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

func TestJSONRawObjectZeroValueSet(t *testing.T) {
	var o RawObject
	o.set("a", true)
	if v, ok := o.Get("a"); !ok || v != true || o.String() != `{"a":true}` {
		t.Fatalf("zero RawObject after set: %#v %v %s", v, ok, o.String())
	}
}
