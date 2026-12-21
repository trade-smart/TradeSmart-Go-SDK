//go:build windows

package tradesmart

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// The Windows security values the test reads back.
const (
	seFileObject            = 1        // SE_FILE_OBJECT
	daclSecurityInformation = 0x4      // DACL_SECURITY_INFORMATION
	fileAllAccess           = 0x1F01FF // FILE_ALL_ACCESS: full control
	accessAllowedACEType    = 0
	seDACLProtected         = 0x1000
	errorSharingViolation   = syscall.Errno(32) // ERROR_SHARING_VIOLATION
)

// aclHeader is the Windows ACL header.
type aclHeader struct {
	aclRevision, sbz1       byte
	aclSize, aceCount, sbz2 uint16
}

// accessAllowedACE is the Windows ACCESS_ALLOWED_ACE; the SID starts at sidStart.
type accessAllowedACE struct {
	aceType, aceFlags byte
	aceSize           uint16
	mask              uint32
	sidStart          uint32
}

// aceInfo is one entry of a file's access list.
type aceInfo struct {
	kind byte
	mask uint32
	sid  string
}

// readDACL returns the entries of the access list of the file at path and whether it is protected from
// inheritance.
func readDACL(t *testing.T, path string) ([]aceInfo, bool) {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var dacl *aclHeader
	var sd uintptr
	r, _, _ := testProc(t, "advapi32.dll", "GetNamedSecurityInfoW").Call(uintptr(unsafe.Pointer(name)), seFileObject, //nolint:gosec // G103: GetNamedSecurityInfoW takes the UTF-16 path and two out pointers
		daclSecurityInformation, 0, 0, uintptr(unsafe.Pointer(&dacl)), 0, uintptr(unsafe.Pointer(&sd))) //nolint:gosec // G103: the two out pointers of GetNamedSecurityInfoW
	if r != 0 {
		t.Fatalf("GetNamedSecurityInfoW: %v", syscall.Errno(r))
	}
	return decodeDACL(t, sd, dacl)
}

// readHandleDACL is readDACL for an open file (read through the handle, so no second open is needed).
func readHandleDACL(t *testing.T, f *os.File) ([]aceInfo, bool) {
	t.Helper()
	var dacl *aclHeader
	var sd uintptr
	r, _, _ := testProc(t, "advapi32.dll", "GetSecurityInfo").Call(f.Fd(), seFileObject, daclSecurityInformation, 0, 0,
		uintptr(unsafe.Pointer(&dacl)), 0, uintptr(unsafe.Pointer(&sd))) //nolint:gosec // G103: the two out pointers of GetSecurityInfo
	if r != 0 {
		t.Fatalf("GetSecurityInfo: %v", syscall.Errno(r))
	}
	return decodeDACL(t, sd, dacl)
}

// decodeDACL reads the entries of dacl inside the security descriptor sd, then frees sd.
func decodeDACL(t *testing.T, sd uintptr, dacl *aclHeader) ([]aceInfo, bool) {
	t.Helper()
	defer func() { _, _, _ = testProc(t, "kernel32.dll", "LocalFree").Call(sd) }()
	var control uint16
	var revision uint32
	if ok, _, e := testProc(t, "advapi32.dll", "GetSecurityDescriptorControl").Call(sd, uintptr(unsafe.Pointer(&control)), //nolint:gosec // G103: GetSecurityDescriptorControl fills control and revision
		uintptr(unsafe.Pointer(&revision))); ok == 0 { //nolint:gosec // G103: the two out pointers of GetSecurityDescriptorControl
		t.Fatalf("GetSecurityDescriptorControl: %v", e)
	}
	if dacl == nil {
		t.Fatal("the file has no access list (everyone has access)")
	}
	var aces []aceInfo
	for i := 0; i < int(dacl.aceCount); i++ {
		var ace *accessAllowedACE
		if ok, _, e := testProc(t, "advapi32.dll", "GetAce").Call(uintptr(unsafe.Pointer(dacl)), uintptr(i), //nolint:gosec // G103: GetAce takes the access list
			uintptr(unsafe.Pointer(&ace))); ok == 0 { //nolint:gosec // G103: and returns a pointer to the entry
			t.Fatalf("GetAce: %v", e)
		}
		sid, err := (*syscall.SID)(unsafe.Pointer(&ace.sidStart)).String() //nolint:gosec // G103: the SID starts at the entry's SidStart field
		if err != nil {
			t.Fatal(err)
		}
		aces = append(aces, aceInfo{kind: ace.aceType, mask: ace.mask, sid: sid})
	}
	return aces, control&seDACLProtected != 0
}

// testProc returns a procedure of a system DLL, failing the test when it is missing.
func testProc(t *testing.T, dll, name string) *syscall.LazyProc {
	t.Helper()
	proc := syscall.NewLazyDLL(dll).NewProc(name)
	if err := proc.Find(); err != nil {
		t.Fatal(err)
	}
	return proc
}

// assertOwnerOnly fails unless the access list is protected and gives full control to the current user
// and, when it differs, the default owner of new files, and to nobody else.
func assertOwnerOnly(t *testing.T, aces []aceInfo, protected bool) {
	t.Helper()
	user, owner, err := processUserAndOwner()
	if err != nil {
		t.Fatal(err)
	}
	userSID, err := user.String()
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{userSID: true}
	if owner != nil {
		// An elevated process's new files are owned by the Administrators group, which keeps access too.
		ownerSID, err := owner.String()
		if err != nil {
			t.Fatal(err)
		}
		allowed[ownerSID] = true
	}
	if !protected {
		t.Error("the access list inherits entries from the folder")
	}
	sawUser := false
	for _, ace := range aces {
		if ace.kind != accessAllowedACEType || ace.mask != fileAllAccess || !allowed[ace.sid] {
			t.Errorf("unexpected entry %+v (allowed: %v)", ace, allowed)
		}
		if ace.sid == userSID {
			sawUser = true
		}
	}
	if !sawUser {
		t.Errorf("the current user %s has no entry: %+v", userSID, aces)
	}
}

// The access list is decided by the host, never by the platform argument: a token written with the Posix
// rules on a Windows host still gets the owner-only list.
func TestWindowsTokenFileGrantsOnlyTheCurrentUserWhateverThePlatform(t *testing.T) {
	for _, plat := range []platform{platformWindows, platformPosix} {
		path := filepath.Join(t.TempDir(), "tradesmart", "token.json")
		issued := time.Now().Add(-time.Minute).Truncate(time.Second).In(IST)
		login := storedLogin{ClientID: syntheticClientID, AccessToken: NewSecret(tokenValue), IssuedAt: issued,
			ExpiresAt: nextExpiry(issued)}
		if err := writeTokenFile(path, login, plat, EnvironmentProduction); err != nil {
			t.Fatal(err)
		}
		aces, protected := readDACL(t, path)
		assertOwnerOnly(t, aces, protected)
	}
}

func TestWindowsTokenFileGrantsOnlyTheCurrentUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tradesmart", "token.json")
	saveLogin(t, path, tokenValue)
	aces, protected := readDACL(t, path)
	assertOwnerOnly(t, aces, protected)
}

func TestWindowsTempFileIsOwnerOnlyFromItsCreation(t *testing.T) {
	dir := t.TempDir()
	f, err := createPrivateTemp(dir, "token.json", platformWindows)
	if err != nil {
		t.Fatal(err)
	}
	temp := f.Name()
	defer func() { _ = os.Remove(temp) }()
	if !regexp.MustCompile(`^\.token\.json\.[^.]+\.tmp$`).MatchString(filepath.Base(temp)) || filepath.Dir(temp) != dir {
		t.Errorf("temp file %q is not .token.json.<random>.tmp in %s", temp, dir)
	}
	// Before anything is written, the access list given at creation is already the owner-only one.
	aces, protected := readHandleDACL(t, f)
	assertOwnerOnly(t, aces, protected)
	// The file is opened without sharing: while the SDK writes it, no other handle can be opened on it.
	if other, err := os.Open(temp); err == nil {
		_ = other.Close()
		t.Error("a second open of the temp file succeeded while it was being written")
	} else if !errors.Is(err, errorSharingViolation) {
		t.Errorf("second open: %v, want a sharing violation", err)
	}
	if _, err := f.Write([]byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	aces, protected = readDACL(t, temp)
	assertOwnerOnly(t, aces, protected)
}

func TestWindowsTempFileNamesDoNotCollide(t *testing.T) {
	dir := t.TempDir()
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		f, err := createPrivateTemp(dir, "token.json", platformWindows)
		if err != nil {
			t.Fatal(err)
		}
		if seen[f.Name()] {
			t.Errorf("name %s used twice", f.Name())
		}
		seen[f.Name()] = true
		_ = f.Close()
	}
}
