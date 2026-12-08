package tradesmart

import "time"

// IST is India Standard Time, a fixed UTC+05:30 with no daylight saving (no time-zone database is
// needed). Date-time fields read from the server are in IST, and Date means 00:00 IST that day.
var IST = time.FixedZone("IST", 19800)

// errFieldInput is a request value the SDK refuses before sending anything. The field is the contract's
// field name ("time" for every time input); the reason never holds the value.
type errFieldInput struct {
	field  string
	reason string
}

func (e errFieldInput) Error() string { return "invalid " + e.field + ": " + e.reason }

// timeForm says which constructor built a TimeInput.
type timeForm uint8

const (
	timeUnset timeForm = iota
	timeInstant
	timeEpoch
	timeDate
	timeRefused
)

// TimeInput is a request time (a from/to date of the history calls): an instant, epoch seconds or a date
// (00:00 IST that day). Build one with At, Epoch, Date or TimeText. The zero value means "not set".
type TimeInput struct {
	form    timeForm
	instant time.Time
	epoch   int64
	year    int
	month   time.Month
	day     int
}

// At returns the instant t as a time input.
func At(t time.Time) TimeInput {
	return TimeInput{form: timeInstant, instant: t}
}

// Epoch returns a time input of sec seconds since 1970-01-01T00:00:00Z.
func Epoch(sec int64) TimeInput {
	return TimeInput{form: timeEpoch, epoch: sec}
}

// Date returns 00:00 IST of the given day (years 1-9999). A day that does not exist, such as 30 February,
// is refused when the time is used, never moved to another day.
func Date(year int, month time.Month, day int) TimeInput {
	return TimeInput{form: timeDate, year: year, month: month, day: day}
}

// TimeText reads a time from text: an RFC 3339 date-time with an offset ("2026-11-30T09:15:00+05:30" or
// "...Z") is that instant, and "YYYY-MM-DD" is Date of that day. Anything else, including a date-time
// without an offset (its instant would depend on a guessed zone), is refused when the time is used.
func TimeText(s string) TimeInput {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return At(t)
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return Date(t.Year(), t.Month(), t.Day())
	}
	return TimeInput{form: timeRefused}
}

// IsZero reports whether t is the zero value (not set).
func (t TimeInput) IsZero() bool {
	return t.form == timeUnset
}

// epochSeconds converts t to epoch seconds: an instant with its fraction of a second truncated toward zero,
// a date at 00:00 IST, epoch seconds as they are. A zero or refused input is errFieldInput on field "time".
func epochSeconds(t TimeInput) (int64, error) {
	switch t.form {
	case timeInstant:
		sec := t.instant.Unix()
		if sec < 0 && t.instant.Nanosecond() > 0 {
			sec++ // Unix() rounds down; the contract truncates toward zero
		}
		return sec, nil
	case timeEpoch:
		return t.epoch, nil
	case timeDate:
		day := time.Date(t.year, t.month, t.day, 0, 0, 0, 0, IST)
		if t.year < 1 || t.year > 9999 || day.Year() != t.year || day.Month() != t.month || day.Day() != t.day {
			return 0, errFieldInput{field: "time", reason: "the date does not exist"}
		}
		return day.Unix(), nil
	case timeRefused:
		return 0, errFieldInput{field: "time", reason: "must be an RFC 3339 date-time with an offset or a date YYYY-MM-DD"}
	default:
		return 0, errFieldInput{field: "time", reason: "no time given"}
	}
}
