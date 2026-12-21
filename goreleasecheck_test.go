package tradesmart

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// scripts/gorelease-check.sh is the API compatibility gate of a release after the first: it runs gorelease against
// the previous release tag and fails on any incompatible change except the one every release makes, the new value
// of the exported constant Version (gorelease reports any change of a constant's value as incompatible). These
// tests give it saved gorelease reports (its optional third argument) instead of running gorelease.

const releaseModule = "github.com/trade-smart/TradeSmart-Go-SDK/v2"

// report223 is gorelease's report for 2.3.0 against v2.2.0 (the sandbox switch), as gorelease printed it.
const report223 = "# " + releaseModule + "\n" +
	"## incompatible changes\n" +
	"Version: value changed from \"2.2.0\" to \"2.3.0\"\n" +
	"## compatible changes\n" +
	"(*TradeSmart).Environment: added\n" +
	"Environment: added\n" +
	"SandboxBaseURL: added\n" +
	"\n" +
	"# " + releaseModule + "/examples/sandbox\n" +
	"## compatible changes\n" +
	"package added\n" +
	"\n" +
	"# summary\n" +
	"Cannot suggest a release version.\n" +
	"Incompatible changes were detected.\n"

// versionOnly is a report whose only change is the constant (a patch release).
const versionOnly = "# " + releaseModule + "\n" +
	"## incompatible changes\n" +
	"Version: value changed from \"2.3.0\" to \"2.3.1\"\n" +
	"\n" +
	"# summary\n" +
	"Cannot suggest a release version.\n" +
	"Incompatible changes were detected.\n"

// runGoreleaseCheck writes report to a temp file and runs the script with args and that file; it returns the exit
// code, the standard output (the report and the ok line) and the standard error (one line per problem).
func runGoreleaseCheck(t *testing.T, report string, args ...string) (int, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("gorelease-check.sh is a POSIX shell script: the release workflow and the Docker gates run it on Linux")
	}
	file := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(file, []byte(report), 0o600); err != nil {
		t.Fatalf("write report: %v", err)
	}
	script := filepath.Join(moduleRoot(t), "scripts", "gorelease-check.sh")
	cmd := exec.CommandContext(t.Context(), "sh", append(append([]string{script}, args...), file)...) //nolint:gosec // the repository's own script
	cmd.Dir = t.TempDir()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, stdout.String(), stderr.String()
	case errors.As(err, &exit):
		return exit.ExitCode(), stdout.String(), stderr.String()
	default:
		t.Fatalf("run gorelease-check.sh: %v", err)
		return -1, "", ""
	}
}

func TestGoreleaseCheckAcceptsTheVersionConstantAndAddedAPI(t *testing.T) {
	code, out, errs := runGoreleaseCheck(t, report223, "v2.2.0", "v2.3.0")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, want 0; stderr:\n%s", code, errs)
	}
	if !strings.HasSuffix(out, "gorelease check ok: v2.3.0 against v2.2.0\n") {
		t.Errorf("output %q does not end with the ok line", out)
	}
}

func TestGoreleaseCheckAcceptsAPatchThatChangesOnlyTheConstant(t *testing.T) {
	code, _, errs := runGoreleaseCheck(t, versionOnly, "v2.3.0", "v2.3.1")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, want 0; stderr:\n%s", code, errs)
	}
}

func TestGoreleaseCheckIgnoresBlankLines(t *testing.T) {
	report := strings.Replace(report223, "## compatible changes\n", "  \t\n## compatible changes\n\t\n", 1)
	code, _, errs := runGoreleaseCheck(t, report, "v2.2.0", "v2.3.0")
	if code != 0 || errs != "" {
		t.Fatalf("exit %d, want 0; stderr:\n%s", code, errs)
	}
}

func TestGoreleaseCheckRefuses(t *testing.T) {
	root := "# " + releaseModule + "\n"
	allowed := `Version: value changed from "2.2.0" to "2.3.0"`
	// patchWithAPI: a patch whose constant line is right but which adds API.
	patchWithAPI := root + "## incompatible changes\n" + `Version: value changed from "2.2.0" to "2.2.1"` + "\n" +
		"## compatible changes\nEnvironment: added\n"
	for _, tc := range []struct {
		name   string
		report string
		args   []string
		want   string // one whole line of the standard error
	}{
		{"another incompatible change", strings.Replace(report223, "## compatible changes\n",
			"Quote: removed\n## compatible changes\n", 1), []string{"v2.2.0", "v2.3.0"},
			"gorelease check: incompatible change: Quote: removed"},
		{"the constant set to another version", strings.Replace(report223, `to "2.3.0"`, `to "2.4.0"`, 1),
			[]string{"v2.2.0", "v2.3.0"}, `gorelease check: incompatible change: Version: value changed from "2.2.0" to "2.4.0"`},
		{"the constant changed from another version", strings.Replace(report223, `from "2.2.0"`, `from "2.1.0"`, 1),
			[]string{"v2.2.0", "v2.3.0"}, `gorelease check: incompatible change: Version: value changed from "2.1.0" to "2.3.0"`},
		{"a Version constant in another package", "# " + releaseModule + "/examples/sandbox\n" +
			"## incompatible changes\n" + allowed + "\n" + root + "## compatible changes\nEnvironment: added\n",
			[]string{"v2.2.0", "v2.3.0"}, "gorelease check: incompatible change: " + allowed},
		{"the constant line twice", strings.Replace(report223, allowed+"\n", allowed+"\n"+allowed+"\n", 1),
			[]string{"v2.2.0", "v2.3.0"}, "gorelease check: incompatible change: " + allowed},
		{"added API in a patch release", patchWithAPI, []string{"v2.2.0", "v2.2.1"},
			"gorelease check: the report lists added API, which needs a new minor version, not v2.2.1"},
		{"a version that is not newer", versionOnly, []string{"v2.3.1", "v2.3.1"},
			"gorelease check FAILED: v2.3.1 is not newer than v2.3.1"},
		{"a new major version", report223, []string{"v2.2.0", "v3.0.0"},
			"gorelease check FAILED: v3.0.0 is a new major version of v2.2.0 (a new module path, not this gate)"},
		{"errors in the base version", strings.Replace(report223, "## compatible changes\n",
			"## errors in base version:\nfoo.go:1: undefined: bar\n## compatible changes\n", 1),
			[]string{"v2.2.0", "v2.3.0"}, "gorelease check: unexpected section: ## errors in base version:"},
		{"a diagnostics heading", strings.Replace(report223, "# summary\n", "# diagnostics\nrequirements changed\n# summary\n", 1),
			[]string{"v2.2.0", "v2.3.0"}, "gorelease check: unexpected heading: # diagnostics"},
		{"no report for the module", "# summary\nerror loading base\n", []string{"v2.2.0", "v2.3.0"},
			"gorelease check: no report for " + releaseModule + " (gorelease could not compare the module with v2.2.0?)"},
		{"an empty report", "", []string{"v2.2.0", "v2.3.0"},
			"gorelease check: no report for " + releaseModule + " (gorelease could not compare the module with v2.2.0?)"},
		{"a base without the v", report223, []string{"2.2.0", "v2.3.0"}, `gorelease check: the base "2.2.0" is not vX.Y.Z or none`},
		{"a prerelease version", report223, []string{"v2.2.0", "v2.3.0-rc.1"}, `gorelease check: the version "v2.3.0-rc.1" is not vX.Y.Z`},
		{"a version number too long to compare", report223, []string{"v2.2.0", "v2.9999999999.0"},
			`gorelease check: the version "v2.9999999999.0" is not vX.Y.Z`},
		{"a saved report with no base", report223, []string{"none", "v2.3.0"}, "gorelease check: a saved report needs a base tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, _, errs := runGoreleaseCheck(t, tc.report, tc.args...)
			if code == 0 {
				t.Fatalf("exit 0, want a failure; stderr:\n%s", errs)
			}
			if !slices.Contains(strings.Split(errs, "\n"), tc.want) {
				t.Errorf("stderr lacks the line %q:\n%s", tc.want, errs)
			}
		})
	}
}
