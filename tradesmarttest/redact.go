package tradesmarttest

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The broker's own copy of the SDK's secret redaction (contract section 13): it cannot reach the client's
// unexported code. Its tests run the SDK's redaction cases (testdata/redaction_cases.json), so the two cannot
// drift. Requests() shows the payloads it masks.

// redactMask replaces a secret value.
const redactMask = "***"

// isSecretKey reports whether key (any letter case) is one of the secret keys of contract section 13.
func isSecretKey(key string) bool {
	switch strings.ToLower(key) {
	case "authorization", "access_token", "accesstoken", "susertoken", "refresh_token", "checksum", "code",
		"secret_key", "app_key", "password":
		return true
	}
	return false
}

// secretKeys is the same list as isSecretKey, as a regular-expression alternation.
const secretKeys = `access_token|accesstoken|app_key|authorization|checksum|code|password|refresh_token|secret_key|susertoken`

// space is the white space of the reference's patterns (Unicode white space, not only ASCII).
const space = `\t\n\x{0b}\f\r \x{1c}-\x{1f}\x{85}\p{Z}`

var (
	// bearerPattern is "Bearer <anything>" (an Authorization header).
	bearerPattern = regexp.MustCompile(`(?i)Bearer[` + space + `]+[^` + space + `]+`)
	// quotedKeyPattern is a quoted secret key and its colon; the value is scanned by hand.
	quotedKeyPattern = regexp.MustCompile(`(?i)(?:"(?:` + secretKeys + `)"|'(?:` + secretKeys + `)')[` + space +
		`]*:[` + space + `]*`)
	// pairPattern is a key=value pair of a secret key.
	pairPattern = regexp.MustCompile(`(?i)\b(` + secretKeys + `)=[^&` + space + `]*`)
)

// redactText returns text with every secret replaced by "***": a Bearer token, the value of a quoted secret
// key ("key": "value", 'key': 'value' or an unquoted value) and a key=value pair.
func redactText(text string) string {
	out := bearerPattern.ReplaceAllLiteralString(text, "Bearer "+redactMask)
	out = redactQuotedValues(out)
	return pairPattern.ReplaceAllString(out, "${1}="+redactMask)
}

// redactQuotedValues masks the value after every quoted secret key: a quoted value up to its closing quote
// (backslash escapes skipped; to the end when it never closes), or an unquoted value up to the next comma,
// bracket, quote or space.
func redactQuotedValues(text string) string {
	var b strings.Builder
	copied, from := 0, 0
	for from < len(text) {
		loc := quotedKeyPattern.FindStringIndex(text[from:])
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

// maskPayload returns a deep copy of payload in which the value of every secret key, at any depth, is "***"
// and every text is redacted. The input is not changed.
func maskPayload(payload map[string]any) map[string]any {
	out := make(map[string]any, len(payload))
	for key, value := range payload {
		if isSecretKey(key) {
			out[key] = redactMask
			continue
		}
		out[key] = maskValue(value)
	}
	return out
}

// maskValue is maskPayload for one value.
func maskValue(value any) any {
	switch v := value.(type) {
	case string:
		return redactText(v)
	case map[string]any:
		return maskPayload(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = maskValue(item)
		}
		return out
	default:
		return value
	}
}
