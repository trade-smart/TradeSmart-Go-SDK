package tradesmart

import (
	"testing"
	"time"
)

// TestConformanceTokenExpiry runs every case of token_expiry.json. next_expiry goes through NewAccessToken;
// its issued_at text is read with TimeText, so the naive case (a date-time without an offset) is the input
// the SDK refuses, as Go's time.Time always carries an instant. is_expired goes through IsExpired of a
// token with the case's issue and expiry instants.
func TestConformanceTokenExpiry(t *testing.T) {
	vectors := loadVectors(t, "token_expiry.json")
	if len(vectors.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vectors.Cases {
		runVector(t, "token_expiry.json", c.Name, func(t *testing.T) {
			input := mustObject(t, c.Input)
			expected := mustObject(t, c.Expected)
			function, _ := input.Get("function")
			issuedText, _ := input.Get("issued_at")
			switch function {
			case "next_expiry":
				in := TimeText(issuedText.(string))
				if wantErr, ok := expected.Get("error"); ok {
					if wantErr != "ValueError" || in.form == timeInstant {
						t.Fatalf("TimeText(%q) is an instant; want %v", issuedText, wantErr)
					}
					return
				}
				if in.form != timeInstant {
					t.Fatalf("TimeText(%q) is not an instant", issuedText)
				}
				tok, err := NewAccessToken(tokenValue, in.instant)
				if err != nil {
					t.Fatal(err)
				}
				wantText, _ := expected.Get("expires_at")
				want := mustTime(t, wantText.(string))
				if !tok.ExpiresAt().Equal(want) || tok.ExpiresAt().Format(time.RFC3339) != wantText {
					t.Errorf("expires_at = %s, want %s", tok.ExpiresAt().Format(time.RFC3339Nano), wantText)
				}
			case "is_expired":
				expiresText, _ := input.Get("expires_at")
				nowText, _ := input.Get("now")
				tok := accessTokenUntil(NewSecret(tokenValue), mustTime(t, issuedText.(string)), mustTime(t, expiresText.(string)))
				want, _ := expected.Get("expired")
				if got := tok.IsExpired(mustTime(t, nowText.(string))); got != want {
					t.Errorf("IsExpired = %v, want %v", got, want)
				}
			default:
				t.Fatalf("unknown function %v", function)
			}
		})
	}
}
