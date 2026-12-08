package tradesmart

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// wantEpoch checks that in converts to want epoch seconds.
func wantEpoch(t *testing.T, name string, in TimeInput, want int64) {
	t.Helper()
	got, err := epochSeconds(in)
	if err != nil || got != want {
		t.Errorf("%s: epochSeconds = %d, %v; want %d", name, got, err, want)
	}
}

// wantTimeRefused checks that in is refused on the field "time".
func wantTimeRefused(t *testing.T, name string, in TimeInput) {
	t.Helper()
	got, err := epochSeconds(in)
	var fe errFieldInput
	if !errors.As(err, &fe) || fe.field != "time" {
		t.Errorf("%s: epochSeconds = %d, %v; want errFieldInput on field time", name, got, err)
	}
}

func TestTimeInputISTZone(t *testing.T) {
	if name, offset := time.Date(2026, 1, 1, 0, 0, 0, 0, IST).Zone(); name != "IST" || offset != 19800 {
		t.Fatalf("IST zone = %s %d", name, offset)
	}
}

func TestTimeInputDate(t *testing.T) {
	want := time.Date(2026, 11, 30, 0, 0, 0, 0, IST).Unix()
	wantEpoch(t, "Date", Date(2026, 11, 30), want)
	if want != 1795977000 {
		t.Fatalf("epoch of 2026-11-30T00:00+05:30 = %d", want)
	}
	wantEpoch(t, "Date before 1970", Date(1969, 12, 31), -106200)
	wantTimeRefused(t, "Date 30 February", Date(2026, 2, 30))
	wantTimeRefused(t, "Date month 13", Date(2026, 13, 1))
	wantTimeRefused(t, "Date day 0", Date(2026, 1, 0))
	wantTimeRefused(t, "Date year 0", Date(0, 1, 1))
	wantTimeRefused(t, "Date year 10000", Date(10000, 1, 1))
}

func TestTimeInputAt(t *testing.T) {
	instant := time.Date(2026, 11, 10, 3, 45, 0, 0, time.UTC)
	wantEpoch(t, "At UTC", At(instant), 1794282300)
	wantEpoch(t, "At IST", At(instant.In(IST)), 1794282300)
	wantEpoch(t, "At fraction truncated", At(instant.Add(900*time.Millisecond)), 1794282300)
	wantEpoch(t, "At before 1970 truncated toward zero", At(time.Unix(-2, 100)), -1)
	wantEpoch(t, "At exactly before 1970", At(time.Unix(-2, 0)), -2)
}

func TestTimeInputEpoch(t *testing.T) {
	wantEpoch(t, "Epoch", Epoch(1794282300), 1794282300)
	wantEpoch(t, "Epoch zero", Epoch(0), 0)
	wantEpoch(t, "Epoch negative", Epoch(-5), -5)
}

func TestTimeInputText(t *testing.T) {
	if TimeText("2026-11-30") != Date(2026, 11, 30) {
		t.Errorf("TimeText(2026-11-30) = %#v, want Date(2026, 11, 30)", TimeText("2026-11-30"))
	}
	wantEpoch(t, "TimeText date", TimeText("2026-11-30"), 1795977000)
	wantEpoch(t, "TimeText IST", TimeText("2026-11-30T09:15:00+05:30"), 1796010300)
	wantEpoch(t, "TimeText Z", TimeText("2026-11-10T03:45:00Z"), 1794282300)
	wantEpoch(t, "TimeText UTC offset", TimeText("2026-11-10T03:45:00+00:00"), 1794282300)
	wantEpoch(t, "TimeText fraction", TimeText("2026-11-10T09:15:00.900+05:30"), 1794282300)
	for _, refused := range []string{
		"2026-11-30T09:15:00", "2026-11-30 09:15:00", "2026-11-30T09:15", "", " 2026-11-30", "2026-11-30 ",
		"2026-02-30", "2026-1-5", "30-11-2026", "1794282300", "now", "2026-11-30T25:00:00+05:30",
	} {
		wantTimeRefused(t, "TimeText "+refused, TimeText(refused))
	}
}

func TestTimeInputZeroValue(t *testing.T) {
	var zero TimeInput
	if !zero.IsZero() {
		t.Fatal("TimeInput{} is not zero")
	}
	wantTimeRefused(t, "TimeInput{}", zero)
	for name, in := range map[string]TimeInput{
		"Date":     Date(2026, 11, 30),
		"Epoch 0":  Epoch(0),
		"At":       At(time.Unix(0, 0)),
		"TimeText": TimeText("2026-11-30T09:15:00"),
	} {
		if in.IsZero() {
			t.Errorf("%s: IsZero() = true", name)
		}
	}
}

func TestTimeInputRefusalHoldsNoText(t *testing.T) {
	_, err := epochSeconds(TimeText("SYNTHETIC-2026-11-30T09:15:00"))
	if err == nil || len(err.Error()) == 0 {
		t.Fatalf("err = %v", err)
	}
	for _, part := range []string{"SYNTHETIC", "09:15"} {
		if strings.Contains(err.Error(), part) {
			t.Errorf("error %q holds the input", err.Error())
		}
	}
}
