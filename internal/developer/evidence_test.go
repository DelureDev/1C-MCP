package developer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeTestFailuresAndConfirmationStayDistinct(t *testing.T) {
	for _, tc := range []struct {
		rc   int
		code string
	}{{21, "BSL_SYNTAX"}, {22, "QUERY_SOURCE_MISSING"}, {23, "CONFIRMATION_REQUIRED"}, {1, "TEST_RUNNER_FAILED"}, {0, "INVALID_TEST_REPORT"}} {
		t.Run(tc.code, func(t *testing.T) {
			e := packageEngine(t, func(ctx context.Context, exe string, args []string, root string) (int, error) {
				if filepath.Base(exe) == "native.exe" {
					return tc.rc, nil
				}
				return fileDesigner(ctx, exe, args, root)
			}, func(o *Options) { testSuite(t, o, "native", "configuration") })
			s := task(t, e, "dev_snapshot", Input{})
			in := fromJob(s)
			in.Suite = "native"
			if tc.rc != 21 && tc.rc != 22 {
				expectRequestFault(t, e, "dev_test", in, tc.code)
				return
			}
			j := task(t, e, "dev_test", in)
			p := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "issues"})
			if j.Verdict != "failed" || len(p.Issues) != 1 || p.Issues[0].Code != tc.code || j.Steps[0].Exit != tc.rc {
				t.Fatal(j, p)
			}
		})
	}
}
func TestSupportEvidenceBoundToReadAndPublish(t *testing.T) {
	content := "original support descriptor"
	run := func(ctx context.Context, exe string, args []string, root string) (int, error) {
		rc, err := fileDesigner(ctx, exe, args, root)
		if out := argAfter(args, "/DumpConfigToFiles"); out != "" && err == nil {
			target := filepath.Join(out, "Ext", "ParentConfigurations.bin")
			if mkdir := os.MkdirAll(filepath.Dir(target), 0700); mkdir != nil {
				return -1, mkdir
			}
			err = writeNew(target, []byte(content))
		}
		return rc, err
	}
	e := testEngine(t, run, false)
	s := task(t, e, "dev_snapshot", Input{})
	if s.SupportSHA != digestOf(content) {
		t.Fatal("missing parent configuration evidence")
	}
	edit := preview(t, e, s)
	content = "changed support descriptor"
	expectRequestFault(t, e, "dev_stage", edit, "SUPPORT_CHANGED")
	if _, _, f := e.snapshot(fromJob(s)); f != nil {
		t.Fatal("parent lost")
	}
	name := filepath.Join(e.workDir(s.Request), "src", "Ext", "ParentConfigurations.bin")
	must(t, os.WriteFile(name, []byte("altered descriptor"), 0600))
	if _, _, f := e.snapshot(fromJob(s)); f != stale {
		t.Fatal("accepted altered descriptor")
	}
}
