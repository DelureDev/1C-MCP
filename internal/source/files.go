package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxBSL      = 16 << 20
	maxXML      = 32 << 20
	maxDumpInfo = 96 << 20
	maxSet      = 256 << 20
	maxManifest = 65536
)

var badDump = errors.New("не удалось подтвердить состав выгрузки XML/BSL. Проверьте формат, имена объектов, версию и доступ к файлам")
var badGrant = errors.New("неверное разрешение на исходники. Нужен отдельный локальный файл index-sources для каждой базы")

func localPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && !strings.HasPrefix(path, `\\`) && !strings.HasPrefix(path, "//")
}

func openDump(dir string) (*os.Root, error) {
	if !localPath(dir) {
		return nil, badDump
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return nil, badDump
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, badDump
	}
	return r, nil
}

// Relative names come from a fixed Designer layout, never an MCP request.
// Reject links even inside the root. Binary modules are presence markers only.
func regular(r *os.Root, path string) (os.FileInfo, error) {
	name := filepath.FromSlash(path)
	if !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, badDump
	}
	var info os.FileInfo
	var err error
	for pos := 0; pos <= len(name); pos++ {
		if pos != len(name) && name[pos] != os.PathSeparator {
			continue
		}
		info, err = r.Lstat(name[:pos])
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 || pos < len(name) && !info.IsDir() {
			return nil, badDump
		}
	}
	if info == nil || !info.Mode().IsRegular() {
		return nil, badDump
	}
	return info, nil
}

func readLocal(r *os.Root, path string, limit int) ([]byte, error) {
	fi, e := regular(r, path)
	if e != nil || fi == nil {
		return nil, e
	}
	if fi.Size() > int64(limit) {
		return nil, tooBig
	}
	f, e := r.Open(filepath.FromSlash(path))
	if e != nil {
		return nil, badDump
	}
	defer f.Close()
	now, e := f.Stat()
	if e != nil || !now.Mode().IsRegular() || !os.SameFile(now, fi) {
		return nil, badDump
	}
	// A real ConfigDumpInfo can be tens of MiB. Preallocate once and
	// reject truncation or growth while reading the approved file.
	b := make([]byte, int(fi.Size()))
	if _, e = io.ReadFull(f, b); e != nil {
		return nil, badDump
	}
	var extra [1]byte
	if n, e := f.Read(extra[:]); n != 0 || e != io.EOF {
		return nil, badDump
	}
	return b, nil
}

func fileDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func loadGrant(path string) ([]byte, error) {
	if !localPath(path) {
		return nil, badGrant
	}
	r, e := openDump(filepath.Dir(path))
	if e != nil {
		return nil, badGrant
	}
	defer r.Close()
	b, e := readLocal(r, filepath.Base(path), maxManifest)
	if e != nil || len(b) == 0 {
		return nil, badGrant
	}
	return b, nil
}

type fileset struct {
	root  *os.Root
	used  int
	files map[string]string
}

func (f *fileset) read(path string, limit int, optional bool) ([]byte, error) {
	if len(f.files) >= 8192 {
		return nil, tooBig
	}
	b, e := readLocal(f.root, path, limit)
	if e != nil {
		return nil, e
	}
	if b == nil {
		if !optional {
			return nil, badDump
		}
		f.files[path] = "absent"
		return nil, nil
	}
	f.used += len(b)
	if f.used > maxSet {
		return nil, tooBig
	}
	f.files[path] = fileDigest(b)
	return b, nil
}

func (f *fileset) binary(path string) (bool, error) {
	if len(f.files) >= 8192 {
		return false, tooBig
	}
	st, e := regular(f.root, path)
	if e != nil {
		return false, badDump
	}
	if st == nil {
		f.files[path] = "absent"
		return false, nil
	}
	f.files[path] = "binary"
	return true, nil
}

func exactGrant(path, hash string) bool {
	raw, err := loadGrant(path)
	return err == nil && fileDigest(raw) == hash
}

// Check the original manifest and the exact approved bytes, including missing
// files. A matching timestamp alone never authorizes a changed file. Stream
// verification to avoid allocating a new copy of the dump on every call.
func (c *catalog) unchanged(ctx context.Context) bool {
	if !exactGrant(c.path, c.grantHash) {
		return false
	}
	r, e := openDump(c.spec.Root)
	if e != nil {
		return false
	}
	defer r.Close()
	buf := make([]byte, 64<<10)
	var total int64
	for name, want := range c.files {
		if ctx.Err() != nil {
			return false
		}
		st, e := regular(r, name)
		if e != nil {
			return false
		}
		if st == nil {
			if want != "absent" {
				return false
			}
			continue
		}
		if want == "absent" {
			return false
		}
		if want == "binary" {
			continue
		}
		total += st.Size()
		if total > maxSet {
			return false
		}
		f, e := r.Open(filepath.FromSlash(name))
		if e != nil {
			return false
		}
		fi, e := f.Stat()
		if e != nil || !os.SameFile(fi, st) || !fi.Mode().IsRegular() {
			f.Close()
			return false
		}
		h := sha256.New()
		n, e := io.CopyBuffer(h, io.LimitReader(f, st.Size()+1), buf)
		f.Close()
		if e != nil || n != st.Size() || fmt.Sprintf("%x", h.Sum(nil)) != want {
			return false
		}
	}
	return true
}
