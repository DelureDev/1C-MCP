package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A head names a sealed image plus the exact selection re-exported from it.
// Publication is an atomic pointer change, never an in-place database edit.
type head struct {
	Workspace    string
	Request      string
	Parent       string
	Tree         string
	Image        string
	Revision     string
	Baseline     string `json:",omitempty"`
	Staged       bool   `json:",omitempty"`
	Extension    string `json:",omitempty"`
	ExtensionSHA string `json:",omitempty"`
	SupportSHA   string `json:",omitempty"`
	Protected    bool   `json:",omitempty"`
	Tracked      bool   `json:",omitempty"`
	Aligned      bool   `json:",omitempty"`
	ManagedSHA   string `json:",omitempty"`
}

var supportChanged = &fault{Code: "SUPPORT_CHANGED", Message: "При обратной выгрузке изменились сведения о поддержке. Новая ревизия не принята."}

// Track the opaque descriptor when exported. Its presence does not imply
// that supplier locks or licensing terms permit any particular change.
func supportHash(ctx context.Context, dir string) (string, *fault) {
	path := filepath.Join(dir, "Ext", "ParentConfigurations.bin")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return "", nil
	}
	digest, err := fileDigest(ctx, path)
	if err != nil {
		return "", incomplete
	}
	return digest, nil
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
	if e.c.needsParity() && !h.Staged && !h.Aligned {
		return head{}, nil, incomplete
	}
	t, f := readExport(e.c, filepath.Join(e.workDir(h.Request), "src"))
	if f != nil || h.Tree != treeDigest(t) {
		return head{}, nil, stale
	}
	if h.Tracked {
		if digest, f := supportHash(context.Background(), filepath.Join(e.workDir(h.Request), "src")); f != nil || digest != h.SupportSHA {
			return head{}, nil, stale
		}
	}
	return h, t, nil
}

func (e *Engine) clone(ctx context.Context, j *record, h head) (*driver, *fault) {
	if f := e.advance(j, "copy"); f != nil {
		return nil, f
	}
	root := e.workDir(j.Request)
	if j.Operation != "dev_check" && j.Operation != "dev_build" && j.Operation != "dev_test" {
		if f := e.capacity(j.Operation, h); f != nil {
			return nil, f
		}
	}
	if os.Mkdir(root, 0700) != nil || !validDir(root) || os.Mkdir(filepath.Join(root, "base"), 0700) != nil {
		return nil, incomplete
	}
	if e.c.Personal {
		return e.checkout(ctx, j, h, root)
	}
	from, expected := filepath.Join(e.c.Root, "seed", imageName), e.c.SeedSHA
	if h.Request != "" {
		from, expected = image(e.workDir(h.Request)), h.Image
	}
	switch j.Operation {
	case "dev_backup":
		if os.Mkdir(filepath.Join(root, "cold"), 0700) != nil {
			return nil, incomplete
		}
		if _, err := copyImage(ctx, from, coldImage(root), expected); err != nil {
			return nil, stale
		}
		from = coldImage(root)
	case "dev_restore":
		if !idWithPrefix(j.Restore, "backup_") || !digestKey.MatchString(j.RestoreSHA) {
			return nil, denied
		}
		from, expected = coldImage(e.workDir(strings.TrimPrefix(j.Restore, "backup_"))), j.RestoreSHA
	}
	if _, err := copyImage(ctx, from, image(root), expected); err != nil {
		if j.Operation == "dev_backup" {
			discardCold(root)
		}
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
	aligned := j.Operation != "dev_stage" && e.c.needsParity()
	if aligned {
		if f := e.native(ctx, d, j, "compare-db", "parity", nil); f != nil {
			return f
		}
	}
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
	support, f := supportHash(ctx, filepath.Join(d.root, "src"))
	if f != nil {
		return f
	}
	if parent.Tracked && support != parent.SupportSHA {
		return supportChanged
	}
	h.Tracked, h.SupportSHA = true, support
	// Managed code is optional and is never added to the normal edit scope.
	// Bind it to this verified export before the owner can opt in to debugging.
	if e.c.AllowDebug {
		if raw, err := readSmall(filepath.Join(d.root, "src", filepath.FromSlash(managedPath)), 32<<20); err == nil && len(raw) > 0 {
			h.ManagedSHA = sum(raw)
		}
	}
	h.Aligned = aligned
	j.SupportSHA = support
	h.Staged = j.Operation == "dev_stage"
	h.Protected = j.Operation == "dev_apply" || h.Staged && parent.Protected
	if j.Operation != "dev_refresh" {
		h.Extension, h.ExtensionSHA = parent.Extension, parent.ExtensionSHA
	}
	if h.Staged {
		h.Baseline = parent.Baseline
		if !parent.Staged {
			h.Baseline = parent.Revision
		}
	}
	if j.Operation == "dev_apply" && j.Kind == "cfe" {
		h.Extension, h.ExtensionSHA = j.Artifact, j.ArtifactSHA
	}
	if j.Operation == "dev_restore" {
		if j.Saved == nil || j.Saved.Staged || j.Saved.Image != j.RestoreSHA || j.Saved.Tree != h.Tree || j.Saved.ManagedSHA != "" && j.Saved.ManagedSHA != h.ManagedSHA {
			return incomplete
		}
		h.Extension, h.ExtensionSHA = j.Saved.Extension, j.Saved.ExtensionSHA
		if e.c.Personal {
			saved, f := e.readPoint(j.Restore)
			if f != nil {
				return f
			}
			if f = e.rewind(ctx, image(d.root), saved, j.RestoreSHA); f != nil {
				return f
			}
			h.Image = j.RestoreSHA
		} else {
			// Opening a file database in Designer may update service bytes. The
			// final restored image is a second byte-for-byte copy of the tested one.
			if !validDir(filepath.Dir(image(d.root))) || os.Remove(image(d.root)) != nil {
				return incomplete
			}
			from := coldImage(e.workDir(strings.TrimPrefix(j.Restore, "backup_")))
			verified, err := copyImage(ctx, from, image(d.root), j.RestoreSHA)
			if err != nil {
				return incomplete
			}
			h.Image = verified
		}
	}
	h.Revision = e.revision(h)
	if !e.current() {
		return denied
	}
	if ctx.Err() != nil {
		return reason(ctx.Err())
	}
	if e.c.Personal {
		j.CommitProof = hashJSON(h)
		if f = e.advance(j, "publish_head"); f != nil {
			return f
		}
	}
	if writeRecord(e.headFile(ws), h) != nil {
		return incomplete
	}
	j.Workspace = ws
	j.Revision = h.Revision
	j.Parent = parent.Revision
	switch j.Operation {
	case "dev_stage":
		j.Effect = "staged"
	case "dev_apply":
		j.Effect = "applied"
	case "dev_restore":
		j.Effect = "restored"
	}
	return nil
}
