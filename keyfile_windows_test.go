//go:build windows

package tradesmart

import (
	"path/filepath"
	"testing"
)

// On a Windows host the saved keys always get the owner-only access list, whatever platform the caller
// passes: the list is decided by the host, never by the platform argument.
func TestKeyFileWindowsGrantsOnlyTheCurrentUserWhateverThePlatform(t *testing.T) {
	for _, plat := range []platform{platformWindows, platformPosix} {
		path := filepath.Join(t.TempDir(), "tradesmart", keyFileName)
		if err := saveKeys(path, syntheticClientID, savedKeys{AppKey: strPtr(testAppKey)}, plat); err != nil {
			t.Fatal(err)
		}
		aces, protected := readDACL(t, path)
		assertOwnerOnly(t, aces, protected)
		if err := saveKeys(path, "OTHER9", savedKeys{AppKey: strPtr(otherAppKey)}, plat); err != nil {
			t.Fatal(err)
		}
		if _, err := forgetKeys(path, "OTHER9", plat); err != nil {
			t.Fatal(err)
		}
		aces, protected = readDACL(t, path)
		assertOwnerOnly(t, aces, protected)
	}
}
