package tradesmart

import (
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"
)

// TestConformanceTimeConversion runs every case of time_conversion.json. A request time is a TimeInput:
// {datetime: text} goes through TimeText (a date-time without an offset is the naive case, refused on
// field time), {date: YYYY-MM-DD} through Date, {epoch: n} through Epoch.
func TestConformanceTimeConversion(t *testing.T) {
	vectors := loadVectors(t, "time_conversion.json")
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vectors.Cases {
		runVector(t, "time_conversion.json", c.Name, func(t *testing.T) {
			input := mustObject(t, c.Input)
			expected := mustObject(t, c.Expected)
			function, _ := input.Get("function")
			value, _ := input.Get("value")
			switch function {
			case "to_epoch":
				checkToEpoch(t, mustObject(t, value), expected)
			case "parse_ist":
				got, err := fieldISTDateTime(value, nil)
				if err != nil {
					t.Fatalf("fieldISTDateTime: %v", err)
				}
				checkDateTime(t, got, expected, IST)
			case "parse_epoch":
				got, err := fieldEpochTime(value)
				if wantErr, ok := expected.Get("error"); ok {
					var fe errFieldParse
					if wantErr != "ValueError" || !errors.As(err, &fe) {
						t.Fatalf("fieldEpochTime = %v, %v; want %v", got, err, wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("fieldEpochTime: %v", err)
				}
				checkDateTime(t, got, expected, time.UTC)
			default:
				t.Fatalf("unknown function %v", function)
			}
		})
	}
}

func checkToEpoch(t *testing.T, value, expected *RawObject) {
	t.Helper()
	if value.Len() != 1 {
		t.Fatalf("value has keys %q, want one", value.Keys())
	}
	var in TimeInput
	switch key := value.Keys()[0]; key {
	case "datetime":
		text, _ := value.Get(key)
		in = TimeText(text.(string))
	case "date":
		text, _ := value.Get(key)
		day, err := time.Parse(time.DateOnly, text.(string))
		if err != nil {
			t.Fatalf("date %v: %v", text, err)
		}
		in = Date(day.Year(), day.Month(), day.Day())
	case "epoch":
		n, _ := value.Get(key)
		sec, err := strconv.ParseInt(string(n.(json.Number)), 10, 64)
		if err != nil {
			t.Fatalf("epoch %v: %v", n, err)
		}
		in = Epoch(sec)
	default:
		t.Fatalf("unknown value key %q", key)
	}
	got, err := epochSeconds(in)
	if wantErr, ok := expected.Get("error"); ok {
		var fe errFieldInput
		if wantErr != "RequestValidationError" || !errors.As(err, &fe) || fe.field != "time" {
			t.Fatalf("epochSeconds = %d, %v; want %v on field time", got, err, wantErr)
		}
		return
	}
	want, _ := expected.Get("epoch")
	if err != nil || strconv.FormatInt(got, 10) != want {
		t.Fatalf("epochSeconds = %d, %v; want %v", got, err, want)
	}
}

// checkDateTime compares got with expected.datetime (ISO text with an offset, or null) and checks the zone.
func checkDateTime(t *testing.T, got *time.Time, expected *RawObject, zone *time.Location) {
	t.Helper()
	want, ok := expected.Get("datetime")
	if !ok {
		t.Fatalf("expected has no datetime: %s", expected)
	}
	if want == nil {
		if got != nil {
			t.Fatalf("got %v, want nil", got)
		}
		return
	}
	if got == nil {
		t.Fatalf("got nil, want %v", want)
	}
	if s := got.Format("2006-01-02T15:04:05-07:00"); s != want || got.Location() != zone {
		t.Fatalf("got %s (%s), want %v in %s", s, got.Location(), want, zone)
	}
}
