package tradesmart

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestBuildAuthorizeURL(t *testing.T) {
	cfg := DefaultConfig()
	got, err := BuildAuthorizeURL(cfg, "APPKEY-SYNTH-001")
	if err != nil {
		t.Fatal(err)
	}
	if want := cfg.AuthorizeURL + "?client_id=APPKEY-SYNTH-001"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestBuildAuthorizeURLEncodesEveryReservedCharacter(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AuthorizeURL = "http://127.0.0.1:9/authorize"
	got, err := BuildAuthorizeURL(cfg, "a b+c/d?e&f=g#h%i~j.k_l-mé:@!$'()*,;[]")
	if err != nil {
		t.Fatal(err)
	}
	want := "http://127.0.0.1:9/authorize?client_id=" +
		"a%20b%2Bc%2Fd%3Fe%26f%3Dg%23h%25i~j.k_l-m%C3%A9%3A%40%21%24%27%28%29%2A%2C%3B%5B%5D"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestBuildAuthorizeURLKeepsTheConfiguredAddress(t *testing.T) {
	cfg := DefaultConfig()
	cfg.AuthorizeURL = "http://127.0.0.1:9/authorize/"
	got, err := BuildAuthorizeURL(cfg, "k")
	if err != nil {
		t.Fatal(err)
	}
	if got != "http://127.0.0.1:9/authorize/?client_id=k" || strings.Contains(strings.TrimPrefix(got, "http://"), "//") {
		t.Errorf("got %q", got)
	}
}

func TestBuildAuthorizeURLRefusals(t *testing.T) {
	cfg := DefaultConfig()
	bad := DefaultConfig()
	bad.AuthorizeURL = "ftp://127.0.0.1/x"
	for name, tc := range map[string]struct {
		cfg    ClientConfig
		appKey string
		want   string
	}{
		"empty app key":     {cfg, "", "app_key must not be empty"},
		"invalid UTF-8":     {cfg, "k\xff", "app_key must be valid UTF-8 text"},
		"bad authorize url": {bad, "k", "authorize_url must start with http:// or https://"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := BuildAuthorizeURL(tc.cfg, tc.appKey)
			var ce *ConfigurationError
			if !errors.As(err, &ce) || err.Error() != tc.want {
				t.Fatalf("err = %v, want *ConfigurationError %q", err, tc.want)
			}
		})
	}
}

func TestComputeChecksumRefusals(t *testing.T) {
	for name, parts := range map[string][3]string{
		"empty app key":    {"", "s", "c"},
		"empty secret key": {"a", "", "c"},
		"empty code":       {"a", "s", ""},
		"invalid UTF-8":    {"a", "s\xff", "c"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ComputeChecksum(parts[0], parts[1], parts[2])
			var ce *ConfigurationError
			if !errors.As(err, &ce) || got != "" {
				t.Fatalf("ComputeChecksum = %q, %v; want *ConfigurationError", got, err)
			}
			for _, out := range []string{fmt.Sprintf("%v", err), fmt.Sprintf("%+v", err), fmt.Sprintf("%#v", err)} {
				if strings.Contains(out, "s\xff") {
					t.Errorf("the error shows the secret key: %s", out)
				}
			}
		})
	}
}
