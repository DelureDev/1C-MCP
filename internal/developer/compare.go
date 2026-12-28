package developer

import (
	"maps"
	"math/big"
	"slices"
	"strings"
)

type TestDelta struct {
	Name   string       `json:"name"`
	Status string       `json:"status"`
	Before *Measurement `json:"before,omitempty"`
	After  *Measurement `json:"after,omitempty"`
}

type TestComparison struct {
	Workspace string         `json:"workspace_id"`
	Suite     string         `json:"suite_id"`
	Baseline  string         `json:"baseline_job_id"`
	Job       string         `json:"job_id"`
	From      string         `json:"baseline_revision"`
	To        string         `json:"revision"`
	Counts    map[string]int `json:"counts"`
	Verdict   string         `json:"verdict"`
	Rows      []TestDelta    `json:"comparisons"`
	Total     int            `json:"total"`
	Next      int            `json:"next_offset,omitempty"`
}

func compatibleTest(c config, j record, s Suite) bool {
	if j.Operation != "dev_test" || j.State != "completed" || j.Suite != s.ID || j.Kind != s.Kind || j.TestContext != s.Context ||
		j.TestCount != len(j.Measurements) || j.TestCount < 1 || j.TestCount > 64 {
		return false
	}
	// Legacy immutable suites are part of the fingerprint on both receipts.
	if j.SuiteSHA != "" {
		return j.SuiteSHA == s.SHA
	}
	return !slices.ContainsFunc(c.owner.Suites, func(a Suite) bool { return s.ID == a.ID })
}
func sameNumber(a, b string) bool {
	x, ok := new(big.Rat).SetString(a)
	y, valid := new(big.Rat).SetString(b)
	return ok && valid && x.Cmp(y) == 0
}

func (e *Engine) compareTests(in Input) (TestComparison, *fault) {
	if in.Job == in.Baseline || !idWithPrefix(in.Job, "job_") || !idWithPrefix(in.Baseline, "job_") {
		return TestComparison{}, invalid
	}
	before, f := e.read(strings.TrimPrefix(in.Baseline, "job_"))
	if f != nil {
		return TestComparison{}, f
	}
	after, f := e.read(strings.TrimPrefix(in.Job, "job_"))
	if f != nil {
		return TestComparison{}, f
	}
	s, ok := e.suite(before.Suite)
	if !ok || before.Workspace != after.Workspace || !compatibleTest(e.c, before, s) || !compatibleTest(e.c, after, s) {
		return TestComparison{}, denied
	}
	out := TestComparison{Workspace: after.Workspace, Suite: s.ID, Baseline: before.Job, Job: after.Job, From: before.Revision, To: after.Revision, Counts: map[string]int{}, Verdict: "passed"}
	byName := map[string]TestDelta{}
	for _, v := range before.Measurements {
		byName[v.Name] = TestDelta{Name: v.Name, Before: &v}
	}
	for _, v := range after.Measurements {
		d := byName[v.Name]
		d.Name = v.Name
		d.After = &v
		byName[v.Name] = d
	}
	rows := make([]TestDelta, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		d := byName[name]
		a, b := d.Before, d.After
		switch {
		case a == nil:
			d.Status = "added"
		case b == nil:
			d.Status = "missing"
		case !sameNumber(a.Expected, b.Expected):
			d.Status = "expectation_changed"
		case !a.Passed && b.Passed:
			d.Status = "fixed"
		case a.Passed && !b.Passed:
			d.Status = "regressed"
		case !b.Passed:
			d.Status = "still_failing"
		default:
			d.Status = "stable"
		}
		if b == nil || !b.Passed || d.Status == "expectation_changed" {
			out.Verdict = "failed"
		}
		out.Counts[d.Status]++
		rows = append(rows, d)
	}
	var page Page
	out.Rows = portion(&page, in, rows)
	out.Total, out.Next = page.Total, page.Next
	return out, nil
}
