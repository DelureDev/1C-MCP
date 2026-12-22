//go:build unix

package developer

// Portable filesystem behavior for the offline checker and tests. The
// supported native Designer backend is Windows only.
import (
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

func principal() (string, error)               { return strconv.Itoa(os.Getuid()), nil }
func publishRecord(tmp, path string) error     { return os.Rename(tmp, path) }
func privateDirectory(dir, owner string) error { return os.Mkdir(dir, 0700) }
func localVolume(string) bool                  { return true }
func plainDirectory(string) bool               { return true }
func regularFile(path string, stable bool) (*os.File, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, e
	}
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		f.Close()
		return nil, denied
	}
	return f, nil
}
func tryLock(root string) (*os.File, error) {
	if !validDir(root) {
		return nil, denied
	}
	f, e := os.OpenFile(filepath.Join(root, "writer.lock"), os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
