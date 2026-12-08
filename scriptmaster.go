package tradesmart

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"unicode/utf8"
)

// Script-master parsing (contract section 8.3). Header-based only: no column name is assumed. The CSV
// rules are those of Python's csv module, not strict, which the reference SDK uses: a field that starts
// with " is quoted ("" inside it is one quote; the delimiter and line breaks inside it are literal; text
// after its closing quote up to the next delimiter is appended), a quote anywhere else is literal, and \n,
// \r and \r\n end a record outside quotes. The delimiter is whichever of , | TAB ; occurs most in the first
// non-blank line of the first 4096 characters (a tie goes to the first in that order; , when none occurs).
// Rows whose cells are all blank are skipped; the first remaining row is the header; header cells and
// values are trimmed; a short row has no key for the missing columns, a long row's extra cells are dropped
// and with duplicate header names the last column wins.
//
// The file is read streaming, rune by rune, so its bytes are never held whole. A file that is not UTF-8
// text, or not valid CSV for the parser (a NUL character, a field longer than Python's default field
// limit), is a *ResponseParseError that asks for the file to be deleted and downloaded again. Invalid UTF-8
// anywhere in the file is reported as such even when a CSV error comes first (Python decodes before it
// parses); otherwise the first CSV error in the file is reported.

// scriptMasterFieldLimit is the longest field, in characters: Python's csv.field_size_limit() default.
const scriptMasterFieldLimit = 131072

// delimiterSampleChars is how many characters the delimiter is chosen from.
const delimiterSampleChars = 4096

// delimiterCandidates are the delimiters, in tie-break order.
const delimiterCandidates = ",|\t;"

// errInvalidUTF8 is a byte sequence that is not UTF-8.
var errInvalidUTF8 = errors.New("tradesmart: invalid UTF-8")

// csvError is text the parser cannot read as CSV; reason is Python's csv message.
type csvError struct{ reason string }

func (e *csvError) Error() string { return e.reason }

// parseScriptMaster parses a script master read from r into header-keyed rows, every value a trimmed
// string, in file order. The file is named after the exchange in error messages. A read failure that is
// not a decoding error passes through unchanged.
func parseScriptMaster(r io.Reader, exchange Exchange) ([]map[string]string, error) {
	name := scriptMasterFileName(exchange)
	src := &runeSource{in: bufio.NewReaderSize(r, 64*1024)}
	rows, err := parseRows(src)
	if err == nil {
		return rows, nil
	}
	var bad *csvError
	switch {
	case errors.As(err, &bad):
		if src.drainFindsInvalidUTF8() {
			return nil, notUTF8Error(name)
		}
		return nil, scriptMasterParseError("script master file " + name + " is not a valid script master (" +
			bad.reason + "); delete it and download the instruments again")
	case errors.Is(err, errInvalidUTF8):
		return nil, notUTF8Error(name)
	default:
		return nil, err
	}
}

// loadScriptMaster reads and parses the script-master file at path. A missing file is an error for which
// errors.Is(err, fs.ErrNotExist) holds (the callers download it once more).
func loadScriptMaster(path string, exchange Exchange) ([]map[string]string, error) {
	f, err := openShared(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return parseScriptMaster(f, exchange)
}

// scriptMasterFileName is <EXCH>_symbols.txt.
func scriptMasterFileName(exchange Exchange) string {
	code := ParseExchange(string(exchange))
	return string(code) + "_symbols.txt"
}

// notUTF8Error is the *ResponseParseError of a file that is not UTF-8 text.
func notUTF8Error(name string) *ResponseParseError {
	return scriptMasterParseError("script master file " + name +
		" is not valid UTF-8 text; delete it and download the instruments again")
}

// scriptMasterParseError is a script-master *ResponseParseError (no body).
func scriptMasterParseError(message string) *ResponseParseError {
	return parseError(message, "")
}

// parseRows reads every record of src into rows.
func parseRows(src *runeSource) ([]map[string]string, error) {
	first, err := src.peek()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return []map[string]string{}, nil
		}
		return nil, err
	}
	if first == 0xFEFF {
		_, _ = src.next() // one byte-order mark never becomes part of the first header
	}
	sample, err := src.head(delimiterSampleChars)
	if err != nil {
		return nil, err
	}
	delimiter := chooseDelimiter(sample)
	rows := []map[string]string{}
	var header []string
	var raw []string
	field := make([]rune, 0, 64)
	for {
		if _, err := src.peek(); errors.Is(err, io.EOF) {
			return rows, nil
		} else if err != nil {
			return nil, err
		}
		raw, err = readRecord(src, delimiter, raw[:0], field)
		if err != nil {
			return nil, err
		}
		if allBlank(raw) {
			continue
		}
		if header == nil {
			header = make([]string, len(raw))
			for i, cell := range raw {
				header[i] = pyStrip(cell)
			}
			continue
		}
		row := make(map[string]string, min(len(header), len(raw)))
		for i := range min(len(header), len(raw)) {
			row[header[i]] = pyStrip(raw[i])
		}
		rows = append(rows, row)
	}
}

// allBlank reports whether every cell is blank (Python's str.strip()).
func allBlank(cells []string) bool {
	for _, cell := range cells {
		if pyStrip(cell) != "" {
			return false
		}
	}
	return true
}

// chooseDelimiter picks the delimiter from the first non-blank line of sample.
func chooseDelimiter(sample []rune) rune {
	line := firstNonBlankLine(sample)
	best, bestCount := ',', 0
	for _, d := range delimiterCandidates {
		count := 0
		for _, r := range line {
			if r == d {
				count++
			}
		}
		if count > bestCount {
			best, bestCount = d, count
		}
	}
	return best
}

// firstNonBlankLine is the first line of text (split where Python's str.splitlines() splits) that is not
// blank, or nil.
func firstNonBlankLine(text []rune) []rune {
	start := 0
	for i := 0; i <= len(text); i++ {
		if i < len(text) && !isPyLineBreak(text[i]) {
			continue
		}
		if line := text[start:i]; pyStrip(string(line)) != "" {
			return line
		}
		if i < len(text) && text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			i++
		}
		start = i + 1
	}
	return nil
}

// isPyLineBreak reports the line boundaries of Python's str.splitlines().
func isPyLineBreak(r rune) bool {
	switch r {
	case '\n', '\r', '\v', '\f', 0x1C, 0x1D, 0x1E, 0x85, 0x2028, 0x2029:
		return true
	}
	return false
}

// readRecord reads one record of src (not at its end) into row, split as Python's csv.reader splits it.
// field is scratch space.
func readRecord(src *runeSource, delimiter rune, row []string, field []rune) ([]string, error) {
	for {
		field = field[:0]
		var err error
		if c, _ := src.peek(); c == '"' {
			_, _ = src.next()
			field, err = readQuoted(src, delimiter, field)
		} else {
			field, err = readUntilEnd(src, delimiter, field)
		}
		if err != nil {
			return nil, err
		}
		row = append(row, string(field))
		c, err := src.next()
		if errors.Is(err, io.EOF) {
			return row, nil
		}
		if err != nil {
			return nil, err
		}
		if c == delimiter {
			if _, err := src.peek(); errors.Is(err, io.EOF) {
				return append(row, ""), nil // a delimiter at the very end opens one more (empty) field
			}
			continue
		}
		if c == '\r' {
			if next, _ := src.peek(); next == '\n' {
				_, _ = src.next()
			}
		}
		return row, nil
	}
}

// readQuoted reads a quoted field after its opening quote: up to the closing quote, then literally up to
// the end of the field. An unterminated quoted field ends with the text (not strict).
func readQuoted(src *runeSource, delimiter rune, field []rune) ([]rune, error) {
	for {
		c, err := src.next()
		if errors.Is(err, io.EOF) {
			return field, nil
		}
		if err != nil {
			return nil, err
		}
		if c != '"' {
			if field, err = appendRune(field, c); err != nil {
				return nil, err
			}
			continue
		}
		if next, _ := src.peek(); next == '"' {
			_, _ = src.next()
			if field, err = appendRune(field, '"'); err != nil {
				return nil, err
			}
			continue
		}
		return readUntilEnd(src, delimiter, field) // the closing quote: the rest is literal
	}
}

// readUntilEnd appends runes up to (not including) the delimiter, a line break or the end.
func readUntilEnd(src *runeSource, delimiter rune, field []rune) ([]rune, error) {
	for {
		c, err := src.peek()
		if errors.Is(err, io.EOF) {
			return field, nil
		}
		if err != nil {
			return nil, err
		}
		if c == delimiter || c == '\n' || c == '\r' {
			return field, nil
		}
		_, _ = src.next()
		if field, err = appendRune(field, c); err != nil {
			return nil, err
		}
	}
}

// appendRune appends c to field, refusing a NUL and a field past the limit before it grows further.
func appendRune(field []rune, c rune) ([]rune, error) {
	if c == 0 {
		return nil, &csvError{reason: "line contains NUL"}
	}
	if len(field) >= scriptMasterFieldLimit {
		return nil, &csvError{reason: "field larger than field limit (" + strconv.Itoa(scriptMasterFieldLimit) + ")"}
	}
	return append(field, c), nil
}

// runeSource is the decoded text of a reader, one rune at a time, with a one-rune look-ahead and a replay
// of the delimiter sample. Invalid UTF-8 is errInvalidUTF8 (a correctly encoded U+FFFD is text).
type runeSource struct {
	in      *bufio.Reader
	replay  []rune
	peeked  rune
	hasPeek bool
	err     error
}

// next returns the next rune, io.EOF at the end, errInvalidUTF8 or the reader's error.
func (s *runeSource) next() (rune, error) {
	if s.hasPeek {
		s.hasPeek = false
		return s.peeked, nil
	}
	return s.read()
}

// peek returns the next rune without consuming it.
func (s *runeSource) peek() (rune, error) {
	if s.hasPeek {
		return s.peeked, nil
	}
	r, err := s.read()
	if err != nil {
		return 0, err
	}
	s.peeked, s.hasPeek = r, true
	return r, nil
}

// read takes the next rune from the replay, else from the reader; an error sticks.
func (s *runeSource) read() (rune, error) {
	if len(s.replay) > 0 {
		r := s.replay[0]
		s.replay = s.replay[1:]
		return r, nil
	}
	if s.err != nil {
		return 0, s.err
	}
	r, size, err := s.in.ReadRune()
	if err != nil {
		s.err = err
		return 0, err
	}
	if r == utf8.RuneError && size == 1 {
		s.err = errInvalidUTF8
		return 0, s.err
	}
	return r, nil
}

// head returns up to n runes from the current position and puts them back to be read again.
func (s *runeSource) head(n int) ([]rune, error) {
	out := make([]rune, 0, n)
	for len(out) < n {
		r, err := s.next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	s.replay = append(out[:len(out):len(out)], s.replay...)
	return out, nil
}

// drainFindsInvalidUTF8 reads the rest of the input and reports whether it holds invalid UTF-8 (a read
// failure counts as no).
func (s *runeSource) drainFindsInvalidUTF8() bool {
	if errors.Is(s.err, errInvalidUTF8) {
		return true
	}
	if s.err != nil {
		return false
	}
	for {
		r, size, err := s.in.ReadRune()
		if err != nil {
			return false
		}
		if r == utf8.RuneError && size == 1 {
			return true
		}
	}
}
