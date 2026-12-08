package tradesmart

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// loneSurrogateMark brackets the hex digits of a lone surrogate escape while a vector file is parsed (the
// SDK's JSON reader refuses lone surrogates, as it must for server bodies).
const loneSurrogateMark = "\x00lone-surrogate:"

// loadVectorsWithLoneSurrogates reads a vector file whose strings may hold a lone surrogate escape
// (\ud800): each one becomes its WTF-8 bytes ("\xed\xa0\x80"), the form a Go string holds when text was
// mis-decoded, which is not valid UTF-8.
func loadVectorsWithLoneSurrogates(t *testing.T, file string) vectorFile {
	t.Helper()
	data, err := os.ReadFile(specPath(t, "conformance/"+file))
	if err != nil {
		t.Fatalf("read vectors: %v", err)
	}
	tree, err := parseJSON(markLoneSurrogates(data))
	if err != nil {
		t.Fatalf("decode %s: %v", file, err)
	}
	root, ok := unmarkLoneSurrogates(tree).(*RawObject)
	if !ok {
		t.Fatalf("decode %s: the file is not a JSON object", file)
	}
	var vf vectorFile
	cases, _ := root.Get("cases")
	items, ok := cases.([]any)
	if !ok {
		t.Fatalf("decode %s: cases is not an array", file)
	}
	for i, item := range items {
		c, ok := item.(*RawObject)
		if !ok {
			t.Fatalf("decode %s: case %d is not an object", file, i)
		}
		vc := vectorCase{}
		name, _ := c.Get("name")
		vc.Name, _ = name.(string)
		vc.Input, _ = c.Get("input")
		vc.Expected, _ = c.Get("expected")
		vf.Cases = append(vf.Cases, vc)
	}
	return vf
}

// markLoneSurrogates rewrites every \uXXXX escape of a lone surrogate inside a JSON string as the escaped
// marker \u0000lone-surrogate:xxxx\u0000; a surrogate pair and an escaped backslash stay as they are.
func markLoneSurrogates(data []byte) []byte {
	var out []byte
	inString := false
	for i := 0; i < len(data); {
		c := data[i]
		switch {
		case !inString:
			inString = c == '"'
		case c == '"':
			inString = false
		case c == '\\' && i+1 < len(data) && data[i+1] == 'u':
			r, ok := hex4(data, i+2)
			if ok && utf16.IsSurrogate(r) {
				if r < 0xDC00 && i+11 < len(data) && data[i+6] == '\\' && data[i+7] == 'u' {
					if low, ok := hex4(data, i+8); ok && low >= 0xDC00 && low <= 0xDFFF {
						out = append(out, data[i:i+12]...)
						i += 12
						continue
					}
				}
				out = append(out, fmt.Sprintf(`\u0000lone-surrogate:%04x\u0000`, r)...)
				i += 6
				continue
			}
			out = append(out, data[i:i+2]...)
			i += 2
			continue
		case c == '\\' && i+1 < len(data):
			out = append(out, data[i:i+2]...)
			i += 2
			continue
		}
		out = append(out, c)
		i++
	}
	return out
}

// unmarkLoneSurrogates replaces each marker in the tree's strings (keys included) by the WTF-8 bytes of
// its surrogate.
func unmarkLoneSurrogates(v any) any {
	switch v := v.(type) {
	case string:
		return unmarkString(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = unmarkLoneSurrogates(item)
		}
		return out
	case *RawObject:
		out := newRawObject()
		for _, key := range v.Keys() {
			value, _ := v.Get(key)
			out.set(unmarkString(key), unmarkLoneSurrogates(value))
		}
		return out
	default:
		return v
	}
}

func unmarkString(s string) string {
	for {
		start := strings.Index(s, loneSurrogateMark)
		if start < 0 {
			return s
		}
		hexStart := start + len(loneSurrogateMark)
		var r rune
		_, _ = fmt.Sscanf(s[hexStart:hexStart+4], "%04x", &r)
		wtf8 := string([]byte{byte(0xE0 | r>>12), byte(0x80 | (r>>6)&0x3F), byte(0x80 | r&0x3F)}) //nolint:gosec // r is a surrogate, below 0x10000
		s = s[:start] + wtf8 + s[hexStart+5:]
	}
}

// vectorPayload turns a vector's input.payload (a list of [key, value] pairs) into a Payload, keeping the
// key order at every depth.
func vectorPayload(t *testing.T, v any) Payload {
	t.Helper()
	pairs, ok := v.([]any)
	if !ok {
		t.Fatalf("payload is not a list of pairs: %T", v)
	}
	payload := Payload{}
	for _, item := range pairs {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			t.Fatalf("payload item is not a [key, value] pair")
		}
		key, ok := pair[0].(string)
		if !ok {
			t.Fatalf("payload key is not a string")
		}
		payload = append(payload, Field{Key: key, Value: vectorValue(t, pair[1])})
	}
	return payload
}

// vectorValue maps a parsed vector value to a Request value: an object becomes a Payload in the file's key
// order, a list []any, and a JSON number a decimal.Decimal read from its exact text (Go's Request refuses
// floats; the vectors' numbers are what a caller passes as decimals).
func vectorValue(t *testing.T, v any) any {
	t.Helper()
	switch v := v.(type) {
	case *RawObject:
		payload := Payload{}
		for _, key := range v.Keys() {
			value, _ := v.Get(key)
			payload = append(payload, Field{Key: key, Value: vectorValue(t, value)})
		}
		return payload
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = vectorValue(t, item)
		}
		return out
	case json.Number:
		d, ok := parseDecimalText(string(v))
		if !ok {
			t.Fatalf("vector number is not decimal text")
		}
		return d
	default:
		return v // string, bool or nil
	}
}

// encodePayload is what a request does before sending: convert the payload, then encode the body.
func encodePayload(v any) ([]byte, error) {
	ordered, err := toOrdered(v)
	if err != nil {
		return nil, err
	}
	return encodeJData(ordered)
}

func TestConformanceJDataEncoding(t *testing.T) {
	vectors := loadVectorsWithLoneSurrogates(t, "jdata_encoding.json")
	if len(vectors.Cases) != 29 {
		t.Fatalf("jdata_encoding.json has %d cases, want 29 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "jdata_encoding.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			raw, _ := input.Get("payload")
			payload := vectorPayload(t, raw)
			got, err := encodePayload(payload)
			if wantErr, isErr := expected.Get("error"); isErr {
				if wantErr != "RequestValidationError" {
					t.Fatalf("unexpected error kind %v in the vector", wantErr)
				}
				var rve *RequestValidationError
				if !errors.As(err, &rve) {
					t.Fatalf("err = %v, want *RequestValidationError", err)
				}
				fieldsRaw, _ := expected.Get("fields")
				var want []string
				for _, f := range fieldsRaw.([]any) {
					want = append(want, f.(string))
				}
				var gotFields []string
				for _, fe := range rve.Errors {
					if fe.Type != "string_unicode" {
						t.Errorf("error type = %q, want string_unicode", fe.Type)
					}
					if len(fe.Loc) != 1 {
						t.Errorf("loc = %q, want the top-level key alone", fe.Loc)
						continue
					}
					gotFields = append(gotFields, fe.Loc[0])
				}
				if !slices.Equal(gotFields, want) {
					t.Errorf("fields = %q, want %q", gotFields, want)
				}
				assertNoValueInError(t, err, "RELIANCE-EQ", "TESTUID", "\xed")
				if got != nil {
					t.Errorf("body = %q, want nothing", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			body, _ := expected.Get("body")
			if string(got) != body.(string) {
				t.Errorf("body\n got %q\nwant %q", got, body)
			}
			hexText, _ := expected.Get("utf8_hex")
			wantBytes, err := hex.DecodeString(hexText.(string))
			if err != nil {
				t.Fatalf("utf8_hex: %v", err)
			}
			if string(got) != string(wantBytes) {
				t.Errorf("bytes\n got %x\nwant %x", got, wantBytes)
			}
		})
	}
}

// TestConformanceJDataOCOBodies encodes the exact nested bodies of oco_requests.json as Request payloads (the
// OCO methods build them in TestConformanceOcoRequests) and compares them with the file's own key order, byte for byte.
func TestConformanceJDataOCOBodies(t *testing.T) {
	vectors := loadVectors(t, "oco_requests.json")
	bodies := 0
	for _, tc := range vectors.Cases {
		expected := tc.Expected.(*RawObject)
		raw, ok := expected.Get("payload")
		if !ok {
			continue // a validation case (TestConformanceOcoRequests)
		}
		bodies++
		runVector(t, "oco_requests.json", tc.Name, func(t *testing.T) {
			object := raw.(*RawObject)
			got, err := encodePayload(vectorValue(t, object))
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			// The file's object as compact JSON in its own key order; its values are ASCII without %, & or +
			// apart from what the replacements below cover.
			text := object.String()
			text = strings.NewReplacer("%", "%25", "&", "%26", "+", "%2B").Replace(text)
			if want := "jData=" + text; string(got) != want {
				t.Errorf("body\n got %s\nwant %s", got, want)
			}
		})
	}
	if bodies != 22 {
		t.Fatalf("oco_requests.json has %d payload cases, want 22", bodies)
	}
}

// assertNoValueInError fails when any rendering of err (also %+v and %#v) holds one of the values.
func assertNoValueInError(t *testing.T, err error, values ...string) {
	t.Helper()
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		text := fmt.Sprintf(format, err)
		for _, value := range values {
			if strings.Contains(text, value) {
				t.Errorf("%s of the error holds a value: %s", format, text)
			}
		}
	}
}
