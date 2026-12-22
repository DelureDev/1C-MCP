package developer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"onec-mcp/internal/domain"
)

func changesEngine(t *testing.T, apply func([]string) (int, error)) *Engine {
	t.Helper()
	o := testTemplate(t)
	o.AllowDatabaseUpdate = true
	o.AllowRestore = true
	src := testExport()
	src[formFile] = []byte(xmlPrefix + "Опечатка" + xmlSuffix)
	must(t, writeRecord(o.Source, src))
	return reopen(t, createTestProfile(t, o), func(ctx context.Context, exe string, args []string, root string) (int, error) {
		if slices.Contains(args, "/UpdateDBCfg") {
			if filepath.Join(root, "base") != argAfter(args, "/F") || filepath.Base(filepath.Dir(root)) != "work" || slices.Contains(args, "-Extension") {
				return 1, denied
			}
			return apply(args)
		}
		return fileDesigner(ctx, exe, args, root)
	})
}

func backupFor(t *testing.T, e *Engine, s Status) Status {
	t.Helper()
	b := task(t, e, "dev_backup", fromJob(s))
	if b.Backup != "backup_"+b.Request || !digestKey.MatchString(b.BackupSHA) || b.Effect != "backup_verified" || b.Revision != s.Revision || b.Verdict != "passed" {
		t.Fatal(b)
	}
	if len(b.Steps) != 1 || b.Steps[0].Kind != "export" {
		t.Fatal("no trial restore")
	}
	return b
}
func prepDB(t *testing.T, e *Engine, s, b Status) Status {
	t.Helper()
	req := fromJob(s)
	req.Checks = []string{"configuration", "modules"}
	checked := task(t, e, "dev_check", req)
	in := fromJob(s)
	in.Kind = "configuration"
	in.Backup = b.Backup
	in.CheckJob = checked.Job
	p := task(t, e, "dev_prepare_apply", in)
	if p.Prepared != "prepared_"+p.Request || !digestKey.MatchString(p.ApprovalSHA) || p.Expires == 0 || p.Effect != "prepared" || p.BackupSHA != b.BackupSHA || checked.Verdict != "passed" {
		t.Fatal(checked, p)
	}
	return p
}
func approvedInput(t *testing.T, e *Engine, p Status) Input {
	t.Helper()
	if f := Approve(t.Context(), e.path, p.Job, p.ApprovalSHA, ""); f != nil {
		t.Fatal(f)
	}
	in := fromJob(p)
	in.Prepared = p.Prepared
	in.ApprovalSHA = p.ApprovalSHA
	in.Request = domain.CallID()
	return in
}
func TestApplyBackupAndRollbackChain(t *testing.T) {
	runs := 0
	e := changesEngine(t, func(args []string) (int, error) {
		runs++
		return 0, response(args, "0", "Принятие изменений...\r\n\r\nОбновление конфигурации успешно завершено")
	})
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	st := task(t, e, "dev_stage", preview(t, e, s))
	in := fromJob(st)
	in.Kind = "configuration"
	in.Backup = b.Backup
	expectRequestFault(t, e, "dev_prepare_apply", in, "CHECK_REQUIRED")
	check := fromJob(st)
	check.Checks = []string{"modules"}
	in.CheckJob = task(t, e, "dev_check", check).Job
	expectRequestFault(t, e, "dev_prepare_apply", in, "CHECK_REQUIRED")
	p := prepDB(t, e, st, b)
	a := fromJob(st)
	a.Prepared = p.Prepared
	a.ApprovalSHA = p.ApprovalSHA
	expectRequestFault(t, e, "dev_apply", a, "LOCAL_APPROVAL_REQUIRED")
	if f := Approve(t.Context(), e.path, p.Job, digestOf("different"), ""); f == nil {
		t.Fatal("wrong consent")
	}
	a = approvedInput(t, e, p)
	wrong := a
	wrong.Request = domain.CallID()
	expectRequestFault(t, e, "dev_restore", wrong, "DEV_DENIED")
	if runs != 0 {
		t.Fatal("early update")
	}
	res := task(t, e, "dev_apply", a)
	if res.Effect != "applied" || res.Parent != st.Revision || res.Revision == st.Revision || runs != 1 {
		t.Fatal(res)
	}
	if j := task(t, e, "dev_apply", a); j.Job != res.Job || runs != 1 {
		t.Fatal("replayed update")
	}
	b2 := backupFor(t, e, res)
	revert := fromJob(res)
	revert.Kind = "restore"
	revert.Backup = b2.Backup
	revert.Restore = b.Backup
	r := task(t, e, "dev_prepare_apply", revert)
	restored := task(t, e, "dev_restore", approvedInput(t, e, r))
	if restored.Effect != "restored" || restored.Parent != res.Revision || restored.Revision == s.Revision || runs != 1 {
		t.Fatal(restored)
	}
	h, src, f := e.snapshot(fromJob(restored))
	if f != nil || h.Staged || h.Image != b.BackupSHA || string(src[formFile]) != xmlPrefix+"Опечатка"+xmlSuffix {
		t.Fatal(h, f)
	}
	if _, err := os.Stat(image(e.workDir(res.Request))); err != nil {
		t.Fatal("destroyed previous revision")
	}
}
func TestUnknownUpdateQuarantinesOtherEffects(t *testing.T) {
	calls := 0
	e := changesEngine(t, func(args []string) (int, error) { calls++; return 0, response(args, "0", "warning after update") })
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	st := task(t, e, "dev_stage", preview(t, e, s))
	p := prepDB(t, e, st, b)
	in := approvedInput(t, e, p)
	j := waitJob(t, e, call[Status](t, e, "dev_apply", in))
	if j.State != "unknown" || j.Effect != "unknown" || calls != 1 {
		t.Fatal(j)
	}
	e.Close()
	e = reopen(t, e.path, e.run)
	if got := call[Status](t, e, "dev_apply", in); got.State != "unknown" || got.Job != j.Job {
		t.Fatal("lost unknown")
	}
	in.Request = domain.CallID()
	expectRequestFault(t, e, "dev_apply", in, "EFFECT_UNKNOWN")
	if calls != 1 {
		t.Fatal("unsafe retry")
	}
	if _, _, f := e.snapshot(fromJob(st)); f != nil {
		t.Fatal("parent lost")
	}
}
func TestBackupAndReviewAreBoundToWorkspaceAndBytes(t *testing.T) {
	e := changesEngine(t, func(args []string) (int, error) { return -1, denied })
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	other := task(t, e, "dev_snapshot", Input{})
	b2 := backupFor(t, e, other)
	st := task(t, e, "dev_stage", preview(t, e, s))
	p := prepDB(t, e, st, b)
	invalid := fromJob(st)
	invalid.Kind = "configuration"
	invalid.CheckJob = p.CheckJob
	invalid.Backup = b2.Backup
	expectRequestFault(t, e, "dev_prepare_apply", invalid, "BACKUP_REQUIRED")
	run := approvedInput(t, e, p)
	must(t, os.WriteFile(coldImage(e.workDir(b.Request)), []byte("corrupt backup"), 0600))
	expectRequestFault(t, e, "dev_apply", run, "BACKUP_REQUIRED")
	if _, _, f := e.snapshot(fromJob(st)); f != nil {
		t.Fatal("lost staged copy")
	}
}
