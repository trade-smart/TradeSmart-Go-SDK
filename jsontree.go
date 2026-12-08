package tradesmart

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// maxJSONDepth is the deepest nesting of arrays and objects parseJSON accepts.
const maxJSONDepth = 512

// jsonParseError is a body that is not valid JSON. It names the byte offset and a fixed reason, never any
// text of the input (a body may hold tokens or prices).
type jsonParseError struct {
	offset int64
	reason string
}

func (e *jsonParseError) Error() string {
	return "invalid JSON at byte " + strconv.FormatInt(e.offset, 10) + ": " + e.reason
}

// parseJSON reads one JSON value (RFC 8259, strict) into a tree: objects become *RawObject (source order;
// a duplicate key keeps the last value at the first key's position, as Python's json.loads into a dict),
// arrays []any, strings string, booleans bool, null nil and numbers json.Number with their exact source
// text, so no number passes through a float64. Trailing data, NaN and Infinity, invalid UTF-8, a lone
// surrogate escape and nesting deeper than maxJSONDepth are refused with a *jsonParseError.
func parseJSON(data []byte) (any, error) {
	if err := checkJSONText(data); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	p := jsonTreeParser{dec: dec}
	value, err := p.value(0)
	if err != nil {
		return nil, err
	}
	end := dec.InputOffset()
	for i, c := range data[end:] {
		if !isJSONSpace(c) {
			return nil, &jsonParseError{offset: end + int64(i), reason: "data after the JSON value"}
		}
	}
	return value, nil
}

// jsonTreeParser builds the tree from the decoder's token stream.
type jsonTreeParser struct {
	dec *json.Decoder
}

// value reads the next value; depth is the number of arrays and objects already open around it.
func (p *jsonTreeParser) value(depth int) (any, error) {
	tok, err := p.dec.Token()
	if err != nil {
		return nil, p.fail(err)
	}
	delim, isDelim := tok.(json.Delim)
	if !isDelim {
		return tok, nil // string, bool, nil or json.Number
	}
	if depth >= maxJSONDepth {
		return nil, &jsonParseError{offset: p.dec.InputOffset() - 1, reason: "nesting deeper than 512 levels"}
	}
	switch delim {
	case '{':
		return p.object(depth + 1)
	case '[':
		return p.array(depth + 1)
	default:
		return nil, &jsonParseError{offset: p.dec.InputOffset() - 1, reason: "unexpected delimiter"}
	}
}

func (p *jsonTreeParser) object(depth int) (any, error) {
	o := newRawObject()
	for p.dec.More() {
		tok, err := p.dec.Token()
		if err != nil {
			return nil, p.fail(err)
		}
		key, ok := tok.(string)
		if !ok {
			return nil, &jsonParseError{offset: p.dec.InputOffset(), reason: "object key is not a string"}
		}
		value, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		o.set(key, value)
	}
	if err := p.close(); err != nil {
		return nil, err
	}
	return o, nil
}

func (p *jsonTreeParser) array(depth int) (any, error) {
	items := []any{}
	for p.dec.More() {
		value, err := p.value(depth)
		if err != nil {
			return nil, err
		}
		items = append(items, value)
	}
	if err := p.close(); err != nil {
		return nil, err
	}
	return items, nil
}

// close reads the closing delimiter of the current array or object (the decoder checks that it matches).
func (p *jsonTreeParser) close() error {
	tok, err := p.dec.Token()
	if err != nil {
		return p.fail(err)
	}
	if d, ok := tok.(json.Delim); !ok || (d != '}' && d != ']') {
		return &jsonParseError{offset: p.dec.InputOffset(), reason: "unexpected value"}
	}
	return nil
}

// fail turns a decoder error into a *jsonParseError, dropping the decoder's message (it quotes input).
func (p *jsonTreeParser) fail(err error) error {
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) {
		return &jsonParseError{offset: syntax.Offset, reason: "syntax error"}
	}
	return &jsonParseError{offset: p.dec.InputOffset(), reason: "unexpected end of input or syntax error"}
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// checkJSONText refuses what encoding/json would accept by replacing it with U+FFFD: invalid UTF-8 anywhere
// and a \u escape of a lone surrogate inside a string.
func checkJSONText(data []byte) error {
	inString := false
	for i := 0; i < len(data); {
		c := data[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRune(data[i:])
			if r == utf8.RuneError && size == 1 {
				return &jsonParseError{offset: int64(i), reason: "invalid UTF-8"}
			}
			i += size
			continue
		}
		switch {
		case !inString:
			inString = c == '"'
			i++
		case c == '"':
			inString = false
			i++
		case c == '\\' && i+1 < len(data) && data[i+1] == 'u':
			n, err := checkUnicodeEscape(data, i)
			if err != nil {
				return err
			}
			i += n
		case c == '\\' && i+1 < len(data) && data[i+1] < utf8.RuneSelf:
			i += 2 // a two-character escape such as \" or \\
		default:
			i++
		}
	}
	return nil
}

// checkUnicodeEscape checks the \u escape at data[i:] and returns its length: a surrogate must be a high
// surrogate followed by a \u escape of a low one. A malformed escape is left to the decoder.
func checkUnicodeEscape(data []byte, i int) (int, error) {
	r, ok := hex4(data, i+2)
	if !ok || !utf16.IsSurrogate(r) {
		return 2, nil
	}
	if r < 0xDC00 && i+11 < len(data) && data[i+6] == '\\' && data[i+7] == 'u' {
		if low, ok := hex4(data, i+8); ok && low >= 0xDC00 && low <= 0xDFFF {
			return 12, nil
		}
	}
	return 0, &jsonParseError{offset: int64(i), reason: "lone surrogate escape"}
}

// hex4 reads four hexadecimal digits at data[i:].
func hex4(data []byte, i int) (rune, bool) {
	if i+4 > len(data) {
		return 0, false
	}
	var r rune
	for _, c := range data[i : i+4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}
