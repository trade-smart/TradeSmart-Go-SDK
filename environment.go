package tradesmart

import (
	"os"
	"runtime"
)

// platform is the operating-system family whose file rules apply (contract section 6.5). It is injected
// wherever a location is computed or a permission is checked, so the Windows rules are tested on any host.
type platform int

const (
	// platformPosix: $XDG_CONFIG_HOME and $HOME, owner-only modes (0600 files, 0700 folders).
	platformPosix platform = iota
	// platformWindows: %APPDATA% and %USERPROFILE%, an owner-only access list instead of modes.
	platformWindows
)

// windowsRules reports whether the Windows rules apply (paths and variable names ignoring letter case, the
// Windows shells' quoting).
func (p platform) windowsRules() bool { return p == platformWindows }

// hostPlatform is the platform of the computer the SDK runs on.
func hostPlatform() platform {
	if runtime.GOOS == "windows" {
		return platformWindows
	}
	return platformPosix
}

// environment is the process environment as the SDK sees it: variables, the home folder, the platform and
// the current folder. The real one is processEnvironment; tests inject their own (an empty temp folder), so
// a test never reads or writes the saved login of the machine.
type environment interface {
	// Get returns the variable as set (not trimmed) and whether it is set.
	Get(name string) (string, bool)
	// HomeDir returns the home folder (USERPROFILE on Windows, HOME elsewhere), or "" when unknown.
	HomeDir() string
	// Platform returns whose file rules apply.
	Platform() platform
	// Cwd returns the current folder (absolute), or "" when unknown.
	Cwd() string
}

// processEnvironment is the environment of this process.
type processEnvironment struct{}

// Get returns the process's variable (on Windows the name is matched ignoring letter case).
func (processEnvironment) Get(name string) (string, bool) { return os.LookupEnv(name) }

// HomeDir returns the user's home folder, or "" when it is unknown.
func (processEnvironment) HomeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// Platform returns the host's platform.
func (processEnvironment) Platform() platform { return hostPlatform() }

// Cwd returns the current folder, or "" when it cannot be found.
func (processEnvironment) Cwd() string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return cwd
}

// envValue returns the variable name stripped of surrounding whitespace; a value that is then empty counts
// as unset (contract section 6.4).
func envValue(env environment, name string) (string, bool) {
	raw, ok := env.Get(name)
	if !ok {
		return "", false
	}
	value := pyStrip(raw)
	return value, value != ""
}
