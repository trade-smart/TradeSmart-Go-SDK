package tradesmart

import (
	"path/filepath"
	"strings"
)

// Where a script master is saved (contract section 8.1; design section 7.10): <folder>/<EXCH>_symbols.txt,
// the folder being DestDir when given, else ClientConfig.InstrumentsDir, else the user cache folder:
// %LOCALAPPDATA%\tradesmart\Cache (fallback ~\AppData\Local\tradesmart\Cache) under Windows rules, and
// $XDG_CACHE_HOME/tradesmart (an absolute value only; fallback ~/.cache/tradesmart) under Posix rules, on
// Linux and macOS alike. These are the folders of the JavaScript, Java and .NET SDKs, so the files are
// shared. The Go runtime's user cache folder is deliberately not used: on macOS it is ~/Library/Caches. A
// leading ~ (alone or before a separator) in DestDir or InstrumentsDir is the home folder; a relative folder
// is made absolute against the current folder. Every variable comes from the injected environment, so the
// rules of either platform are tested on any host.

// cacheDirName is the SDK's folder name inside the user cache folder.
const cacheDirName = "tradesmart"

// resolveCacheFolder returns the script-master folder when no DestDir is given: cfg.InstrumentsDir (a
// leading ~ expanded), else the platform's user cache folder; always absolute. A needed but unknown home or
// current folder, or a path holding a NUL character, is a *ConfigurationError naming the variable or
// setting, never its value.
func resolveCacheFolder(env environment, cfg ClientConfig) (string, error) {
	if cfg.InstrumentsDir != "" {
		return expandedFolder(env, cfg.InstrumentsDir, "instruments_dir")
	}
	plat := env.Platform()
	var folder string
	if plat == platformWindows {
		if local, ok := envValue(env, "LOCALAPPDATA"); ok {
			folder = filepath.Join(localSeparators(local, plat), cacheDirName, "Cache")
		} else {
			home, err := cacheHome(env)
			if err != nil {
				return "", err
			}
			folder = filepath.Join(home, "AppData", "Local", cacheDirName, "Cache")
		}
	} else {
		if xdg, ok := envValue(env, "XDG_CACHE_HOME"); ok && strings.HasPrefix(xdg, "/") {
			folder = filepath.Join(xdg, cacheDirName)
		} else {
			home, err := cacheHome(env)
			if err != nil {
				return "", err
			}
			folder = filepath.Join(home, ".cache", cacheDirName)
		}
	}
	if strings.ContainsRune(folder, 0) {
		variable := "XDG_CACHE_HOME"
		if plat == platformWindows {
			variable = "LOCALAPPDATA"
		}
		return "", newConfigurationError("the script master's cache folder (" + variable + " or the home folder) " +
			"is not a valid path; fix it, or set instruments_dir")
	}
	return cacheAbsolute(env, folder)
}

// scriptMasterTarget returns the file of the exchange code: in destDir when not empty (a leading ~
// expanded), else in resolveCacheFolder's folder.
func scriptMasterTarget(env environment, cfg ClientConfig, code, destDir string) (string, error) {
	var folder string
	var err error
	if destDir != "" {
		folder, err = expandedFolder(env, destDir, "DestDir")
	} else {
		folder, err = resolveCacheFolder(env, cfg)
	}
	if err != nil {
		return "", err
	}
	return filepath.Join(folder, code+"_symbols.txt"), nil
}

// expandedFolder is folder (named setting in errors) with a leading ~ expanded, made absolute.
func expandedFolder(env environment, folder, setting string) (string, error) {
	if strings.ContainsRune(folder, 0) {
		return "", newConfigurationError(setting + " is not a valid path")
	}
	text := localSeparators(folder, env.Platform())
	if text == "~" || strings.HasPrefix(text, "~/") || strings.HasPrefix(text, "~"+string(filepath.Separator)) {
		home, err := cacheHome(env)
		if err != nil {
			return "", err
		}
		text = filepath.Join(home, strings.TrimPrefix(text, "~"))
	}
	return cacheAbsolute(env, text)
}

// cacheHome is the home folder, or a *ConfigurationError naming its variable when it is unknown.
func cacheHome(env environment) (string, error) {
	home := pyStrip(env.HomeDir())
	if home == "" || strings.ContainsRune(home, 0) {
		variable := "HOME"
		if env.Platform() == platformWindows {
			variable = "USERPROFILE"
		}
		return "", newConfigurationError("cannot find the home folder for the script master: " + variable +
			" is not set; set it, or set instruments_dir")
	}
	return localSeparators(home, env.Platform()), nil
}

// cacheAbsolute is path made absolute against the current folder.
func cacheAbsolute(env environment, path string) (string, error) {
	if absolute, ok := absoluteAgainst(env, path); ok {
		return absolute, nil
	}
	return "", newConfigurationError("cannot find the current folder to complete the script master's relative " +
		"folder; set instruments_dir to a full path")
}
