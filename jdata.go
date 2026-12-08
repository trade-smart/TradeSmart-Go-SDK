package tradesmart

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// encodeJData returns the request body of v (contract section 3.2), exactly: "jData=" and compact JSON in
// the value's own key order, strings escaped as the contract lists (\" \\ \b \t \n \f \r, other control
// characters as \u00xx in lower-case hex, everything else as itself in UTF-8: no HTML escaping, U+2028 and
// U+2029 raw), then % → %25, & → %26 and + → %2B. Nothing else is escaped. A key or string, at any depth,
// that is not valid UTF-8 (a lone surrogate included) is a *RequestValidationError of type string_unicode
// with one entry per top-level key that holds one, sorted, and no body: nothing can be sent.
func encodeJData(v orderedValue) ([]byte, error) {
	if v.kind == orderedObject {
		var bad []string
		for i, key := range v.keys {
			if !utf8.ValidString(key) || !validUTF8Tree(v.items[i]) {
				bad = append(bad, strings.ToValidUTF8(key, string(utf8.RuneError)))
			}
		}
		if len(bad) > 0 {
			slices.Sort(bad)
			return nil, stringUnicodeError(bad)
		}
	} else if !validUTF8Tree(v) {
		return nil, validationError("", "string_unicode", "text is not valid UTF-8")
	}
	b := make([]byte, 0, 256)
	b = append(b, "jData="...)
	return appendJDataValue(b, v), nil
}

// validUTF8Tree reports whether every key and string of v is valid UTF-8.
func validUTF8Tree(v orderedValue) bool {
	switch v.kind {
	case orderedString:
		return utf8.ValidString(v.text)
	case orderedObject:
		for _, key := range v.keys {
			if !utf8.ValidString(key) {
				return false
			}
		}
	}
	for _, item := range v.items {
		if !validUTF8Tree(item) {
			return false
		}
	}
	return true
}

// stringUnicodeError names each top-level key (sorted) whose key or value cannot be encoded as UTF-8.
func stringUnicodeError(keys []string) *RequestValidationError {
	const reason = "text is not valid UTF-8"
	err := validationError(keys[0], "string_unicode", reason)
	for _, key := range keys[1:] {
		err.Errors = append(err.Errors, FieldError{Type: "string_unicode", Loc: []string{key}, Msg: reason})
	}
	err.Message = "Invalid request parameters: " + strings.Join(keys, ", ") + " (" + reason + ")"
	return err
}

func appendJDataValue(b []byte, v orderedValue) []byte {
	switch v.kind {
	case orderedObject:
		b = append(b, '{')
		for i, key := range v.keys {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJDataString(b, key)
			b = append(b, ':')
			b = appendJDataValue(b, v.items[i])
		}
		return append(b, '}')
	case orderedList:
		b = append(b, '[')
		for i, item := range v.items {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJDataValue(b, item)
		}
		return append(b, ']')
	default:
		return appendJDataString(b, v.text)
	}
}

// appendJDataString writes s (valid UTF-8) as a JSON string with the contract's escapes, % & + already
// replaced: the replacements act on the whole JSON text, but only strings can hold these characters, and
// one pass over each byte is the same as replacing % first, then & and +.
func appendJDataString(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			b = append(b, '\\', '"')
		case '\\':
			b = append(b, '\\', '\\')
		case '\b':
			b = append(b, '\\', 'b')
		case '\t':
			b = append(b, '\\', 't')
		case '\n':
			b = append(b, '\\', 'n')
		case '\f':
			b = append(b, '\\', 'f')
		case '\r':
			b = append(b, '\\', 'r')
		case '%':
			b = append(b, "%25"...)
		case '&':
			b = append(b, "%26"...)
		case '+':
			b = append(b, "%2B"...)
		default:
			if c < 0x20 {
				b = append(b, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xF])
			} else {
				b = append(b, c) // ASCII, DEL, or a byte of a UTF-8 sequence (written as itself)
			}
		}
	}
	return append(b, '"')
}
