package tradesmart

import (
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
)

// The response field types of contract §7.1. Each converter takes a value as parseJSON produces it and
// returns the typed value, nil for an absent or blank value, or an errFieldParse that never holds the value.
// A float64 is never accepted: no wire number passes through binary floating point.

// errFieldParse is a wire value that does not fit its field type. The reason names the type, never the value.
type errFieldParse struct {
	reason string
}

func (e errFieldParse) Error() string { return "invalid " + e.reason }

// Epoch seconds of 0001-01-01T00:00:00Z and 9999-12-31T23:59:59Z (the range of Python's datetime).
const (
	minEpochSeconds = -62135596800
	maxEpochSeconds = 253402300799
)

// numberText returns the decimal text of a number-like value (a string, stripped, or a json.Number) and
// whether it is absent or blank; any other type fails as reason.
func numberText(v any, reason string) (text string, blank bool, err error) {
	switch value := v.(type) {
	case nil:
		return "", true, nil
	case string:
		text = pyStrip(value)
		return text, text == "", nil
	case json.Number:
		return string(value), false, nil
	default:
		return "", false, errFieldParse{reason: reason}
	}
}

// decimalField reads a number-like value as a decimal: blank → nil; text outside the grammar, a bool or
// any other type fails as reason.
func decimalField(v any, reason string) (*decimal.Decimal, error) {
	text, blank, err := numberText(v, reason)
	if err != nil || blank {
		return nil, err
	}
	d, ok := parseDecimalText(text)
	if !ok {
		return nil, errFieldParse{reason: reason}
	}
	return &d, nil
}

// fieldPrice reads a price or money amount: blank → nil; non-finite, a bool or text outside the price
// grammar fails. The decimal keeps the exponent of the wire text.
func fieldPrice(v any) (*decimal.Decimal, error) {
	return decimalField(v, "price")
}

// fieldStreamPrice reads a stream quote/depth or order-update price: as fieldPrice, and the ATO sentinel
// 42949672.95 (an unsigned 32-bit value / 100, "price not set") is nil.
func fieldStreamPrice(v any) (*decimal.Decimal, error) {
	d, err := fieldPrice(v)
	if err != nil || d == nil {
		return nil, err
	}
	if d.Equal(decimal.New(4294967295, -2)) {
		return nil, nil
	}
	return d, nil
}

// fieldVolume reads a volume or open interest: as fieldPrice.
func fieldVolume(v any) (*decimal.Decimal, error) {
	return decimalField(v, "volume")
}

// fieldQuantity reads a quantity: an integral value ("65.0" is 65; "65.5", a bool or a value outside int64
// fails); blank → nil.
func fieldQuantity(v any) (*int64, error) {
	d, err := decimalField(v, "quantity")
	if err != nil || d == nil {
		return nil, err
	}
	if !d.IsInteger() || d.LessThan(decimal.NewFromInt(math.MinInt64)) || d.GreaterThan(decimal.NewFromInt(math.MaxInt64)) {
		return nil, errFieldParse{reason: "quantity"}
	}
	n := d.IntPart()
	return &n, nil
}

// fieldStr reads an id or text: a string as it is (blank included), a JSON number as its exact text (an id
// such as 00022 keeps its zeros); nil → nil; a bool or a container fails.
func fieldStr(v any) (*string, error) {
	switch value := v.(type) {
	case nil:
		return nil, nil
	case string:
		return &value, nil
	case json.Number:
		text := string(value)
		return &text, nil
	default:
		return nil, errFieldParse{reason: "string"}
	}
}

// fieldEpochTime reads epoch seconds (text or number; a fraction truncated toward zero) as a UTC instant;
// 0 and blank → nil; non-numeric text or a time outside the years 1-9999 fails.
func fieldEpochTime(v any) (*time.Time, error) {
	d, err := decimalField(v, "epoch time")
	if err != nil || d == nil {
		return nil, err
	}
	seconds := d.Truncate(0)
	if seconds.IsZero() {
		return nil, nil
	}
	if seconds.LessThan(decimal.NewFromInt(minEpochSeconds)) || seconds.GreaterThan(decimal.NewFromInt(maxEpochSeconds)) {
		return nil, errFieldParse{reason: "epoch time"}
	}
	t := time.Unix(seconds.IntPart(), 0).UTC()
	return &t, nil
}

// maxShapeRunes is the longest shape reported, in code points (as the Python reference's [:40]).
const maxShapeRunes = 40

// fieldISTDateTime reads IST text in one of the documented formats (HH:MM:SS DD-MM-YYYY,
// DD-MM-YYYY HH:MM:SS, DD/MM/YYYY HH:MM:SS, DD-MM-YYYY, DD-Mon-YYYY; ASCII digits, 1-2 digit fields and a
// 4-digit year; surrounding whitespace ignored) as an instant in IST. Blank, non-string and unknown values
// are nil and never an error; for an unknown text, onUnknownShape (when not nil) receives its shape: digits
// as '9', at most 40 code points, never the value. The caller deduplicates shapes (unknownShapes).
func fieldISTDateTime(v any, onUnknownShape func(shape string)) (*time.Time, error) {
	raw, ok := v.(string)
	if !ok {
		return nil, nil
	}
	text := pyStrip(raw)
	if text == "" {
		return nil, nil
	}
	if t, ok := parseIST(text); ok {
		return &t, nil
	}
	if onUnknownShape != nil {
		onUnknownShape(timestampShape(text))
	}
	return nil, nil
}

// parseIST tries the documented formats in order.
func parseIST(text string) (time.Time, bool) {
	// HH:MM:SS DD-MM-YYYY
	s := istScanner{s: text}
	if h, mi, sec, ok := s.clock(); ok && s.lit(' ') {
		if d, mo, y, ok := s.date('-'); ok && s.end() {
			return makeIST(y, mo, d, h, mi, sec)
		}
	}
	// DD-MM-YYYY HH:MM:SS, DD/MM/YYYY HH:MM:SS, DD-MM-YYYY
	for _, sep := range []byte{'-', '/'} {
		s = istScanner{s: text}
		d, mo, y, ok := s.date(sep)
		if !ok {
			continue
		}
		if sep == '-' && s.end() {
			return makeIST(y, mo, d, 0, 0, 0)
		}
		if s.lit(' ') {
			if h, mi, sec, ok := s.clock(); ok && s.end() {
				return makeIST(y, mo, d, h, mi, sec)
			}
		}
	}
	// DD-Mon-YYYY
	s = istScanner{s: text}
	if d, ok := s.num(2); ok && s.lit('-') {
		if mo, ok := s.monthName(); ok && s.lit('-') {
			if y, ok := s.year(); ok && s.end() {
				return makeIST(y, mo, d, 0, 0, 0)
			}
		}
	}
	return time.Time{}, false
}

// makeIST returns the IST instant of a wall-clock time, or false when that time does not exist.
func makeIST(year, month, day, hour, minute, second int) (time.Time, bool) {
	if year < 1 || month < 1 || month > 12 || day < 1 || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, 0, IST)
	if t.Day() != day { // 31-02 rolls over into March
		return time.Time{}, false
	}
	return t, true
}

// istScanner reads the fixed parts of an IST timestamp.
type istScanner struct {
	s   string
	pos int
}

// num reads 1 to maxDigits ASCII digits.
func (s *istScanner) num(maxDigits int) (int, bool) {
	start := s.pos
	n := 0
	for s.pos < len(s.s) && s.pos-start < maxDigits && s.s[s.pos] >= '0' && s.s[s.pos] <= '9' {
		n = n*10 + int(s.s[s.pos]-'0')
		s.pos++
	}
	return n, s.pos > start
}

// year reads exactly four ASCII digits.
func (s *istScanner) year() (int, bool) {
	start := s.pos
	n, ok := s.num(4)
	return n, ok && s.pos-start == 4
}

func (s *istScanner) lit(c byte) bool {
	if s.pos < len(s.s) && s.s[s.pos] == c {
		s.pos++
		return true
	}
	return false
}

func (s *istScanner) end() bool { return s.pos == len(s.s) }

// clock reads H:M:S.
func (s *istScanner) clock() (hour, minute, second int, ok bool) {
	var okH, okM, okS bool
	hour, okH = s.num(2)
	if !okH || !s.lit(':') {
		return 0, 0, 0, false
	}
	minute, okM = s.num(2)
	if !okM || !s.lit(':') {
		return 0, 0, 0, false
	}
	second, okS = s.num(2)
	return hour, minute, second, okS
}

// date reads D<sep>M<sep>YYYY.
func (s *istScanner) date(sep byte) (day, month, year int, ok bool) {
	var okD, okM, okY bool
	day, okD = s.num(2)
	if !okD || !s.lit(sep) {
		return 0, 0, 0, false
	}
	month, okM = s.num(2)
	if !okM || !s.lit(sep) {
		return 0, 0, 0, false
	}
	year, okY = s.year()
	return day, month, year, okY
}

// monthName reads a three-letter English month abbreviation, in any letter case.
func (s *istScanner) monthName() (int, bool) {
	if s.pos+3 > len(s.s) {
		return 0, false
	}
	month := 0
	switch strings.ToLower(s.s[s.pos : s.pos+3]) {
	case "jan":
		month = 1
	case "feb":
		month = 2
	case "mar":
		month = 3
	case "apr":
		month = 4
	case "may":
		month = 5
	case "jun":
		month = 6
	case "jul":
		month = 7
	case "aug":
		month = 8
	case "sep":
		month = 9
	case "oct":
		month = 10
	case "nov":
		month = 11
	case "dec":
		month = 12
	default:
		return 0, false
	}
	s.pos += 3
	return month, true
}

// timestampShape returns text with every digit (of any script, as Python's \d) as '9', cut to
// maxShapeRunes code points.
func timestampShape(text string) string {
	var b strings.Builder
	count := 0
	for _, r := range text {
		if count == maxShapeRunes {
			break
		}
		count++
		if unicode.IsDigit(r) {
			b.WriteByte('9')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// maxUnknownShapes is how many distinct unknown timestamp shapes are reported (one WARNING each).
const maxUnknownShapes = 50

// unknownShapes remembers the unknown timestamp shapes already reported, for one client or stream. The
// zero value is ready to use; it is safe for concurrent use.
type unknownShapes struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

// firstReport reports whether shape should be logged now: it is new and fewer than maxUnknownShapes
// shapes were reported before.
func (u *unknownShapes) firstReport(shape string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if _, seen := u.seen[shape]; seen || len(u.seen) >= maxUnknownShapes {
		return false
	}
	if u.seen == nil {
		u.seen = map[string]struct{}{}
	}
	u.seen[shape] = struct{}{}
	return true
}

// full reports whether maxUnknownShapes shapes were reported (no further shape will be).
func (u *unknownShapes) full() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.seen) >= maxUnknownShapes
}

// isPySpace reports whether r is whitespace for Python's str.strip(): Go's unicode.IsSpace plus
// U+001C-U+001F, which Python counts too.
func isPySpace(r rune) bool {
	return unicode.IsSpace(r) || (r >= 0x1C && r <= 0x1F)
}

// pyStrip removes leading and trailing whitespace as Python's str.strip() does.
func pyStrip(s string) string {
	return strings.TrimFunc(s, isPySpace)
}
