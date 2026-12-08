package tradesmart

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// unsendableToken is the error text of a token that cannot be sent in a header (contract section 6.3).
const unsendableToken = "access_token must contain only printable ASCII characters (no spaces, line breaks or other " +
	"control characters); check how the token was copied or read"

// AccessToken is an access token with its issue time and its expiry, the first 06:00 IST strictly after
// the issue time (contract section 6.3). Formatting it (String, every fmt verb, slog) never shows the token.
// The zero AccessToken holds no token.
type AccessToken struct {
	token     Secret
	issuedAt  time.Time
	expiresAt time.Time
	// session holds the other fields of a GenAcsTok answer; nil for a token made any other way.
	session *sessionFields
}

// sessionFields are the fields of a GenAcsTok answer besides the access token (models.json AccessToken).
type sessionFields struct {
	susertoken, refreshToken            Secret
	expiresIn, userID, accountID, uname *string
	raw                                 *RawObject
}

// NewAccessToken returns the token issued at issuedAt, expiring at the first 06:00 IST strictly after it.
// The token is stripped of surrounding whitespace (the line break of a token read from a file) and must
// then be non-empty and consist of visible ASCII only (U+0021 to U+007E), so it can always be sent in a
// header; otherwise, or for a zero issuedAt, the error is a *ConfigurationError that never shows the token.
func NewAccessToken(token string, issuedAt time.Time) (AccessToken, error) {
	text, err := checkTokenText(token)
	if err != nil {
		return AccessToken{}, err
	}
	if issuedAt.IsZero() {
		return AccessToken{}, newConfigurationError("issued_at must be set")
	}
	return accessTokenUntil(NewSecret(text), issuedAt, nextExpiry(issuedAt)), nil
}

// accessTokenUntil returns a token with the given issue and expiry instants, unchecked (the saved login,
// whose expiry is the stored one capped at the 06:00 IST rule).
func accessTokenUntil(token Secret, issuedAt, expiresAt time.Time) AccessToken {
	return AccessToken{token: token, issuedAt: issuedAt, expiresAt: expiresAt.In(IST)}
}

// checkTokenText returns token stripped of surrounding whitespace, or a *ConfigurationError when it is then
// empty or holds anything but visible ASCII. The error never shows the token.
func checkTokenText(token string) (string, error) {
	text := pyStrip(token)
	if text == "" {
		return "", newConfigurationError("access_token must not be empty")
	}
	if !isSendableToken(text) {
		return "", newConfigurationError(unsendableToken)
	}
	return text, nil
}

// isSendableToken reports whether every byte of token is visible ASCII (U+0021 to U+007E).
func isSendableToken(token string) bool {
	for i := 0; i < len(token); i++ {
		if token[i] < '!' || token[i] > '~' {
			return false
		}
	}
	return true
}

// nextExpiry returns the first 06:00 IST strictly after issuedAt, in IST.
func nextExpiry(issuedAt time.Time) time.Time {
	local := issuedAt.In(IST)
	expiry := time.Date(local.Year(), local.Month(), local.Day(), 6, 0, 0, 0, IST)
	if !expiry.After(local) {
		expiry = expiry.AddDate(0, 0, 1)
	}
	return expiry
}

// Value returns the token.
func (t AccessToken) Value() Secret { return t.token }

// IssuedAt returns when the token was issued.
func (t AccessToken) IssuedAt() time.Time { return t.issuedAt }

// ExpiresAt returns when the token expires, in IST.
func (t AccessToken) ExpiresAt() time.Time { return t.expiresAt }

// IsExpired reports whether the token has expired at now: now >= ExpiresAt, so a token is already expired
// at the exact instant of its expiry.
func (t AccessToken) IsExpired(now time.Time) bool { return !now.Before(t.expiresAt) }

// String shows the issue and expiry times; the token is shown as ***.
func (t AccessToken) String() string {
	return "AccessToken(issued_at=" + tokenTimeText(t.issuedAt) + ", expires_at=" + tokenTimeText(t.expiresAt) +
		", access_token=" + redactMask + ")"
}

// GoString is String, so %#v never shows the token either.
func (t AccessToken) GoString() string { return t.String() }

// Format writes String for every verb.
func (t AccessToken) Format(f fmt.State, _ rune) {
	_, _ = f.Write([]byte(t.String()))
}

// LogValue logs the issue and expiry times only.
func (t AccessToken) LogValue() slog.Value {
	return slog.GroupValue(slog.String("issued_at", tokenTimeText(t.issuedAt)),
		slog.String("expires_at", tokenTimeText(t.expiresAt)), slog.String("access_token", redactMask))
}

// Susertoken returns the session's susertoken (GenerateSession only; the zero Secret otherwise).
func (t AccessToken) Susertoken() Secret {
	if t.session == nil {
		return Secret{}
	}
	return t.session.susertoken
}

// RefreshToken returns the session's refresh token (GenerateSession only; the zero Secret otherwise). The
// API has no refresh endpoint.
func (t AccessToken) RefreshToken() Secret {
	if t.session == nil {
		return Secret{}
	}
	return t.session.refreshToken
}

// ExpiresIn returns the answer's expires_in as text, or nil. The expiry is ExpiresAt; this is informative.
func (t AccessToken) ExpiresIn() *string {
	return t.sessionText(func(s *sessionFields) *string { return s.expiresIn })
}

// UserID returns the answer's uid, or nil.
func (t AccessToken) UserID() *string {
	return t.sessionText(func(s *sessionFields) *string { return s.userID })
}

// AccountID returns the answer's actid, or nil.
func (t AccessToken) AccountID() *string {
	return t.sessionText(func(s *sessionFields) *string { return s.accountID })
}

// Uname returns the answer's uname, or nil.
func (t AccessToken) Uname() *string {
	return t.sessionText(func(s *sessionFields) *string { return s.uname })
}

// Raw returns the GenAcsTok answer with every token masked (contract section 13), or nil for a token made
// any other way.
func (t AccessToken) Raw() *RawObject {
	if t.session == nil {
		return nil
	}
	return t.session.raw
}

// sessionText returns a copy of one text field of the session, or nil.
func (t AccessToken) sessionText(field func(*sessionFields) *string) *string {
	if t.session == nil {
		return nil
	}
	if v := field(t.session); v != nil {
		text := *v
		return &text
	}
	return nil
}

// accessTokenFromResponse reads the success answer of GenAcsTok, received at issuedAt: access_token must
// be a non-blank string (susertoken and refresh_token strings when present; expires_in, uid, actid and
// uname text or numbers), else the answer is a *ResponseParseError that names the fields only. A token that
// cannot be sent in a header is a *ConfigurationError.
func accessTokenFromResponse(body any, resp rawResponse, issuedAt time.Time) (AccessToken, error) {
	obj, ok := body.(*RawObject)
	if !ok {
		return AccessToken{}, parseError(genAcsTok+": could not parse the access token (expected a JSON object)",
			string(resp.Body))
	}
	var failed []string
	secret := func(key string, required bool) Secret {
		value, present := obj.Get(key)
		text, isText := value.(string)
		switch {
		case !present || value == nil:
			if required {
				failed = append(failed, key)
			}
		case !isText || (required && pyStrip(text) == ""):
			failed = append(failed, key)
		default:
			return NewSecret(text)
		}
		return Secret{}
	}
	text := func(key string) *string {
		value, _ := obj.Get(key)
		out, err := fieldStr(value)
		if err != nil {
			failed = append(failed, key)
		}
		return out
	}
	token := secret("access_token", true)
	session := &sessionFields{
		susertoken:   secret("susertoken", false),
		refreshToken: secret("refresh_token", false),
		expiresIn:    text("expires_in"),
		userID:       text("uid"),
		accountID:    text("actid"),
		uname:        text("uname"),
		raw:          redactObject(obj),
	}
	if len(failed) > 0 {
		return AccessToken{}, parseError(genAcsTok+": could not parse the access token (fields: "+
			strings.Join(failed, ", ")+")", string(resp.Body))
	}
	value, err := checkTokenText(token.Reveal())
	if err != nil {
		return AccessToken{}, err
	}
	t := accessTokenUntil(NewSecret(value), issuedAt, nextExpiry(issuedAt))
	t.session = session
	return t, nil
}
