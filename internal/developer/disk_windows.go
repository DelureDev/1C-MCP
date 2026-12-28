package developer

import (
	"errors"
	"os"
	"path/filepath"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows can briefly deny replacing a file while another handle is
// closing. Retry the rename of the same, already synced bytes only. Never
// rerun the operation that produced the record or remove the old value.
func publishRecord(tmp, path string) error {
	var err error
	for _, delay := range []time.Duration{0, 5, 10, 20, 40} {
		if delay > 0 {
			time.Sleep(delay * time.Millisecond)
		}
		if !validDir(filepath.Dir(path)) {
			return denied
		}
		err = os.Rename(tmp, path)
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
	}
	return err
}

func principal() (string, error) {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return "", e
	}
	return u.User.Sid.String(), nil
}

func privateDirectory(dir, owner string) error {
	ptr, e := windows.UTF16PtrFromString(dir)
	if e != nil {
		return e
	}
	// Protected inheritable DACL. No inherited access from a shared parent.
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + owner + ")(A;OICI;FA;;;SY)")
	if e != nil {
		return e
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd, Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{}))}
	return windows.CreateDirectory(ptr, &sa)
}

func localVolume(p string) bool {
	v := filepath.VolumeName(p)
	if len(v) != 2 {
		return false
	}
	s, e := windows.UTF16PtrFromString(v + `\`)
	return e == nil && windows.GetDriveType(s) == windows.DRIVE_FIXED
}

func plainDirectory(path string) bool {
	for {
		p, e := windows.UTF16PtrFromString(path)
		if e != nil {
			return false
		}
		a, e := windows.GetFileAttributes(p)
		if e != nil || a&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return false
		}
		next := filepath.Dir(path)
		if next == path {
			return true
		}
		path = next
	}
}

func fileHandle(path string, access, share, create uint32) (*os.File, error) {
	p, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(p, access, share, nil, create, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if e != nil {
		return nil, e
	}
	var st windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &st) != nil || st.NumberOfLinks != 1 || st.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		windows.CloseHandle(h)
		return nil, denied
	}
	return os.NewFile(uintptr(h), path), nil
}
func regularFile(path string, stable bool) (*os.File, error) {
	share := uint32(windows.FILE_SHARE_READ)
	if !stable {
		share |= windows.FILE_SHARE_DELETE
	}
	return fileHandle(path, windows.GENERIC_READ, share, windows.OPEN_EXISTING)
}
func tryLock(root string) (*os.File, error) {
	if !validDir(root) {
		return nil, denied
	}
	return fileHandle(filepath.Join(root, "writer.lock"), windows.GENERIC_READ|windows.GENERIC_WRITE, 0, windows.OPEN_ALWAYS)
}

func editImageFile(path string) (*os.File, error) {
	return fileHandle(path, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, windows.OPEN_EXISTING)
}
func renameImage(from, to string) error {
	a, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	// No replacement and no cross-volume fallback copying.
	return windows.MoveFileEx(a, b, windows.MOVEFILE_WRITE_THROUGH)
}

// Deny writes, replacement and deletion from validation until disposition.
// Mark this exact handle, never remove a newly resolved path after hashing.
func claimDisposable(path string) (*os.File, error) {
	if !local(path) || !validDir(filepath.Dir(path)) {
		return nil, denied
	}
	return fileHandle(path, windows.GENERIC_READ|windows.DELETE, 0, windows.OPEN_EXISTING)
}
func removeClaimed(file *os.File) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &remove, 1)
}
