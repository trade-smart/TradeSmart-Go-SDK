//go:build windows

package tradesmart

import (
	"os"
	"syscall"
)

// openShared opens the SDK's own script master (or its sidecar) for reading with delete sharing as well as
// read and write sharing, so another client or process of the SDK can replace the file while this reader
// still holds it; the reader keeps its old copy. os.Open shares read and write only, and a replace over
// such a handle is a sharing violation. A missing file is an error for which errors.Is(err, fs.ErrNotExist)
// holds, as with os.Open.
func openShared(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil,
		syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}
