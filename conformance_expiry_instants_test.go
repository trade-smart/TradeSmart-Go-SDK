package tradesmart

import (
	"testing"
	"time"
)

// The expiry instant of contract section 10.2 (expiry_instants.json): the expiry date at the exchange close in
// IST, or at an expiry time (IST) that overrides it. The live option chain's default expiry is the nearest one
// whose instant is after now.

// vectorExpiryClock reads an optional "HH:MM" of a vector as the time of day it names.
func vectorExpiryClock(t *testing.T, input *RawObject) *time.Duration {
	t.Helper()
	value, _ := input.Get("expiry_time")
	if value == nil {
		return nil
	}
	parsed, err := time.Parse("15:04", value.(string))
	if err != nil {
		t.Fatalf("expiry_time %v: %v", value, err)
	}
	d := time.Duration(parsed.Hour())*time.Hour + time.Duration(parsed.Minute())*time.Minute
	return &d
}

func TestConformanceExpiryInstants(t *testing.T) {
	vectors := loadVectors(t, "expiry_instants.json")
	if len(vectors.Cases) != 33 {
		t.Fatalf("expiry_instants.json has %d cases, want 33 (a case was added or removed: check this test)", len(vectors.Cases))
	}
	for _, tc := range vectors.Cases {
		runVector(t, "expiry_instants.json", tc.Name, func(t *testing.T) {
			input := tc.Input.(*RawObject)
			expected := tc.Expected.(*RawObject)
			day, err := time.Parse(time.DateOnly, vectorText(input, "date"))
			if err != nil {
				t.Fatal(err)
			}
			date := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, IST)
			exchange := vectorText(input, "exchange")
			override := vectorExpiryClock(t, input)
			switch vectorText(input, "function") {
			case "expiry_instant":
				got, err := expiryInstant(exchange, date, override)
				if vectorText(expected, "error") != "" {
					if err == nil {
						t.Fatalf("expiryInstant = %v, want an error", got)
					}
					return
				}
				if err != nil {
					t.Fatalf("expiryInstant: %v", err)
				}
				if text := got.Format(time.RFC3339); text != vectorText(expected, "instant") {
					t.Fatalf("expiryInstant = %s, want %s", text, vectorText(expected, "instant"))
				}
			case "option_has_expired":
				now := vectorInstant(t, vectorText(input, "now"))
				got, err := optionHasExpired(exchange, date, override, now)
				if err != nil {
					t.Fatalf("optionHasExpired: %v", err)
				}
				want, _ := expected.Get("expired")
				if got != (want == true) {
					t.Fatalf("optionHasExpired = %v, want %v", got, want)
				}
			default:
				t.Fatalf("function %q", vectorText(input, "function"))
			}
		})
	}
}
