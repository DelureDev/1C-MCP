package developer

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"onec-mcp/internal/domain"
)

func personalFixture(t *testing.T, run executor) *Engine {
	t.Helper()
	o := testTemplate(t)
	o.AllowDatabaseUpdate = true
	o.AllowRestore = true
	o.Personal = true
	src := testExport()
	src[formFile] = []byte(xmlPrefix + "Опечатка" + xmlSuffix)
	must(t, writeRecord(o.Source, src))
	if run == nil {
		run = personalDesigner
	}
	return reopen(t, createTestProfile(t, o), run)
}
func personalDesigner(ctx context.Context, exe string, args []string, root string) (int, error) {
	if slices.Contains(args, "/UpdateDBCfg") {
		return 0, response(args, "0", "Принятие изменений...\r\n\r\nОбновление конфигурации успешно завершено")
	}
	return fileDesigner(ctx, exe, args, root)
}
func requireOne(t *testing.T, e *Engine, want string) {
	t.Helper()
	count := 0
	must(t, filepath.WalkDir(e.c.Root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == imageName {
			count++
			if path != image(e.c.Root) {
				t.Error("stranded checkout", path)
			}
		}
		return nil
	}))
	got, err := fileDigest(t.Context(), image(e.c.Root))
	if err != nil || count != 1 || want != "" && want != got {
		t.Fatalf("working file (%d) got %q want %q err %v", count, got, want, err)
	}
	if _, err := os.Lstat(e.loanPath()); !os.IsNotExist(err) {
		t.Fatal("unsettled transfer")
	}
}

func TestPersonalOneDatabaseAcrossJobsAndRestart(t *testing.T) {
	e := personalFixture(t, nil)
	requireOne(t, e, e.c.SeedSHA)
	s := task(t, e, "dev_snapshot", Input{})
	requireOne(t, e, e.c.SeedSHA)
	plan := preview(t, e, s)
	expectRequestFault(t, e, "dev_stage", plan, "BACKUP_REQUIRED")
	b := backupFor(t, e, s)
	b2 := task(t, e, "dev_backup", fromJob(s))
	if b2.Effect != "backup_reused" || b2.Backup != b.Backup || len(b2.Steps) != 0 {
		t.Fatal(b2)
	}
	plan.Request = domain.CallID()
	st := task(t, e, "dev_stage", plan)
	prep := prepDB(t, e, st, b)
	a := task(t, e, "dev_apply", approvedInput(t, e, prep))
	requireOne(t, e, "")
	e.Close()
	e = reopen(t, e.path, personalDesigner)
	reopened := task(t, e, "dev_snapshot", Input{})
	if reopened.Effect != "resumed" || len(reopened.Steps) != 0 || reopened.Workspace != s.Workspace || reopened.Revision != a.Revision {
		t.Fatal(reopened)
	}
	save := backupFor(t, e, a)
	r := fromJob(a)
	r.Kind = "restore"
	r.Backup = save.Backup
	r.Restore = b.Backup
	restored := task(t, e, "dev_restore", approvedInput(t, e, task(t, e, "dev_prepare_apply", r)))
	if restored.Effect != "restored" || restored.Workspace != s.Workspace {
		t.Fatal(restored)
	}
	requireOne(t, e, b.BackupSHA)
	status := call[map[string]any](t, e, "dev_workspace", Input{})
	if status["state"] != "ready" || status["checkpoint_count"] != 2 || status["revision"] != restored.Revision {
		t.Fatal(status)
	}
}
func TestPersonalDetectManualChangesAndInvalidatePlan(t *testing.T) {
	e := personalFixture(t, nil)
	s := task(t, e, "dev_snapshot", Input{})
	plan := preview(t, e, s)
	src := testExport()
	must(t, writeRecord(image(e.c.Root), src))
	changed, err := fileDigest(t.Context(), image(e.c.Root))
	must(t, err)
	expectRequestFault(t, e, "dev_stage", plan, "EXTERNAL_CHANGE")
	expectRequestFault(t, e, "dev_snapshot", Input{}, "EXTERNAL_CHANGE")
	status := call[map[string]any](t, e, "dev_workspace", Input{})
	if status["state"] != "external_change" || status["image_sha256"] != changed {
		t.Fatal(status)
	}
	req := fromJob(s)
	req.SourceSHA = digestOf("stale")
	expectRequestFault(t, e, "dev_refresh", req, "EXTERNAL_CHANGE")
	req.SourceSHA = changed
	fresh := task(t, e, "dev_refresh", req)
	if fresh.Effect != "refreshed" || fresh.Revision == s.Revision || fresh.Workspace != s.Workspace {
		t.Fatal(fresh)
	}
	plan.Request = domain.CallID()
	expectRequestFault(t, e, "dev_stage", plan, "STALE_PLAN")
	requireOne(t, e, changed)
}
func TestPersonalServiceBytesAndPartialMutationAreRewound(t *testing.T) {
	e := personalFixture(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
		if slices.Contains(args, "/LoadConfigFromFiles") {
			must(t, os.WriteFile(image(root), []byte("partial"), 0600))
			return 1, denied
		}
		rc, err := personalDesigner(ctx, exe, args, root)
		if slices.Contains(args, "/CheckModules") {
			must(t, os.WriteFile(image(root), bytes.Repeat([]byte{7}, 3*blockSize+35), 0600))
		}
		return rc, err
	})
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	req := fromJob(s)
	req.Checks = []string{"modules"}
	task(t, e, "dev_check", req)
	requireOne(t, e, b.BackupSHA)
	j := waitJob(t, e, call[Status](t, e, "dev_stage", preview(t, e, s)))
	if j.State != "failed" || j.Effect != "rolled_back" {
		t.Fatal(j)
	}
	requireOne(t, e, b.BackupSHA)
	if r := task(t, e, "dev_snapshot", Input{}); r.Revision != s.Revision {
		t.Fatal(r)
	}
}
func TestPersonalBlocksReuseAndCorruption(t *testing.T) {
	e := personalFixture(t, nil)
	file := image(e.c.Root)
	raw := bytes.Repeat([]byte("abcd"), blockSize)
	must(t, os.WriteFile(file, raw, 0600))
	p, f := e.capture(t.Context(), file, sum(raw))
	if f != nil {
		t.Fatal(f)
	}
	if len(p.Blocks) != 4 || p.Blocks[0] != p.Blocks[3] {
		t.Fatal(p)
	}
	must(t, writeRecord(e.pointPath("backup_"+domain.CallID()), p))
	raw[blockSize+3]++
	must(t, os.WriteFile(file, raw, 0600))
	p, f = e.capture(t.Context(), file, sum(raw))
	if f != nil {
		t.Fatal(f)
	}
	if _, n, f := e.blockUsage(); f != nil || n != 2 {
		t.Fatal(n, f)
	}
	must(t, os.WriteFile(e.blockPath(p.Blocks[1]), []byte("bad"), 0600))
	if _, f = e.capture(t.Context(), file, sum(raw)); f != corruptPoint {
		t.Fatal(f)
	}
	requireOne(t, e, sum(raw))
}

func TestPersonalDiscardOnlyOwnUnappliedStage(t *testing.T) {
	e := personalFixture(t, nil)
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	stage := task(t, e, "dev_stage", preview(t, e, s))
	revert := fromJob(stage)
	revert.Kind = "restore"
	revert.Backup = b.Backup
	revert.Restore = b.Backup
	p := task(t, e, "dev_prepare_apply", revert)
	noConsent := fromJob(stage)
	noConsent.Prepared = p.Prepared
	noConsent.ApprovalSHA = p.ApprovalSHA
	expectRequestFault(t, e, "dev_restore", noConsent, "LOCAL_APPROVAL_REQUIRED")
	restored := task(t, e, "dev_restore", approvedInput(t, e, p))
	if restored.Effect != "restored" || restored.Parent != stage.Revision {
		t.Fatal(restored)
	}
	requireOne(t, e, b.BackupSHA)
}

// Recreate the window after publishing the durable receipt and before
// removing its pending marker. No scheduler timing is required.
func TestPersonalTerminalReceiptHandoff(t *testing.T) {
	owner := personalFixture(t, nil)
	s := task(t, owner, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Request = domain.CallID()
	b := task(t, owner, "dev_backup", in)
	owner.wg.Wait()
	reader := reopen(t, owner.path, personalDesigner)
	lock, err := tryLock(owner.c.Root)
	must(t, err)
	defer lock.Close()
	name := filepath.Join(owner.c.Root, "pending.json")
	must(t, writeRecord(name, b.Request))
	for _, j := range []Status{
		call[Status](t, reader, "dev_status", Input{Job: b.Job}),
		call[Status](t, reader, "dev_backup", in),
	} {
		if j.Job != b.Job || j.State != "running" || j.Phase != "finalizing" || j.Operation != "dev_backup" ||
			j.Backup != "" || j.Error != nil || j.Verdict != "not_run" || len(j.Results) != 0 {
			t.Fatalf("premature receipt or incorrect replay: %+v", j)
		}
	}
	changed := in
	changed.Revision = digestOf("different request")
	wantFault(t, reader, "dev_backup", changed, conflict)
	if old := call[Status](t, reader, "dev_status", Input{Job: s.Job}); old.State != "completed" || old.Revision != s.Revision {
		t.Fatal("unrelated receipt hidden", old)
	}
	if _, err := os.Stat(name); err != nil {
		t.Fatal("reader removed the active marker", err)
	}
	// The receipt must also stay private between moving pending.json and
	// closing the writer handle, even if the worker is descheduled here.
	if f := owner.finishPending(b.Request); f != nil {
		t.Fatal(f)
	}
	if _, err := os.Lstat(name); !os.IsNotExist(err) {
		t.Fatal("pending not handed off", err)
	}
	if _, err := os.Lstat(owner.finishingPath(b.Request)); err != nil {
		t.Fatal("missing handoff marker", err)
	}
	for _, j := range []Status{
		call[Status](t, reader, "dev_status", Input{Job: b.Job}),
		call[Status](t, reader, "dev_backup", in),
	} {
		if j.State != "running" || j.Phase != "finalizing" || j.Backup != "" {
			t.Fatalf("early publication after move: %+v", j)
		}
	}
	must(t, lock.Close())
	// A crash can also leave just the final receipt and marker behind.
	after := call[Status](t, reader, "dev_status", Input{Job: b.Job})
	if after.State != "completed" || after.Backup != b.Backup || after.Request != b.Request {
		t.Fatal("receipt lost after owner exited", after)
	}
	if _, err := os.Lstat(owner.finishingPath(b.Request)); !os.IsNotExist(err) {
		t.Fatal("stale handoff marker", err)
	}
	again := task(t, reader, "dev_backup", fromJob(s))
	if again.Effect != "backup_reused" || again.Backup != b.Backup || len(again.Steps) != 0 {
		t.Fatal("extra backup or extra operation", again)
	}
}
