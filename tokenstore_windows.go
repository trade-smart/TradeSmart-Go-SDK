//go:build windows

package tradesmart

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

// sddlRevision1 is SDDL_REVISION_1, the only security-descriptor text revision.
const sddlRevision1 = 1

// maxTempAttempts bounds the random names tried for a temp file (as os.CreateTemp does).
const maxTempAttempts = 10000

// tokenOwner is the Windows TOKEN_OWNER structure: the default owner of the objects this process creates.
type tokenOwner struct {
	Owner *syscall.SID
}

// openPrivateFile opens path for reading.
func openPrivateFile(path string) (*os.File, error) {
	return os.Open(path) //nolint:gosec // the user's own token file
}

// ownerProblem is empty on Windows: mode bits are not enforced, the per-user profile folder protects the
// file (and the SDK writes it with an owner-only access list).
func ownerProblem(os.FileInfo) string { return "" }

// createPrivateTemp creates a new temp file .<base>.<random>.tmp in dir, open for writing. Under Windows
// rules the file is created with an access list of its own, given in the create call itself, so the file
// never exists with the folder's access: full control for this process's user and, when it differs, for the
// default owner of new files (an elevated process creates files owned by the Administrators group), nothing
// for anyone else, nothing inherited. It is opened without sharing, so no other handle can be opened on it
// while the SDK writes it; a rename on the same volume keeps the list. A file whose access list cannot be
// set is never created, so the save fails. Under Posix rules it is os.CreateTemp.
func createPrivateTemp(dir, base string, plat platform) (*os.File, error) {
	if plat != platformWindows {
		return os.CreateTemp(dir, "."+base+".*.tmp")
	}
	sd, free, err := ownerOnlySecurityDescriptor()
	if err != nil {
		return nil, err
	}
	defer free()
	sa := syscall.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	for range maxTempAttempts {
		random := make([]byte, 8)
		_, _ = rand.Read(random) // never fails (crypto/rand)
		name := filepath.Join(dir, "."+base+"."+hex.EncodeToString(random)+".tmp")
		path, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			return nil, &os.PathError{Op: "createtemp", Path: name, Err: err}
		}
		h, err := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, &sa, syscall.CREATE_NEW,
			syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return os.NewFile(uintptr(h), name), nil
		}
		if !errors.Is(err, syscall.ERROR_FILE_EXISTS) && !errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
			return nil, &os.PathError{Op: "createtemp", Path: name, Err: err}
		}
	}
	return nil, &os.PathError{Op: "createtemp", Path: filepath.Join(dir, "."+base+".*.tmp"), Err: os.ErrExist}
}

// ownerOnlySecurityDescriptor returns a self-relative security descriptor (allocated by Windows, outside Go
// memory) whose protected access list gives full control to this process's user and, when it differs, to
// the default owner of new files; free releases it.
func ownerOnlySecurityDescriptor() (sd uintptr, free func(), err error) {
	user, owner, err := processUserAndOwner()
	if err != nil {
		return 0, nil, fmt.Errorf("cannot restrict the file to its owner: %w", err)
	}
	userSID, err := user.String()
	if err != nil {
		return 0, nil, fmt.Errorf("cannot restrict the file to its owner: %w", err)
	}
	// D:P = a protected access list (nothing inherited); A;;FA = allow full control (FILE_ALL_ACCESS).
	sddl := "D:P(A;;FA;;;" + userSID + ")"
	if owner != nil {
		if ownerSID, err := owner.String(); err == nil && ownerSID != userSID {
			sddl += "(A;;FA;;;" + ownerSID + ")"
		}
	}
	convert, err := systemProc("advapi32.dll", "ConvertStringSecurityDescriptorToSecurityDescriptorW")
	if err != nil {
		return 0, nil, err
	}
	localFree, err := systemProc("kernel32.dll", "LocalFree")
	if err != nil {
		return 0, nil, err
	}
	text, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return 0, nil, fmt.Errorf("cannot restrict the file to its owner: %w", err)
	}
	ok, _, e := convert.Call(uintptr(unsafe.Pointer(text)), sddlRevision1, uintptr(unsafe.Pointer(&sd)), 0) //nolint:gosec // G103: ConvertStringSecurityDescriptorToSecurityDescriptorW takes the UTF-16 text and the out pointer; text is kept alive below
	runtime.KeepAlive(text)
	if ok == 0 {
		return 0, nil, fmt.Errorf("cannot restrict the file to its owner: %w", e)
	}
	return sd, func() { _, _, _ = localFree.Call(sd) }, nil
}

// systemProc returns the named procedure of a system DLL (advapi32 and kernel32 are known DLLs, always
// loaded from the system folder), or an error: LazyProc.Call would panic on a missing one.
func systemProc(dll, name string) (*syscall.LazyProc, error) {
	proc := syscall.NewLazyDLL(dll).NewProc(name)
	if err := proc.Find(); err != nil {
		return nil, fmt.Errorf("cannot restrict the file to its owner: %w", err)
	}
	return proc, nil
}

// processUserAndOwner returns this process's user and the default owner of the objects it creates.
func processUserAndOwner() (user, owner *syscall.SID, err error) {
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = token.Close() }()
	tu, err := token.GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	n := uint32(64)
	for {
		buf := make([]byte, n)
		err := syscall.GetTokenInformation(token, syscall.TokenOwner, &buf[0], uint32(len(buf)), &n) //nolint:gosec // small
		if err == nil {
			return tu.User.Sid, (*tokenOwner)(unsafe.Pointer(&buf[0])).Owner, nil //nolint:gosec // G103: GetTokenInformation(TokenOwner) fills buf with a TOKEN_OWNER structure
		}
		if !errors.Is(err, syscall.ERROR_INSUFFICIENT_BUFFER) || n <= uint32(len(buf)) { //nolint:gosec // small
			return nil, nil, err
		}
	}
}
