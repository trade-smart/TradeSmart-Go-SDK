package tradesmart

import (
	"context"
	"strings"
	"testing"
)

// A production client and a sandbox client in one process do not mix: each request goes to its own
// host, with its own token, and each client reports its own environment.
func TestProductionAndSandboxClientsSideBySide(t *testing.T) {
	reply := okReply(fixture(t, "user_details_success.json"))
	productionTransport := newMemTransport(reply)
	sandboxTransport := newMemTransport(reply)
	productionCfg := memClientConfig()
	sandboxCfg := memClientConfig()
	sandboxCfg.Environment = EnvironmentSandbox

	production, err := newWithDeps("PRODID1",
		&Options{AccessToken: NewSecret("production-token-1"), Config: &productionCfg},
		productionTransport, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = production.Close() })
	sandbox, err := newWithDeps("SANDID1",
		&Options{AccessToken: NewSecret("sandbox-token-1"), Config: &sandboxCfg},
		sandboxTransport, testEnv(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sandbox.Close() })

	ctx := context.Background()
	if _, err := production.Profile(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sandbox.Profile(ctx); err != nil {
		t.Fatal(err)
	}

	if production.Environment() != EnvironmentProduction || sandbox.Environment() != EnvironmentSandbox {
		t.Fatalf("environments = %v and %v", production.Environment(), sandbox.Environment())
	}
	seenByProduction, seenBySandbox := productionTransport.sent(), sandboxTransport.sent()
	if len(seenByProduction) != 1 || len(seenBySandbox) != 1 {
		t.Fatalf("requests = %d and %d, want 1 and 1", len(seenByProduction), len(seenBySandbox))
	}
	if !strings.HasPrefix(seenByProduction[0].URL, DefaultConfig().BaseURL) ||
		strings.HasPrefix(seenByProduction[0].URL, SandboxBaseURL) {
		t.Errorf("production request went to %q", seenByProduction[0].URL)
	}
	if !strings.HasPrefix(seenBySandbox[0].URL, SandboxBaseURL) {
		t.Errorf("sandbox request went to %q", seenBySandbox[0].URL)
	}
	if got := seenByProduction[0].Header.Get("Authorization"); got != "Bearer production-token-1" {
		t.Errorf("production Authorization is not its own token")
	}
	if got := seenBySandbox[0].Header.Get("Authorization"); got != "Bearer sandbox-token-1" {
		t.Errorf("sandbox Authorization is not its own token")
	}
}
