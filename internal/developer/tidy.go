package developer

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Only exact duplicates of locally verified outputs may be removed. Never
// delete a source directory wholesale: a developer may have added a file.
func redundantFiles(ctx context.Context, scratch, authoritative string) (int64, error) {
	if _, err := os.Lstat(scratch); os.IsNotExist(err) {
		return 0, nil
	}
	if scratch == authoritative || !validDir(scratch) || !validDir(authoritative) {
		return 0, denied
	}
	var files, dirs []string
	err := filepath.WalkDir(scratch, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() {
			if !validDir(path) {
				return denied
			}
			dirs = append(dirs, path)
			return nil
		}
		if !d.Type().IsRegular() || strings.EqualFold(filepath.Ext(path), ".1cd") {
			return denied
		}
		if len(files) >= 4096 {
			return quota
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return 0, err
	}
	var n int64
	for _, path := range files {
		rel, err := filepath.Rel(scratch, path)
		if err != nil || !filepath.IsLocal(rel) {
			return n, denied
		}
		if !slices.Contains([]string{".xml", ".bin", ".bsl", ".txt", ".html", ".mxl"}, strings.ToLower(filepath.Ext(rel))) {
			continue
		}
		other := filepath.Join(authoritative, rel)
		if _, err := os.Lstat(other); os.IsNotExist(err) {
			continue
		}
		removed, err := removeDuplicate(ctx, path, other)
		if err != nil {
			return n, err
		}
		n += removed
	}
	for _, dir := range slices.Backward(dirs) {
		if validDir(dir) {
			_ = os.Remove(dir)
		} // only an empty directory
	}
	return n, nil
}

func (e *Engine) tidyJob(ctx context.Context, j record) (int64, error) {
	if !e.c.Personal || !requestID.MatchString(j.Request) || !e.current() {
		return 0, denied
	}
	if _, err := os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		return 0, needRecovery
	}
	base := e.workDir(j.Request)
	switch j.Operation {
	case "dev_backup":
		if j.Effect == "backup_verified" && j.Saved != nil && requestID.MatchString(j.Saved.Request) {
			return redundantFiles(ctx, filepath.Join(base, "trial"), filepath.Join(e.workDir(j.Saved.Request), "src"))
		}
	case "dev_stage":
		if j.Effect == "staged" {
			return redundantFiles(ctx, filepath.Join(base, "delta"), filepath.Join(base, "src"))
		}
	case "dev_extension_snapshot":
		if j.Effect == "extension_snapshot" {
			return redundantFiles(ctx, filepath.Join(base, "existing"), filepath.Join(base, "project"))
		}
	}
	return 0, nil
}

// Reconcile crash residue only under the profile writer lock. No named point,
// checkout, user backup or diagnostic from a failed job is a cleanup target.
func (e *Engine) cleanupTemps() (int64, error) {
	if !e.c.Personal || !e.current() {
		return 0, denied
	}
	if _, err := os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		return 0, needRecovery
	}
	var bytes int64
	for _, sub := range []string{"heads", "points", "blocks", "jobs"} {
		dir := filepath.Join(e.c.Root, sub)
		if !validDir(dir) {
			return bytes, denied
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return bytes, err
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !privateTemporary.MatchString(entry.Name()) {
				continue
			}
			name := filepath.Join(dir, entry.Name())
			f, err := inputFile(name, true)
			if err != nil {
				return bytes, err
			}
			info, err := f.Stat()
			f.Close()
			if err != nil || os.Remove(name) != nil {
				return bytes, incomplete
			}
			bytes += info.Size()
		}
	}
	return bytes, nil
}

// Tidy is a local maintenance command. It never rotates recovery points.
func Tidy(ctx context.Context, path string) (int64, *fault) {
	e, f := newEngine(path, runProcess)
	if f != nil {
		return 0, f
	}
	defer e.Close()
	if !e.c.Personal {
		return 0, denied
	}
	lock, err := e.acquireWriter("")
	if err != nil {
		return 0, busy
	}
	defer lock.Close()
	if f = e.recoverPending(); f != nil {
		return 0, f
	}
	for _, name := range []string{"checkout.json", "pending.json", "quarantine.json", "debug-host.json"} {
		if _, err := os.Lstat(filepath.Join(e.c.Root, name)); !os.IsNotExist(err) {
			return 0, needRecovery
		}
	}
	h, f := e.personalHead()
	if f != nil {
		return 0, f
	}
	if h.Request != "" {
		if f = e.ensureImage(ctx, h); f != nil {
			return 0, f
		}
	}
	n, err := e.cleanupTemps()
	if err != nil {
		return n, incomplete
	}
	reclaimed, f := e.pruneBlocks()
	n += reclaimed
	if f != nil {
		return n, f
	}
	entries, err := publishedFiles(filepath.Join(e.c.Root, "jobs"))
	if err != nil {
		return n, incomplete
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return n, reason(ctx.Err())
		}
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !requestID.MatchString(id) {
			return n, denied
		}
		j, f := e.read(id)
		if f != nil {
			return n, f
		}
		if j.State != "completed" || j.Verdict != "passed" {
			continue
		}
		if !slices.Contains([]string{"dev_backup", "dev_stage", "dev_extension_snapshot"}, j.Operation) {
			continue
		}
		reclaimed, err := e.tidyJob(ctx, j)
		n += reclaimed
		if err != nil {
			return n, incomplete
		}
	}
	return n, nil
}

func removeDuplicate(ctx context.Context, path, other string) (int64, error) {
	reference, err := inputFile(other, true)
	if err != nil {
		return 0, err
	}
	defer reference.Close()
	candidate, err := claimDisposable(path)
	if err != nil {
		return 0, err
	}
	defer candidate.Close()
	info, err := candidate.Stat()
	if err != nil {
		return 0, err
	}
	original, err := transfer(ctx, reference, nil)
	if err != nil {
		return 0, err
	}
	duplicate, err := transfer(ctx, candidate, nil)
	if err != nil {
		return 0, err
	}
	if original != duplicate {
		return 0, nil
	}
	if err = removeClaimed(candidate); err != nil {
		return 0, err
	}
	return info.Size(), nil
}
