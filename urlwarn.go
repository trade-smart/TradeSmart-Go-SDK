package tradesmart

import (
	"context"
	"log/slog"
	"net"
	"net/url"
	"strings"
)

// The configuration accepts plain http:// and ws:// URLs (the contract allows them), but over one the
// access token, order bodies and login codes travel unencrypted. A client or stream built with such a URL
// to a host that is not loopback (the literal localhost, 127.0.0.0/8 or ::1; no name is looked up) logs one
// WARN "unencrypted connection", whose attribute url_kind names the kinds of URL concerned, never a URL.

// urlKind is one URL setting a client or stream uses and the url_kind word that names it.
type urlKind struct {
	kind  string
	value string
}

// clientURLKinds are the URL settings a client uses.
func clientURLKinds(cfg ClientConfig) []urlKind {
	return []urlKind{
		{"rest", cfg.BaseURL}, {"authorize", cfg.AuthorizeURL}, {"script_master", cfg.ScriptMasterBaseURL},
	}
}

// streamURLKinds are the URL settings a stream uses (the live option chain downloads the script master).
func streamURLKinds(cfg ClientConfig) []urlKind {
	return []urlKind{{"stream", cfg.WsURL}, {"script_master", cfg.ScriptMasterBaseURL}}
}

// warnUnencrypted logs one WARN on the named logger when any of urls is plain to a host that is not
// loopback; nothing otherwise. Built with no call context: the record belongs to the constructor.
//
//nolint:contextcheck // a constructor has no context; the WARN is not part of any call
func warnUnencrypted(log sdkLog, name string, urls []urlKind) {
	var kinds []string
	for _, u := range urls {
		if isPlainURL(u.value) && !isLoopbackURL(u.value) {
			kinds = append(kinds, u.kind)
		}
	}
	if len(kinds) == 0 {
		return
	}
	log.log(context.Background(), name, slog.LevelWarn, safe("unencrypted connection"),
		safeString("url_kind", safe(strings.Join(kinds, ","))))
}

// isPlainURL reports whether raw is an http:// or ws:// URL (the configuration has checked the scheme).
func isPlainURL(raw string) bool {
	return strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "ws://")
}

// isLoopbackURL reports whether raw's host is the literal localhost or a loopback address; a URL that does
// not parse is not loopback.
func isLoopbackURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
