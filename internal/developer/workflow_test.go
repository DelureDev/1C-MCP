package developer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

// The fake is limited to the process boundary. Copies, exports, imports,
// journal persistence and validation all go through the production path.
func fileDesigner(ctx context.Context, exe string, args []string, root string) (int, error) {
	base := argAfter(args, "/F")
	if base != filepath.Join(root, "base") || filepath.Base(filepath.Dir(root)) != "work" || !requestID.MatchString(filepath.Base(root)) || slices.Contains(args, "/UpdateDBCfg") {
		return -1, errors.New("unsafe target")
	}
	img := filepath.Join(base, imageName)
	b, err := os.ReadFile(img)
	if err != nil {
		return -1, err
	}
	var src tree
	if err = json.Unmarshal(b, &src); err != nil {
		return -1, err
	}
	switch {
	case slices.Contains(args, "/CompareCfg"):
		if err := writeNew(argAfter(args, "-ReportFile"), nativeReport(equalReport)); err != nil {
			return -1, err
		}
	case slices.Contains(args, "/DumpConfigToFiles"):
		if err := dumpFiles(argAfter(args, "/DumpConfigToFiles"), src); err != nil {
			return -1, err
		}
	case slices.Contains(args, "/LoadConfigFromFiles"):
		files := strings.Split(argAfter(args, "-files"), ",")
		if len(files) != 2 {
			return -1, errors.New("partial form")
		}
		for _, rel := range files {
			key := filepath.ToSlash(rel)
			if key != formFile && key != bslFile {
				return -1, errors.New("unapproved file")
			}
			src[key], err = os.ReadFile(filepath.Join(argAfter(args, "/LoadConfigFromFiles"), rel))
			if err != nil {
				return -1, err
			}
		}
		if err := writeRecord(img, src); err != nil {
			return -1, err
		}
	case slices.Contains(args, "/CheckConfig"):
		if bytes.Contains(src[formFile], []byte(">Опечатка<")) {
			return 101, response(args, "101", `Документ.Тест.Форма.Основная.Форма Отсутствует обработчик:  Форма "Опечатка"`)
		}
		return 0, response(args, "0", "Ошибок не обнаружено.")
	case slices.Contains(args, "/CheckModules"):
		return 0, response(args, "0", "Синтаксических ошибок не обнаружено!")
	default:
		return -1, errors.New("unexpected command")
	}
	return 0, response(args, "0", "")
}
func testEngine(t *testing.T, run executor, readonly bool) *Engine {
	t.Helper()
	o := testTemplate(t)
	if readonly {
		o.IncludeText = false
		o.AllowEdits = false
	}
	src := testExport()
	src[formFile] = []byte(xmlPrefix + "Опечатка" + xmlSuffix)
	must(t, writeRecord(o.Source, src))
	return reopen(t, createTestProfile(t, o), run)
}
func reopen(t *testing.T, path string, run executor) *Engine {
	t.Helper()
	e, f := newEngine(path, run)
	if f != nil {
		t.Fatal(f)
	}
	t.Cleanup(e.Close)
	return e
}
func call[T any](t *testing.T, e *Engine, op string, in Input) T {
	t.Helper()
	if op != "dev_capabilities" {
		in.Target = "lesson"
	}
	v, f := e.Call(t.Context(), op, in)
	if f != nil {
		t.Fatal(op, f)
	}
	got, ok := v.(T)
	if !ok {
		t.Fatalf("%s: wrong result %T", op, v)
	}
	return got
}
func waitJob(t *testing.T, e *Engine, job Status) Status {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for job.State == "running" && time.Now().Before(until) {
		time.Sleep(time.Millisecond * 5)
		job = call[Status](t, e, "dev_status", Input{Job: job.Job})
	}
	if job.State == "running" {
		t.Fatal("worker did not finish")
	}
	return job
}
func task(t *testing.T, e *Engine, op string, in Input) Status {
	t.Helper()
	if in.Request == "" {
		in.Request = domain.CallID()
	}
	st := waitJob(t, e, call[Status](t, e, op, in))
	if st.State != "completed" || st.Error != nil {
		t.Fatalf("%s: %+v", op, st)
	}
	return st
}
func fromJob(j Status) Input { return Input{Workspace: j.Workspace, Revision: j.Revision} }
func planInput(t *testing.T, e *Engine, s Status) Input {
	t.Helper()
	req := fromJob(s)
	req.View = "events"
	req.OnlyUnbound = true
	req.Module = example
	p := call[Page](t, e, "dev_inspect", req)
	if p.Total != 1 || len(p.Events) != 1 || p.Events[0].Handler != "Опечатка" {
		t.Fatal("missing event")
	}
	ev := p.Events[0]
	req = fromJob(s)
	req.View = "procedure"
	req.Module = example
	req.Procedure = "Старое"
	b := call[Page](t, e, "dev_inspect", req)
	if b.Text != entry || b.Procedure == nil || b.Procedure.SHA != digestOf(entry) {
		t.Fatal("wrong procedure or hash")
	}
	in := fromJob(s)
	in.Request = domain.CallID()
	in.Edits = []Edit{
		{Kind: "replace_procedure", Module: example, Procedure: req.Procedure, SHA: b.Procedure.SHA, NewText: strings.Replace(b.Text, "Старое", "Открытие", 1)},
		{Kind: "set_event", Module: example, EventID: ev.ID, ExpectedHandler: ev.Handler, Handler: "Открытие"},
	}
	return in
}
func preview(t *testing.T, e *Engine, s Status) Input {
	t.Helper()
	r := task(t, e, "dev_plan", planInput(t, e, s))
	if r.Effect != "none" || r.Revision != s.Revision || r.Plan == "" || r.Expires <= time.Now().Unix() {
		t.Fatal("bad plan")
	}
	b, _ := json.Marshal(r)
	if bytes.Contains(b, []byte("plan_hash")) || bytes.Contains(b, []byte("Ответ")) {
		t.Fatal("plan exposed diff or token early")
	}
	p := call[Page](t, e, "dev_result", Input{Job: r.Job, Result: "diff"})
	if len(p.Diff) != 2 || p.Diff[0].Line != 3 || p.Diff[1].After != "Открытие" || !digestKey.MatchString(p.PlanHash) || !digestKey.MatchString(p.Candidate) {
		t.Fatal("bad diff")
	}
	stage := fromJob(s)
	stage.Plan = r.Plan
	stage.PlanHash = p.PlanHash
	stage.Request = domain.CallID()
	return stage
}

func TestCopyInspectCheckPlanStageRestart(t *testing.T) {
	e := testEngine(t, fileDesigner, false)
	if len(e.Tools()) != 8 || !slices.Contains(e.Tools(), "dev_stage") {
		t.Fatal(e.Tools())
	}
	s := task(t, e, "dev_snapshot", Input{})
	if s.IssueCount != 1 || s.Bindings != "failed" || s.Effect != "scratch_only" || !digestKey.MatchString(s.Revision) {
		t.Fatalf("bad snapshot: %+v", s)
	}
	p := call[Page](t, e, "dev_result", Input{Job: s.Job, Result: "issues"})
	if len(p.Issues) != 1 || p.Issues[0].Code != "HANDLER_MISSING" {
		t.Fatal("defect not diagnosed")
	}
	ci := fromJob(s)
	ci.Checks = []string{"configuration", "modules"}
	c := task(t, e, "dev_check", ci)
	if c.Verdict != "failed" || len(c.Steps) != 2 || c.Steps[0].Exit != 101 || c.Steps[1].Status != "passed" {
		t.Fatalf("incorrect pre-check: %+v", c)
	}
	stage := preview(t, e, s)
	e.Close()
	e = reopen(t, e.path, fileDesigner)
	current := task(t, e, "dev_stage", stage)
	if current.Bindings != "passed" || current.Effect != "staged" || current.Revision == s.Revision || current.Parent != s.Revision || current.Workspace != s.Workspace || len(current.Steps) != 2 {
		t.Fatalf("bad stage: %+v", current)
	}
	if r := task(t, e, "dev_stage", stage); r.Job != current.Job || r.Revision != current.Revision {
		t.Fatal("blind rerun after lost response")
	}
	ci = fromJob(current)
	ci.Checks = []string{"configuration", "modules"}
	ok := task(t, e, "dev_check", ci)
	if ok.Verdict != "passed" || len(ok.Steps) != 2 {
		t.Fatalf("bad verification: %+v", ok)
	}
	i := fromJob(current)
	i.View = "summary"
	m := call[Page](t, e, "dev_inspect", i)
	if len(m.Modules) != 1 || m.Modules[0].Events != 2 || m.Modules[0].Missing != 0 {
		t.Fatal("bad final bindings")
	}
	i.View = "symbols"
	i.Module = example
	i.Filter = "крыт"
	if r := call[Page](t, e, "dev_inspect", i); r.Total != 1 || r.Symbols[0].Name != "Открытие" {
		t.Fatal("wrong symbol filter")
	}
	for _, p := range []string{filepath.Join(e.c.Root, "seed", imageName), filepath.Join(e.c.Root, "work", s.Request, "base", imageName), filepath.Join(filepath.Dir(e.c.Root), imageName)} {
		b, err := os.ReadFile(p)
		must(t, err)
		if sum(b) != e.c.SeedSHA {
			t.Fatal("input or parent was changed")
		}
	}
	if _, err := os.Stat(filepath.Join(e.c.Root, "work", ok.Request, "base", imageName)); !os.IsNotExist(err) {
		t.Fatal("kept disposable check image")
	}
}
