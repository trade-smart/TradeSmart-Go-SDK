package tradesmart

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The per-user token file shared by every TradeSmart SDK (contract sections 6.5 and 13), so a login made
// with any SDK's login command serves all of them. Location: TRADESMART_TOKEN_FILE, else
// %APPDATA%\tradesmart\token.json on Windows (fallback ~\AppData\Roaming) and
// $XDG_CONFIG_HOME/tradesmart/token.json elsewhere (fallback ~/.config). Content: a JSON object with
// client_id, access_token, issued_at and expires_at. Messages name the file, never its contents.

const (
	// tokenFileVar overrides the location of the token file.
	tokenFileVar = "TRADESMART_TOKEN_FILE"
	// maxPrivateFileBytes is the longest token file read; a real one is under 1 KiB.
	maxPrivateFileBytes = 64 * 1024
	// issueSkew is how far issued_at may lie ahead of this computer's clock.
	issueSkew = 5 * time.Minute
	// tokenTimeLayout is the written timestamp form: seconds precision, a numeric offset with a colon, never Z.
	tokenTimeLayout = "2006-01-02T15:04:05-07:00"
	// maxOffsetMinutes is the largest offset read (Python's reader accepts any offset under 24 hours).
	maxOffsetMinutes = 24*60 - 1
	// emptyOrNotRegular is the problem of an empty file or an entry that is not a regular file (a FIFO, a
	// device, a folder): such an entry is refused before it is opened, so a read never waits on a FIFO.
	emptyOrNotRegular = "is empty or not a regular file; delete it and log in again"
	// privateFileTooLarge is the problem of a file longer than maxPrivateFileBytes.
	privateFileTooLarge = "is too large (over 65536 bytes); delete it and log in again"
)

// tokenTimestamp is the only accepted timestamp form (ASCII digits only): YYYY-MM-DDTHH:MM:SS, optionally
// . and 1 to 9 fraction digits, then Z, z or +HH:MM / -HH:MM.
var tokenTimestamp = regexp.MustCompile(`^([0-9]{4})-([0-9]{2})-([0-9]{2})T([0-9]{2}):([0-9]{2}):([0-9]{2})` +
	`(?:\.([0-9]{1,9}))?(?:[Zz]|([+-])([0-9]{2}):([0-9]{2}))\z`)

// storedLogin is the content of the token file.
type storedLogin struct {
	ClientID    string
	AccessToken Secret
	IssuedAt    time.Time
	ExpiresAt   time.Time
}

// token returns the login's token, with the stored (already capped) expiry.
func (l storedLogin) token() AccessToken {
	return accessTokenUntil(l.AccessToken, l.IssuedAt, l.ExpiresAt)
}

// tokenTimeText returns t as the token file writes it, at t's own offset.
func tokenTimeText(t time.Time) string { return t.Format(tokenTimeLayout) }

// ---- location ----

// resolveTokenPath returns where the token file lives (absolute). TRADESMART_TOKEN_FILE is stripped (blank
// counts as unset), a leading ~ (alone or followed by a separator) is the home folder, and a relative path is
// made absolute against env.Cwd(); a symbolic link is not resolved (its own path is used). Under Windows
// rules a backslash is a separator on any host. A needed but unknown home folder, or a path holding a NUL
// character, is a *ConfigurationError naming the variable, never its value.
func resolveTokenPath(env environment, e Environment) (string, error) {
	plat := env.Platform()
	names := variablesFor(e)
	if override, ok := envValue(env, names.tokenFile); ok {
		if strings.ContainsRune(override, 0) {
			return "", newConfigurationError(names.tokenFile + " is not a valid path; set it to the token file's path")
		}
		text := localSeparators(override, plat)
		path := text
		if text == "~" || strings.HasPrefix(text, "~/") || strings.HasPrefix(text, "~"+string(filepath.Separator)) {
			home, err := homeFolder(env, names.tokenFile)
			if err != nil {
				return "", err
			}
			path = filepath.Join(home, strings.TrimPrefix(text, "~"))
		}
		return absolutePath(env, path, names.tokenFile)
	}
	return defaultTokenPath(env, e)
}

// defaultTokenPath is the per-user default token file of e (token.json or sandbox-token.json in the per-user
// folder), whatever the token file variables say. Its errors name e's token file variable.
func defaultTokenPath(env environment, e Environment) (string, error) {
	plat := env.Platform()
	names := variablesFor(e)
	variable := "XDG_CONFIG_HOME"
	if plat == platformWindows {
		variable = "APPDATA"
	}
	folder, ok := envValue(env, variable)
	if ok {
		folder = localSeparators(folder, plat)
	} else {
		home, err := homeFolder(env, names.tokenFile)
		if err != nil {
			return "", err
		}
		if plat == platformWindows {
			folder = filepath.Join(home, "AppData", "Roaming")
		} else {
			folder = filepath.Join(home, ".config")
		}
	}
	if strings.ContainsRune(folder, 0) {
		return "", newConfigurationError("the token file's folder (" + variable + " or the home folder) is not a " +
			"valid path; fix it, or set " + names.tokenFile + " to the token file's full path")
	}
	return absolutePath(env, filepath.Join(folder, "tradesmart", defaultTokenFileName(e)), names.tokenFile)
}

// homeFolder returns the home folder, or a *ConfigurationError naming its variable when it is unknown.
func homeFolder(env environment, tokenFileName string) (string, error) {
	home := pyStrip(env.HomeDir())
	if home == "" || strings.ContainsRune(home, 0) {
		variable := "HOME"
		if env.Platform() == platformWindows {
			variable = "USERPROFILE"
		}
		return "", newConfigurationError("cannot find the home folder: " + variable + " is not set; set it, or set " +
			tokenFileName + " to the token file's path")
	}
	return localSeparators(home, env.Platform()), nil
}

// localSeparators returns a Windows path with this host's separator, so the Windows rules also run (in
// tests) on a host whose separator is /. It changes nothing on Windows itself or under Posix rules.
func localSeparators(text string, plat platform) string {
	if plat == platformWindows && filepath.Separator != '\\' {
		return strings.ReplaceAll(text, `\`, string(filepath.Separator))
	}
	return text
}

// absolutePath returns path made absolute against env.Cwd() and cleaned (lexically: links are not resolved).
// Its error names variable, the token file variable of the environment the path is for.
func absolutePath(env environment, path, variable string) (string, error) {
	if absolute, ok := absoluteAgainst(env, path); ok {
		return absolute, nil
	}
	return "", newConfigurationError("cannot find the current folder to complete the token file's relative " +
		"path; set " + variable + " to the token file's full path")
}

// absoluteAgainst returns path made absolute against env.Cwd() and cleaned (lexically: links are not
// resolved); false when path is relative and the current folder is unknown.
func absoluteAgainst(env environment, path string) (string, bool) {
	if filepath.IsAbs(path) {
		return filepath.Clean(path), true
	}
	cwd := env.Cwd()
	if cwd == "" {
		return "", false
	}
	if runtime.GOOS == "windows" && filepath.VolumeName(path) == "" &&
		(strings.HasPrefix(path, `\`) || strings.HasPrefix(path, "/")) {
		// Rooted without a drive: the current folder's drive.
		return filepath.Clean(filepath.VolumeName(cwd) + path), true
	}
	return filepath.Join(cwd, path), true
}

// ---- read ----

// readTokenFile reads the saved login at path; nil and no error when there is no file (or no folder). Every
// field must be a non-blank string (trimmed); the timestamps must match the accepted form exactly; an
// issued_at more than 5 minutes after now refuses the file, and expires_at is capped at the first 06:00 IST
// after issued_at, so an edited file cannot extend the token's validity. A token that cannot be sent in a
// header (anything but visible ASCII) refuses the file too. Under Posix rules (on a Unix host) a file owned
// by another user or with any group or other permission bit is refused. Every refusal is a
// *ConfigurationError naming the file and the problem, never its contents.
func readTokenFile(path string, now time.Time, plat platform, e Environment) (*storedLogin, error) {
	refuse := func(problem string) error { return newConfigurationError("the saved login at " + path + " " + problem) }
	data, found, err := readPrivateFile(path, plat, refuse)
	if err != nil || !found {
		return nil, err
	}
	tree, err := parseJSON(data)
	if err != nil {
		return nil, refuse("is not valid JSON")
	}
	obj, ok := tree.(*RawObject)
	if !ok {
		return nil, refuse("is not a JSON object")
	}
	// The file's environment is checked first (before the other fields, timestamps and expiry), so a login of
	// the other environment is named as such and its content is never judged or shown.
	held, ok := fileEnvironmentOf(obj)
	if !ok {
		return nil, refuse("has an invalid 'environment'")
	}
	if held != e.orProduction() {
		return nil, refuse("is for " + describeEnvironment(held) + otherEnvironmentLogin(e))
	}
	field := func(key string) (string, error) {
		value, _ := obj.Get(key)
		text, ok := value.(string)
		if text = pyStrip(text); !ok || text == "" {
			return "", refuse("has no usable '" + key + "'")
		}
		return text, nil
	}
	timestamp := func(key string) (time.Time, error) {
		text, err := field(key)
		if err != nil {
			return time.Time{}, err
		}
		t, ok := parseTokenTime(text)
		if !ok {
			return time.Time{}, refuse("has an invalid '" + key + "'")
		}
		return t, nil
	}
	issuedAt, err := timestamp("issued_at")
	if err != nil {
		return nil, err
	}
	if issuedAt.After(now.Add(issueSkew)) {
		// Otherwise the 06:00 IST cap below, anchored on issued_at, would not bound anything.
		return nil, refuse("has an 'issued_at' in the future (check this computer's clock); log in again")
	}
	expiresAt, err := timestamp("expires_at")
	if err != nil {
		return nil, err
	}
	if limit := nextExpiry(issuedAt); limit.Before(expiresAt) {
		expiresAt = limit
	}
	token, err := field("access_token")
	if err != nil {
		return nil, err
	}
	if !isSendableToken(token) {
		return nil, refuse("has an 'access_token' with characters that cannot be sent (only printable ASCII is " +
			"allowed); log in again")
	}
	clientID, err := field("client_id")
	if err != nil {
		return nil, err
	}
	return &storedLogin{ClientID: clientID, AccessToken: NewSecret(token), IssuedAt: issuedAt, ExpiresAt: expiresAt}, nil
}

// readPrivateFile returns the UTF-8 content of a private file; found is false when the file or its folder
// does not exist. An entry that is empty or not a regular file, or longer than maxPrivateFileBytes, is
// refused by its path before it is opened; under Posix rules the owner and mode are checked on the opened
// file (so the check and the read see the same file) before anything is read. refuse builds the error of a
// problem.
func readPrivateFile(path string, plat platform, refuse func(problem string) error) (data []byte, found bool, err error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, refuse("cannot be read")
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, false, refuse(emptyOrNotRegular)
	}
	if info.Size() > maxPrivateFileBytes {
		return nil, false, refuse(privateFileTooLarge)
	}
	f, err := openPrivateFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, refuse("cannot be read")
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return nil, false, refuse("cannot be read")
	}
	if !opened.Mode().IsRegular() {
		return nil, false, refuse(emptyOrNotRegular)
	}
	if plat == platformPosix {
		if problem := ownerProblem(opened); problem != "" {
			return nil, false, refuse(problem)
		}
	}
	// Never more than the limit and one byte, even if the file grew after the check above.
	data, err = io.ReadAll(io.LimitReader(f, maxPrivateFileBytes+1))
	switch {
	case err != nil || !utf8.Valid(data):
		return nil, false, refuse("cannot be read")
	case len(data) > maxPrivateFileBytes:
		return nil, false, refuse(privateFileTooLarge)
	case len(data) == 0:
		return nil, false, refuse(emptyOrNotRegular)
	}
	return data, true, nil
}

// parseTokenTime reads a token-file timestamp (already trimmed) in the one accepted form; more than 6
// fraction digits are truncated to microseconds. A date or time that does not exist, or an offset of 24
// hours or more, is refused.
func parseTokenTime(text string) (time.Time, bool) {
	m := tokenTimestamp.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, false
	}
	n := func(i int) int {
		v, _ := strconv.Atoi(m[i]) // only ASCII digits match
		return v
	}
	year, month, day, hour, minute, second := n(1), n(2), n(3), n(4), n(5), n(6)
	nanos := 0
	if fraction := m[7]; fraction != "" {
		micros := (fraction + "00000")[:6]
		v, _ := strconv.Atoi(micros)
		nanos = v * 1000
	}
	zone := time.UTC
	if m[8] != "" {
		offset := n(9)*60 + n(10)
		if offset > maxOffsetMinutes {
			return time.Time{}, false
		}
		if m[8] == "-" {
			offset = -offset
		}
		zone = time.FixedZone("", offset*60)
	}
	if year < 1 || month < 1 || month > 12 || hour > 23 || minute > 59 || second > 59 {
		return time.Time{}, false
	}
	t := time.Date(year, time.Month(month), day, hour, minute, second, nanos, zone)
	if t.Day() != day || t.Month() != time.Month(month) {
		return time.Time{}, false // 30 February, day 00, ...
	}
	return t, true
}

// ---- write ----

// writeTokenFile writes the login to path atomically, owner-only (see writePrivateFile), always with this
// host's rules (on Windows the owner-only access list), whatever platform the caller names, as saveKeys does.
func writeTokenFile(path string, l storedLogin, _ platform, e Environment) error {
	return writePrivateFile(path, encodeTokenFile(l, e), hostPlatform(), nil)
}

// encodeTokenFile returns the file's JSON as Python's json.dumps writes it (", " and ": " separators, ASCII
// only, other characters escaped as \uXXXX), with the timestamps at seconds precision and their own offset.
func encodeTokenFile(l storedLogin, e Environment) []byte {
	var b strings.Builder
	b.WriteString("{")
	for i, member := range [][2]string{
		{"client_id", l.ClientID}, {"access_token", l.AccessToken.Reveal()},
		{"issued_at", tokenTimeText(l.IssuedAt)}, {"expires_at", tokenTimeText(l.ExpiresAt)},
	} {
		if i > 0 {
			b.WriteString(", ")
		}
		writeASCIIJSONString(&b, member[0])
		b.WriteString(": ")
		writeASCIIJSONString(&b, member[1])
	}
	if e == EnvironmentSandbox {
		// A sandbox login names itself, last; a production login has no environment field.
		b.WriteString(", ")
		writeASCIIJSONString(&b, "environment")
		b.WriteString(": ")
		writeASCIIJSONString(&b, string(EnvironmentSandbox))
	}
	b.WriteString("}")
	return []byte(b.String())
}

// writeASCIIJSONString writes text as a JSON string holding ASCII only, as Python's json.dumps does.
func writeASCIIJSONString(b *strings.Builder, text string) {
	b.WriteByte('"')
	for _, r := range text {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		default:
			switch {
			case r >= ' ' && r <= '~':
				b.WriteRune(r)
			case r > 0xFFFF:
				r -= 0x10000
				_, _ = fmt.Fprintf(b, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
			default:
				_, _ = fmt.Fprintf(b, `\u%04x`, r)
			}
		}
	}
	b.WriteByte('"')
}

// writePrivateFile writes a private file atomically: a missing folder is created (0700 under Posix rules),
// a temp file .<name>.<random>.tmp is created exclusively in that folder by createPrivateTemp (0600 under
// Posix rules; under Windows rules on a Windows host it is created with its owner-only access list in the
// create call itself and opened without sharing, so it never exists with the folder's access: a save that
// cannot set the list fails), written, flushed to disk and renamed over path (os.Rename replaces an
// existing file on every platform). On failure the temp file is removed and an existing file is left as it
// was.
// afterTemp is a test seam called with the temp file's path before the rename; nil in the SDK.
func writePrivateFile(path string, payload []byte, plat platform, afterTemp func(temp string) error) error {
	unixModes := plat == platformPosix && runtime.GOOS != "windows"
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if unixModes {
			if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // a folder needs its search bit; owner only
				return err
			}
		}
	}
	f, err := createPrivateTemp(dir, filepath.Base(path), plat)
	if err != nil {
		return err
	}
	temp := f.Name()
	err = writeTemp(f, payload, unixModes)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil && afterTemp != nil {
		err = afterTemp(temp)
	}
	if err == nil {
		err = os.Rename(temp, path)
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	return nil
}

// writeTemp sets mode 0600 on the open temp file under Posix rules (whatever the umask), then writes payload
// and flushes it to disk.
func writeTemp(f *os.File, payload []byte, unixModes bool) error {
	if unixModes {
		if err := f.Chmod(0o600); err != nil {
			return err
		}
	}
	if _, err := f.Write(payload); err != nil {
		return err
	}
	return f.Sync()
}

// ---- environments ----

// defaultTokenFileName is the name of the token file of e in the default folder.
func defaultTokenFileName(e Environment) string {
	if e == EnvironmentSandbox {
		return "sandbox-token.json"
	}
	return "token.json"
}

// fileEnvironmentOf reads the 'environment' field of a parsed token file: absent is production; a string is
// stripped and its ASCII letter case ignored; anything else (another value, a non-string, null) is not
// readable (ok false).
func fileEnvironmentOf(obj *RawObject) (Environment, bool) {
	value, present := obj.Get("environment")
	if !present {
		return EnvironmentProduction, true
	}
	text, isText := value.(string)
	if !isText {
		return "", false
	}
	return parseEnvironment(foldASCII(pyStrip(text)))
}

// tokenFileEnvironment is the environment the token file at path holds a login of; ok is false when the file
// is absent or unreadable, is not a JSON object, or has an environment that cannot be read (nothing is
// judged then).
// Unlike readTokenFile it applies no owner or mode check: whatever its permissions, a file that holds the other
// environment's login must not be replaced or removed (the check protects the content of a login being
// used, not a file about to be judged).
func tokenFileEnvironment(path string, _ platform) (Environment, bool) {
	data, ok := readUnchecked(path)
	if !ok {
		return "", false
	}
	tree, err := parseJSON(data)
	if err != nil {
		return "", false
	}
	obj, isObject := tree.(*RawObject)
	if !isObject {
		return "", false
	}
	return fileEnvironmentOf(obj)
}

// readUnchecked reads a regular file of at most maxPrivateFileBytes without any owner or mode check; ok is
// false when it is absent, not a regular file, too large or unreadable. Only tokenFileEnvironment uses it,
// and the content only decides which environment the file belongs to.
func readUnchecked(path string) ([]byte, bool) {
	// Judged by its path first, as readPrivateFile does: opening a FIFO would wait for a writer.
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Size() > maxPrivateFileBytes {
		return nil, false
	}
	f, err := openPrivateFile(path)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPrivateFileBytes {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPrivateFileBytes+1))
	if err != nil || len(data) > maxPrivateFileBytes {
		return nil, false
	}
	return data, true
}

// otherEnvironmentLogin ends the refusal of a saved login of the other environment: the login command of the
// client's environment e. A message ending with it names that command already, so FromEnv adds only the other
// SDKs' commands after it.
func otherEnvironmentLogin(e Environment) string { return "; log in with: " + loginCommand(e) }
