package tradesmart

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// scripts/releasecheck.sh refuses to release a version whose text is not ready: the code's Version, a dated
// CHANGELOG heading for the version and a README that no longer says "unreleased". The tag job of the release
// workflow and step 1 of the release run book run it; these tests run it on fixture trees in temp folders.

// releasedTree is a module folder ready for the release of 2.2.0.
var releasedTree = map[string]string{
	"version.go": "package tradesmart\n\n// Version is the version of this SDK.\nconst Version = \"2.2.0\"\n",
	"CHANGELOG.md": "# Changelog\n\n## [Unreleased]\n\n## [2.2.0] \u2014 2026-12-10\n\n### Added\n\n" +
		"- Everything.\n\n## [2.1.0] \u2014 2026-11-26\n",
	"README.md": "# TradeSmart SDK for Go\n\n> **Version 2.2.0. TradeSmart SDK behaviour 2.0 \u2014 full.**\n",
}

// runReleaseCheck writes files (releasedTree with changes; an empty value removes a file) to a temp folder,
// runs the script there with args and returns its exit code and combined output.
func runReleaseCheck(t *testing.T, changes map[string]string, args ...string) (int, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("releasecheck.sh is a POSIX shell script: the release's tag job and the Docker gates run it on Linux")
	}
	dir := t.TempDir()
	files := map[string]string{}
	for name, text := range releasedTree {
		files[name] = text
	}
	for name, text := range changes {
		files[name] = text
	}
	for name, text := range files {
		if text == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	script := filepath.Join(moduleRoot(t), "scripts", "releasecheck.sh")
	cmd := exec.CommandContext(t.Context(), "sh", append([]string{script}, args...)...) //nolint:gosec // the repository's own script
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0, string(out)
	case errors.As(err, &exit):
		return exit.ExitCode(), string(out)
	default:
		t.Fatalf("run releasecheck.sh: %v", err)
		return -1, ""
	}
}

func TestReleaseCheckPassesOnAReleasedTree(t *testing.T) {
	code, out := runReleaseCheck(t, nil, "2.2.0")
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, out)
	}
	if !strings.Contains(out, "release check ok: 2.2.0") {
		t.Errorf("output %q lacks the ok line", out)
	}
}

func TestReleaseCheckRefusesATreeThatIsNotReady(t *testing.T) {
	for _, tc := range []struct {
		name    string
		changes map[string]string
		args    []string
		want    []string // each must appear in the output
	}{
		{
			name: "readme says unreleased",
			changes: map[string]string{"README.md": "# TradeSmart SDK for Go\n\n" +
				"> **Version 2.2.0 (unreleased). TradeSmart SDK behaviour 2.0 \u2014 full.**\n"},
			want: []string{"README.md:3:", "unreleased"},
		},
		{
			name: "readme says Unreleased on a wrapped line",
			changes: map[string]string{"README.md": "# TradeSmart SDK for Go\n\n> **Version 2.2.0\n" +
				"> (Unreleased).**\n"},
			want: []string{"README.md:4:"},
		},
		{
			name: "changelog heading unreleased",
			changes: map[string]string{"CHANGELOG.md": "# Changelog\n\n## [2.2.0] \u2014 unreleased\n\n" +
				"### Added\n"},
			want: []string{"CHANGELOG.md:3:", "unreleased"},
		},
		{
			name:    "changelog heading without a date",
			changes: map[string]string{"CHANGELOG.md": "# Changelog\n\n## [2.2.0]\n"},
			want:    []string{"CHANGELOG.md:3:", "YYYY-MM-DD"},
		},
		{
			name:    "changelog heading for another version only",
			changes: map[string]string{"CHANGELOG.md": "# Changelog\n\n## [2.1.0] \u2014 2026-11-26\n"},
			want:    []string{"CHANGELOG.md:", "no heading"},
		},
		{
			name:    "changelog heading for a version with the same digits",
			changes: map[string]string{"CHANGELOG.md": "# Changelog\n\n## [2x2y0] \u2014 2026-11-26\n"},
			want:    []string{"CHANGELOG.md:", "no heading"},
		},
		{
			name: "code says another version",
			changes: map[string]string{"version.go": "package tradesmart\n\n// Version.\n" +
				"const Version = \"2.1.0\"\n"},
			want: []string{"version.go:4:", "2.1.0"},
		},
		{
			name:    "no version constant",
			changes: map[string]string{"version.go": "package tradesmart\n"},
			want:    []string{"version.go:"},
		},
		{
			name:    "missing readme",
			changes: map[string]string{"README.md": ""},
			want:    []string{"README.md:", "missing"},
		},
		{
			name: "argument with the v",
			args: []string{"v2.2.0"},
			want: []string{"X.Y.Z"},
		},
		{
			name: "no argument",
			args: []string{},
			want: []string{"X.Y.Z"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if args == nil {
				args = []string{"2.2.0"}
			}
			code, out := runReleaseCheck(t, tc.changes, args...)
			if code != 1 {
				t.Fatalf("exit %d, want 1:\n%s", code, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, "release check ok") {
				t.Errorf("output claims ok:\n%s", out)
			}
		})
	}
}

// TestReleaseCheckReportsEveryProblem: one run names every file that is not ready, so a release commit is fixed
// in one go.
func TestReleaseCheckReportsEveryProblem(t *testing.T) {
	code, out := runReleaseCheck(t, map[string]string{
		"version.go":   "package tradesmart\n\nconst Version = \"2.1.0\"\n",
		"CHANGELOG.md": "# Changelog\n\n## [2.2.0] \u2014 unreleased\n",
		"README.md":    "# TradeSmart SDK for Go\n\nVersion 2.2.0 (unreleased).\n",
	}, "2.2.0")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	for _, want := range []string{"version.go:3:", "CHANGELOG.md:3:", "README.md:3:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A problem quotes the file's text as it is: dash's echo would expand backslash escapes in it (\c ends the
// output there), so the script prints with printf.
func TestReleaseCheckQuotesFileTextVerbatim(t *testing.T) {
	code, out := runReleaseCheck(t, map[string]string{"README.md": "# TradeSmart SDK for Go\n\n" +
		`> Version 2.2.0 (unreleased) in C:\cache\new` + "\n"}, "2.2.0")
	if code != 1 {
		t.Fatalf("exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(out, `README.md:3: says unreleased: > Version 2.2.0 (unreleased) in C:\cache\new`) {
		t.Errorf("output %q does not quote the line verbatim", out)
	}
	if !strings.Contains(out, "release check FAILED") {
		t.Errorf("output %q lacks the summary line", out)
	}
}
