package tradesmart

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The secret redaction of contract section 13. It applies to every log line, to the Raw and Body of
// errors and to the Raw of models.

// redactMask replaces a secret value.
const redactMask = "***"

// bodyLimit is the most characters an error body keeps, after redaction (contract section 13).
const bodyLimit = 2000

// isRedactedKey reports whether key (any letter case) is one of the secret keys of contract section 13.
// It is the one list every redaction in the SDK uses.
func isRedactedKey(key string) bool {
	switch strings.ToLower(key) {
	case "authorization", "access_token", "accesstoken", "susertoken", "refresh_token", "checksum", "code",
		"secret_key", "app_key", "password":
		return true
	}
	return false
}

// redactKeysAlternation is the same list as isRedactedKey, as a regular-expression alternation.
const redactKeysAlternation = `access_token|accesstoken|app_key|authorization|checksum|code|password|refresh_token|secret_key|susertoken`

// redactSpace is the white space of the reference's patterns (Unicode white space, not only ASCII).
const redactSpace = `\t\n\x{0b}\f\r \x{1c}-\x{1f}\x{85}\p{Z}`

var (
	// redactBearer is "Bearer <anything>" (an Authorization header).
	redactBearer = regexp.MustCompile(`(?i)Bearer[` + redactSpace + `]+[^` + redactSpace + `]+`)
	// redactJSONKey is a quoted secret key and its colon; the value is scanned by hand, in linear time.
	redactJSONKey = regexp.MustCompile(`(?i)(?:"(?:` + redactKeysAlternation + `)"|'(?:` + redactKeysAlternation +
		`)')[` + redactSpace + `]*:[` + redactSpace + `]*`)
	// redactPair is a key=value pair of a secret key (a query string, a form body, a log line).
	redactPair = regexp.MustCompile(`(?i)\b(` + redactKeysAlternation + `)=[^&` + redactSpace + `]*`)
)

// redact returns text with every secret of contract section 13 replaced by "***": a Bearer token, the value
// of a quoted secret key ("key": "value", 'key': 'value', or an unquoted value) and a key=value pair.
func redact(text string) string {
	out := redactBearer.ReplaceAllLiteralString(text, "Bearer "+redactMask)
	out = redactJSONPairs(out)
	return redactPair.ReplaceAllString(out, "${1}="+redactMask)
}

// redactBody returns text redacted and then cut to at most limit characters (never inside a character).
func redactBody(text string, limit int) string {
	out := redact(text)
	count := 0
	for i := range out {
		if count == limit {
			return out[:i]
		}
		count++
	}
	return out
}

// redactJSONPairs masks the value after every quoted secret key: a quoted value up to its closing quote
// (backslash escapes skipped; to the end of the text when it never closes), or an unquoted value up to the
// next comma, bracket, quote or space.
func redactJSONPairs(text string) string {
	var b strings.Builder
	copied, from := 0, 0
	for from < len(text) {
		loc := redactJSONKey.FindStringIndex(text[from:])
		if loc == nil {
			break
		}
		start := from + loc[1]
		from = start
		if start >= len(text) {
			break
		}
		var end int
		var masked string
		if first := text[start]; first == '"' || first == '\'' {
			if closeAt := closingQuote(text, start); closeAt < 0 {
				end, masked = len(text), string(first)+redactMask
			} else {
				end, masked = closeAt+1, string(first)+redactMask+string(first)
			}
		} else {
			end, masked = bareValueEnd(text, start), redactMask
		}
		if end == start {
			continue
		}
		b.WriteString(text[copied:start])
		b.WriteString(masked)
		copied, from = end, end
	}
	if copied == 0 {
		return text
	}
	b.WriteString(text[copied:])
	return b.String()
}

// closingQuote returns the index of the quote that closes the one at open, or -1.
func closingQuote(text string, open int) int {
	quote := text[open]
	for i := open + 1; i < len(text); {
		switch text[i] {
		case '\\':
			i += 2
		case quote:
			return i
		default:
			i++
		}
	}
	return -1
}

// bareValueEnd returns the end of an unquoted value that starts at start.
func bareValueEnd(text string, start int) int {
	i := start
	for i < len(text) {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == ',' || r == '}' || r == ']' || r == '"' || r == '\'' || unicode.IsSpace(r) {
			break
		}
		i += size
	}
	return i
}

// redactObject returns a copy of o, in wire order, in which the value of every secret key at any depth is
// "***" and every text value is redacted; numbers keep their exact text. A value of a type the JSON reader
// never makes is replaced by "***". The input is not changed; nil gives nil.
func redactObject(o *RawObject) *RawObject {
	if o == nil {
		return nil
	}
	out := newRawObject()
	for _, key := range o.keys {
		if isRedactedKey(key) {
			out.set(key, redactMask)
			continue
		}
		out.set(key, redactTreeValue(o.values[key]))
	}
	return out
}

// redactTreeValue is redactObject for one value.
func redactTreeValue(value any) any {
	switch v := value.(type) {
	case nil, bool, json.Number:
		return value
	case string:
		return redact(v)
	case *RawObject:
		if v == nil {
			return nil
		}
		return redactObject(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = redactTreeValue(item)
		}
		return out
	default:
		return redactMask
	}
}
