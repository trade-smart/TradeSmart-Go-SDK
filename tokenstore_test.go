package tradesmart

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ---- location ----

func TestTokenPathFromTheVariable(t *testing.T) {
	env := testEnv(t)
	for name, tc := range map[string]struct {
		value string
		want  string
	}{
		"absolute":            {filepath.Join(env.dir, "a", "tok.json"), filepath.Join(env.dir, "a", "tok.json")},
		"stripped":            {" \t" + filepath.Join(env.dir, "tok.json") + "\n", filepath.Join(env.dir, "tok.json")},
		"home":                {"~/tok.json", filepath.Join(env.home, "tok.json")},
		"home alone":          {"~", env.home},
		"relative":            {filepath.Join("sub", "tok.json"), filepath.Join(env.cwd, "sub", "tok.json")},
		"relative with dots":  {filepath.Join("sub", "..", "tok.json"), filepath.Join(env.cwd, "tok.json")},
		"tilde in the middle": {filepath.Join("a~", "tok.json"), filepath.Join(env.cwd, "a~", "tok.json")},
	} {
		t.Run(name, func(t *testing.T) {
			env.vars["TRADESMART_TOKEN_FILE"] = tc.value
			got, err := resolveTokenPath(env, EnvironmentProduction)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTokenPathPosixDefaults(t *testing.T) {
	env := testEnv(t)
	env.plat = platformPosix
	delete(env.vars, "TRADESMART_TOKEN_FILE")
	got, err := resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(env.home, ".config", "tradesmart", "token.json"); got != want {
		t.Errorf("XDG_CONFIG_HOME: got %q, want %q", got, want)
	}
	env.vars["XDG_CONFIG_HOME"] = filepath.Join(env.dir, "xdg")
	env.vars["TRADESMART_TOKEN_FILE"] = "  "
	got, err = resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(env.dir, "xdg", "tradesmart", "token.json"); got != want {
		t.Errorf("blank override: got %q, want %q", got, want)
	}
	delete(env.vars, "XDG_CONFIG_HOME")
	got, err = resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(env.home, ".config", "tradesmart", "token.json"); got != want {
		t.Errorf("fallback: got %q, want %q", got, want)
	}
}

func TestTokenPathWindowsDefaults(t *testing.T) {
	env := testEnv(t)
	env.plat = platformWindows
	delete(env.vars, "TRADESMART_TOKEN_FILE")
	got, err := resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(env.dir, "appdata", "tradesmart", "token.json"); got != want {
		t.Errorf("APPDATA: got %q, want %q", got, want)
	}
	delete(env.vars, "APPDATA")
	got, err = resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	// <home>\AppData\Roaming\tradesmart\token.json, with this host's separator.
	if want := filepath.Join(env.home, "AppData", "Roaming", "tradesmart", "token.json"); got != want {
		t.Errorf("APPDATA unset: got %q, want %q", got, want)
	}
	env.vars["TRADESMART_TOKEN_FILE"] = `~\sub\tok.json`
	got, err = resolveTokenPath(env, EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(env.home, "sub", "tok.json"); got != want {
		t.Errorf("backslashes: got %q, want %q", got, want)
	}
}

func TestTokenPathNeedsTheHomeFolder(t *testing.T) {
	for _, tc := range []struct {
		plat     platform
		value    string
		variable string
	}{{platformPosix, "", "HOME"}, {platformWindows, "", "USERPROFILE"}, {platformPosix, "~/tok.json", "HOME"}} {
		env := testEnv(t)
		env.plat = tc.plat
		env.home = " "
		delete(env.vars, "XDG_CONFIG_HOME")
		delete(env.vars, "APPDATA")
		env.vars["TRADESMART_TOKEN_FILE"] = tc.value
		_, err := resolveTokenPath(env, EnvironmentProduction)
		var ce *ConfigurationError
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), tc.variable+" is not set") {
			t.Errorf("%v %q: err = %v, want *ConfigurationError naming %s", tc.plat, tc.value, err, tc.variable)
		}
	}
}

func TestTokenPathRefusesANulCharacter(t *testing.T) {
	env := testEnv(t)
	env.vars["TRADESMART_TOKEN_FILE"] = "tok\x00secret-part.json"
	_, err := resolveTokenPath(env, EnvironmentProduction)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), "secret-part") {
		t.Fatalf("err = %#v, want *ConfigurationError without the value", err)
	}
}

func TestTokenPathRelativeNeedsTheCurrentFolder(t *testing.T) {
	env := testEnv(t)
	env.cwd = ""
	env.vars["TRADESMART_TOKEN_FILE"] = "tok.json"
	_, err := resolveTokenPath(env, EnvironmentProduction)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "cannot find the current folder") {
		t.Fatalf("err = %v", err)
	}
}

// ---- read ----

func saveLogin(t *testing.T, path, token string) storedLogin {
	t.Helper()
	issued := time.Now().Add(-time.Minute).Truncate(time.Second).In(IST)
	login := storedLogin{ClientID: syntheticClientID, AccessToken: NewSecret(token), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(path, login, hostPlatform(), EnvironmentProduction); err != nil {
		t.Fatal(err)
	}
	return login
}

func TestReadTokenFileMissing(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{filepath.Join(dir, "token.json"), filepath.Join(dir, "no", "such", "token.json")} {
		login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
		if login != nil || err != nil {
			t.Errorf("%s: %+v, %v; want nil, nil", path, login, err)
		}
	}
}

func TestReadTokenFileRefusesGroupOrOtherAccess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not enforced on Windows")
	}
	path := filepath.Join(t.TempDir(), "token.json")
	saveLogin(t, path, tokenValue)
	if err := os.Chmod(path, 0o644); err != nil { //nolint:gosec // the unsafe mode under test
		t.Fatal(err)
	}
	login, err := readTokenFile(path, time.Now(), platformPosix, EnvironmentProduction)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || login != nil || !strings.Contains(err.Error(), "unsafe permissions") {
		t.Fatalf("readTokenFile = %+v, %v; want the unsafe-permissions error", login, err)
	}
	// Under Windows rules the mode bits are not checked.
	if login, err := readTokenFile(path, time.Now(), platformWindows, EnvironmentProduction); err != nil || login == nil {
		t.Errorf("Windows rules: %+v, %v", login, err)
	}
}

func TestReadTokenFileTrimsTheToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	writeRawTokenFile(t, path, map[string]any{"client_id": " " + syntheticClientID + "\n", "access_token": tokenValue + "\r\n",
		"issued_at": time.Now().In(IST).Format(time.RFC3339), "expires_at": "2099-01-01T06:00:00+05:30"})
	login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if login.AccessToken.Reveal() != tokenValue || login.ClientID != syntheticClientID {
		t.Errorf("login = %q %q", login.ClientID, login.AccessToken.Reveal())
	}
}

func TestReadTokenFileRefusesAnUnsendableToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	for _, token := range []string{"synthetic-tökén-0001", "synthetic token-0001", "synthetic\ttoken-0001"} {
		writeRawTokenFile(t, path, map[string]any{"client_id": syntheticClientID, "access_token": token,
			"issued_at": time.Now().In(IST).Format(time.RFC3339), "expires_at": "2099-01-01T06:00:00+05:30"})
		login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
		var ce *ConfigurationError
		if !errors.As(err, &ce) || login != nil {
			t.Fatalf("%q: readTokenFile = %+v, %v; want *ConfigurationError", token, login, err)
		}
		if out := fmt.Sprintf("%v %+v %#v", err, err, err); strings.Contains(out, "-0001") || !strings.Contains(out, path) {
			t.Errorf("%q: the error shows the token or misses the file: %s", token, out)
		}
	}
}

func TestReadTokenFileRefusesUnusableFiles(t *testing.T) {
	now := time.Now().In(IST).Format(time.RFC3339)
	good := func() map[string]any {
		return map[string]any{"client_id": syntheticClientID, "access_token": tokenValue, "issued_at": now,
			"expires_at": "2099-01-01T06:00:00+05:30"}
	}
	for name, tc := range map[string]struct {
		content []byte
		fields  func() map[string]any
		problem string
	}{
		"empty":            {content: []byte{}, problem: "is empty or not a regular file"},
		"not JSON":         {content: []byte("{" + tokenValue), problem: "is not valid JSON"},
		"not an object":    {content: []byte(`["` + tokenValue + `"]`), problem: "is not a JSON object"},
		"invalid UTF-8":    {content: []byte("{\"client_id\": \"\xff\"}"), problem: "cannot be read"},
		"too large":        {content: []byte(`{"x": "` + strings.Repeat("a", 70000) + `"}`), problem: "is too large"},
		"no client id":     {fields: func() map[string]any { f := good(); delete(f, "client_id"); return f }, problem: "has no usable 'client_id'"},
		"blank client id":  {fields: func() map[string]any { f := good(); f["client_id"] = " "; return f }, problem: "has no usable 'client_id'"},
		"numeric token":    {fields: func() map[string]any { f := good(); f["access_token"] = 12; return f }, problem: "has no usable 'access_token'"},
		"no expiry":        {fields: func() map[string]any { f := good(); delete(f, "expires_at"); return f }, problem: "has no usable 'expires_at'"},
		"month 13":         {fields: func() map[string]any { f := good(); f["expires_at"] = "2099-13-01T06:00:00+05:30"; return f }, problem: "has an invalid 'expires_at'"},
		"30 February":      {fields: func() map[string]any { f := good(); f["expires_at"] = "2099-02-30T06:00:00+05:30"; return f }, problem: "has an invalid 'expires_at'"},
		"hour 24":          {fields: func() map[string]any { f := good(); f["expires_at"] = "2099-01-01T24:00:00+05:30"; return f }, problem: "has an invalid 'expires_at'"},
		"offset of 24h":    {fields: func() map[string]any { f := good(); f["expires_at"] = "2099-01-01T06:00:00+24:00"; return f }, problem: "has an invalid 'expires_at'"},
		"non-ASCII digits": {fields: func() map[string]any { f := good(); f["expires_at"] = "2099-01-01T06:00:0١+05:30"; return f }, problem: "has an invalid 'expires_at'"},
		"issued in future": {fields: func() map[string]any {
			f := good()
			f["issued_at"] = time.Now().Add(6 * time.Minute).Format(time.RFC3339)
			return f
		}, problem: "has an 'issued_at' in the future"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token.json")
			if tc.fields != nil {
				writeRawTokenFile(t, path, tc.fields())
			} else if err := os.WriteFile(path, tc.content, 0o600); err != nil {
				t.Fatal(err)
			}
			login, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
			var ce *ConfigurationError
			if !errors.As(err, &ce) || login != nil {
				t.Fatalf("readTokenFile = %+v, %v; want *ConfigurationError", login, err)
			}
			if want := "the saved login at " + path + " " + tc.problem; !strings.HasPrefix(err.Error(), want) {
				t.Errorf("message = %q, want prefix %q", err.Error(), want)
			}
			if out := fmt.Sprintf("%v %+v %#v", err, err, err); strings.Contains(out, tokenValue) {
				t.Errorf("the error shows the token: %s", out)
			}
		})
	}
}

func TestReadTokenFileAcceptsAnIssueTimeWithinFiveMinutes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	now := time.Date(2026, 11, 10, 9, 0, 0, 0, IST)
	writeRawTokenFile(t, path, map[string]any{"client_id": syntheticClientID, "access_token": tokenValue,
		"issued_at": "2026-11-10T09:05:00+05:30", "expires_at": "2026-11-11T06:00:00+05:30"})
	if _, err := readTokenFile(path, now, hostPlatform(), EnvironmentProduction); err != nil {
		t.Errorf("five minutes ahead: %v", err)
	}
	if _, err := readTokenFile(path, now.Add(-time.Second), hostPlatform(), EnvironmentProduction); err == nil {
		t.Error("five minutes and a second ahead was accepted")
	}
}

func TestReadTokenFileRefusesADirectory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
	var ce *ConfigurationError
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "is empty or not a regular file") {
		t.Fatalf("err = %v", err)
	}
}

// ---- write ----

func TestWriteTokenFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "tradesmart", "token.json")
	login := saveLogin(t, path, tokenValue)
	got, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientID != login.ClientID || !got.AccessToken.Equal(login.AccessToken) || !got.IssuedAt.Equal(login.IssuedAt) ||
		!got.ExpiresAt.Equal(login.ExpiresAt) {
		t.Errorf("read %+v, wrote %+v", got, login)
	}
	if runtime.GOOS != "windows" {
		for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != want {
				t.Errorf("%s: mode %v, want %v", p, info.Mode().Perm(), want)
			}
		}
	}
	assertOnlyFiles(t, filepath.Dir(path), "token.json")
}

func TestWriteTokenFileOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	saveLogin(t, path, "synthetic-old-token")
	saveLogin(t, path, tokenValue)
	got, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if got.AccessToken.Reveal() != tokenValue {
		t.Errorf("token = %q", got.AccessToken.Reveal())
	}
	assertOnlyFiles(t, filepath.Dir(path), "token.json")
}

func TestWriteTokenFileFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	issued := time.Date(2026, 11, 10, 9, 15, 30, 999_999_999, IST)
	login := storedLogin{ClientID: "SYNTHé\"\\", AccessToken: NewSecret(tokenValue), IssuedAt: issued,
		ExpiresAt: nextExpiry(issued)}
	if err := writeTokenFile(path, login, hostPlatform(), EnvironmentProduction); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The client id's e-acute is written as a JSON escape: backslash, u00e9.
	want := `{"client_id": "SYNTH` + "\\" + `u00e9\"\\", "access_token": "` + tokenValue +
		`", "issued_at": "2026-11-10T09:15:30+05:30", "expires_at": "2026-11-11T06:00:00+05:30"}`
	if string(data) != want {
		t.Errorf("file = %s\nwant   %s", data, want)
	}
}

func TestWriteTokenFileEscapesAsPythonDoes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	clientID := "S\b\f\x01\x7f\U0001F600"
	issued := time.Date(2026, 11, 10, 9, 15, 30, 0, IST)
	login := storedLogin{ClientID: clientID, AccessToken: NewSecret(tokenValue), IssuedAt: issued, ExpiresAt: nextExpiry(issued)}
	data := encodeTokenFile(login, EnvironmentProduction)
	bs := "\\"
	want := `{"client_id": "S` + bs + "b" + bs + "f" + bs + "u0001" + bs + "u007f" + bs + "ud83d" + bs + `ude00", `
	if !strings.HasPrefix(string(data), want) {
		t.Errorf("file = %s\nwant prefix %s", data, want)
	}
	if err := writeTokenFile(path, login, hostPlatform(), EnvironmentProduction); err != nil {
		t.Fatal(err)
	}
	got, err := readTokenFile(path, issued, hostPlatform(), EnvironmentProduction)
	if err != nil {
		t.Fatal(err)
	}
	if got.ClientID != "S\b\f\x01\x7f\U0001F600" {
		t.Errorf("client id read back = %q", got.ClientID)
	}
}

func TestWriteTokenFileFailureLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token.json")
	injected := errors.New("injected failure")
	var tempSeen string
	err := writePrivateFile(path, encodeTokenFile(storedLogin{ClientID: syntheticClientID, AccessToken: NewSecret(tokenValue),
		IssuedAt: time.Now(), ExpiresAt: time.Now()}, EnvironmentProduction), hostPlatform(), func(temp string) error {
		tempSeen = temp
		info, err := os.Stat(temp)
		if err != nil {
			t.Errorf("the temp file is missing: %v", err)
		} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("temp file mode %v", info.Mode().Perm())
		}
		return injected
	})
	if !errors.Is(err, injected) {
		t.Fatalf("err = %v, want the injected failure", err)
	}
	if !regexp.MustCompile(`^\.token\.json\.[^.]+\.tmp$`).MatchString(filepath.Base(tempSeen)) ||
		filepath.Dir(tempSeen) != dir {
		t.Errorf("temp file %q is not .token.json.<random>.tmp beside the file", tempSeen)
	}
	assertOnlyFiles(t, dir)
}

func TestWriteTokenFileFailureKeepsTheOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.json")
	saveLogin(t, path, "synthetic-old-token")
	err := writePrivateFile(path, []byte("{}"), hostPlatform(), func(string) error { return errors.New("injected") })
	if err == nil {
		t.Fatal("the injected failure was lost")
	}
	got, err := readTokenFile(path, time.Now(), hostPlatform(), EnvironmentProduction)
	if err != nil || got.AccessToken.Reveal() != "synthetic-old-token" {
		t.Fatalf("old file: %+v, %v", got, err)
	}
	assertOnlyFiles(t, filepath.Dir(path), "token.json")
}

func TestWriteTokenFileRenameFailureRemovesTheTempFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "token.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeTokenFile(path, storedLogin{ClientID: syntheticClientID, AccessToken: NewSecret(tokenValue),
		IssuedAt: time.Now(), ExpiresAt: time.Now()}, hostPlatform(), EnvironmentProduction); err == nil {
		t.Fatal("a rename over a folder succeeded")
	} else if strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), tokenValue) {
		t.Errorf("the error shows the token: %v", err)
	}
	assertOnlyFiles(t, dir, "token.json")
}

// assertOnlyFiles fails unless dir holds exactly the named entries.
func assertOnlyFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if strings.Join(got, ",") != strings.Join(names, ",") {
		t.Errorf("%s holds %q, want %q", dir, got, names)
	}
}
