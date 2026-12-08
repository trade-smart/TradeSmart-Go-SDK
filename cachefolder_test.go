package tradesmart

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// The script-master folder: InstrumentsDir when set, else the user cache folder of the platform (never the
// Go runtime's user cache folder, which on macOS is ~/Library/Caches).
func TestResolveCacheFolder(t *testing.T) {
	cases := []struct {
		name  string
		setup func(env *fakeEnvironment, cfg *ClientConfig)
		want  func(env *fakeEnvironment) string
	}{
		{"windows LOCALAPPDATA", func(env *fakeEnvironment, _ *ClientConfig) { env.plat = platformWindows },
			func(env *fakeEnvironment) string {
				return filepath.Join(env.dir, "localappdata", "tradesmart", "Cache")
			}},
		{"windows LOCALAPPDATA with backslashes", func(env *fakeEnvironment, _ *ClientConfig) {
			env.plat = platformWindows
			env.vars["LOCALAPPDATA"] = env.dir + `\local\app`
		}, func(env *fakeEnvironment) string {
			return filepath.Join(env.dir, "local", "app", "tradesmart", "Cache")
		}},
		{"windows blank LOCALAPPDATA", func(env *fakeEnvironment, _ *ClientConfig) {
			env.plat = platformWindows
			env.vars["LOCALAPPDATA"] = "  "
		}, func(env *fakeEnvironment) string {
			return filepath.Join(env.home, "AppData", "Local", "tradesmart", "Cache")
		}},
		{"posix XDG_CACHE_HOME", func(env *fakeEnvironment, _ *ClientConfig) {
			env.plat = platformPosix
			env.vars["XDG_CACHE_HOME"] = posixAbsolute(filepath.Join(env.dir, "xdg-cache"))
		}, func(env *fakeEnvironment) string { return filepath.Join(env.dir, "xdg-cache", "tradesmart") }},
		{"posix relative XDG_CACHE_HOME is ignored", func(env *fakeEnvironment, _ *ClientConfig) {
			env.plat = platformPosix
			env.vars["XDG_CACHE_HOME"] = "relative/cache"
		}, func(env *fakeEnvironment) string { return filepath.Join(env.home, ".cache", "tradesmart") }},
		{"posix without XDG_CACHE_HOME (Linux and macOS)", func(env *fakeEnvironment, _ *ClientConfig) {
			env.plat = platformPosix
			delete(env.vars, "XDG_CACHE_HOME")
			env.home = filepath.Join(env.dir, "elsewhere")
		}, func(env *fakeEnvironment) string { return filepath.Join(env.dir, "elsewhere", ".cache", "tradesmart") }},
		{"InstrumentsDir", func(env *fakeEnvironment, cfg *ClientConfig) {
			cfg.InstrumentsDir = filepath.Join(env.dir, "masters")
		}, func(env *fakeEnvironment) string { return filepath.Join(env.dir, "masters") }},
		{"InstrumentsDir with a leading ~", func(_ *fakeEnvironment, cfg *ClientConfig) {
			cfg.InstrumentsDir = "~/masters"
		}, func(env *fakeEnvironment) string { return filepath.Join(env.home, "masters") }},
		{"InstrumentsDir ~ alone", func(_ *fakeEnvironment, cfg *ClientConfig) { cfg.InstrumentsDir = "~" },
			func(env *fakeEnvironment) string { return env.home }},
		{"InstrumentsDir ~user is not expanded", func(_ *fakeEnvironment, cfg *ClientConfig) {
			cfg.InstrumentsDir = "~other"
		}, func(env *fakeEnvironment) string { return filepath.Join(env.dir, "~other") }},
		{"relative InstrumentsDir", func(_ *fakeEnvironment, cfg *ClientConfig) { cfg.InstrumentsDir = "data/masters" },
			func(env *fakeEnvironment) string { return filepath.Join(env.dir, "data", "masters") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := testEnv(t)
			cfg := DefaultConfig()
			tc.setup(env, &cfg)
			got, err := resolveCacheFolder(env, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if want := tc.want(env); got != want {
				t.Fatalf("folder %q, want %q", got, want)
			}
		})
	}
}

func TestResolveCacheFolderErrors(t *testing.T) {
	for _, plat := range []platform{platformPosix, platformWindows} {
		env := testEnv(t)
		env.plat = plat
		delete(env.vars, "XDG_CACHE_HOME")
		delete(env.vars, "LOCALAPPDATA")
		env.home = ""
		_, err := resolveCacheFolder(env, DefaultConfig())
		var config *ConfigurationError
		variable := map[platform]string{platformPosix: "HOME", platformWindows: "USERPROFILE"}[plat]
		if !errors.As(err, &config) || !strings.Contains(err.Error(), variable+" is not set") ||
			!strings.Contains(err.Error(), "instruments_dir") {
			t.Fatalf("no home (%d): %T %v", plat, err, err)
		}
	}
	env := testEnv(t)
	env.cwd = ""
	cfg := DefaultConfig()
	cfg.InstrumentsDir = "relative"
	if _, err := resolveCacheFolder(env, cfg); err == nil || !strings.Contains(err.Error(), "instruments_dir") {
		t.Fatalf("no current folder: %v", err)
	}
	env = testEnv(t)
	env.plat = platformWindows
	env.vars["LOCALAPPDATA"] = "C:\\bad\x00path"
	_, err := resolveCacheFolder(env, DefaultConfig())
	if err == nil || strings.Contains(err.Error(), "bad") || !strings.Contains(err.Error(), "LOCALAPPDATA") {
		t.Fatalf("a NUL in the variable: %v", err)
	}
}

// The target file: DestDir first (a leading ~ expanded), else the folder of resolveCacheFolder.
func TestScriptMasterTarget(t *testing.T) {
	env := testEnv(t)
	cfg := DefaultConfig()
	got, err := scriptMasterTarget(env, cfg, "NFO", "~/x")
	if err != nil || got != filepath.Join(env.home, "x", "NFO_symbols.txt") {
		t.Fatalf("%q, %v", got, err)
	}
	got, err = scriptMasterTarget(env, cfg, "NFO", "")
	folder, _ := resolveCacheFolder(env, cfg)
	if err != nil || got != filepath.Join(folder, "NFO_symbols.txt") {
		t.Fatalf("%q, %v", got, err)
	}
	if _, err := scriptMasterTarget(env, cfg, "NFO", "a\x00b"); err == nil {
		t.Fatal("a NUL in DestDir was accepted")
	}
}

// posixAbsolute is dir as a Posix absolute path (starting with /) that names the same folder on this host:
// dir itself on Unix; on Windows dir without its drive, with forward slashes (the drive of the current
// folder, the test's temp folder, completes it). It lets the Posix rules run on any host without leaving the
// test's temp folder.
func posixAbsolute(dir string) string {
	return filepath.ToSlash(strings.TrimPrefix(dir, filepath.VolumeName(dir)))
}

func TestPosixAbsoluteNamesTheSameFolder(t *testing.T) {
	env := testEnv(t)
	dir := filepath.Join(env.dir, "x")
	text := posixAbsolute(dir)
	if !strings.HasPrefix(text, "/") {
		t.Fatalf("%q does not start with /", text)
	}
	if got, ok := absoluteAgainst(env, filepath.FromSlash(text)); !ok || got != dir {
		t.Fatalf("%q resolves to %q", text, got)
	}
}
