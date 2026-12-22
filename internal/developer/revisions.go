package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// A head names a sealed image plus the exact selection re-exported from it.
// Publication is an atomic pointer change, never an in-place database edit.
type head struct {
	Workspace string
	Request   string
	Parent    string
	Tree      string
	Image     string
	Revision  string
}

func (e *Engine) revision(h head) string {
	h.Revision = ""
	return hashJSON([]any{e.c.fingerprint, h})
}
func (e *Engine) workDir(rid string) string { return filepath.Join(e.c.Root, "work", rid) }
func (e *Engine) headFile(ws string) string { return filepath.Join(e.c.Root, "heads", ws+".json") }
func image(root string) string              { return filepath.Join(root, "base", imageName) }

func (e *Engine) snapshot(in Input) (head, tree, *fault) {
	if !idWithPrefix(in.Workspace, "ws_") || !digestKey.MatchString(in.Revision) {
		return head{}, nil, invalid
	}
	b, err := readSmall(e.headFile(in.Workspace), 4096)
	var h head
	if err != nil || json.Unmarshal(b, &h) != nil || h.Workspace != in.Workspace || !requestID.MatchString(h.Request) {
		return head{}, nil, denied
	}
	if h.Revision != in.Revision || e.revision(h) != in.Revision {
		return head{}, nil, stale
	}
	t, f := readExport(e.c, filepath.Join(e.workDir(h.Request), "src"))
	if f != nil || h.Tree != treeDigest(t) {
		return head{}, nil, stale
	}
	return h, t, nil
}

func (e *Engine) clone(ctx context.Context, j *record, h head) (*driver, *fault) {
	if f := e.advance(j, "copy"); f != nil {
		return nil, f
	}
	root := e.workDir(j.Request)
	if j.Operation != "dev_check" {
		entries, err := os.ReadDir(filepath.Dir(root))
		if err != nil {
			return nil, incomplete
		}
		kept := 0
		for _, entry := range entries {
			if !requestID.MatchString(entry.Name()) {
				return nil, denied
			}
			if _, err := os.Lstat(image(e.workDir(entry.Name()))); !os.IsNotExist(err) {
				kept++
			}
		}
		if kept >= maxCopies {
			return nil, quota
		}
	}
	if os.Mkdir(root, 0700) != nil || !validDir(root) || os.Mkdir(filepath.Join(root, "base"), 0700) != nil {
		return nil, incomplete
	}
	from, expected := filepath.Join(e.c.Root, "seed", imageName), e.c.SeedSHA
	if h.Request != "" {
		from, expected = image(e.workDir(h.Request)), h.Image
	}
	if _, err := copyImage(ctx, from, image(root), expected); err != nil {
		if ctx.Err() != nil {
			return nil, reason(ctx.Err())
		}
		if err == stale {
			return nil, stale
		}
		return nil, baseBusy
	}
	j.Effect = "scratch_only"
	return &driver{c: e.c, root: root, run: e.run}, nil
}

func (e *Engine) native(ctx context.Context, d *driver, j *record, kind, id string, files []string) *fault {
	if f := e.advance(j, kind); f != nil {
		return f
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(e.c.TimeoutSeconds)*time.Second)
	defer cancel()
	step, issues, f := d.command(ctx, kind, id, files)
	j.Steps = append(j.Steps, step)
	j.Issues = append(j.Issues, issues...)
	if len(j.Issues) > 4096 {
		j.Issues = nil
		return quota
	}
	if step.Status == "failed" {
		j.Verdict = "failed"
	}
	return f
}

func (e *Engine) publish(ctx context.Context, j *record, d *driver, parent head, want tree) *fault {
	if f := e.native(ctx, d, j, "export", "src", nil); f != nil {
		return f
	}
	if f := e.advance(j, "verify"); f != nil {
		return f
	}
	t, f := readExport(e.c, filepath.Join(d.root, "src"))
	if f != nil {
		return f
	}
	if want != nil && !equalTree(want, t) {
		return &fault{Code: "ROUND_TRIP_MISMATCH", Message: "Обратная выгрузка отличается от просмотренного плана. Новая ревизия не принята."}
	}
	_, issues, f := summaries(e.c, t)
	if f != nil {
		return f
	}
	j.Bindings = "passed"
	if len(issues) > 0 {
		j.Bindings = "failed"
	}
	j.Issues = issues
	digest, err := fileDigest(ctx, image(d.root))
	if err != nil {
		return incomplete
	}
	ws := parent.Workspace
	if ws == "" {
		ws = "ws_" + j.Request
		if _, err := os.Lstat(e.headFile(ws)); !os.IsNotExist(err) {
			return incomplete
		}
	} else {
		current, _, f := e.snapshot(Input{Workspace: ws, Revision: parent.Revision})
		if f != nil || current != parent {
			return stale
		}
	}
	h := head{Request: j.Request, Workspace: ws, Parent: parent.Revision, Tree: treeDigest(t), Image: digest}
	h.Revision = e.revision(h)
	if !e.current() {
		return denied
	}
	if ctx.Err() != nil {
		return reason(ctx.Err())
	}
	if writeRecord(e.headFile(ws), h) != nil {
		return incomplete
	}
	j.Workspace = ws
	j.Revision = h.Revision
	j.Parent = parent.Revision
	if want != nil {
		j.Effect = "staged"
	}
	return nil
}
