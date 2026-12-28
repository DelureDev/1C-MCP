package developer

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Snapshots in a personal profile are lists of immutable, compressed blocks.
// The file is never mapped live by two jobs. Logical restore points and the
// one rolling undo record reuse identical blocks, even across restarts.
const (
	blockSize     = 1 << 20
	maxBlocks     = 1 << 18
	maxBlockStore = int64(8) << 30
)

var (
	corruptPoint = &fault{Code: "CHECKPOINT_INVALID", Message: "Не удаётся подтвердить состояние точки восстановления. Файл базы сохранён, проверьте локальный журнал."}
	pointBudget  = &fault{Code: "CHECKPOINT_LIMIT", Message: "Исчерпан бюджет хранилища точек восстановления. Нужна проверка владельцем. Сохранённые точки не удалены."}
)

type point struct {
	Profile  string
	Image    string
	Size     int64
	Blocks   []string
	Checksum string
}

func (e *Engine) blockPath(hash string) string {
	return filepath.Join(e.c.Root, "blocks", hash+".deflate")
}
func (e *Engine) pointPath(id string) string { return filepath.Join(e.c.Root, "points", id+".json") }
func (e *Engine) readPoint(id string) (point, *fault) {
	var p point
	if id != "rolling" && !idWithPrefix(id, "backup_") {
		return p, denied
	}
	data, err := readSmall(e.pointPath(id), 24<<20)
	if err != nil || json.Unmarshal(data, &p) != nil || p.Profile != e.c.fingerprint || p.Size < 1 || p.Size > int64(blockSize)*maxBlocks ||
		!digestKey.MatchString(p.Image) || int64(len(p.Blocks)) != (p.Size+blockSize-1)/blockSize {
		return point{}, corruptPoint
	}
	checksum := p.Checksum
	p.Checksum = ""
	if checksum == "" || hashJSON(p) != checksum {
		return point{}, corruptPoint
	}
	p.Checksum = checksum
	for _, hash := range p.Blocks {
		if !digestKey.MatchString(hash) {
			return point{}, corruptPoint
		}
	}
	return p, nil
}
func (e *Engine) decodeBlock(hash string, buf []byte) *fault {
	raw, err := readSmall(e.blockPath(hash), 2*blockSize)
	if err != nil {
		return corruptPoint
	}
	r := flate.NewReader(bytes.NewReader(raw))
	defer r.Close()
	if _, err = io.ReadFull(r, buf); err != nil {
		return corruptPoint
	}
	var extra [1]byte
	if n, err := r.Read(extra[:]); n != 0 || err != io.EOF || sum(buf) != hash {
		return corruptPoint
	}
	return nil
}

// Validate every byte before a restore may overwrite even the first page.
func (e *Engine) verifyPoint(ctx context.Context, p point, want string) *fault {
	if want != p.Image || !digestKey.MatchString(want) {
		return corruptPoint
	}
	buf := make([]byte, blockSize)
	h := sha256.New()
	remain := p.Size
	for _, hash := range p.Blocks {
		if ctx.Err() != nil {
			return reason(ctx.Err())
		}
		slice := buf[:min(int64(blockSize), remain)]
		if f := e.decodeBlock(hash, slice); f != nil {
			return f
		}
		_, _ = h.Write(slice)
		remain -= int64(len(slice))
	}
	if remain != 0 || hex.EncodeToString(h.Sum(nil)) != want {
		return corruptPoint
	}
	return nil
}

func (e *Engine) blockUsage() (int64, int, *fault) {
	entries, err := publishedFiles(filepath.Join(e.c.Root, "blocks"))
	if err != nil {
		return 0, 0, incomplete
	}
	var size int64
	for _, entry := range entries {
		hash, suffix := strings.CutSuffix(entry.Name(), ".deflate")
		if !suffix || !digestKey.MatchString(hash) || !entry.Type().IsRegular() {
			return 0, 0, denied
		}
		info, err := entry.Info()
		if err != nil || info.Size() <= 0 || info.Size() > blockSize*2 {
			return 0, 0, corruptPoint
		}
		size += info.Size()
	}
	return size, len(entries), nil
}

// Only unreferenced blocks, never a named point, may be reclaimed. Disable
// collection on any malformed manifest, unexpected entry or incomplete job.
func (e *Engine) pruneBlocks() (int64, *fault) {
	if !e.c.Personal || !e.current() {
		return 0, denied
	}
	if _, err := os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		return 0, interrupted
	}
	entries, err := publishedFiles(filepath.Join(e.c.Root, "points"))
	if err != nil {
		return 0, incomplete
	}
	pinned := map[string]bool{}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			return 0, denied
		}
		p, f := e.readPoint(name)
		if f != nil {
			return 0, f
		}
		for _, id := range p.Blocks {
			pinned[id] = true
		}
	}
	if _, _, f := e.blockUsage(); f != nil {
		return 0, f
	}
	blocks, err := publishedFiles(filepath.Join(e.c.Root, "blocks"))
	if err != nil {
		return 0, incomplete
	}
	var reclaimed int64
	for _, entry := range blocks {
		hash, ok := strings.CutSuffix(entry.Name(), ".deflate")
		if !ok || !digestKey.MatchString(hash) {
			return reclaimed, denied
		}
		if pinned[hash] {
			continue
		}
		name := e.blockPath(hash)
		file, err := inputFile(name, true)
		if err != nil {
			return reclaimed, denied
		}
		info, err := file.Stat()
		file.Close()
		if err != nil || os.Remove(name) != nil {
			return reclaimed, incomplete
		}
		reclaimed += info.Size()
	}
	return reclaimed, nil
}

func (e *Engine) capture(ctx context.Context, source, expected string) (point, *fault) {
	if !e.c.Personal || !digestKey.MatchString(expected) || source != image(e.c.Root) {
		return point{}, denied
	}
	if _, err := e.cleanupTemps(); err != nil {
		return point{}, incomplete
	}
	if p, f := e.readPoint("rolling"); f == nil && p.Image == expected {
		if f = e.verifyPoint(ctx, p, expected); f != nil {
			return point{}, f
		}
		return p, nil
	}
	if _, f := e.pruneBlocks(); f != nil {
		return point{}, f
	}
	used, _, f := e.blockUsage()
	if f != nil {
		return point{}, f
	}
	in, err := inputFile(source, true)
	if err != nil {
		return point{}, baseBusy
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil || info.Size() < 1 || info.Size() > int64(blockSize)*maxBlocks {
		return point{}, pointBudget
	}
	p := point{Profile: e.c.fingerprint, Size: info.Size(), Image: expected}
	h := sha256.New()
	buf := make([]byte, blockSize)
	var packed bytes.Buffer
	w, err := flate.NewWriter(&packed, flate.BestSpeed)
	if err != nil {
		return point{}, incomplete
	}
	for pos := int64(0); pos < p.Size; pos += blockSize {
		if ctx.Err() != nil {
			return point{}, reason(ctx.Err())
		}
		slice := buf[:min(int64(blockSize), p.Size-pos)]
		if _, err = io.ReadFull(in, slice); err != nil {
			return point{}, incomplete
		}
		_, _ = h.Write(slice)
		hash := sum(slice)
		p.Blocks = append(p.Blocks, hash)
		name := e.blockPath(hash)
		if _, err = os.Lstat(name); os.IsNotExist(err) {
			packed.Reset()
			w.Reset(&packed)
			if _, err = w.Write(slice); err != nil || w.Close() != nil {
				return point{}, incomplete
			}
			used += int64(packed.Len())
			if used > maxBlockStore {
				return point{}, pointBudget
			}
			if writeBlock(name, packed.Bytes()) != nil {
				return point{}, incomplete
			}
		} else if err != nil {
			return point{}, denied
		}
	}
	if hex.EncodeToString(h.Sum(nil)) != expected {
		return point{}, externalChange
	}
	if f := e.verifyPoint(ctx, p, expected); f != nil {
		return point{}, f
	}
	p.Checksum = hashJSON(p)
	if writeRecord(e.pointPath("rolling"), p) != nil {
		return point{}, incomplete
	}
	if _, f := e.pruneBlocks(); f != nil {
		return point{}, f
	}
	return p, nil
}

// Rewind only the checked-out test file, never the owner's seed and never a
// path supplied by MCP. A failed rewind keeps the journal and all blocks.
func (e *Engine) rewind(ctx context.Context, dest string, p point, want string) *fault {
	if !e.c.Personal || !e.current() || !validDir(filepath.Dir(dest)) {
		return denied
	}
	loan, f := e.readLoan()
	if f != nil || !e.loanTarget(loan, dest) {
		return denied
	}
	if f = e.verifyPoint(ctx, p, want); f != nil {
		return f
	}
	file, err := editImageFile(dest)
	if err != nil {
		return baseBusy
	}
	defer file.Close()
	buf := make([]byte, blockSize)
	for i, hash := range p.Blocks {
		if ctx.Err() != nil {
			return reason(ctx.Err())
		}
		pos := int64(i) * blockSize
		slice := buf[:min(int64(blockSize), p.Size-pos)]
		n, err := file.ReadAt(slice, pos)
		if err != nil && err != io.EOF {
			return incomplete
		}
		if n == len(slice) && sum(slice) == hash {
			continue
		}
		if f = e.decodeBlock(hash, slice); f != nil {
			return f
		}
		if n, err = file.WriteAt(slice, pos); err != nil || n != len(slice) {
			return incomplete
		}
	}
	if file.Truncate(p.Size) != nil || file.Sync() != nil {
		return incomplete
	}
	if _, err = file.Seek(0, 0); err != nil {
		return incomplete
	}
	if digest, err := transfer(ctx, file, nil); err != nil || digest != want {
		return corruptPoint
	}
	return nil
}
