package tradesmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// wantFieldError checks that err is an errFieldParse whose text holds none of the value.
func wantFieldError(t *testing.T, err error, value any) {
	t.Helper()
	var fe errFieldParse
	if !errors.As(err, &fe) {
		t.Fatalf("value %#v: err = %v (%T), want errFieldParse", value, err, err)
	}
	if s, ok := value.(string); ok && len(strings.TrimSpace(s)) > 1 && strings.Contains(err.Error(), strings.TrimSpace(s)) {
		t.Errorf("error %q holds the value", err.Error())
	}
}

func plainOf(d *decimal.Decimal) string {
	if d == nil {
		return "<nil>"
	}
	return plainDecimal(*d)
}

func TestFieldPrice(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{"101.10", "101.10"},
		{json.Number("1E+2"), "100"},
		{json.Number("101.10"), "101.10"},
		{" 2.5\t", "2.5"},
		{string(rune(0xa0)) + "2.5" + string(rune(0x2003)), "2.5"}, // Unicode spaces, as Python strips them
		{"-0", "0"},
		{"", "<nil>"},
		{"   ", "<nil>"},
		{nil, "<nil>"},
	}
	for _, c := range cases {
		got, err := fieldPrice(c.in)
		if err != nil {
			t.Errorf("fieldPrice(%#v): %v", c.in, err)
			continue
		}
		if plainOf(got) != c.want {
			t.Errorf("fieldPrice(%#v) = %s, want %s", c.in, plainOf(got), c.want)
		}
	}
	for _, bad := range []any{"NaN", "Infinity", "-inf", true, false, "1e1001", "abc", "1_0", json.Number("1e1001"),
		3.5, 7, []any{}, newRawObject()} {
		got, err := fieldPrice(bad)
		if got != nil {
			t.Errorf("fieldPrice(%#v) = %s, want nil", bad, plainOf(got))
		}
		wantFieldError(t, err, bad)
	}
}

func TestFieldStreamPrice(t *testing.T) {
	for _, sentinel := range []any{"42949672.95", json.Number("42949672.95"), "42949672.950"} {
		got, err := fieldStreamPrice(sentinel)
		if err != nil || got != nil {
			t.Errorf("fieldStreamPrice(%#v) = %s, %v; want nil, nil", sentinel, plainOf(got), err)
		}
	}
	got, err := fieldStreamPrice(json.Number("101.10"))
	if err != nil || plainOf(got) != "101.10" {
		t.Errorf("fieldStreamPrice(101.10) = %s, %v", plainOf(got), err)
	}
	if got, err := fieldStreamPrice(""); err != nil || got != nil {
		t.Errorf("fieldStreamPrice(blank) = %s, %v", plainOf(got), err)
	}
	_, err = fieldStreamPrice(true)
	wantFieldError(t, err, true)
}

func TestFieldVolume(t *testing.T) {
	got, err := fieldVolume(json.Number("12345678901234567"))
	if err != nil || plainOf(got) != "12345678901234567" {
		t.Fatalf("fieldVolume = %s, %v", plainOf(got), err)
	}
	if got, err := fieldVolume(""); err != nil || got != nil {
		t.Fatalf("fieldVolume(blank) = %s, %v", plainOf(got), err)
	}
	_, err = fieldVolume("NaN")
	wantFieldError(t, err, "NaN")
}

func TestFieldQuantity(t *testing.T) {
	cases := []struct {
		in   any
		want int64
	}{
		{"10.00", 10},
		{"65.0", 65},
		{json.Number("65"), 65},
		{json.Number("1E+2"), 100},
		{" 7 ", 7},
		{"-3", -3},
		{"-0", 0},
		{"9223372036854775807", 9223372036854775807},
		{"-9223372036854775808", -9223372036854775808},
	}
	for _, c := range cases {
		got, err := fieldQuantity(c.in)
		if err != nil || got == nil || *got != c.want {
			t.Errorf("fieldQuantity(%#v) = %v, %v; want %d", c.in, got, err, c.want)
		}
	}
	for _, blank := range []any{nil, "", " "} {
		if got, err := fieldQuantity(blank); err != nil || got != nil {
			t.Errorf("fieldQuantity(%#v) = %v, %v; want nil", blank, got, err)
		}
	}
	for _, bad := range []any{"10.5", "65.5", json.Number("0.1"), true, false, "abc", "NaN",
		"9223372036854775808", "-9223372036854775809", "1e30", 4} {
		got, err := fieldQuantity(bad)
		if got != nil {
			t.Errorf("fieldQuantity(%#v) = %d, want nil", bad, *got)
		}
		wantFieldError(t, err, bad)
	}
}

func TestFieldStr(t *testing.T) {
	cases := []struct {
		in   any
		want *string
	}{
		{json.Number("00022"), ptr("00022")},
		{json.Number("1.50"), ptr("1.50")},
		{"abc", ptr("abc")},
		{"", ptr("")},
		{" x ", ptr(" x ")},
		{nil, nil},
	}
	for _, c := range cases {
		got, err := fieldStr(c.in)
		if err != nil {
			t.Errorf("fieldStr(%#v): %v", c.in, err)
			continue
		}
		if (got == nil) != (c.want == nil) || (got != nil && *got != *c.want) {
			t.Errorf("fieldStr(%#v) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, bad := range []any{true, []any{}, newRawObject(), 5} {
		got, err := fieldStr(bad)
		if got != nil {
			t.Errorf("fieldStr(%#v) = %q, want nil", bad, *got)
		}
		wantFieldError(t, err, bad)
	}
}

func ptr[T any](v T) *T { return &v }

func TestFieldEpochTime(t *testing.T) {
	want := time.Date(2026, 11, 10, 3, 45, 0, 0, time.UTC)
	for _, in := range []any{"1794282300", json.Number("1794282300"), "1794282300.9", " 1794282300 ", json.Number("1.7942823009E+9")} {
		got, err := fieldEpochTime(in)
		if err != nil || got == nil || !got.Equal(want) || got.Location() != time.UTC {
			t.Errorf("fieldEpochTime(%#v) = %v, %v; want %v UTC", in, got, err, want)
		}
	}
	got, err := fieldEpochTime("-1.9")
	if err != nil || got == nil || got.Unix() != -1 {
		t.Errorf("fieldEpochTime(-1.9) = %v, %v; want -1 (truncated toward zero)", got, err)
	}
	for _, null := range []any{"0", json.Number("0"), "0.5", "", "  ", nil} {
		if got, err := fieldEpochTime(null); err != nil || got != nil {
			t.Errorf("fieldEpochTime(%#v) = %v, %v; want nil", null, got, err)
		}
	}
	for _, bad := range []any{"abc", "NaN", true, "253402300800", "-62135596801", 5, []any{}} {
		got, err := fieldEpochTime(bad)
		if got != nil {
			t.Errorf("fieldEpochTime(%#v) = %v, want nil", bad, got)
		}
		wantFieldError(t, err, bad)
	}
	for _, edge := range []string{"253402300799", "-62135596800"} {
		if got, err := fieldEpochTime(edge); err != nil || got == nil {
			t.Errorf("fieldEpochTime(%s) = %v, %v; want a time", edge, got, err)
		}
	}
}

func TestFieldISTDateTime(t *testing.T) {
	cases := map[string]string{
		"09:15:00 10-11-2026":    "2026-11-10T09:15:00+05:30",
		"10-11-2026 09:15:00":    "2026-11-10T09:15:00+05:30",
		"10/11/2026 09:15:00":    "2026-11-10T09:15:00+05:30",
		"10-11-2026":             "2026-11-10T00:00:00+05:30",
		"26-NOV-2026":            "2026-11-26T00:00:00+05:30",
		"26-nov-2026":            "2026-11-26T00:00:00+05:30",
		"  10-11-2026 09:15:00 ": "2026-11-10T09:15:00+05:30",
		"9:5:1 1-2-2026":         "2026-02-01T09:05:01+05:30",
		"29-02-2024":             "2024-02-29T00:00:00+05:30",
		"23:59:59 31-12-9999":    "9999-12-31T23:59:59+05:30",
	}
	for in, want := range cases {
		var shapes []string
		got, err := fieldISTDateTime(in, func(s string) { shapes = append(shapes, s) })
		if err != nil || got == nil {
			t.Errorf("fieldISTDateTime(%q) = %v, %v", in, got, err)
			continue
		}
		if s := got.Format("2006-01-02T15:04:05-07:00"); s != want || got.Location() != IST {
			t.Errorf("fieldISTDateTime(%q) = %s (%s), want %s IST", in, s, got.Location(), want)
		}
		if len(shapes) != 0 {
			t.Errorf("fieldISTDateTime(%q) reported shapes %q", in, shapes)
		}
	}
	if got, err := fieldISTDateTime("09:15:00 10-11-2026", nil); err != nil || got == nil {
		t.Fatalf("nil callback: %v, %v", got, err)
	}
}

func TestFieldISTDateTimeUnknownShapes(t *testing.T) {
	unknown := map[string]string{
		"2026-11-10T09:15:00":         "9999-99-99T99:99:99",
		"31-02-2026":                  "99-99-9999",
		"24:00:00 10-11-2026":         "99:99:99 99-99-9999",
		"10-Foo-2026":                 "99-Foo-9999",
		"10-11-26":                    "99-99-99",
		"١٠-١١-٢٠٢٦":                  "99-99-9999",
		"00-11-2026":                  "99-99-9999",
		"10-11-0000":                  "99-99-9999",
		strings.Repeat("1", 60):       strings.Repeat("9", 40),
		"x" + strings.Repeat("é", 50): "x" + strings.Repeat("é", 39),
	}
	for in, wantShape := range unknown {
		var shapes []string
		got, err := fieldISTDateTime(in, func(s string) { shapes = append(shapes, s) })
		if err != nil || got != nil {
			t.Errorf("fieldISTDateTime(%q) = %v, %v; want nil, nil", in, got, err)
		}
		if !slices.Equal(shapes, []string{wantShape}) {
			t.Errorf("fieldISTDateTime(%q) reported %q, want [%q]", in, shapes, wantShape)
		}
	}
	for _, quiet := range []any{"", "   ", nil, json.Number("1794282300"), true, newRawObject()} {
		var shapes []string
		got, err := fieldISTDateTime(quiet, func(s string) { shapes = append(shapes, s) })
		if err != nil || got != nil || len(shapes) != 0 {
			t.Errorf("fieldISTDateTime(%#v) = %v, %v, shapes %q; want nil, nil, none", quiet, got, err, shapes)
		}
	}
	if got, err := fieldISTDateTime("garbage", nil); err != nil || got != nil {
		t.Errorf("nil callback on an unknown shape: %v, %v", got, err)
	}
}

func TestFieldUnknownShapesReportsEachShapeOnceUpToFifty(t *testing.T) {
	var u unknownShapes
	if !u.firstReport("99-99") || u.firstReport("99-99") {
		t.Fatal("a shape must be reported once")
	}
	for i := 1; i < maxUnknownShapes; i++ {
		if !u.firstReport(fmt.Sprintf("shape %c", rune('A'+i))) {
			t.Fatalf("shape %d not reported", i+1)
		}
	}
	if !u.full() {
		t.Fatal("registry not full after 50 shapes")
	}
	if u.firstReport("one more") {
		t.Fatal("a 51st shape was reported")
	}
}

func TestFieldParseErrorHoldsNoValue(t *testing.T) {
	err := errFieldParse{reason: "price"}
	if err.Error() != "invalid price" {
		t.Fatalf("Error() = %q", err.Error())
	}
}

func TestFieldISTDateTimeEveryMonthName(t *testing.T) {
	names := []string{"Jan", "FEB", "mar", "Apr", "MAY", "jun", "Jul", "aUG", "Sep", "Oct", "Nov", "dec"}
	for i, name := range names {
		got, err := fieldISTDateTime("01-"+name+"-2026", nil)
		if err != nil || got == nil || got.Month() != time.Month(i+1) || got.Day() != 1 || got.Year() != 2026 {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	for _, bad := range []string{"01-Ju-2026", "01-June-2026", "01-J1n-2026", "01-Nov-26", "1-Nov-2026 "} {
		if got, _ := fieldISTDateTime(bad+"x", nil); got != nil {
			t.Errorf("%q accepted: %v", bad+"x", got)
		}
	}
}
