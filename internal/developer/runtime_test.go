package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func testSuite(t *testing.T, opt *Options, id, kind string) {
	t.Helper()
	filename := filepath.Join(filepath.Dir(opt.Dir), id+".exe")
	must(t, writeNew(filename, []byte("trusted suite "+id)))
	opt.Suites = append(opt.Suites, Suite{ID: id, Kind: kind, Exe: filename})
}
func measure(r testRequest, pass bool) testResult {
	v := "20"
	if !pass {
		v = "10"
	}
	return testResult{Nonce: r.Nonce, Suite: r.Suite, Revision: r.Revision, ArtifactSHA: r.ArtifactSHA, Checks: []Measurement{{Name: "count", Actual: v, Expected: "20", Passed: pass}}}
}
func runFixture(t *testing.T, good bool, seen *int, designer executor) executor {
	return func(ctx context.Context, exe string, args []string, root string) (int, error) {
		if filepath.Base(exe) == "1cv8.exe" {
			return designer(ctx, exe, args, root)
		}
		if len(args) != 0 {
			return -1, denied
		}
		*seen++
		b, err := os.ReadFile(filepath.Join(root, "request.json"))
		if err != nil {
			return -1, err
		}
		var r testRequest
		if json.Unmarshal(b, &r) != nil || filepath.Base(exe) != r.Suite+".exe" || !requestID.MatchString(r.Nonce) || !digestKey.MatchString(r.Revision) || filepath.Base(r.Designer) != "1cv8.exe" {
			return -1, incomplete
		}
		if r.Kind == "epf" {
			hash, err := fileDigest(ctx, artifactFile(root, "epf"))
			if err != nil || hash != r.ArtifactSHA || hash == "" {
				return -1, stale
			}
		}
		if _, err := os.Stat(image(root)); err != nil {
			return -1, err
		}
		if err := os.WriteFile(image(root), []byte("changed on purpose, scratch only"), 0600); err != nil {
			return -1, err
		}
		return 0, writeRecord(filepath.Join(root, "result.json"), measure(r, good))
	}
}

func TestSuiteStrictResults(t *testing.T) {
	r := testRequest{Nonce: "random", Suite: "registered", Revision: digestOf("revision"), ArtifactSHA: digestOf("binary")}
	good := measure(r, true)
	raw, err := json.Marshal(good)
	must(t, err)
	valid := string(raw)
	for _, pair := range [][2]string{{"random", "old"}, {"registered", "forged"}, {r.Revision, digestOf("other")}, {r.ArtifactSHA, ""}, {"count", "raw:path"}, {"20", "NaN"}, {"20", "1e15"}, {`"passed":true`, `"passed":null`}, {`"passed":true`, `"passed":false`}, {`"passed":true,`, ""}, {`"checks":`, `"debug":1,"checks":`}, {`"checks":`, `"CHECKS":`}, {`"nonce":`, `"nonce":"random","nonce":`}} {
		other := strings.Replace(valid, pair[0], pair[1], 1)
		if other == valid {
			t.Fatalf("bad negative fixture %v", pair)
		}
		if _, f := parseMeasurements(r, []byte(other)); f == nil {
			t.Fatalf("accepted %v", pair)
		}
	}
	for _, n := range []int{0, 2, 65} {
		bad := measure(r, true)
		bad.Checks = slices.Repeat(bad.Checks, n)
		raw, _ := json.Marshal(bad)
		if _, f := parseMeasurements(r, raw); f == nil {
			t.Fatalf("accepted %d checks", n)
		}
	}
	for _, v := range []bool{false, true} {
		raw, _ := json.Marshal(measure(r, v))
		got, f := parseMeasurements(r, raw)
		if f != nil || len(got) != 1 || got[0].Passed != v {
			t.Fatal(got, f)
		}
	}
}

func TestTrustedConfigSuiteAndFailedMeasurement(t *testing.T) {
	seen := 0
	e := packageEngine(t, runFixture(t, false, &seen, fileDesigner), func(o *Options) { testSuite(t, o, "sums", "configuration") })
	s := task(t, e, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Suite = "sums"
	j := task(t, e, "dev_test", in)
	if seen != 1 || j.Effect != "scratch_only" || j.Verdict != "failed" || j.Revision != s.Revision || j.Suite != "sums" {
		t.Fatal(seen, j)
	}
	if _, err := os.Stat(image(e.workDir(j.Request))); !os.IsNotExist(err) {
		t.Fatal("left test database")
	}
	p := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "tests"})
	if p.Total != 1 || p.Tests[0].Passed || p.Tests[0].Expected != "20" {
		t.Fatal(p)
	}
	h, _, f := e.snapshot(in)
	if f != nil {
		t.Fatal(f)
	}
	got, err := fileDigest(t.Context(), image(e.workDir(h.Request)))
	must(t, err)
	if got != h.Image {
		t.Fatal("suite modified head")
	}
	in.Request = j.Request
	if call[Status](t, e, "dev_test", in).Job != j.Job || seen != 1 {
		t.Fatal("replayed test")
	}
	in.Request = ""
	in.Suite = "missing"
	expectRequestFault(t, e, "dev_test", in, "DEV_DENIED")
	in.Suite = "sums"
	must(t, os.WriteFile(e.c.Suites[0].Exe, []byte("different suite"), 0600))
	expectRequestFault(t, e, "dev_test", in, "TEST_SUITE_CHANGED")
	if seen != 1 {
		t.Fatal("unpinned executable ran")
	}
}

func TestPackageRuntimeNeedsOwnerConsentAndExactArtifact(t *testing.T) {
	seen := 0
	e := packageEngine(t, runFixture(t, true, &seen, packDesigner), func(o *Options) { testSuite(t, o, "prices", "epf"); testSuite(t, o, "other", "epf") })
	s := task(t, e, "dev_snapshot", Input{})
	b := buildFixture(t, e, s)
	in := fromJob(s)
	in.Suite = "prices"
	in.Artifact = b.Artifact
	in.ArtifactSHA = b.ArtifactSHA
	expectRequestFault(t, e, "dev_test", in, "LOCAL_APPROVAL_REQUIRED")
	if f := Approve(t.Context(), e.path, b.Job, digestOf("wrong"), "prices"); f == nil {
		t.Fatal("unreviewed hash")
	}
	if f := Approve(t.Context(), e.path, b.Job, b.ArtifactSHA, "prices"); f != nil {
		t.Fatal(f)
	}
	if seen != 0 {
		t.Fatal("approval executed test")
	}
	in.Suite = "other"
	expectRequestFault(t, e, "dev_test", in, "LOCAL_APPROVAL_REQUIRED")
	in.Suite = "prices"
	j := task(t, e, "dev_test", in)
	if seen != 1 || j.ArtifactSHA != b.ArtifactSHA || j.Verdict != "passed" {
		t.Fatal(seen, j)
	}
	expectRequestFault(t, e, "dev_test", in, "APPROVAL_USED")
	dest := filepath.Join(filepath.Dir(e.c.Root), "report.epf")
	if f := ExportArtifact(t.Context(), e.path, b.Artifact, b.ArtifactSHA, dest); f != nil {
		t.Fatal(f)
	}
	if f := ExportArtifact(t.Context(), e.path, b.Artifact, b.ArtifactSHA, dest); f == nil {
		t.Fatal("overwrote destination")
	}
	if f := ExportArtifact(t.Context(), e.path, b.Artifact, b.ArtifactSHA, dest+".exe"); f == nil {
		t.Fatal("wrong extension")
	}
	if f := ExportArtifact(t.Context(), e.path, b.Artifact, b.ArtifactSHA, filepath.Join(e.c.Root, "work", "new.epf")); f == nil {
		t.Fatal("write to profile")
	}
	must(t, os.WriteFile(artifactFile(e.workDir(b.Request), "epf"), []byte("replaced"), 0600))
	if f := Approve(t.Context(), e.path, b.Job, b.ArtifactSHA, "other"); f == nil {
		t.Fatal("tampered package")
	}
}

func TestRenewOnlyUnusedExpiredBuildApproval(t *testing.T) {
	seen := 0
	e := packageEngine(t, runFixture(t, true, &seen, packDesigner), func(o *Options) { testSuite(t, o, "prices", "epf") })
	s := task(t, e, "dev_snapshot", Input{})
	b := buildFixture(t, e, s)
	req := fromJob(s)
	req.Suite, req.Artifact, req.ArtifactSHA = "prices", b.Artifact, b.ArtifactSHA
	renew := func() *fault { return Approve(t.Context(), e.path, b.Job, b.ArtifactSHA, "prices") }
	if f := renew(); f != nil {
		t.Fatal(f)
	}
	if f := renew(); f == nil {
		t.Fatal("extended live consent")
	}
	record, f := e.read(b.Request)
	if f != nil {
		t.Fatal(f)
	}
	file := e.approvalFile(record, "prices")
	expired := approval{Digest: consentDigest(record, "prices"), Expires: 1}
	must(t, writeRecord(file, approval{Digest: digestOf("different"), Expires: 1}))
	if f := renew(); f == nil {
		t.Fatal("replaced foreign consent")
	}
	must(t, writeRecord(file, expired))
	expectRequestFault(t, e, "dev_test", req, "LOCAL_APPROVAL_REQUIRED")
	if f := renew(); f != nil {
		t.Fatal("could not replace expired unused consent", f)
	}
	if j := task(t, e, "dev_test", req); j.Verdict != "passed" || seen != 1 {
		t.Fatal(j, seen)
	}
	must(t, writeRecord(file, expired))
	if f := renew(); f != consentUsed {
		t.Fatalf("expected APPROVAL_USED, got %v", f)
	}
	expectRequestFault(t, e, "dev_test", req, "APPROVAL_USED")
	if seen != 1 {
		t.Fatal("approved twice")
	}
}
