package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

func wantFault(t *testing.T, e *Engine, op string, in Input, expect *fault) {
	t.Helper()
	if in.Target == "" {
		in.Target = "lesson"
	}
	if _, f := e.Call(t.Context(), op, in); f == nil || f.Code != expect.Code {
		t.Fatalf("%s wanted %s got %v", op, expect.Code, f)
	}
}
func rejected(t *testing.T, e *Engine, op string, in Input, code string) Status {
	t.Helper()
	r := waitJob(t, e, call[Status](t, e, op, in))
	if r.Error == nil || r.Error.Code != code || r.Verdict != "blocked" || r.State == "completed" {
		t.Fatalf("%s expected %s, got %+v", op, code, r)
	}
	return r
}

func TestReadOnlyBoundariesAndRevocation(t *testing.T) {
	e := testEngine(t, fileDesigner, true)
	if len(e.Tools()) != 6 || slices.Contains(e.Tools(), "dev_plan") || slices.Contains(e.Tools(), "dev_stage") {
		t.Fatal(e.Tools())
	}
	for _, op := range []string{"dev_stage", "dev_plan", "dev_apply", "dev_run", "apply_change"} {
		wantFault(t, e, op, Input{}, denied)
	}
	wantFault(t, e, "dev_snapshot", Input{Target: "elsewhere", Request: domain.CallID()}, denied)
	wantFault(t, e, "dev_status", Input{Job: "job_../../file"}, invalid)
	wantFault(t, e, "dev_status", Input{Request: domain.CallID(), Job: "job_" + domain.CallID()}, invalid)
	s := task(t, e, "dev_snapshot", Input{})
	i := fromJob(s)
	i.Module = example
	i.View = "procedure"
	i.Procedure = "Старое"
	wantFault(t, e, "dev_inspect", i, denied)
	i.View = "events"
	i.Procedure = ""
	i.Limit = 1
	a := call[Page](t, e, "dev_inspect", i)
	if a.Total != 2 || a.Next != 1 || len(a.Events) != 1 {
		t.Fatal("bad page")
	}
	i.Offset = a.Next
	b := call[Page](t, e, "dev_inspect", i)
	if b.Next != 0 || len(b.Events) != 1 || b.Events[0].ID == a.Events[0].ID {
		t.Fatal("bad next page")
	}
	i.Limit = 51
	wantFault(t, e, "dev_inspect", i, invalid)
	i.Limit = 5
	i.Module = "Документ.Другой.Форма.Основная"
	wantFault(t, e, "dev_inspect", i, denied)
	i = fromJob(s)
	i.Checks = []string{"modules", "modules"}
	i.Request = domain.CallID()
	wantFault(t, e, "dev_check", i, invalid)
	i.Checks = []string{"КлючиСтроки"}
	wantFault(t, e, "dev_check", i, denied)
	other := testEngine(t, fileDesigner, false)
	wantFault(t, other, "dev_status", Input{Request: s.Request}, denied)
	wantFault(t, other, "dev_result", Input{Job: s.Job, Result: "issues"}, denied)
	rev := e.c
	rev.TimeoutSeconds++
	must(t, writeRecord(e.path, rev))
	wantFault(t, e, "dev_status", Input{Request: s.Request}, denied)
	wantFault(t, e, "dev_result", Input{Job: s.Job, Result: "issues"}, denied)
	newer := reopen(t, e.path, fileDesigner)
	wantFault(t, newer, "dev_status", Input{Request: s.Request}, denied)
}

func TestNextJobAcceptsCompletedWriterHandoff(t *testing.T) {
	e := testEngine(t, fileDesigner, false)
	s := task(t, e, "dev_snapshot", Input{})
	e.wg.Wait()
	lock, err := tryLock(e.c.Root)
	must(t, err)
	must(t, writeRecord(filepath.Join(e.c.Root, "pending.json"), s.Request))
	released := make(chan error, 1)
	go func() { time.Sleep(20 * time.Millisecond); released <- lock.Close() }()
	in := fromJob(s)
	in.Checks = []string{"configuration"}
	in.Request = domain.CallID()
	in.Target = "lesson"
	reply, f := e.Call(t.Context(), "dev_check", in)
	must(t, <-released)
	if f != nil {
		t.Fatal(f)
	}
	if got := waitJob(t, e, reply.(Status)); got.State != "completed" || got.Verdict != "failed" {
		t.Fatalf("bad check: %+v", got)
	}
}

func TestConcurrentWriterAndLostResponse(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	var hits atomic.Int32
	e := testEngine(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
		if hits.Add(1) == 1 {
			close(entered)
		}
		select {
		case <-ctx.Done():
			return -1, ctx.Err()
		case <-resume:
		}
		return fileDesigner(ctx, exe, args, root)
	}, false)
	second := reopen(t, e.path, fileDesigner)
	in := Input{Target: "lesson", Request: domain.CallID()}
	request, cancel := context.WithCancel(t.Context())
	_, f := e.Call(request, "dev_snapshot", in)
	cancel()
	if f != nil {
		t.Fatal(f)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("request cancellation killed accepted job")
	}
	j := call[Status](t, second, "dev_status", Input{Request: in.Request})
	if j.State != "running" || j.Phase != "export" {
		t.Fatal("missing progress")
	}
	again := call[Status](t, second, "dev_snapshot", in)
	if again.Job != j.Job || again.State != "running" {
		t.Fatal("retry not idempotent")
	}
	wantFault(t, second, "dev_snapshot", Input{Request: domain.CallID()}, busy)
	wantFault(t, second, "dev_check", Input{Request: in.Request, Workspace: "ws_" + in.Request, Revision: strings.Repeat("b", 64), Checks: []string{"modules"}}, conflict)
	close(resume)
	j = waitJob(t, second, j)
	if j.State != "completed" || hits.Load() != 1 {
		t.Fatal("second launch or incomplete job")
	}
	e.Close()
	if call[Status](t, second, "dev_snapshot", in).Revision != j.Revision {
		t.Fatal("lost response not recoverable")
	}
}

func TestStageRejectsTamperAndExpiry(t *testing.T) {
	for _, key := range []string{"stale", "wrong token", "edited journal", "expired", "external edit", "different image", "wrong workspace", "revoked"} {
		t.Run(key, func(t *testing.T) {
			var loads atomic.Int32
			e := testEngine(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
				if slices.Contains(args, "/LoadConfigFromFiles") {
					loads.Add(1)
				}
				return fileDesigner(ctx, exe, args, root)
			}, false)
			s := task(t, e, "dev_snapshot", Input{})
			stage := preview(t, e, s)
			switch key {
			case "stale":
				task(t, e, "dev_stage", stage)
				stage.Request = domain.CallID()
				loads.Store(0)
			case "wrong token":
				stage.PlanHash = strings.Repeat("1", 64)
			case "edited journal", "expired":
				id := strings.TrimPrefix(stage.Plan, "plan_")
				job, f := e.read(id)
				if f != nil {
					t.Fatal(f)
				}
				if key == "expired" {
					job.Expires = time.Now().Unix() - 10
					job.Preview = previewDigest(&job)
					stage.PlanHash = job.Preview
				} else {
					job.Edits[0].NewText = strings.Replace(job.Edits[0].NewText, "2", "4", 1)
				}
				must(t, e.save(job))
			case "external edit":
				p := filepath.Join(e.workDir(s.Request), "src", filepath.FromSlash(bslFile))
				must(t, os.WriteFile(p, []byte(pre+entry+post+"\r\n"), 0600))
			case "different image":
				must(t, os.WriteFile(image(e.workDir(s.Request)), []byte("different"), 0600))
			case "wrong workspace":
				other := task(t, e, "dev_snapshot", Input{})
				stage.Workspace = other.Workspace
				stage.Revision = other.Revision
			case "revoked":
				c := e.c
				c.AllowEdits = false
				must(t, writeRecord(e.path, c))
				wantFault(t, e, "dev_stage", stage, denied)
				wantFault(t, e, "dev_result", Input{Job: "job_" + strings.TrimPrefix(stage.Plan, "plan_"), Result: "diff"}, denied)
				return
			}
			rejected(t, e, "dev_stage", stage, "STALE_PLAN")
			if loads.Load() != 0 {
				t.Fatal("invalid plan started Designer import")
			}
		})
	}
}

func TestInterruptedImportCannotAdvanceOrRetry(t *testing.T) {
	for _, key := range []string{"missing file", "changed metadata", "no result", "timeout", "revoke after load"} {
		t.Run(key, func(t *testing.T) {
			var loads atomic.Int32
			var e *Engine
			e = testEngine(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
				rc, err := fileDesigner(ctx, exe, args, root)
				if slices.Contains(args, "/LoadConfigFromFiles") {
					loads.Add(1)
					switch key {
					case "timeout":
						return -1, context.DeadlineExceeded
					case "no result":
						err = os.Remove(argAfter(args, "/DumpResult"))
					case "revoke after load":
						c := e.c
						c.AllowEdits = false
						err = writeRecord(e.path, c)
					}
				}
				if slices.Contains(args, "/DumpConfigToFiles") && loads.Load() > 0 {
					dir := argAfter(args, "/DumpConfigToFiles")
					switch key {
					case "missing file":
						err = os.Remove(filepath.Join(dir, filepath.FromSlash(formFile)))
					case "changed metadata":
						err = os.WriteFile(filepath.Join(dir, "Configuration.xml"), append(testExport()["Configuration.xml"], '\n'), 0600)
					}
				}
				return rc, err
			}, false)
			s := task(t, e, "dev_snapshot", Input{})
			in := preview(t, e, s)
			first := call[Status](t, e, "dev_stage", in)
			e.wg.Wait()
			if key == "revoke after load" {
				wantFault(t, e, "dev_status", Input{Job: first.Job}, denied)
				c := e.c
				must(t, writeRecord(e.path, c))
			}
			r := call[Status](t, e, "dev_status", Input{Request: in.Request})
			if r.State != "unknown" || r.Effect != "unknown" || r.Verdict != "blocked" || r.Error == nil || r.Revision != s.Revision {
				t.Fatalf("false success: %+v", r)
			}
			if key == "changed metadata" && r.Error.Code != "ROUND_TRIP_MISMATCH" {
				t.Fatal(r.Error)
			}
			if key == "timeout" && r.Error.Code != "DEV_TIMEOUT" {
				t.Fatal(r.Error)
			}
			other := reopen(t, e.path, fileDesigner)
			replay := call[Status](t, other, "dev_stage", in)
			if replay.Job != first.Job || replay.State != "unknown" {
				t.Fatal("retried uncertain load")
			}
			in.Request = domain.CallID()
			wantFault(t, other, "dev_stage", in, interrupted)
			info := fromJob(s)
			info.View = "summary"
			if call[Page](t, other, "dev_inspect", info).Modules[0].Missing != 1 || loads.Load() != 1 {
				t.Fatal("advanced or re-applied")
			}
		})
	}
}
func TestInterruptedReservationDoesNotRemainRunning(t *testing.T) {
	for _, first := range []string{"status", "retry"} {
		t.Run(first, func(t *testing.T) {
			e := testEngine(t, fileDesigner, false)
			in := Input{Target: "lesson", Request: domain.CallID()}
			op := "dev_snapshot"
			id := in.Request
			r := record{Status: Status{Request: id, Job: "job_" + id, Operation: op, State: "running", Phase: "accepted", Verdict: "not_run", Bindings: "not_run", Effect: "none"}, Profile: e.c.fingerprint, RequestDigest: hashJSON([]any{e.c.fingerprint, op, in})}
			must(t, e.save(r))
			e.Close()
			fresh := reopen(t, e.path, fileDesigner)
			var j Status
			if first == "status" {
				j = call[Status](t, fresh, "dev_status", Input{Request: id})
			} else {
				j = call[Status](t, fresh, op, in)
			}
			if j.State != "failed" || j.Verdict != "blocked" || j.Effect != "none" || j.Error == nil || j.Error.Code != "INCOMPLETE_EVIDENCE" || len(j.Steps) != 0 {
				t.Fatalf("unrecoverable reservation: %+v", j)
			}
			if r := call[Status](t, fresh, op, in); r.State != "failed" || r.Job != j.Job {
				t.Fatal("re-executed after restart")
			}
			if _, err := os.Stat(fresh.workDir(id)); !os.IsNotExist(err) {
				t.Fatal("unexpected work directory")
			}
		})
	}
}

func TestAbandonedJobIsReconciledBeforeAnyWriter(t *testing.T) {
	e := testEngine(t, fileDesigner, false)
	s := task(t, e, "dev_snapshot", Input{})
	e.Close()
	id := domain.CallID()
	r := record{Status: Status{Request: id, Job: "job_" + id, Operation: "dev_stage", State: "running", Workspace: s.Workspace, Revision: s.Revision, Phase: "load"}, Profile: e.c.fingerprint}
	must(t, e.save(r))
	must(t, writeRecord(filepath.Join(e.c.Root, "pending.json"), id))
	fresh := reopen(t, e.path, fileDesigner)
	recovered := call[Status](t, fresh, "dev_status", Input{Request: id})
	if recovered.State != "unknown" || recovered.Effect != "unknown" || recovered.Error == nil || recovered.Error.Code != "EFFECT_UNKNOWN" {
		t.Fatal(recovered)
	}
	if _, err := os.Stat(filepath.Join(e.c.Root, "quarantine.json")); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(e.jobPath(id))
	must(t, err)
	var data map[string]any
	must(t, json.Unmarshal(b, &data))
	data["state"] = "completed"
	must(t, writeRecord(e.jobPath(id), data))
	wantFault(t, fresh, "dev_status", Input{Request: id}, incomplete)
}
