package developer

import (
	"context"
	"strings"
	"time"
)

func previewDigest(j *record) string {
	return hashJSON([]any{j.Profile, j.Workspace, j.Revision, j.Plan, j.Candidate, j.Expires, j.Edits, j.Changes})
}
func (e *Engine) plan(j *record, before tree, edits []Edit) *fault {
	next, diff, f := prepare(e.c.Scopes, before, edits)
	if f != nil {
		return f
	}
	j.Edits = edits
	j.Changes = diff
	j.Candidate = treeDigest(next)
	j.Plan = "plan_" + j.Request
	j.Expires = time.Now().Add(previewTTL).Unix()
	j.Preview = previewDigest(j)
	if _, f := bounded(Page{Workspace: j.Workspace, Revision: j.Revision, Total: len(diff), Diff: diff, PlanHash: j.Preview, Candidate: j.Candidate}); f != nil {
		return f
	}
	if !e.current() {
		return denied
	}
	j.Results = []string{"diff"}
	return nil
}

func (e *Engine) stage(ctx context.Context, j *record, in Input, h head, before tree) *fault {
	r, f := e.read(strings.TrimPrefix(in.Plan, "plan_"))
	if f != nil || r.Operation != "dev_plan" || r.State != "completed" || r.Plan != in.Plan || r.Workspace != h.Workspace || r.Revision != h.Revision ||
		r.Expires <= time.Now().Unix() || r.Preview != in.PlanHash || r.Preview != previewDigest(&r) {
		return stale
	}
	next, changes, f := prepare(e.c.Scopes, before, r.Edits)
	if f != nil || r.Candidate != treeDigest(next) || hashJSON(changes) != hashJSON(r.Changes) {
		return stale
	}
	if e.c.Personal && !h.Staged {
		if b, f := e.pointForRevision(ctx, h); f != nil || b.Backup == "" {
			return backupRequired
		}
	}
	j.Plan = r.Plan
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	defer func() {
		if j.Effect == "scratch_only" {
			e.discardWork(d.root)
		}
	}()
	files, f := writeDelta(d.root, e.c.Scopes, before, next)
	if f != nil {
		return f
	}
	if r.Expires <= time.Now().Unix() {
		return stale
	}
	d.delta = next
	// No mutable work is performed in the parent directory. If anything fails
	// after starting the import, quarantine this attempt instead of retrying.
	j.Effect = "unknown"
	if f := e.native(ctx, d, j, "load", "stage", files); f != nil {
		return f
	}
	return e.publish(ctx, j, d, h, next)
}
func (e *Engine) execute(ctx context.Context, j *record, in Input) *fault {
	if j.Operation == "dev_snapshot" {
		if e.c.Personal {
			if done, f := e.resume(ctx, j); done || f != nil {
				return f
			}
		}
		d, f := e.clone(ctx, j, head{})
		if f != nil {
			return f
		}
		if f = e.publish(ctx, j, d, head{}, nil); f != nil {
			e.discardWork(d.root)
		}
		return f
	}
	if f := e.advance(j, "read"); f != nil {
		return f
	}
	h, t, f := e.snapshot(in)
	if f != nil {
		return f
	}
	if j.Operation == "dev_refresh" {
		return e.refresh(ctx, j, h, in.SourceSHA)
	}
	if f := e.ensureImage(ctx, h); f != nil {
		return f
	}
	switch j.Operation {
	case "dev_debug_host":
		return e.startHost(ctx, j, h, t)
	case "dev_plan":
		return e.plan(j, t, in.Edits)
	case "dev_backup":
		return e.backup(ctx, j, h, t)
	case "dev_prepare_apply":
		return e.prepareApply(ctx, j, in, h)
	case "dev_apply", "dev_restore":
		return e.apply(ctx, j, in, h, t)
	case "dev_test":
		return e.runSuite(ctx, j, in, h)
	case "dev_extension_snapshot", "dev_extension_identity":
		return e.inspectExtension(ctx, j, in, h)
	case "dev_project":
		return e.project(j, in)
	case "dev_build":
		return e.build(ctx, j, in, h, t)
	case "dev_stage":
		return e.stage(ctx, j, in, h, t)
	case "dev_check":
		d, f := e.clone(ctx, j, h)
		if f != nil {
			return f
		}
		defer e.discardWork(d.root)
		for _, kind := range in.Checks {
			if f = e.native(ctx, d, j, kind, kind, nil); f != nil {
				return f
			}
		}
		if !e.current() {
			return denied
		}
		return nil
	}
	return denied
}
