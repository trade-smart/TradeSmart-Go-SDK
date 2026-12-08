package tradesmart

import (
	"context"
	"os/exec"
	"runtime"
)

// The browser opener of the login command: the platform's own program with the URL as one argument, never a
// shell string. The command prints the URL as well, since a server usually has no browser.

// systemBrowser returns the opener of this computer; it reports false when no browser could be started.
func systemBrowser(ctx context.Context, env environment) func(url string) bool {
	// The opener hands the URL to the browser and ends by itself: it is neither waited for nor stopped by a
	// cancellation, so no goroutine watches it.
	ctx = context.WithoutCancel(ctx)
	return func(url string) bool {
		name, args := browserCommand(runtime.GOOS, env, url)
		if name == "" {
			return false
		}
		cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: a fixed program with an argument list, never a shell
		if err := cmd.Start(); err != nil {
			return false
		}
		_ = cmd.Process.Release()
		return true
	}
}

// browserCommand returns the program and arguments that open url on goos; "" when there is no way to open
// one (a Unix system without a display).
func browserCommand(goos string, env environment, url string) (string, []string) {
	switch goos {
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		return "open", []string{url}
	}
	if !hasDisplay(env) {
		return "", nil
	}
	return "xdg-open", []string{url}
}

// hasDisplay reports whether an X11 or Wayland display is set.
func hasDisplay(env environment) bool {
	for _, name := range []string{"DISPLAY", "WAYLAND_DISPLAY"} {
		if value, ok := env.Get(name); ok && value != "" {
			return true
		}
	}
	return false
}
