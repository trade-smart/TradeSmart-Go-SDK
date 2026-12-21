package tradesmart

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The monorepo's compose file mounts the repository's parent folder and works in the module's folder;
// the public repository's compose file (repo-root/compose.yaml, placed at the public root) mounts the
// repository itself and works at its root. Everything else, services, images, commands and comments,
// is the same line for line, so the public CI's Docker gates run what the monorepo runs.
var composeAllowedDifferences = strings.NewReplacer("..:/repo", ".:/repo", "/repo/sdk-go", "/repo")

func composeLines(t *testing.T, data []byte) []string {
	t.Helper()
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}

func TestComposeFilesDifferOnlyInTheMountAndTheWorkingDirectory(t *testing.T) {
	public, err := os.ReadFile(filepath.Join("repo-root", "compose.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		t.Skip("monorepo only: the public repository has one compose file")
	}
	if err != nil {
		t.Fatal(err)
	}
	monorepo, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	want, got := composeLines(t, monorepo), composeLines(t, public)
	if len(want) != len(got) {
		t.Fatalf("compose.yaml has %d lines, repo-root/compose.yaml %d: keep them line for line equal", len(want), len(got))
	}
	changed := 0
	for i := range want {
		expected := composeAllowedDifferences.Replace(want[i])
		if expected != want[i] {
			changed++
		}
		if got[i] != expected {
			t.Errorf("line %d: repo-root/compose.yaml has %q, want %q (compose.yaml: %q)", i+1, got[i], expected, want[i])
		}
	}
	// The two allowed differences exist (three mounts and the working directory), so the files are
	// really the monorepo and the public form, not two copies of one.
	if changed != 4 {
		t.Errorf("%d lines differ by the mount or the working directory, want 4", changed)
	}
	if strings.Contains(string(public), "sdk-go") {
		t.Error("repo-root/compose.yaml names sdk-go/, which the public repository does not have")
	}
}

// composeServiceVariables returns, by service, the variable names each service's environment map lists in a
// compose file (the keys under "    environment:" of "  <service>:" in services), and, under "<top>:<name>",
// the keys of each other top-level block (the x- anchors, such as the variables passed to the live suite).
func composeServiceVariables(t *testing.T, data []byte) map[string][]string {
	t.Helper()
	byService := map[string][]string{}
	top, service, inEnvironment := "", "", false
	key := func(trimmed string) string { return strings.TrimSuffix(strings.Fields(trimmed)[0], ":") }
	for _, line := range composeLines(t, data) {
		trimmed := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			continue
		case indent == 0:
			top, service, inEnvironment = key(trimmed), "", false
		case top != "services":
			if indent == 2 {
				byService["<top>:"+top] = append(byService["<top>:"+top], key(trimmed))
			}
		case indent == 2:
			service, inEnvironment = key(trimmed), false
		case indent == 4:
			inEnvironment = trimmed == "environment:"
		case indent == 6 && inEnvironment:
			byService[service] = append(byService[service], key(trimmed))
		}
	}
	return byService
}

func TestComposeLoginServicePassesTheEnvironmentSwitchAndTheSandboxVariables(t *testing.T) {
	data, err := os.ReadFile("compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	byService := composeServiceVariables(t, data)
	login := byService["login"]
	for _, name := range []string{"TRADESMART_CLIENT_ID", "TRADESMART_APP_KEY", "TRADESMART_SECRET_KEY",
		"TRADESMART_ENVIRONMENT", "TRADESMART_SANDBOX_CLIENT_ID", "TRADESMART_SANDBOX_APP_KEY",
		"TRADESMART_SANDBOX_SECRET_KEY", "TRADESMART_SANDBOX_ACCESS_TOKEN"} {
		if !slicesContains(login, name) {
			t.Errorf("the login service does not pass %s: %v", name, login)
		}
	}
	// A token-file variable names a path inside the container: neither is passed to the login.
	for _, name := range []string{"TRADESMART_SANDBOX_TOKEN_FILE", "TRADESMART_TOKEN_FILE"} {
		if slicesContains(login, name) {
			t.Errorf("the login service passes %s", name)
		}
	}
	// Only the login sees the switch and the sandbox variables: never the live suite, the shared live
	// variables or a gate.
	for service, names := range byService {
		if service == "login" {
			continue
		}
		for _, name := range names {
			if name == "TRADESMART_ENVIRONMENT" || strings.HasPrefix(name, "TRADESMART_SANDBOX_") {
				t.Errorf("%s passes %s", service, name)
			}
		}
	}
	if len(byService["<top>:x-env"]) == 0 || len(byService["live"]) == 0 {
		t.Errorf("the compose file was not read: %v", byService)
	}
}

func slicesContains(list []string, item string) bool {
	for _, v := range list {
		if v == item {
			return true
		}
	}
	return false
}
