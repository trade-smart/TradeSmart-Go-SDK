package tradesmart

import (
	"crypto/subtle"
	"fmt"
	"log/slog"
)

// Secret holds a secret text, such as a secret key or an access token, so that it is never printed by
// accident: String, GoString, every fmt verb (%v, %+v, %#v, %s, ...), slog and JSON or text marshalling all
// give "***". Reveal returns the value. The zero Secret is the empty secret.
//
// The value is held behind a pointer, so even reflection-based printing of a struct that keeps a Secret in
// an unexported field (where fmt cannot call these methods) shows an address, never the text.
type Secret struct {
	value *string
}

// NewSecret returns a Secret holding v.
func NewSecret(v string) Secret {
	return Secret{value: &v}
}

// Reveal returns the secret text ("" for the zero Secret). Never log or print the result.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// Equal reports whether s and o hold the same text, comparing in constant time.
func (s Secret) Equal(o Secret) bool {
	return subtle.ConstantTimeCompare([]byte(s.Reveal()), []byte(o.Reveal())) == 1
}

// String returns "***".
func (s Secret) String() string { return redactMask }

// GoString returns "***", so %#v never shows the value.
func (s Secret) GoString() string { return redactMask }

// Format writes "***" for every verb and flag.
func (s Secret) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(redactMask))
}

// LogValue returns "***", so a Secret passed to slog is never logged.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redactMask) }

// MarshalJSON returns the JSON string "***".
func (s Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redactMask + `"`), nil }

// MarshalText returns "***".
func (s Secret) MarshalText() ([]byte, error) { return []byte(redactMask), nil }
