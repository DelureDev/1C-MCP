package developer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"onec-mcp/internal/domain"
)

func TestOwnerPinsInstalledExportWithoutReinitializing(t *testing.T) {
	probe := &updateProbe{before: extensionFiles(), after: updateSources()}
	old := packageEngine(t, probe.run, func(o *Options) { o.Personal = true; o.AllowExtensions = true; o.AllowRestore = true })
	s := task(t, old, "dev_snapshot", Input{})
	g := updateGrant()
	if slices.Contains(old.Tools(), "dev_extension_snapshot") {
		t.Fatal("ungranted export")
	}
	old.wg.Wait()
	lock, err := tryLock(old.c.Root)
	must(t, err)
	if f := PinExtension(old.path, g, false); f != busy {
		t.Fatal("pinning during a job", f)
	}
	must(t, lock.Close())
	if f := PinExtension(old.path, g, false); f != nil {
		t.Fatal(f)
	}
	if old.current() {
		t.Fatal("did not invalidate existing server")
	}
	e := reopen(t, old.path, probe.run)
	if e.c.fingerprint != old.c.fingerprint || !slices.Contains(e.Tools(), "dev_extension_snapshot") {
		t.Fatal("lost profile identity or grant")
	}
	in := fromJob(s)
	in.Request = domain.CallID()
	in.Extension = "Unknown"
	wantFault(t, e, "dev_extension_snapshot", in, denied)
	in.Extension = g.Name
	j := task(t, e, "dev_extension_snapshot", in)
	if j.Project != "" || j.Effect != "extension_snapshot" || j.SourceSHA != g.SourceSHA || j.ExtensionUUID != g.UUID || j.Name != g.Name {
		t.Fatal(j)
	}
	manifest := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "files"})
	if len(manifest.Files) != len(extensionFiles()) {
		t.Fatal(manifest)
	}
	for i, row := range manifest.Files {
		page := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "project_file", FileIndex: &i})
		if digestOf(page.Text) != row.SHA {
			t.Fatal("source drift")
		}
	}
	requireOne(t, e, e.c.SeedSHA)
	probe.before = probe.after
	in.Request = domain.CallID()
	expectRequestFault(t, e, "dev_extension_snapshot", in, extensionIdentity.Code)
	if f := PinExtension(e.path, ExtensionUpdateGrant{Name: g.Name}, true); f != nil {
		t.Fatal(f)
	}
	if e.current() {
		t.Fatal("revocation not observed")
	}
	fresh := reopen(t, old.path, probe.run)
	wantFault(t, fresh, "dev_result", Input{Job: j.Job, Result: "files"}, denied)
	if next := task(t, fresh, "dev_snapshot", Input{}); next.Revision != s.Revision {
		t.Fatal("revision lost")
	}
}

func TestOwnerSuiteIdentityAndRevocation(t *testing.T) {
	e := personalFixture(t, nil)
	runner := filepath.Join(filepath.Dir(e.c.Root), "trusted.exe")
	must(t, os.WriteFile(runner, []byte("trusted"), 0600))
	s := Suite{ID: "test", Kind: "configuration", Context: "managed_client", Exe: runner, SHA: digestOf("stale")}
	if f := PinSuite(t.Context(), e.path, s, false); f != suiteChanged {
		t.Fatal(f)
	}
	s.SHA = digestOf("trusted")
	if f := PinSuite(t.Context(), e.path, s, false); f != nil {
		t.Fatal(f)
	}
	got := reopen(t, e.path, personalDesigner)
	if actual, ok := got.suite(s.ID); !ok || actual != s {
		t.Fatal(actual)
	}
	if f := PinSuite(t.Context(), got.path, s, false); f != conflict {
		t.Fatal(f)
	}
	if f := PinSuite(t.Context(), got.path, Suite{ID: s.ID}, true); f != nil {
		t.Fatal(f)
	}
	if got.current() {
		t.Fatal("cached suite survived revocation")
	}
	if f := PinExtension(e.path, updateGrant(), false); f != denied {
		t.Fatal("extension enablement escalation", f)
	}
	must(t, writeRecord(got.c.grantsPath(), ownerGrants{Profile: digestOf("foreign"), Suites: []Suite{s}}))
	if _, f := loadProfile(e.path); f != denied {
		t.Fatal("wrong grants binding")
	}
}

func TestCompareTestsDistinguishesChangedOracleFromFix(t *testing.T) {
	o := testTemplate(t)
	runner := filepath.Join(filepath.Dir(o.Dir), "trusted.exe")
	must(t, os.WriteFile(runner, []byte("trusted"), 0600))
	o.Suites = []Suite{{ID: "test", Kind: "configuration", Exe: runner}}
	e := reopen(t, createTestProfile(t, o), personalDesigner)
	write := func(rows []Measurement, workspace, sha string) string {
		id := domain.CallID()
		j := record{Status: Status{Request: id, Job: "job_" + id, Operation: "dev_test", Kind: "configuration", State: "completed", Suite: "test", Workspace: workspace, Revision: digestOf(id), TestCount: len(rows)}, Profile: e.c.fingerprint, Measurements: rows, SuiteSHA: sha}
		must(t, e.save(j))
		return j.Job
	}
	w := "ws_" + domain.CallID()
	prev := []Measurement{{"a", false, "2", "1.0"}, {"b", true, "2", "2"}, {"c", false, "3", "4"}, {"d", true, "4", "4"}, {"e", true, "4", "4.00"}, {"f", false, "0", "1"}}
	next := []Measurement{{"a", true, "1.00", "1"}, {"b", false, "1", "2"}, {"c", true, "3", "3"}, {"e", true, "4.00", "4"}, {"f", false, "0", "1"}, {"g", true, "7", "7"}}
	in := Input{Baseline: write(prev, w, ""), Job: write(next, w, digestOf("trusted")), Limit: 2}
	result := call[TestComparison](t, e, "dev_compare_tests", in)
	if result.Verdict != "failed" || result.Total != 7 || result.Next != 2 || len(result.Rows) != 2 {
		t.Fatal(result)
	}
	for _, k := range []string{"fixed", "regressed", "expectation_changed", "missing", "stable", "still_failing", "added"} {
		if result.Counts[k] != 1 {
			t.Fatal(k, result)
		}
	}
	in.Offset = 2
	if r := call[TestComparison](t, e, "dev_compare_tests", in); r.Rows[0].Name != "c" || r.Rows[1].After != nil {
		t.Fatal(r)
	}
	in.Job = write(next, w, digestOf("wrong"))
	wantFault(t, e, "dev_compare_tests", in, denied)
	in.Job = write(next, "ws_"+domain.CallID(), "")
	wantFault(t, e, "dev_compare_tests", in, denied)
	in.Job = in.Baseline
	wantFault(t, e, "dev_compare_tests", in, invalid)
}

func TestIsolatedExtensionSnapshotsDoNotRetainClones(t *testing.T) {
	probe := &updateProbe{before: extensionFiles(), after: updateSources()}
	g := updateGrant()
	e := packageEngine(t, probe.run, func(o *Options) {
		o.AllowExtensions = true
		o.AllowRestore = true
		o.AllowExtensionUpdates = true
		o.ExtensionUpdates = []ExtensionUpdateGrant{g}
	})
	s := task(t, e, "dev_snapshot", Input{})
	for i := 0; i <= maxCopies; i++ {
		in := fromJob(s)
		in.Extension = g.Name
		if i == maxCopies {
			probe.before = probe.after
			expectRequestFault(t, e, "dev_extension_snapshot", in, extensionIdentity.Code)
		} else {
			got := task(t, e, "dev_extension_snapshot", in)
			if got.SourceSHA != g.SourceSHA {
				t.Fatal("source differs")
			}
		}
		images, err := filepath.Glob(filepath.Join(e.c.Root, "work", "*", "base", imageName))
		if err != nil || len(images) != 1 || images[0] != image(e.workDir(s.Request)) {
			t.Fatalf("unreferenced copy at iteration %d: %v", i, images)
		}
	}
}

func TestParentVerifierIsNotAWorkspaceGrant(t *testing.T) {
	o := testTemplate(t)
	o.AllowBuild, o.AllowExtensions, o.AllowRestore, o.Personal = true, true, true, true
	path := createTestProfile(t, o)
	parent := "Документ.Тест.Форма.Заимствованная"
	if f := PinParent(path, example, false); f != denied {
		t.Fatal("overlapping role", f)
	}
	if f := PinParent(path, "ОбщийМодуль.Демо", false); f != invalid {
		t.Fatal(f)
	}
	if f := PinParent(path, parent, false); f != nil {
		t.Fatal(f)
	}
	c, f := loadProfile(path)
	if f != nil {
		t.Fatal(f)
	}
	if !slices.Equal(c.Scopes, []string{example}) || !slices.Equal(c.owner.Parents, []string{parent}) {
		t.Fatal("expanded normal scopes")
	}
	e := Engine{c: c}
	j := record{Status: Status{Results: []string{"inherited_commands"}}, Commands: []InheritedCommand{{Module: parent, Name: "test"}}}
	req := Input{Result: "inherited_commands"}
	if page, f := e.result(req, j); f != nil || len(page.Commands) != 1 {
		t.Fatal(f)
	}
	if f := PinParent(path, parent, true); f != nil {
		t.Fatal(f)
	}
	e.c, f = loadProfile(path)
	if f != nil {
		t.Fatal(f)
	}
	if _, f := e.result(req, j); f != denied {
		t.Fatal("command result survived revocation")
	}
}
func TestOldExtensionDiffRequiresTheSamePinnedSource(t *testing.T) {
	g := updateGrant()
	e := Engine{c: config{AllowExtensionUpdates: true, AllowExtensions: true, AllowRestore: true, AllowBuild: true, IncludeText: true, ExtensionUpdates: []ExtensionUpdateGrant{g}}}
	j := record{Status: Status{State: "completed", Kind: "cfe", Operation: "dev_build", Name: g.Name, ExtensionUUID: g.UUID, Results: []string{"diff"}}, ExtensionBaseline: g.SourceSHA, Changes: []Change{{Before: "old", After: "new"}}}
	in := Input{Result: "diff"}
	if p, f := e.result(in, j); f != nil || p.Total != 1 {
		t.Fatal(f)
	}
	e.c.ExtensionUpdates[0].SourceSHA = digestOf("different now")
	if _, f := e.result(in, j); f != denied {
		t.Fatal("old text exposed with different grant", f)
	}
}
