package developer

import (
	"os"
	"path/filepath"
	"testing"

	"onec-mcp/internal/domain"
)

func occupy(t *testing.T, e *Engine, n int) {
	t.Helper()
	for range n {
		dir := e.workDir(domain.CallID())
		must(t, os.MkdirAll(filepath.Join(dir, "base"), 0700))
		must(t, writeNew(image(dir), []byte("retained")))
	}
}

func TestReserveRollbackCapacityBeforeApprovingUpdate(t *testing.T) {
	for _, kept := range []int{6, 7, 8} {
		e := changesEngine(t, func(args []string) (int, error) { return -1, denied })
		s := task(t, e, "dev_snapshot", Input{})
		b := backupFor(t, e, s)
		st := task(t, e, "dev_stage", preview(t, e, s))
		occupy(t, e, kept-3)
		check := fromJob(st)
		check.Checks = []string{"configuration", "modules"}
		in := fromJob(st)
		in.CheckJob = task(t, e, "dev_check", check).Job
		in.Kind = "configuration"
		in.Backup = b.Backup
		expectRequestFault(t, e, "dev_prepare_apply", in, "DEV_LIMIT")
	}
}

func TestSnapshotCannotConsumeLastRestoreSlots(t *testing.T) {
	e := changesEngine(t, func(args []string) (int, error) {
		return 0, response(args, "0", "Принятие изменений... Обновление конфигурации успешно завершено")
	})
	s := task(t, e, "dev_snapshot", Input{})
	original := backupFor(t, e, s)
	st := task(t, e, "dev_stage", preview(t, e, s))
	occupy(t, e, 2)
	p := prepDB(t, e, st, original)
	applied := task(t, e, "dev_apply", approvedInput(t, e, p))
	expectRequestFault(t, e, "dev_snapshot", Input{}, "DEV_LIMIT")
	saved := backupFor(t, e, applied)
	expectRequestFault(t, e, "dev_snapshot", Input{}, "DEV_LIMIT")
	expectRequestFault(t, e, "dev_backup", fromJob(applied), "DEV_LIMIT")
	revert := fromJob(applied)
	revert.Kind = "restore"
	revert.Backup = saved.Backup
	revert.Restore = original.Backup
	prepared := task(t, e, "dev_prepare_apply", revert)
	restored := task(t, e, "dev_restore", approvedInput(t, e, prepared))
	if restored.Effect != "restored" {
		t.Fatal(restored)
	}
	expectRequestFault(t, e, "dev_snapshot", Input{}, "DEV_LIMIT")
}
