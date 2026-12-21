package tradesmart

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// The App Key and Secret key saved per client id by the login command (contract section 6.7), shared with the
// other SDKs' login commands: credentials.json in the folder of the token file, holding
// {"version": 1, "clients": {"<client id>": {"app_key": "...", "secret_key": "..."}}}. An entry may hold one
// key only; client ids match ignoring case. The file is read and written like the token file
// (readPrivateFile, writePrivateFile: folder 0700 and file 0600 under Posix rules, atomic replace, a file of
// another user or open to group or others refused; on a Windows host an owner-only access list). The text
// written has the layout of Python's json.dumps(..., indent=2) (with app_key always before secret_key in an
// entry), so the SDKs read and rewrite one another's files; fields this format does not know are dropped on
// a rewrite, as Python does.
//
// Not encrypted: whoever can read the file can read the keys. No locking: two saves at the same moment may
// lose one entry (the last write wins). Nothing here logs; errors name the file, never its contents, and
// savedKeys never shows a key.

const (
	// keyFileName is the saved-keys file's name, beside the token file.
	keyFileName = "credentials.json"
	// keyFileOtherEnvironment is the name ending of another environment's saved keys (<env>-credentials.json).
	keyFileOtherEnvironment = "-" + keyFileName
	// sandboxKeyFileName is the sandbox's saved-keys file, never credentials.json.
	sandboxKeyFileName = "sandbox" + keyFileOtherEnvironment
	// maxLinkHops bounds the symbolic links followed to find the file a link names.
	maxLinkHops = 40
)

// savedKeys are the keys saved for one client id; either may be nil (not saved). Formatting shows "***"
// for a saved key, never the key.
type savedKeys struct {
	AppKey    *string
	SecretKey *Secret
}

// String returns the keys with each saved one shown as "***".
func (k savedKeys) String() string {
	shown := func(saved bool) string {
		if saved {
			return redactMask
		}
		return "<nil>"
	}
	return "savedKeys{AppKey: " + shown(k.AppKey != nil) + ", SecretKey: " + shown(k.SecretKey != nil) + "}"
}

// Format writes String for every verb and flag (%#v included).
func (k savedKeys) Format(f fmt.State, _ rune) { _, _ = f.Write([]byte(k.String())) }

// keyFileError is a saved-keys file that exists but cannot be used (unreadable, corrupt, foreign or
// unsafe). Its text names the file and the problem, never the file's contents.
type keyFileError struct {
	path, why string
}

func (e *keyFileError) Error() string { return e.path + ": " + e.why }

// keyEntry is one client id's saved keys, trimmed; at least one is set.
type keyEntry struct {
	id          string
	app, secret *string
}

// keyFilePath returns the saved-keys file of e in the folder of tokenFile: credentials.json in production,
// sandbox-credentials.json in the sandbox.
func keyFilePath(tokenFile string, e Environment) string {
	return filepath.Join(filepath.Dir(tokenFile), keyFileNameOf(e))
}

// keyFileEnvironment is the environment whose saved-keys file path is, by its own name (keyFilePath gives the
// sandbox's file the name sandbox-credentials.json and every other file the production name or a name the
// user chose).
func keyFileEnvironment(path string) Environment {
	if strings.EqualFold(filepath.Base(path), sandboxKeyFileName) {
		return EnvironmentSandbox
	}
	return EnvironmentProduction
}

// keyFileNameOf is the saved-keys file name of e.
func keyFileNameOf(e Environment) string {
	if e == EnvironmentSandbox {
		return sandboxKeyFileName
	}
	return keyFileName
}

// foreignKeyLink says why the saved-keys file at path, the file of environment e, is refused: it links (links
// followed) to another environment's keys (credentials.json or <env>-credentials.json other than its own
// name), which e must never read or rewrite; "" when it does not. Nothing is read.
func foreignKeyLink(path string, e Environment) string {
	name := linkedFileName(path)
	folded := strings.ToLower(name)
	if folded != keyFileNameOf(e) && (folded == keyFileName || strings.HasSuffix(folded, keyFileOtherEnvironment)) {
		return name
	}
	return ""
}

// readSavedKeys returns the keys saved for clientID (case ignored; the first match in file order); nil and
// no error when there is no file or no entry. An unusable file is a *keyFileError.
func readSavedKeys(path, clientID string, plat platform) (*savedKeys, error) {
	entries, err := loadKeyFile(path, plat)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if sameClientID(e.id, clientID) {
			keys := &savedKeys{AppKey: e.app}
			if e.secret != nil {
				secret := NewSecret(*e.secret)
				keys.SecretKey = &secret
			}
			return keys, nil
		}
	}
	return nil, nil
}

// savedClientIDs returns the client ids with saved keys, sorted by code point (Python's sorted); none when
// there is no file.
func savedClientIDs(path string, plat platform) ([]string, error) {
	entries, err := loadKeyFile(path, plat)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.id)
	}
	sort.Strings(ids) // byte order of UTF-8 is code-point order
	return ids, nil
}

// saveKeys saves the given keys for clientID; other client ids' entries and a key not given are kept. Every
// entry spelt differently (case) is merged into one under clientID's spelling, added last. Keys and the
// client id are trimmed; a blank key counts as not given, and nothing to save, a blank client id or a value
// that is not UTF-8 is an error (nothing is written). An unusable existing file is a *keyFileError and is
// never overwritten. The file is always written with this host's rules (on Windows the owner-only access
// list), whatever plat is: plat only chooses the rules the existing file is read with.
func saveKeys(path, clientID string, keys savedKeys, plat platform) error {
	var given keyEntry
	if keys.AppKey != nil {
		if app := pyStrip(*keys.AppKey); app != "" {
			given.app = &app
		}
	}
	if keys.SecretKey != nil {
		if secret := pyStrip(keys.SecretKey.Reveal()); secret != "" {
			given.secret = &secret
		}
	}
	if given.app == nil && given.secret == nil {
		return errors.New("nothing to save: give an app key and/or a secret key")
	}
	given.id = pyStrip(clientID)
	if given.id == "" {
		return errors.New("nothing to save: the client id is blank")
	}
	for _, text := range []*string{&given.id, given.app, given.secret} {
		if text != nil && !utf8.ValidString(*text) {
			return errors.New("cannot save the keys: a value is not valid UTF-8")
		}
	}
	entries, err := loadKeyFile(path, plat)
	if err != nil {
		return err
	}
	merged := keyEntry{id: given.id}
	kept := entries[:0]
	for _, e := range entries {
		if !sameClientID(e.id, given.id) {
			kept = append(kept, e)
			continue
		}
		if e.app != nil {
			merged.app = e.app
		}
		if e.secret != nil {
			merged.secret = e.secret
		}
	}
	if given.app != nil {
		merged.app = given.app
	}
	if given.secret != nil {
		merged.secret = given.secret
	}
	return writeKeyFile(path, append(kept, merged), nil)
}

// forgetKeys removes the keys of clientID (every entry matching it ignoring case); false when none were
// saved. The file is deleted when no entry is left. An unusable file is a *keyFileError and is not changed.
func forgetKeys(path, clientID string, plat platform) (bool, error) {
	entries, err := loadKeyFile(path, plat)
	if err != nil {
		return false, err
	}
	kept := make([]keyEntry, 0, len(entries))
	for _, e := range entries {
		if !sameClientID(e.id, clientID) {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(entries) {
		return false, nil
	}
	if len(kept) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		return true, nil
	}
	return true, writeKeyFile(path, kept, nil)
}

// deleteKeyFile removes the whole file, whatever it holds (a link is removed, not its target); false when
// there was none. A folder at path is an error and is not removed.
func deleteKeyFile(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if info.IsDir() {
		return false, &keyFileError{path: path, why: "the saved keys are a folder, not a file"}
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, nil
}

// ---- read ----

// loadKeyFile returns every entry in file order (none when there is no file), each with one or both keys,
// trimmed. Two ids equal once trimmed: the later entry wins at the first one's place, as in a Python dict.
func loadKeyFile(path string, plat platform) ([]keyEntry, error) {
	refuse := func(why string) error { return &keyFileError{path: path, why: why} }
	if name := linkedFileName(path); name != filepath.Base(path) {
		if other := foreignKeyLink(path, keyFileEnvironment(path)); other != "" {
			return nil, refuse("the file is a link to another environment's saved keys (" + name +
				"); remove the link (each environment keeps its own keys)")
		}
	}
	data, found, err := readPrivateFile(path, plat, func(problem string) error { return refuse("the file " + problem) })
	if err != nil || !found {
		return nil, err
	}
	tree, err := parseJSON(data)
	if err != nil {
		return nil, refuse("the saved keys are not valid JSON")
	}
	document, ok := tree.(*RawObject)
	if !ok {
		return nil, refuse("the file is not a saved-keys file of this SDK")
	}
	version, ok := document.Get("version")
	if !ok {
		return nil, refuse("the file is not a saved-keys file of this SDK")
	}
	if !isVersionOne(version) {
		return nil, refuse("the saved keys use a format this version of the SDK does not know")
	}
	unexpected := refuse("the saved keys are not in the expected format")
	clientsValue, _ := document.Get("clients")
	clients, ok := clientsValue.(*RawObject)
	if !ok {
		return nil, unexpected
	}
	entries := make([]keyEntry, 0, clients.Len())
	index := map[string]int{}
	for _, rawID := range clients.Keys() {
		value, _ := clients.Get(rawID)
		fields, ok := value.(*RawObject)
		id := pyStrip(rawID)
		if id == "" || !ok {
			return nil, unexpected
		}
		e := keyEntry{id: id}
		for name, target := range map[string]**string{"app_key": &e.app, "secret_key": &e.secret} {
			field, _ := fields.Get(name)
			if field == nil {
				continue
			}
			text, ok := field.(string)
			if text = pyStrip(text); !ok || text == "" {
				return nil, unexpected
			}
			*target = &text
		}
		if e.app == nil && e.secret == nil {
			return nil, unexpected
		}
		if at, seen := index[id]; seen {
			entries[at] = e
		} else {
			index[id] = len(entries)
			entries = append(entries, e)
		}
	}
	return entries, nil
}

// isVersionOne reports whether a JSON value is a number equal to 1 (1, 1.0, 1e0), as Python compares it;
// a boolean or a string is not.
func isVersionOne(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	d, err := decimal.NewFromString(string(number))
	return err == nil && d.Equal(decimal.NewFromInt(1))
}

// linkedFileName returns the name of the file path finally names, following symbolic links (a dangling
// link too) as far as they go; path's own name when it is not a link.
func linkedFileName(path string) string {
	current := path
	for range maxLinkHops {
		info, err := os.Lstat(current)
		if err != nil || info.Mode()&fs.ModeSymlink == 0 {
			break
		}
		target, err := os.Readlink(current)
		if err != nil {
			break
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(current), target)
		}
		current = target
	}
	return filepath.Base(current)
}

// sameClientID reports whether two client ids are equal once trimmed, ignoring case (close to Python's
// casefold: both agree on ASCII ids, TradeSmart's).
func sameClientID(a, b string) bool {
	return foldClientID(a) == foldClientID(b)
}

func foldClientID(id string) string { return strings.ToLower(strings.ToUpper(pyStrip(id))) }

// ---- write ----

// writeKeyFile writes the entries atomically with this host's rules (see saveKeys). afterTemp is the test
// seam of writePrivateFile; nil in the SDK.
func writeKeyFile(path string, entries []keyEntry, afterTemp func(temp string) error) error {
	return writePrivateFile(path, encodeKeyFile(entries), hostPlatform(), afterTemp)
}

// encodeKeyFile returns the file in the layout of Python's json.dumps({"version": 1, "clients": ...},
// indent=2): a 2-space indent, ": " and "," separators, entries in their order, ASCII only
// (other characters escaped as \uXXXX), no trailing newline. Unlike json.dumps, which keeps the order of
// the dict it is given, an entry always lists app_key before secret_key. There is always at least one entry
// (a file left without one is deleted).
func encodeKeyFile(entries []keyEntry) []byte {
	var b strings.Builder
	b.WriteString("{\n  \"version\": 1,\n  \"clients\": {\n")
	for i, e := range entries {
		if i > 0 {
			b.WriteString(",\n")
		}
		b.WriteString("    ")
		writeASCIIJSONString(&b, e.id)
		b.WriteString(": {\n")
		first := true
		for _, field := range [...]struct {
			name  string
			value *string
		}{{"app_key", e.app}, {"secret_key", e.secret}} {
			if field.value == nil {
				continue
			}
			if !first {
				b.WriteString(",\n")
			}
			first = false
			b.WriteString("      ")
			writeASCIIJSONString(&b, field.name)
			b.WriteString(": ")
			writeASCIIJSONString(&b, *field.value)
		}
		b.WriteString("\n    }")
	}
	b.WriteString("\n  }\n}")
	return []byte(b.String())
}
