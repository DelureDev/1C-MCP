package developer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	backupRequired = &fault{Code: "BACKUP_REQUIRED", Message: "Нужна проверенная резервная копия этой рабочей области до правок. Сверьте backup_id, ревизию и целостность."}
	checkRequired  = &fault{Code: "CHECK_REQUIRED", Message: "Нужно успешное задание dev_check для этой ревизии с обеими проверками configuration и modules."}
)

func coldImage(dir string) string { return filepath.Join(dir, "cold", imageName) }

func discardCold(dir string) {
	if validDir(filepath.Dir(coldImage(dir))) {
		_ = os.Remove(coldImage(dir))
	}
}

// The cold file is never opened by Designer. Re-export a trial restoration
// from it, compare all authorized sources, then seal the evidence.
func (e *Engine) backup(ctx context.Context, j *record, h head, t tree) *fault {
	if h.Staged {
		return backupRequired
	}
	if e.c.Personal {
		existing, f := e.pointForRevision(ctx, h)
		if f != nil {
			return f
		}
		if existing.Backup != "" {
			j.Backup, j.BackupSHA, j.ExportSHA, j.SupportSHA = existing.Backup, existing.BackupSHA, existing.ExportSHA, existing.SupportSHA
			j.Effect = "backup_reused"
			return nil
		}
	}
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	defer e.discardWork(d.root)
	defer func() {
		if j.Effect != "backup_verified" {
			discardCold(d.root)
		}
	}()
	if e.c.Personal {
		p, f := e.readPoint("rolling")
		if f != nil {
			return f
		}
		if f = e.rewind(ctx, image(d.root), p, h.Image); f != nil {
			return f
		}
	}
	if f = e.native(ctx, d, j, "export", "trial", nil); f != nil {
		return f
	}
	actual, f := readExport(e.c, filepath.Join(d.root, "trial"))
	if f != nil || !equalTree(actual, t) {
		return mismatch
	}
	digest := h.Image
	if !e.c.Personal {
		got, err := fileDigest(ctx, coldImage(d.root))
		if err != nil || got != h.Image {
			return incomplete
		}
	}
	support, bad := supportHash(ctx, filepath.Join(d.root, "trial"))
	if bad != nil || h.Tracked && support != h.SupportSHA {
		return supportChanged
	}
	j.SupportSHA = support
	j.Saved = &h
	j.Backup, j.BackupSHA, j.ExportSHA = "backup_"+j.Request, digest, h.Tree
	if e.c.Personal {
		p, f := e.readPoint("rolling")
		if f != nil || p.Image != digest {
			return corruptPoint
		}
		if _, err := os.Lstat(e.pointPath(j.Backup)); !os.IsNotExist(err) {
			return incomplete
		}
		j.CommitProof = hashJSON(p)
		if f = e.advance(j, "publish_backup"); f != nil {
			return f
		}
		if writeRecord(e.pointPath(j.Backup), p) != nil {
			return incomplete
		}
	}
	j.Effect = "backup_verified"
	return nil
}

func (e *Engine) verifiedBackup(ctx context.Context, id, workspace, revision string) (record, *fault) {
	if !idWithPrefix(id, "backup_") {
		return record{}, backupRequired
	}
	b, f := e.read(strings.TrimPrefix(id, "backup_"))
	if f != nil || b.Operation != "dev_backup" || b.State != "completed" || b.Verdict != "passed" || b.Effect != "backup_verified" || b.Workspace != workspace ||
		b.Backup != id || b.Saved == nil || b.Saved.Staged || !b.Saved.Aligned || b.Saved.Workspace != workspace || b.Saved.Revision != b.Revision ||
		e.revision(*b.Saved) != b.Revision || revision != "" && b.Revision != revision || b.BackupSHA != b.Saved.Image || b.ExportSHA != b.Saved.Tree ||
		len(b.Steps) != 1 || b.Steps[0].Kind != "export" || b.Steps[0].Status != "passed" {
		return record{}, backupRequired
	}
	if e.c.Personal {
		p, f := e.readPoint(b.Backup)
		if f != nil || e.verifyPoint(ctx, p, b.BackupSHA) != nil {
			return record{}, backupRequired
		}
		return b, nil
	}
	hash, err := fileDigest(ctx, coldImage(e.workDir(b.Request)))
	if err != nil || hash != b.BackupSHA {
		return record{}, backupRequired
	}
	return b, nil
}

func (e *Engine) passedChecks(job string, h head) bool {
	if !h.Staged || !digestKey.MatchString(h.Baseline) || !idWithPrefix(job, "job_") {
		return false
	}
	stage, f := e.read(h.Request)
	if f != nil || stage.Operation != "dev_stage" || stage.Effect != "staged" || stage.State != "completed" || stage.Bindings != "passed" || stage.Workspace != h.Workspace || stage.Revision != h.Revision {
		return false
	}
	c, f := e.read(strings.TrimPrefix(job, "job_"))
	if f != nil || c.Operation != "dev_check" || c.State != "completed" || c.Verdict != "passed" || c.Workspace != h.Workspace || c.Revision != h.Revision || len(c.Steps) != 2 {
		return false
	}
	good := map[string]bool{}
	for _, s := range c.Steps {
		good[s.Kind] = s.Status == "passed" && s.Exit == 0 && s.Result == "0" && s.Outside == 0
	}
	return good["modules"] && good["configuration"]
}

func applyDigest(j *record, h head) string {
	return hashJSON([]any{j.Profile, h, j.Prepared, j.Expires, j.Kind, j.Backup, j.BackupSHA, j.CheckJob, j.Restore, j.RestoreSHA, j.Artifact, j.ArtifactSHA, j.SourceSHA, j.Name})
}

// All evidence is checked again under the single-writer lock immediately
// before execution. A successful build alone never authorizes UpdateDBCfg.
func (e *Engine) verifyChange(ctx context.Context, j *record, h head) *fault {
	baseline := h.Revision
	if h.Staged {
		baseline = h.Baseline
	}
	if !digestKey.MatchString(baseline) {
		return backupRequired
	}
	b, f := e.verifiedBackup(ctx, j.Backup, h.Workspace, baseline)
	if f != nil {
		return f
	}
	j.BackupSHA = b.BackupSHA
	switch j.Kind {
	case "configuration":
		if !e.c.AllowDatabaseUpdate || j.Artifact != "" || j.ArtifactSHA != "" || j.Restore != "" {
			return denied
		}
		if !e.passedChecks(j.CheckJob, h) {
			return checkRequired
		}
		j.SourceSHA = h.Tree
	case "cfe":
		if !e.c.AllowExtensions || h.Staged || j.CheckJob != "" || j.Restore != "" {
			return denied
		}
		artifact, f := e.built(ctx, j.Artifact, j.ArtifactSHA, h)
		if f != nil {
			return f
		}
		if artifact.Kind != "cfe" {
			return denied
		}
		j.Project, j.SourceSHA, j.Name = artifact.Project, artifact.SourceSHA, artifact.Name
	case "restore":
		// Discarding an unpublished stage may return only to its own
		// verified baseline, with the same explicit restore approval.
		discardStage := e.c.Personal && h.Staged && j.Backup == j.Restore && b.Revision == h.Baseline
		if !e.c.AllowRestore || j.CheckJob != "" || j.Artifact != "" || j.ArtifactSHA != "" || (!discardStage && (h.Staged || j.Backup == j.Restore)) {
			return denied
		}
		restore, f := e.verifiedBackup(ctx, j.Restore, h.Workspace, "")
		if f != nil {
			return f
		}
		if restore.Revision == h.Revision {
			return stale
		}
		j.RestoreSHA, j.Saved, j.SourceSHA = restore.BackupSHA, restore.Saved, restore.ExportSHA
	default:
		return invalid
	}
	return nil
}

func (e *Engine) prepareApply(ctx context.Context, j *record, in Input, h head) *fault {
	j.Kind, j.Backup, j.Restore, j.CheckJob = in.Kind, in.Backup, in.Restore, in.CheckJob
	j.Artifact, j.ArtifactSHA = in.Artifact, in.ArtifactSHA
	op := "dev_apply"
	if in.Kind == "restore" {
		op = "dev_restore"
	}
	if f := e.capacity(op, h); f != nil {
		return f
	}
	if f := e.verifyChange(ctx, j, h); f != nil {
		return f
	}
	if hash, err := fileDigest(ctx, e.checkedImage(h)); err != nil || hash != h.Image {
		return stale
	}
	root := e.workDir(j.Request)
	if !validDir(filepath.Dir(root)) || os.Mkdir(root, 0700) != nil || !validDir(root) {
		return incomplete
	}
	j.Prepared = "prepared_" + j.Request
	j.Expires = time.Now().Add(previewTTL).Unix()
	j.ApprovalSHA = applyDigest(j, h)
	j.Effect = "prepared"
	return nil
}

func (e *Engine) apply(ctx context.Context, j *record, in Input, h head, t tree) *fault {
	p, f := e.read(strings.TrimPrefix(in.Prepared, "prepared_"))
	if f != nil || p.Operation != "dev_prepare_apply" || p.State != "completed" || p.Verdict != "passed" || p.Prepared != in.Prepared ||
		p.Workspace != h.Workspace || p.Revision != h.Revision || p.ApprovalSHA != in.ApprovalSHA || p.Expires <= time.Now().Unix() || applyDigest(&p, h) != p.ApprovalSHA {
		return stale
	}
	if (j.Operation == "dev_restore") != (p.Kind == "restore") {
		return denied
	}
	if f = e.consent(p, "", false); f != nil {
		return f
	}
	if f = e.verifyChange(ctx, &p, h); f != nil {
		return f
	}
	if applyDigest(&p, h) != p.ApprovalSHA {
		return stale
	}
	j.Kind, j.Backup, j.BackupSHA, j.Restore, j.RestoreSHA = p.Kind, p.Backup, p.BackupSHA, p.Restore, p.RestoreSHA
	j.Name, j.Project, j.SourceSHA, j.Artifact, j.ArtifactSHA = p.Name, p.Project, p.SourceSHA, p.Artifact, p.ArtifactSHA
	j.Prepared, j.CheckJob, j.Saved = p.Prepared, p.CheckJob, p.Saved
	if p.Kind == "restore" {
		if hash, err := fileDigest(ctx, e.checkedImage(h)); err != nil || hash != h.Image {
			return stale
		}
		t, f = readExport(e.c, filepath.Join(e.workDir(p.Saved.Request), "src"))
		if f != nil || treeDigest(t) != p.SourceSHA {
			return mismatch
		}
	}
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	defer func() {
		if j.Effect == "scratch_only" {
			e.discardWork(d.root)
		}
	}()
	if p.Kind == "cfe" {
		pkg, f := e.loadProject(p.Project, p.SourceSHA, h)
		if f != nil {
			return f
		}
		if pkg.Kind != "cfe" || pkg.Name != p.Name {
			return stale
		}
		d.pkg, d.artifactSHA, d.baseTree = pkg, p.ArtifactSHA, t
		src := artifactFile(e.workDir(strings.TrimPrefix(p.Artifact, "artifact_")), "cfe")
		if _, err := copyImage(ctx, src, artifactFile(d.root, "cfe"), p.ArtifactSHA); err != nil {
			return stale
		}
		if f = e.extensionTarget(ctx, d, j); f != nil {
			return f
		}
		if f = e.steps(ctx, d, j, [2]string{"extension-load", "load"}, [2]string{"extension-check", "syntax"}, [2]string{"extension-preflight", "compat"}, [2]string{"extension-export", "review"}); f != nil {
			return f
		}
		round, f := packageFiles(filepath.Join(d.root, "review"), true)
		if f != nil || comparePackage(pkg, round) != nil {
			return mismatch
		}
	}
	if p.Expires <= time.Now().Unix() || !e.current() || ctx.Err() != nil {
		return stale
	}
	if f = e.consent(p, "", true); f != nil {
		return f
	}
	j.Effect = "unknown"
	d.authorized = true
	switch p.Kind {
	case "configuration":
		if f = e.native(ctx, d, j, "database-apply", "apply", nil); f != nil {
			return f
		}
	case "cfe":
		if f = e.steps(ctx, d, j, [2]string{"extension-apply", "apply"}, [2]string{"extension-export", "installed"}); f != nil {
			return f
		}
		round, f := packageFiles(filepath.Join(d.root, "installed"), true)
		if f != nil || comparePackage(d.pkg, round) != nil {
			return mismatch
		}
		j.ExportSHA = treeDigest(round)
		j.ExtensionUUID = extensionUUID(projectTree{Files: round})
	}
	return e.publish(ctx, j, d, h, t)
}
