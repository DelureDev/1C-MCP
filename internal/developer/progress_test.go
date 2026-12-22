package developer

import (
	"context"
	"slices"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

func TestPriorNativeDiagnosticsAreVisibleDuringNextStep(t *testing.T) {
	waiting, resume := make(chan struct{}), make(chan struct{})
	e := testEngine(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
		if slices.Contains(args, "/CheckModules") {
			close(waiting)
			select {
			case <-ctx.Done():
				return -1, ctx.Err()
			case <-resume:
			}
		}
		return fileDesigner(ctx, exe, args, root)
	}, false)
	s := task(t, e, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Request = domain.CallID()
	in.Checks = []string{"configuration", "modules"}
	first := call[Status](t, e, "dev_check", in)
	select {
	case <-waiting:
	case <-time.After(4 * time.Second):
		t.Fatal("second check did not start")
	}
	progress := call[Status](t, e, "dev_status", Input{Job: first.Job})
	if progress.State != "running" || progress.Phase != "modules" || progress.IssueCount != 1 || !slices.Equal(progress.Results, []string{"issues"}) || progress.Verdict != "failed" {
		t.Fatalf("diagnostic unavailable: %+v", progress)
	}
	p := call[Page](t, e, "dev_result", Input{Job: first.Job, Result: "issues"})
	if len(p.Issues) != 1 || p.Issues[0].Source != "configuration" || p.Issues[0].Handler != "Опечатка" {
		t.Fatal("wrong diagnostic")
	}
	close(resume)
	last := waitJob(t, e, first)
	if last.State != "completed" || last.Verdict != "failed" || last.IssueCount != 1 || !slices.Equal(last.Results, []string{"issues"}) {
		t.Fatalf("lost or duplicated issues: %+v", last)
	}
}
