package developer

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"onec-mcp/internal/domain"
)

func simulateCut(t *testing.T, e *Engine, req string) {
	t.Helper()
	// Never overlap the synthetic cut with the real writer's final cleanup.
	e.wg.Wait()
	r, f := e.read(req)
	if f != nil {
		t.Fatal(f)
	}
	r.State, r.Verdict, r.Phase, r.Effect = "running", "not_run", "publish_backup", "scratch_only"
	if r.Operation == "dev_stage" {
		r.Phase = "publish_head"
		r.Revision = r.Parent
		r.Parent = ""
		r.Effect = "unknown"
	}
	must(t, e.save(r))
	must(t, writeRecord(filepath.Join(e.c.Root, "pending.json"), req))
}

func TestPersonalCommittedPointInterruptedBeforeReceipt(t *testing.T) {
	e := personalFixture(t, nil)
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	p, f := e.readPoint(b.Backup)
	if f != nil {
		t.Fatal(f)
	}
	simulateCut(t, e, b.Request)
	st := call[map[string]any](t, e, "dev_workspace", Input{})
	if st["state"] != "recovery_required" || st["request_id"] != b.Request || st["image_sha256"] != p.Image {
		t.Fatal(st)
	}
	if f = Recover(t.Context(), e.path, b.Request, digestOf("stale")); f != stale {
		t.Fatal(f)
	}
	if f = Recover(t.Context(), e.path, b.Request, b.BackupSHA); f != nil {
		t.Fatal(f)
	}
	if _, f = e.verifiedBackup(t.Context(), b.Backup, s.Workspace, s.Revision); f != nil {
		t.Fatal(f)
	}
	again := task(t, e, "dev_backup", fromJob(s))
	if again.Effect != "backup_reused" || again.Backup != b.Backup {
		t.Fatal(again)
	}
	if f = Recover(t.Context(), e.path, b.Request, b.BackupSHA); f != denied {
		t.Fatal("already recovered", f)
	}
	requireOne(t, e, b.BackupSHA)
}

func TestPersonalCommittedHeadInterruptedBeforeReceipt(t *testing.T) {
	e := personalFixture(t, nil)
	s := task(t, e, "dev_snapshot", Input{})
	b := backupFor(t, e, s)
	stage := task(t, e, "dev_stage", preview(t, e, s))
	simulateCut(t, e, stage.Request)
	actual, err := fileDigest(t.Context(), image(e.c.Root))
	must(t, err)
	if f := Recover(t.Context(), e.path, stage.Request, actual); f != nil {
		t.Fatal(f)
	}
	state := task(t, e, "dev_snapshot", Input{})
	if state.Revision != stage.Revision {
		t.Fatal(state)
	}
	_ = prepDB(t, e, state, b)
	requireOne(t, e, actual)
}

func TestPersonalInterruptedNativeNoReplay(t *testing.T) {
	for _, claimed := range []bool{false, true} {
		t.Run(map[bool]string{true: "claimed", false: "manual-edit-before-claim"}[claimed], func(t *testing.T) {
			e := personalFixture(t, nil)
			snap := task(t, e, "dev_snapshot", Input{})
			id := domain.CallID()
			root := e.workDir(id)
			must(t, os.MkdirAll(filepath.Join(root, "base"), 0700))
			j := record{Status: Status{Request: id, Operation: "dev_test", Job: "job_" + id, Workspace: snap.Workspace, Revision: snap.Revision, State: "running", Phase: "test"}, Profile: e.c.fingerprint}
			must(t, e.save(j))
			must(t, writeRecord(filepath.Join(e.c.Root, "pending.json"), id))
			l := loan{Request: id, Profile: e.c.fingerprint, Image: e.c.SeedSHA, Claimed: claimed}
			l.Checksum = hashJSON(l)
			must(t, writeRecord(e.loanPath(), l))
			must(t, renameImage(image(e.c.Root), image(root)))
			actual := []byte("file changed while checkout in progress")
			must(t, os.WriteFile(image(root), actual, 0600))
			if f := Recover(t.Context(), e.path, id, sum(actual)); f != nil {
				t.Fatal(f)
			}
			expected := sum(actual)
			if claimed {
				expected = e.c.SeedSHA
			}
			requireOne(t, e, expected)
			old := call[Status](t, e, "dev_status", Input{Request: id})
			if old.State != "failed" || old.Phase != "reconciled" {
				t.Fatal(old)
			}
		})
	}
}

func TestPersonalOrphanBlocksAreReclaimedEvenBeforeFailedCapture(t *testing.T) {
	e := personalFixture(t, nil)
	s := task(t, e, "dev_snapshot", Input{})
	backup := backupFor(t, e, s)
	orphan := e.blockPath(digestOf("aborted"))
	must(t, writeNew(orphan, []byte("unfinished")))
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, f := e.capture(canceled, image(e.c.Root), digestOf("future")); f == nil {
		t.Fatal("cancelled capture accepted")
	}
	if _, err := os.Lstat(orphan); !os.IsNotExist(err) {
		t.Fatal("uncommitted block still counted")
	}
	if _, f := e.verifiedBackup(t.Context(), backup.Backup, s.Workspace, s.Revision); f != nil {
		t.Fatal(f)
	}
}
