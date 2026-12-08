package tradesmart

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// RawObject is a JSON object as the server sent it: wire keys in their order, values as the SDK read them
// (*RawObject for an object, []any for an array, string, bool, nil, and json.Number for a number, which keeps
// its exact text). Models carry one as Raw, with secret values already replaced by "***". It is read-only:
// treat the values it returns, slices included, as read-only too. A nil or zero RawObject is empty.
type RawObject struct {
	keys   []string
	values map[string]any
}

// newRawObject returns an empty object.
func newRawObject() *RawObject {
	return &RawObject{values: map[string]any{}}
}

// set adds key with value at the end, or replaces the value of an existing key in its place.
func (o *RawObject) set(key string, value any) {
	if o.values == nil {
		o.values = map[string]any{}
	}
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
}

// Keys returns the wire keys in order (a copy).
func (o *RawObject) Keys() []string {
	if o == nil {
		return []string{}
	}
	return append([]string{}, o.keys...)
}

// Get returns the value of key and whether the key is present (a present key may hold nil, JSON null).
func (o *RawObject) Get(key string) (any, bool) {
	if o == nil {
		return nil, false
	}
	value, ok := o.values[key]
	return value, ok
}

// Len returns the number of keys.
func (o *RawObject) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

// String returns the object as compact JSON text, numbers in their exact wire text.
func (o *RawObject) String() string {
	var b strings.Builder
	writeJSONValue(&b, o)
	return b.String()
}

// writeJSONValue writes a tree value as JSON. Strings are escaped as Python's json.dumps with
// ensure_ascii=False does (only '"', '\\' and control characters below U+0020); invalid UTF-8 becomes
// U+FFFD. A value of any other type is written as null.
func writeJSONValue(b *strings.Builder, value any) {
	switch v := value.(type) {
	case *RawObject:
		b.WriteByte('{')
		for i, key := range v.Keys() {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONString(b, key)
			b.WriteByte(':')
			item, _ := v.Get(key)
			writeJSONValue(b, item)
		}
		b.WriteByte('}')
	case []any:
		b.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONValue(b, item)
		}
		b.WriteByte(']')
	case string:
		writeJSONString(b, v)
	case json.Number:
		b.WriteString(string(v))
	case bool:
		if v {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	default:
		b.WriteString("null")
	}
}

const hexDigits = "0123456789abcdef"

func writeJSONString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); {
		c := s[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				b.WriteRune(utf8.RuneError)
			} else {
				b.WriteString(s[i : i+size])
			}
			i += size
			continue
		}
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			if c < 0x20 {
				b.WriteString(`\u00`)
				b.WriteByte(hexDigits[c>>4])
				b.WriteByte(hexDigits[c&0xF])
			} else {
				b.WriteByte(c)
			}
		}
		i++
	}
	b.WriteByte('"')
}
