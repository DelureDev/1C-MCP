package developer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func local(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.HasPrefix(p, `\\`) && !strings.HasPrefix(p, "//") &&
		!strings.ContainsAny(p[len(filepath.VolumeName(p)):], ":;\"\n\r\x00") && localVolume(p)
}

func validDir(p string) bool {
	if !local(p) {
		return false
	}
	info, e := os.Lstat(p)
	if e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	actual, e := filepath.EvalSymlinks(p)
	return e == nil && strings.EqualFold(actual, p) && plainDirectory(p)
}

func inputFile(path string, stable bool) (*os.File, error) {
	if !local(path) || !validDir(filepath.Dir(path)) {
		return nil, denied
	}
	return regularFile(path, stable)
}

func readSmall(path string, max int64) ([]byte, error) {
	f, e := inputFile(path, false)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil || int64(len(raw)) > max {
		return nil, denied
	}
	return raw, nil
}

// Records are never edited in place. Readers can observe the previous or
// next complete state. Both paths are inside the same private directory.
func writeRecord(path string, v any) error {
	data, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if !local(path) || !validDir(filepath.Dir(path)) {
		return denied
	}
	if _, e := os.Lstat(path); e == nil {
		old, e := inputFile(path, false)
		if e != nil {
			return e
		}
		old.Close()
	} else if !os.IsNotExist(e) {
		return e
	}
	file, e := os.CreateTemp(filepath.Dir(path), ".state-*")
	if e != nil {
		return e
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, e = file.Write(data); e == nil {
		e = file.Sync()
	}
	if ce := file.Close(); ce != nil && e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	return publishRecord(tmp, path)
}

// Temporary metadata files can survive termination between fsync and
// publication. They have no authority over the visible head or manifests.
var privateTemporary = regexp.MustCompile(`^\.state-[0-9]{1,10}$`)

func publishedFiles(root string) ([]os.DirEntry, error) {
	if !validDir(root) {
		return nil, denied
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(entries, func(item os.DirEntry) bool {
		return item.Type().IsRegular() && privateTemporary.MatchString(item.Name())
	}), nil
}

// Publish immutable block names only after all compressed bytes are durable.
// A terminated write cannot leave a zero-length block under its final digest.
func writeBlock(path string, b []byte) error {
	if !local(path) || !validDir(filepath.Dir(path)) {
		return denied
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if _, err = file.Write(b); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return renameImage(tmp, path)
}

func writeNew(path string, b []byte) error {
	if !local(path) || !validDir(filepath.Dir(path)) {
		return denied
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}

type cancelReader struct {
	ctx context.Context
	r   io.Reader
}

func (r cancelReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(b)
}

func transfer(ctx context.Context, in *os.File, out io.Writer) (string, error) {
	info, e := in.Stat()
	if e != nil || info.Size() < 1 {
		return "", malformed
	}
	hash := sha256.New()
	var w io.Writer = hash
	if out != nil {
		w = io.MultiWriter(hash, out)
	}
	n, e := io.CopyBuffer(w, cancelReader{ctx, in}, make([]byte, 1<<20))
	if e != nil || n != info.Size() || ctx.Err() != nil {
		return "", malformed
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Refuse to overwrite a path or follow a link. The Windows input handle
// denies writes and deletion until the transfer has completed.
func copyImage(ctx context.Context, input, dest, expected string) (string, error) {
	if !local(dest) || !validDir(filepath.Dir(dest)) || ctx.Err() != nil {
		return "", denied
	}
	in, e := inputFile(input, true)
	if e != nil {
		return "", e
	}
	defer in.Close()
	out, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	hash, e := transfer(ctx, in, out)
	if e == nil {
		e = out.Sync()
	}
	ce := out.Close()
	if e != nil || ce != nil || expected != "" && hash != expected {
		os.Remove(dest)
		return "", stale
	}
	return hash, nil
}

func fileDigest(ctx context.Context, path string) (string, error) {
	f, e := inputFile(path, true)
	if e != nil {
		return "", e
	}
	defer f.Close()
	return transfer(ctx, f, nil)
}
