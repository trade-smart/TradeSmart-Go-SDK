package tradesmart

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
)

// mustParseJSON parses text that the test knows is valid.
func mustParseJSON(t *testing.T, text string) any {
	t.Helper()
	v, err := parseJSON([]byte(text))
	if err != nil {
		t.Fatalf("parseJSON(%q): %v", text, err)
	}
	return v
}

// jsonEscape returns the JSON escape backslash-u followed by the four hex digits (built at run time so
// that no tool ever turns the escape into its character in this source file).
func jsonEscape(hex string) string {
	return string(rune(0x5c)) + "u" + hex
}

// mustObject returns v as a *RawObject or fails the test.
func mustObject(t *testing.T, v any) *RawObject {
	t.Helper()
	o, ok := v.(*RawObject)
	if !ok {
		t.Fatalf("got %T, want *RawObject", v)
	}
	return o
}

func TestJSONNumbersKeepTheirExactText(t *testing.T) {
	o := mustObject(t, mustParseJSON(t, `{"a":26111500000123456,"b":1.10,"c":1E+2,"d":-0,"e":0.000000000000000000001}`))
	want := map[string]string{"a": "26111500000123456", "b": "1.10", "c": "1E+2", "d": "-0", "e": "0.000000000000000000001"}
	for key, text := range want {
		v, ok := o.Get(key)
		if !ok {
			t.Fatalf("key %q missing", key)
		}
		n, isNumber := v.(json.Number)
		if !isNumber || string(n) != text {
			t.Errorf("%s = %#v (%T), want json.Number %q", key, v, v, text)
		}
	}
}

func TestJSONValueTypes(t *testing.T) {
	o := mustObject(t, mustParseJSON(t, ` {"s":"x`+jsonEscape("00e9")+`\n","t":true,"f":false,"n":null,"arr":[1,"2",[],{}],"obj":{"k":"v"}} `))
	if got, want := o.Keys(), []string{"s", "t", "f", "n", "arr", "obj"}; !slices.Equal(got, want) {
		t.Fatalf("keys = %q, want %q", got, want)
	}
	if v, _ := o.Get("s"); v != "x"+string(rune(0xe9))+string(rune(10)) {
		t.Errorf("s = %#v", v)
	}
	if v, _ := o.Get("t"); v != true {
		t.Errorf("t = %#v", v)
	}
	if v, _ := o.Get("f"); v != false {
		t.Errorf("f = %#v", v)
	}
	if v, ok := o.Get("n"); !ok || v != nil {
		t.Errorf("n = %#v, %v; want nil, true", v, ok)
	}
	v, _ := o.Get("arr")
	arr, ok := v.([]any)
	if !ok || len(arr) != 4 || arr[0] != json.Number("1") || arr[1] != "2" {
		t.Fatalf("arr = %#v", v)
	}
	if inner, ok := arr[2].([]any); !ok || len(inner) != 0 {
		t.Errorf("arr[2] = %#v, want an empty []any", arr[2])
	}
	if inner := mustObject(t, arr[3]); inner.Len() != 0 {
		t.Errorf("arr[3] has %d keys", inner.Len())
	}
	nested := mustObject(t, func() any { v, _ := o.Get("obj"); return v }())
	if v, _ := nested.Get("k"); v != "v" {
		t.Errorf("obj.k = %#v", v)
	}
}

func TestJSONTopLevelScalarsAndArrays(t *testing.T) {
	if v := mustParseJSON(t, `"abc"`); v != "abc" {
		t.Errorf("string: %#v", v)
	}
	if v := mustParseJSON(t, `12.50`); v != json.Number("12.50") {
		t.Errorf("number: %#v", v)
	}
	if v := mustParseJSON(t, "null\r\n\t "); v != nil {
		t.Errorf("null: %#v", v)
	}
	arr, ok := mustParseJSON(t, `[{"a":1},{"a":2}]`).([]any)
	if !ok || len(arr) != 2 {
		t.Fatalf("array: %#v", arr)
	}
}

func TestJSONDuplicateKeyKeepsTheLastValueAtTheFirstPosition(t *testing.T) {
	// Python's json.loads builds a dict: the second "a" replaces the value and keeps the first position.
	// Checked with Python 3.12: json.loads('{"a":1,"b":2,"a":3}') -> {'a': 3, 'b': 2}.
	o := mustObject(t, mustParseJSON(t, `{"a":1,"a":2}`))
	if v, _ := o.Get("a"); v != json.Number("2") || o.Len() != 1 {
		t.Fatalf("a = %#v (len %d), want 2 (len 1)", v, o.Len())
	}
	o = mustObject(t, mustParseJSON(t, `{"a":1,"b":2,"a":3}`))
	if got := o.Keys(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("keys = %q, want [a b]", got)
	}
	if v, _ := o.Get("a"); v != json.Number("3") {
		t.Fatalf("a = %#v, want 3", v)
	}
}

func TestJSONRefusesInvalidText(t *testing.T) {
	const secret = "SYNTHETICSECRET"
	cases := map[string]string{
		"NaN":                     `[NaN,"` + secret + `"]`,
		"Infinity":                `{"` + secret + `":Infinity}`,
		"trailing comma array":    `["` + secret + `",]`,
		"trailing comma object":   `{"` + secret + `":1,}`,
		"lone high surrogate":     `["` + secret + jsonEscape("d800") + `"]`,
		"lone low surrogate":      `["` + secret + jsonEscape("dc00") + `x"]`,
		"high then non-low":       `["` + secret + jsonEscape("d800") + jsonEscape("0041") + `"]`,
		"high then high":          `["` + secret + jsonEscape("d800") + jsonEscape("dbff") + `"]`,
		"high at the end":         `["` + secret + jsonEscape("d800"),
		"invalid UTF-8":           "[\"" + secret + "\xff\"]",
		"UTF-8 encoded surrogate": "[\"" + secret + "\xed\xa0\x80\"]",
		"trailing data":           `{"a":"` + secret + `"} x`,
		"two values":              `"` + secret + `" "b"`,
		"unclosed":                `["` + secret + `"`,
		"empty":                   ``,
		"blank":                   "  \n",
		"bad literal":             `[tru, "` + secret + `"]`,
		"leading zero":            `[01, "` + secret + `"]`,
		"control character":       "[\"" + secret + "\x01\"]",
		"single quotes":           `['` + secret + `']`,
		"missing colon":           `{"` + secret + `" 1}`,
	}
	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			v, err := parseJSON([]byte(text))
			if err == nil {
				t.Fatalf("parseJSON accepted %q: %#v", text, v)
			}
			msg := err.Error()
			if strings.Contains(msg, secret) || strings.Contains(msg, "SYNTH") {
				t.Errorf("error %q holds input text", msg)
			}
			if !strings.Contains(msg, "at byte ") {
				t.Errorf("error %q names no byte offset", msg)
			}
			if strings.Contains(msg, "'") {
				t.Errorf("error %q quotes an input character", msg)
			}
		})
	}
}

func TestJSONErrorNamesTheByteOffset(t *testing.T) {
	_, err := parseJSON([]byte("[1,2,\xff]"))
	var perr *jsonParseError
	if !errors.As(err, &perr) || perr.offset != 5 {
		t.Fatalf("err = %#v, want a *jsonParseError at byte 5", err)
	}
	_, err = parseJSON([]byte(`{"a":1} [`))
	if !errors.As(err, &perr) || perr.offset != 8 {
		t.Fatalf("err = %#v, want a *jsonParseError at byte 8", err)
	}
}

func TestJSONAcceptsSurrogatePairsAndEscapedBackslashes(t *testing.T) {
	pair := jsonEscape("d83d") + jsonEscape("de00")
	// "<pair>", "\\" + "ud800" (an escaped backslash, then plain text), "\\<pair>", "\"\\".
	text := `["` + pair + `","\\` + "ud800" + `","\\` + pair + `","\"\\"]`
	v := mustParseJSON(t, text)
	arr, _ := v.([]any)
	want := []any{"\U0001F600", string(rune(0x5c)) + "ud800", string(rune(0x5c)) + "\U0001F600", `"` + string(rune(0x5c))}
	if !slices.Equal(arr, want) {
		t.Fatalf("got %#v, want %#v", arr, want)
	}
}

func TestJSONDepthLimit(t *testing.T) {
	ok := strings.Repeat("[", 512) + strings.Repeat("]", 512)
	if _, err := parseJSON([]byte(ok)); err != nil {
		t.Fatalf("depth 512 refused: %v", err)
	}
	okObjects := strings.Repeat(`{"a":`, 511) + "[]" + strings.Repeat("}", 511)
	if _, err := parseJSON([]byte(okObjects)); err != nil {
		t.Fatalf("depth 512 (objects) refused: %v", err)
	}
	for _, text := range []string{
		strings.Repeat("[", 513) + strings.Repeat("]", 513),
		strings.Repeat(`{"a":`, 513) + "1" + strings.Repeat("}", 513),
		strings.Repeat("[", 100000),
	} {
		_, err := parseJSON([]byte(text))
		if err == nil || !strings.Contains(err.Error(), "512") {
			t.Errorf("depth over 512: err = %v, want the depth error", err)
		}
	}
}

func TestJSONUnicodeEscapes(t *testing.T) {
	text := `["` + jsonEscape("00e9") + jsonEscape("00E9") + `","` + jsonEscape("D83D") + jsonEscape("DE00") + `","` +
		jsonEscape("abcd") + `"]`
	v := mustParseJSON(t, text)
	want := []any{string([]rune{0xe9, 0xe9}), "\U0001F600", string(rune(0xabcd))}
	if arr, _ := v.([]any); !slices.Equal(arr, want) {
		t.Fatalf("got %#v, want %#v", v, want)
	}
	for _, bad := range []string{
		`["` + jsonEscape("d8") + `"]`,
		`["` + jsonEscape("d800"),
		`["` + jsonEscape("d800") + `\"]`,
		`["` + jsonEscape("d800") + jsonEscape("dbff") + `"]`,
		`["` + jsonEscape("DC00") + `"]`,
		`["` + jsonEscape("zzzz") + `"]`,
		`"\`,
	} {
		if v, err := parseJSON([]byte(bad)); err == nil {
			t.Errorf("parseJSON(%q) accepted: %#v", bad, v)
		}
	}
}
