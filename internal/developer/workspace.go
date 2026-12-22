package developer

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
)

func treeDigest(t tree) string {
	h := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(t)) {
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(k))))
		h.Write([]byte(k))
		h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(t[k]))))
		h.Write(t[k])
	}
	return hex.EncodeToString(h.Sum(nil))
}

func equalTree(a, b tree) bool { return maps.EqualFunc(a, b, bytes.Equal) }

// With Designer 8.3.27 a partial import of only Form.xml or only Module.bsl
// can drop its counterpart even on exit 0. Always send both, then export again.
func writeDelta(root string, scopes []string, before, after tree) ([]string, *fault) {
	if len(before) != len(after) || !validDir(root) {
		return nil, unsafeEdit
	}
	touched := map[string]bool{}
	for name, data := range before {
		other, ok := after[name]
		if !ok || len(other) == 0 {
			return nil, unsafeEdit
		}
		if !bytes.Equal(data, other) {
			touched[name] = true
		}
	}
	var files []string
	for _, key := range scopes {
		s, ok := parseScope(key)
		if !ok {
			return nil, denied
		}
		if !touched[s.BSL] && !touched[s.XML] {
			continue
		}
		if s.XML != "" {
			files = append(files, s.XML)
			delete(touched, s.XML)
		}
		files = append(files, s.BSL)
		delete(touched, s.BSL)
	}
	if len(files) == 0 || len(touched) != 0 {
		return nil, unsafeEdit
	}
	dir := filepath.Join(root, "delta")
	if os.Mkdir(dir, 0700) != nil {
		return nil, incomplete
	}
	fs, e := os.OpenRoot(dir)
	if e != nil {
		return nil, incomplete
	}
	defer fs.Close()
	for _, p := range files {
		rel := filepath.FromSlash(p)
		if len(after[p]) == 0 || fs.MkdirAll(filepath.Dir(rel), 0700) != nil || writeNew(filepath.Join(dir, rel), after[p]) != nil {
			return nil, incomplete
		}
	}
	return files, nil
}
