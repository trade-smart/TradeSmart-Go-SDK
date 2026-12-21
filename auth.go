package tradesmart

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"
)

// ComputeChecksum returns the checksum of the login (contract section 6.2): the lowercase hex SHA-256 of the
// UTF-8 bytes of appKey + secretKey + code, plain concatenation. Each part must be non-empty valid UTF-8,
// else the error is a *ConfigurationError that never shows a part.
func ComputeChecksum(appKey, secretKey, code string) (string, error) {
	if appKey == "" || secretKey == "" || code == "" {
		return "", newConfigurationError("app_key, secret_key and code must all be non-empty")
	}
	text := appKey + secretKey + code
	if !utf8.ValidString(text) {
		return "", newConfigurationError("app_key, secret_key and code must be valid UTF-8 text")
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:]), nil
}

// BuildAuthorizeURL returns the login page address the user opens in a browser (contract section 6.1):
// cfg.AuthorizeURL followed by ?client_id= and the app key, percent-encoded (every byte other than
// A-Z a-z 0-9 - . _ ~ is encoded). An empty app key, one that is not valid UTF-8, or an AuthorizeURL that is
// not an http:// or https:// address is a *ConfigurationError. The configuration's environment is resolved first
// (as a client does): in the sandbox an AuthorizeURL left at its production default becomes
// SandboxAuthorizeURL, and the production host is refused; an unknown Environment is refused.
func BuildAuthorizeURL(cfg ClientConfig, appKey string) (string, error) {
	if !cfg.Environment.valid() {
		return "", newConfigurationError("environment must be 'production' or 'sandbox'")
	}
	// The environment decides the address: a sandbox config never gets the production login page.
	cfg, err := resolveConfigEnvironment(cfg, nil)
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(cfg.AuthorizeURL, "http://") && !strings.HasPrefix(cfg.AuthorizeURL, "https://") {
		return "", newConfigurationError("authorize_url must start with http:// or https://")
	}
	if appKey == "" {
		return "", newConfigurationError("app_key must not be empty")
	}
	if !utf8.ValidString(appKey) {
		return "", newConfigurationError("app_key must be valid UTF-8 text")
	}
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	b.WriteString(cfg.AuthorizeURL)
	b.WriteString("?client_id=")
	for i := 0; i < len(appKey); i++ {
		c := appKey[i]
		if c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&0xF])
	}
	return b.String(), nil
}
