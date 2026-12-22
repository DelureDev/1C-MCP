package developer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScopedMetadataForProjects(t *testing.T) {
	e := packageEngine(t, fileDesigner, nil)
	s := task(t, e, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Module = example
	in.View = "metadata"
	row := call[Page](t, e, "dev_inspect", in)
	if row.Total != 1 || row.Metadata[0].Name != "Основная" || row.Metadata[0].Kind != "Form" || row.Metadata[0].UUID != "ef042345-4322-4ba4-b531-09deb5308a2e" || row.Text != "" {
		t.Fatal(row)
	}
	in.Module = "Документ.Чужой.МодульОбъекта"
	expectRequestFault(t, e, "dev_inspect", in, "DEV_DENIED")
	legacy := testEngine(t, fileDesigner, false)
	prev := task(t, legacy, "dev_snapshot", Input{})
	blocked := fromJob(prev)
	blocked.View = "metadata"
	blocked.Module = example
	expectRequestFault(t, legacy, "dev_inspect", blocked, "DEV_DENIED")
}

func TestBuildDifferenceDoesNotProduceArtifact(t *testing.T) {
	run := func(ctx context.Context, exe string, args []string, root string) (int, error) {
		rc, err := packDesigner(ctx, exe, args, root)
		if path := argAfter(args, "/DumpExternalDataProcessorOrReportToFiles"); path != "" && err == nil {
			diff := strings.Replace(sampleProcessor, ".Основная", ".Изменённая", 1)
			err = os.WriteFile(path, []byte(diff), 0600)
			if err == nil {
				err = os.Remove(filepath.Join(filepath.Dir(path), "Демо", "Ext", "ObjectModule.bsl"))
			}
		}
		return rc, err
	}
	e := packageEngine(t, run, nil)
	s := task(t, e, "dev_snapshot", Input{})
	req := fromJob(s)
	req.Kind = "epf"
	req.Files = processorFiles()
	project := task(t, e, "dev_project", req)
	build := fromJob(s)
	build.SourceSHA = project.SourceSHA
	build.Project = project.Project
	build.Request = project.Request[:35] + "c"
	if build.Request == project.Request {
		build.Request = project.Request[:35] + "d"
	}
	j := waitJob(t, e, call[Status](t, e, "dev_build", build))
	if j.Error == nil || j.Error.Code != "ROUND_TRIP_MISMATCH" || j.Artifact != "" || j.ArtifactSHA != "" || j.Verdict == "passed" {
		t.Fatal(j)
	}
	manifest := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "files"})
	n := slices.IndexFunc(manifest.Files, func(f FileInfo) bool { return f.Path == "Демо.xml" })
	if n < 0 || manifest.Files[n].Comparison != "changed" || !slices.ContainsFunc(manifest.Files, func(f FileInfo) bool { return f.Comparison == "missing" }) {
		t.Fatal(manifest)
	}
	page := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "project_file", FileIndex: &n})
	if !strings.Contains(page.Text, ".Изменённая") || digestOf(page.Text) != manifest.Files[n].Round {
		t.Fatal("missing canonical representation")
	}
	bad := filepath.Join(e.workDir(j.Request), "round", "Демо.xml")
	must(t, os.WriteFile(bad, []byte("altered file"), 0600))
	expectRequestFault(t, e, "dev_result", Input{Job: j.Job, Result: "project_file", FileIndex: &n}, "STALE_PLAN")
}
func TestProjectSourcePaginationPreservesUnicode(t *testing.T) {
	e := packageEngine(t, packDesigner, nil)
	s := task(t, e, "dev_snapshot", Input{})
	req := fromJob(s)
	req.Kind = "epf"
	req.Files = processorFiles()
	text := "\ufeff//" + strings.Repeat("ё🙂\r\n", 9000)
	req.Files[1].Text = text
	p := task(t, e, "dev_project", req)
	m := call[Page](t, e, "dev_result", Input{Job: p.Job, Result: "files"})
	n := slices.IndexFunc(m.Files, func(f FileInfo) bool { return f.Path == req.Files[1].Path })
	in := Input{Job: p.Job, Result: "project_file", FileIndex: &n}
	var all strings.Builder
	for i := 0; i < 32; i++ {
		chunk := call[Page](t, e, "dev_result", in)
		all.WriteString(chunk.Text)
		if chunk.Next == 0 {
			break
		}
		if chunk.Next != i+1 {
			t.Fatal("wrong continuation")
		}
		in.Offset = chunk.Next
	}
	if all.String() != text {
		t.Fatal("lost file bytes")
	}
	in.Offset = 999
	expectRequestFault(t, e, "dev_result", in, "INVALID_REQUEST")
}
