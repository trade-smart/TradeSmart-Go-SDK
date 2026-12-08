package tradesmart

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// warnRecords returns the decoded JSON records of buf at WARN with the message "unencrypted connection".
func warnRecords(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("record %q: %v", line, err)
		}
		if rec["level"] == "WARN" && rec["msg"] == "unencrypted connection" {
			out = append(out, rec)
		}
	}
	return out
}

// newWarnClient builds a client over an in-memory transport with cfg and a JSON logger into buf.
func newWarnClient(t *testing.T, cfg ClientConfig, buf *bytes.Buffer) {
	t.Helper()
	c, err := newWithDeps(testClientID, &Options{AccessToken: NewSecret(testToken), Config: &cfg, Logger: jsonLogger(buf)},
		newMemTransport(), testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}

// newWarnStream builds (and never starts) a stream with cfg and a JSON logger into buf.
func newWarnStream(t *testing.T, cfg ClientConfig, buf *bytes.Buffer) {
	t.Helper()
	s, err := NewStream(testClientID, testToken, &StreamOptions{Config: &cfg, Logger: jsonLogger(buf)})
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Stop(context.Background())
}

// A plain http:// or ws:// URL to a host that is not loopback: one WARN per client or stream, on
// tradesmart.transport or tradesmart.stream, naming the kinds of URL and never the URL, its query or a
// credential.
func TestPlainURLWarnsOnce(t *testing.T) {
	const markerQuery = "?marker=never-logged-marker" // neutral text that must never reach a log record
	cfg := DefaultConfig()
	cfg.BaseURL = "http://api.example.invalid/NorenWClientAPIv2" + markerQuery
	cfg.AuthorizeURL = "http://login.example.invalid/authorize" + markerQuery
	cfg.WsURL = "ws://stream.example.invalid/NorenWSAPI/" + markerQuery

	for _, tc := range []struct {
		name   string
		build  func(*testing.T, ClientConfig, *bytes.Buffer)
		logger string
		kind   string
	}{
		{"client", newWarnClient, logTransport, "rest,authorize"},
		{"stream", newWarnStream, logStream, "stream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			tc.build(t, cfg, &buf)
			recs := warnRecords(t, &buf)
			if len(recs) != 1 {
				t.Fatalf("%d warnings, want 1: %s", len(recs), buf.String())
			}
			if recs[0]["logger"] != tc.logger || recs[0]["url_kind"] != tc.kind {
				t.Fatalf("record %v, want logger %s, url_kind %s", recs[0], tc.logger, tc.kind)
			}
			for _, leak := range []string{"example.invalid", "never-logged-marker", "marker=", testToken} {
				if strings.Contains(buf.String(), leak) {
					t.Fatalf("the log holds %q: %s", leak, buf.String())
				}
			}
		})
	}

	t.Run("script master", func(t *testing.T) {
		c := DefaultConfig()
		c.ScriptMasterBaseURL = "http://files.example.invalid"
		var buf bytes.Buffer
		newWarnClient(t, c, &buf)
		if recs := warnRecords(t, &buf); len(recs) != 1 || recs[0]["url_kind"] != "script_master" {
			t.Fatalf("records %v", recs)
		}
	})
}

// https and wss, and plain URLs to a loopback host (the offline broker, local tests), log nothing.
func TestSecureURLDoesNotWarn(t *testing.T) {
	loopback := DefaultConfig()
	loopback.BaseURL = "http://127.0.0.1:8080/api"
	loopback.AuthorizeURL = "http://localhost:9000/authorize"
	loopback.ScriptMasterBaseURL = "http://[::1]:8081"
	loopback.WsURL = "ws://127.0.0.2:8082/ws"
	for name, cfg := range map[string]ClientConfig{"default": DefaultConfig(), "loopback": loopback} {
		var buf bytes.Buffer
		newWarnClient(t, cfg, &buf)
		newWarnStream(t, cfg, &buf)
		if recs := warnRecords(t, &buf); len(recs) != 0 {
			t.Fatalf("%s: warnings %v", name, recs)
		}
	}
}

func TestIsLoopbackURL(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://localhost/x":          true,
		"http://LOCALHOST:80":         true,
		"http://127.0.0.1:1":          true,
		"http://127.255.255.254":      true,
		"ws://[::1]:9/ws":             true,
		"http://localhost.example":    false,
		"http://128.0.0.1":            false,
		"http://10.0.0.1":             false,
		"http://[::2]":                false,
		"http://user@example.invalid": false,
		"http://%zz":                  false,
	} {
		if got := isLoopbackURL(raw); got != want {
			t.Errorf("isLoopbackURL(%q) = %v, want %v", raw, got, want)
		}
	}
}
