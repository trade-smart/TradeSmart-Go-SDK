package tradesmart

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Synthetic values only: short enough that no scanner takes them for real keys.
const (
	testAppKey    = "synth-app-1"
	testSecretKey = "synth-sec-1" //nolint:gosec // a synthetic test value
	otherAppKey   = "synth-app-2"
	otherSecret   = "synth-sec-2" //nolint:gosec // a synthetic test value
)

func strPtr(s string) *string { return &s }

func secretPtr(s string) *Secret {
	v := NewSecret(s)
	return &v
}

// writeKeyFileBytes writes data as a private file (0600) at path.
func writeKeyFileBytes(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // a test file
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestKeyFilePathIsBesideTheTokenFile(t *testing.T) {
	token := filepath.Join("some", "folder", "token.json")
	if got, want := keyFilePath(token, EnvironmentProduction), filepath.Join("some", "folder", "credentials.json"); got != want {
		t.Errorf("keyFilePath = %q, want %q", got, want)
	}
	if keyFileName != "credentials.json" {
		t.Errorf("keyFileName = %q", keyFileName)
	}
}

func TestKeyFileMissingFileOrEntryIsNil(t *testing.T) {
	dir := t.TempDir()
	for _, path := range []string{filepath.Join(dir, keyFileName), filepath.Join(dir, "no", "such", keyFileName)} {
		keys, err := readSavedKeys(path, syntheticClientID, hostPlatform())
		if keys != nil || err != nil {
			t.Errorf("%s: %v, %v; want nil, nil", path, keys, err)
		}
		ids, err := savedClientIDs(path, hostPlatform())
		if len(ids) != 0 || err != nil {
			t.Errorf("%s: ids %q, %v", path, ids, err)
		}
	}
	path := filepath.Join(dir, keyFileName)
	if err := saveKeys(path, "OTHER9", savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	if keys, err := readSavedKeys(path, syntheticClientID, hostPlatform()); keys != nil || err != nil {
		t.Errorf("no entry: %v, %v; want nil, nil", keys, err)
	}
}

func TestKeyFileWritesThePythonFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "made", keyFileName)
	if err := saveKeys(path, " "+syntheticClientID+" ", savedKeys{AppKey: strPtr(" " + testAppKey + "\n"),
		SecretKey: secretPtr(testSecretKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	if err := saveKeys(path, "OTHER9", savedKeys{SecretKey: secretPtr("séc\U0001F600\"\\")}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	// What Python's json.dumps(..., indent=2) writes: ASCII only, lower-case escapes, no trailing newline.
	want := "{\n  \"version\": 1,\n  \"clients\": {\n" +
		"    \"" + syntheticClientID + "\": {\n      \"app_key\": \"" + testAppKey + "\",\n      \"secret_key\": \"" +
		testSecretKey + "\"\n    },\n" +
		"    \"OTHER9\": {\n      \"secret_key\": \"s\\u00e9c\\ud83d\\ude00\\\"\\\\\"\n    }\n  }\n}"
	if got := string(readBytes(t, path)); got != want {
		t.Errorf("file:\n%s\nwant:\n%s", got, want)
	}
	keys, err := readSavedKeys(path, strings.ToLower(syntheticClientID), hostPlatform())
	if err != nil || keys == nil || keys.AppKey == nil || *keys.AppKey != testAppKey || keys.SecretKey == nil ||
		keys.SecretKey.Reveal() != testSecretKey {
		t.Fatalf("read back: %v, %v", keys, err)
	}
	other, err := readSavedKeys(path, "other9", hostPlatform())
	if err != nil || other == nil || other.AppKey != nil || other.SecretKey.Reveal() != "séc\U0001F600\"\\" {
		t.Fatalf("other read back: %v, %v", other, err)
	}
	ids, err := savedClientIDs(path, hostPlatform())
	if err != nil || strings.Join(ids, ",") != "OTHER9,"+syntheticClientID {
		t.Errorf("ids = %q, %v", ids, err)
	}
}

// A file as the Python login command writes it on Windows (CRLF line ends), with an entry spelt in upper case
// and an entry holding only an app key.
func TestKeyFileReadsAndRewritesAFileOfAnotherSDK(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFileName)
	foreign := strings.ReplaceAll("{\n  \"version\": 1,\n  \"clients\": {\n"+
		"    \"ABC123\": {\n      \"app_key\": \""+testAppKey+"\",\n      \"secret_key\": \""+testSecretKey+"\"\n    },\n"+
		"    \"XYZ9\": {\n      \"app_key\": \""+otherAppKey+"\"\n    }\n  }\n}\n", "\n", "\r\n")
	writeKeyFileBytes(t, path, foreign)
	keys, err := readSavedKeys(path, "abc123", platformPosix)
	if err != nil || keys == nil || *keys.AppKey != testAppKey || keys.SecretKey.Reveal() != testSecretKey {
		t.Fatalf("readSavedKeys = %v, %v", keys, err)
	}
	if err := saveKeys(path, "abc123", savedKeys{AppKey: strPtr("synth-app-new")}, platformPosix); err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"version\": 1,\n  \"clients\": {\n" +
		"    \"XYZ9\": {\n      \"app_key\": \"" + otherAppKey + "\"\n    },\n" +
		"    \"abc123\": {\n      \"app_key\": \"synth-app-new\",\n      \"secret_key\": \"" + testSecretKey + "\"\n    }\n" +
		"  }\n}"
	if got := string(readBytes(t, path)); got != want {
		t.Errorf("rewritten:\n%s\nwant:\n%s", got, want)
	}
	ids, err := savedClientIDs(path, platformPosix)
	if err != nil || strings.Join(ids, ",") != "XYZ9,abc123" {
		t.Errorf("ids = %q, %v", ids, err)
	}
	only, err := readSavedKeys(path, "xyz9", platformPosix)
	if err != nil || only == nil || *only.AppKey != otherAppKey || only.SecretKey != nil {
		t.Errorf("app-key-only entry: %v, %v", only, err)
	}
}

func TestKeyFileFormattingHidesTheKeys(t *testing.T) {
	keys := &savedKeys{AppKey: strPtr(testAppKey), SecretKey: secretPtr(testSecretKey)}
	for _, text := range []string{
		fmt.Sprintf("%v %+v %#v %s", keys, keys, keys, keys),
		fmt.Sprintf("%v %+v %#v %s", *keys, *keys, *keys, *keys),
		fmt.Sprint([]*savedKeys{keys}), fmt.Sprintf("%+v", struct{ K savedKeys }{*keys}),
	} {
		if strings.Contains(text, testAppKey) || strings.Contains(text, testSecretKey) {
			t.Errorf("formatting shows a key: %s", text)
		}
		if !strings.Contains(text, "***") {
			t.Errorf("formatting does not show the mask: %s", text)
		}
	}
	empty := fmt.Sprintf("%v", savedKeys{})
	if strings.Contains(empty, "***") {
		t.Errorf("an empty entry shows a key: %s", empty)
	}
}

func TestKeyFileMergesAndKeepsOtherEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFileName)
	plat := hostPlatform()
	if err := saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, plat); err != nil {
		t.Fatal(err)
	}
	if err := saveKeys(path, "OTHER9", savedKeys{AppKey: strPtr(otherAppKey), SecretKey: secretPtr(otherSecret)}, plat); err != nil {
		t.Fatal(err)
	}
	// A blank key counts as not given: the saved one is kept.
	if err := saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr("  "), SecretKey: secretPtr(testSecretKey)}, plat); err != nil {
		t.Fatal(err)
	}
	keys, err := readSavedKeys(path, syntheticClientID, plat)
	if err != nil || *keys.AppKey != testAppKey || keys.SecretKey.Reveal() != testSecretKey {
		t.Fatalf("merged: %v, %v", keys, err)
	}
	other, err := readSavedKeys(path, "OTHER9", plat)
	if err != nil || *other.AppKey != otherAppKey || other.SecretKey.Reveal() != otherSecret {
		t.Fatalf("other: %v, %v", other, err)
	}
}

func TestKeyFileSaveRefusesNothingToSave(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFileName)
	for _, keys := range []savedKeys{{}, {AppKey: strPtr(" "), SecretKey: secretPtr("\t")}} {
		if err := saveKeys(path, syntheticClientID, keys, hostPlatform()); err == nil {
			t.Errorf("saveKeys(%v) saved", keys)
		}
	}
	if err := saveKeys(path, " ", savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err == nil {
		t.Error("a blank client id was saved")
	}
	if err := saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr("a\xffb")}, hostPlatform()); err == nil {
		t.Error("a key that is not UTF-8 was saved")
	}
	assertOnlyFiles(t, filepath.Dir(path))
}

func TestKeyFileRefusesUnusableFiles(t *testing.T) {
	deep := `{"version": 1, "clients": {}, "x": ` + strings.Repeat("[", 512) + strings.Repeat("]", 512) + "}"
	entry := func(body string) string { return `{"version": 1, "clients": {"SYNTH01": ` + body + `}}` }
	cases := map[string]string{
		"not JSON":             `{"version": 1, "clients": {"A": {"app_key": "synth-leak-1"`,
		"nesting depth 513":    deep,
		"not an object":        `["synth-leak-1"]`,
		"no version":           `{"clients": {"A": {"app_key": "synth-leak-1"}}}`,
		"version 2":            `{"version": 2, "clients": {"A": {"app_key": "synth-leak-1"}}}`,
		"version true":         `{"version": true, "clients": {"A": {"app_key": "synth-leak-1"}}}`,
		"version text":         `{"version": "1", "clients": {"A": {"app_key": "synth-leak-1"}}}`,
		"no clients":           `{"version": 1}`,
		"clients not object":   `{"version": 1, "clients": ["synth-leak-1"]}`,
		"entry not an object":  entry(`"synth-leak-1"`),
		"app key a number":     entry(`{"app_key": 12345, "secret_key": "synth-leak-1"}`),
		"secret key blank":     entry(`{"app_key": "synth-leak-1", "secret_key": "  "}`),
		"secret key an object": entry(`{"app_key": "synth-leak-1", "secret_key": {}}`),
		"empty entry":          entry(`{}`),
		"only nulls":           entry(`{"app_key": null, "secret_key": null, "x": "synth-leak-1"}`),
		"blank client id":      `{"version": 1, "clients": {" ": {"app_key": "synth-leak-1"}}}`,
		"not UTF-8":            "{\"version\": 1, \"clients\": {\"A\": {\"app_key\": \"synth-leak-1\xff\"}}}",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), keyFileName)
			writeKeyFileBytes(t, path, content)
			check := func(op string, err error) {
				t.Helper()
				var kfe *keyFileError
				if !errors.As(err, &kfe) {
					t.Fatalf("%s: err = %v (%T), want *keyFileError", op, err, err)
				}
				text := fmt.Sprintf("%v %+v %#v", err, err, err)
				if !strings.Contains(err.Error(), path) || strings.Contains(text, "synth-leak") ||
					!strings.HasPrefix(err.Error(), path+": ") {
					t.Errorf("%s: message %q must name the file and show none of its content", op, err.Error())
				}
			}
			keys, err := readSavedKeys(path, syntheticClientID, platformPosix)
			if keys != nil {
				t.Errorf("keys = %v", keys)
			}
			check("readSavedKeys", err)
			_, err = savedClientIDs(path, platformPosix)
			check("savedClientIDs", err)
			check("saveKeys", saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, platformPosix))
			_, err = forgetKeys(path, syntheticClientID, platformPosix)
			check("forgetKeys", err)
			if got := readBytes(t, path); !bytes.Equal(got, []byte(content)) {
				t.Error("the refused file was changed")
			}
			assertOnlyFiles(t, filepath.Dir(path), keyFileName)
		})
	}
}

func TestKeyFileAcceptsVersionOneSpeltAsANumber(t *testing.T) {
	for _, version := range []string{"1", "1.0", "1e0", "10E-1"} {
		path := filepath.Join(t.TempDir(), keyFileName)
		writeKeyFileBytes(t, path, `{"version": `+version+`, "clients": {"A": {"app_key": "`+testAppKey+`", "x": 1}}}`)
		if keys, err := readSavedKeys(path, "a", platformPosix); err != nil || keys == nil {
			t.Errorf("version %s: %v, %v", version, keys, err)
		}
	}
}

func TestKeyFileRefusesALinkToAnotherEnvironmentsKeys(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "x-credentials.json")
	if err := saveKeys(other, syntheticClientID, savedKeys{AppKey: strPtr(otherAppKey), SecretKey: secretPtr(otherSecret)},
		hostPlatform()); err != nil {
		t.Fatal(err)
	}
	before := readBytes(t, other)
	path := filepath.Join(dir, keyFileName)
	if err := os.Symlink("x-credentials.json", path); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
	check := func(op, at string, err error) {
		t.Helper()
		var kfe *keyFileError
		if !errors.As(err, &kfe) || !strings.Contains(err.Error(), at) ||
			!strings.Contains(err.Error(), "another environment") {
			t.Errorf("%s: err = %v, want the other-environment refusal", op, err)
		}
	}
	keys, err := readSavedKeys(path, syntheticClientID, hostPlatform())
	if keys != nil {
		t.Errorf("keys read through the link: %v", keys)
	}
	check("readSavedKeys", path, err)
	check("saveKeys", path, saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()))
	_, err = forgetKeys(path, syntheticClientID, hostPlatform())
	check("forgetKeys", path, err)
	if !bytes.Equal(readBytes(t, other), before) {
		t.Error("the other environment's file was changed")
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link was replaced: %v", err)
	}
	// A dangling link to another environment's name is refused too: a save would otherwise replace the link.
	dangling := filepath.Join(t.TempDir(), keyFileName)
	if err := os.Symlink(filepath.Join(dir, "missing", "uat-credentials.json"), dangling); err != nil {
		t.Fatal(err)
	}
	check("saveKeys (dangling)", dangling, saveKeys(dangling, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()))
	// A link to a file of any other name is followed as usual.
	shared := filepath.Join(dir, "shared.json")
	if err := saveKeys(shared, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(t.TempDir(), keyFileName)
	if err := os.Symlink(shared, plain); err != nil {
		t.Fatal(err)
	}
	if got, err := readSavedKeys(plain, syntheticClientID, hostPlatform()); err != nil || got == nil ||
		*got.AppKey != testAppKey {
		t.Errorf("a link to shared.json: %v, %v", got, err)
	}
	// deleteKeyFile removes the link itself, never its target.
	if removed, err := deleteKeyFile(path); !removed || err != nil {
		t.Errorf("deleteKeyFile = %v, %v", removed, err)
	}
	if !bytes.Equal(readBytes(t, other), before) {
		t.Error("deleting the link changed its target")
	}
}

func TestKeyFileForget(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFileName)
	plat := hostPlatform()
	if removed, err := forgetKeys(path, syntheticClientID, plat); removed || err != nil {
		t.Errorf("no file: %v, %v", removed, err)
	}
	for _, id := range []string{syntheticClientID, "OTHER9"} {
		if err := saveKeys(path, id, savedKeys{AppKey: strPtr(testAppKey)}, plat); err != nil {
			t.Fatal(err)
		}
	}
	if removed, err := forgetKeys(path, "nobody", plat); removed || err != nil {
		t.Errorf("unknown id: %v, %v", removed, err)
	}
	if removed, err := forgetKeys(path, strings.ToLower(syntheticClientID), plat); !removed || err != nil {
		t.Errorf("forget: %v, %v", removed, err)
	}
	if ids, err := savedClientIDs(path, plat); err != nil || strings.Join(ids, ",") != "OTHER9" {
		t.Errorf("left: %q, %v", ids, err)
	}
	if removed, err := forgetKeys(path, " other9 ", plat); !removed || err != nil {
		t.Errorf("forget the last: %v, %v", removed, err)
	}
	assertOnlyFiles(t, filepath.Dir(path))
}

func TestKeyFileForgetRemovesEveryCaseVariant(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFileName)
	writeKeyFileBytes(t, path, `{"version": 1, "clients": {"ab1": {"app_key": "a"}, "AB1": {"secret_key": "b"}, `+
		`"Z": {"app_key": "c"}}}`)
	if removed, err := forgetKeys(path, "Ab1", platformPosix); !removed || err != nil {
		t.Fatalf("forget: %v, %v", removed, err)
	}
	if ids, err := savedClientIDs(path, platformPosix); err != nil || strings.Join(ids, ",") != "Z" {
		t.Errorf("left: %q, %v", ids, err)
	}
}

func TestKeyFileDelete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, keyFileName)
	if removed, err := deleteKeyFile(path); removed || err != nil {
		t.Errorf("no file: %v, %v", removed, err)
	}
	writeKeyFileBytes(t, path, "not even JSON")
	if removed, err := deleteKeyFile(path); !removed || err != nil {
		t.Errorf("delete: %v, %v", removed, err)
	}
	assertOnlyFiles(t, dir)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if removed, err := deleteKeyFile(path); removed || err == nil {
		t.Errorf("a folder: %v, %v; want an error", removed, err)
	}
	assertOnlyFiles(t, dir, keyFileName)
}

func TestKeyFilePosixModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mode bits are not enforced on Windows")
	}
	path := filepath.Join(t.TempDir(), "made", keyFileName)
	if err := saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, platformPosix); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v", p, info.Mode().Perm(), want)
		}
	}
	// Group or other bits refuse the file under Posix rules (never overwritten), not under Windows rules.
	if err := os.Chmod(path, 0o640); err != nil { //nolint:gosec // the unsafe mode under test
		t.Fatal(err)
	}
	before := readBytes(t, path)
	_, err := readSavedKeys(path, syntheticClientID, platformPosix)
	var kfe *keyFileError
	if !errors.As(err, &kfe) || !strings.Contains(err.Error(), "unsafe permissions") {
		t.Errorf("group bits: %v", err)
	}
	if err := saveKeys(path, syntheticClientID, savedKeys{SecretKey: secretPtr(testSecretKey)}, platformPosix); !errors.As(err, &kfe) {
		t.Errorf("save over an unsafe file: %v", err)
	}
	if !bytes.Equal(readBytes(t, path), before) {
		t.Error("the unsafe file was overwritten")
	}
	if keys, err := readSavedKeys(path, syntheticClientID, platformWindows); err != nil || keys == nil {
		t.Errorf("Windows rules: %v, %v", keys, err)
	}
	// A file of another user is refused (needs root to arrange).
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, os.Geteuid()+1, -1); err != nil {
		t.Skipf("cannot give the file to another user here (needs root): %v", err)
	}
	if _, err := readSavedKeys(path, syntheticClientID, platformPosix); !errors.As(err, &kfe) ||
		!strings.Contains(err.Error(), "owned by another user") {
		t.Errorf("another user's file: %v", err)
	}
}

func TestKeyFileFailedWriteLeavesNoPartialFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, keyFileName)
	injected := errors.New("injected failure")
	var tempSeen string
	err := writeKeyFile(path, []keyEntry{{id: syntheticClientID, app: strPtr(testAppKey)}}, func(temp string) error {
		tempSeen = temp
		if _, err := os.Stat(temp); err != nil {
			t.Errorf("the temp file is missing: %v", err)
		}
		return injected
	})
	if !errors.Is(err, injected) {
		t.Fatalf("err = %v, want the injected failure", err)
	}
	if !regexp.MustCompile(`^\.credentials\.json\.[^.]+\.tmp$`).MatchString(filepath.Base(tempSeen)) {
		t.Errorf("temp file %q", tempSeen)
	}
	assertOnlyFiles(t, dir)
	// An existing file is left as it was.
	if err := saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, hostPlatform()); err != nil {
		t.Fatal(err)
	}
	before := readBytes(t, path)
	if err := writeKeyFile(path, []keyEntry{{id: "OTHER9", app: strPtr(otherAppKey)}},
		func(string) error { return injected }); !errors.Is(err, injected) {
		t.Fatalf("err = %v", err)
	}
	if !bytes.Equal(readBytes(t, path), before) {
		t.Error("a failed write changed the file")
	}
	assertOnlyFiles(t, dir, keyFileName)
}
