package developer

import (
	"context"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/wire"
)

// Suite is provisioned out of band. Only the ID, kind and declared context are visible in MCP.
// A suite is trusted local software, not a sandbox for unknown executables.
type Suite struct {
	ID      string `json:"suite_id"`
	Kind    string `json:"kind"`
	Context string `json:"context,omitempty"`
	Exe     string `json:"path,omitempty"`
	SHA     string `json:"sha256,omitempty"`
}

type testRequest struct {
	Nonce       string `json:"nonce"`
	Suite       string `json:"suite_id"`
	Revision    string `json:"revision"`
	ArtifactSHA string `json:"artifact_sha256"`
	Kind        string `json:"kind"`
	Designer    string `json:"designer"`
}
type testResult struct {
	Nonce       string        `json:"nonce"`
	Suite       string        `json:"suite_id"`
	Revision    string        `json:"revision"`
	ArtifactSHA string        `json:"artifact_sha256"`
	Checks      []Measurement `json:"checks"`
}
type Measurement struct {
	Name     string `json:"name"`
	Passed   bool   `json:"passed"`
	Actual   string `json:"actual"`
	Expected string `json:"expected"`
}

var (
	decimal      = regexp.MustCompile(`^-?(0|[1-9][0-9]{0,37})(\.[0-9]{1,28})?$`)
	suiteChanged = &fault{Code: "TEST_SUITE_CHANGED", Message: "Исполняемый файл набора недоступен или отличается от зарегистрированного. Проверьте локальный профиль."}
	badReport    = &fault{Code: "INVALID_TEST_REPORT", Message: "Нет корректных измерений для этой ревизии и запуска. Проверьте журнал зарегистрированного набора."}
	suiteFailed  = &fault{Code: "TEST_RUNNER_FAILED", Message: "Тестовый процесс не завершил проверку штатно. Проверьте локальные условия запуска."}
	noRuntime    = &fault{Code: "REVISION_NOT_APPLIED", Message: "Эта ревизия содержит изменения только в Конфигураторе. Сначала проверьте и примените их в копии."}
)

func validSuites(o Options, pinned bool) bool {
	if len(o.Suites) > 16 {
		return false
	}
	ids := map[string]bool{}
	for _, s := range o.Suites {
		if !slices.Contains([]string{"", "managed_client", "external_connection", "client_and_connection"}, s.Context) || !targetKey.MatchString(s.ID) || ids[s.ID] || !local(s.Exe) || !strings.EqualFold(filepath.Ext(s.Exe), ".exe") ||
			(pinned || s.SHA != "") && !digestKey.MatchString(s.SHA) || s.Kind != "configuration" && (!packageType(s.Kind) || !o.AllowBuild) {
			return false
		}
		ids[s.ID] = true
	}
	return true
}
func (e *Engine) suite(id string) (Suite, bool) {
	for _, s := range e.c.Suites {
		if s.ID == id {
			return s, true
		}
	}
	return Suite{}, false
}
func (e *Engine) publicSuites() []Suite {
	out := make([]Suite, 0, len(e.c.Suites))
	for _, s := range e.c.Suites {
		out = append(out, Suite{ID: s.ID, Kind: s.Kind, Context: s.Context})
	}
	return out
}

func parseMeasurements(req testRequest, b []byte) ([]Measurement, *fault) {
	var got testResult
	if !wire.Valid(b) || json.Unmarshal(b, &got) != nil || got.Nonce != req.Nonce || got.Suite != req.Suite ||
		got.Revision != req.Revision || got.ArtifactSHA != req.ArtifactSHA || len(got.Checks) == 0 || len(got.Checks) > 64 {
		return nil, badReport
	}
	// encoding/json accepts case aliases, null for scalars, and missing fields.
	// Require exactly the shape we serialize, independent of JSON key order.
	exact, err := json.Marshal(got)
	var raw, canonical any
	if err != nil || json.Unmarshal(b, &raw) != nil || json.Unmarshal(exact, &canonical) != nil || !reflect.DeepEqual(raw, canonical) {
		return nil, badReport
	}
	seen := map[string]bool{}
	for _, c := range got.Checks {
		if seen[c.Name] || !targetKey.MatchString(c.Name) || !decimal.MatchString(c.Actual) || !decimal.MatchString(c.Expected) {
			return nil, badReport
		}
		actual, ok1 := new(big.Rat).SetString(c.Actual)
		expected, ok2 := new(big.Rat).SetString(c.Expected)
		if !ok1 || !ok2 || c.Passed != (actual.Cmp(expected) == 0) {
			return nil, badReport
		}
		seen[c.Name] = true
	}
	return got.Checks, nil
}

func (e *Engine) runSuite(ctx context.Context, j *record, in Input, h head) *fault {
	s, ok := e.suite(in.Suite)
	if !ok {
		return denied
	}
	if h.Staged {
		return noRuntime
	}
	j.Suite, j.Kind, j.TestContext = s.ID, s.Kind, s.Context
	j.SuiteSHA = s.SHA
	var packageJob record
	switch s.Kind {
	case "epf", "erf":
		b, f := e.built(ctx, in.Artifact, in.ArtifactSHA, h)
		if f != nil {
			return f
		}
		if b.Kind != s.Kind {
			return denied
		}
		packageJob = b
		j.Artifact, j.ArtifactSHA = b.Artifact, b.ArtifactSHA
	case "cfe":
		if h.ExtensionSHA == "" || in.Artifact != "" || in.ArtifactSHA != "" {
			return denied
		}
		j.Artifact, j.ArtifactSHA = h.Extension, h.ExtensionSHA
	case "configuration":
		if in.Artifact != "" || in.ArtifactSHA != "" {
			return invalid
		}
	default:
		return denied
	}
	exe, f := pinned(ctx, s.Exe, s.SHA)
	if f != nil {
		return suiteChanged
	}
	defer exe.Close()
	designer, f := pinned(ctx, e.c.Platform.Exe, e.c.Platform.SHA)
	if f != nil {
		return platformMissing
	}
	defer designer.Close()
	if packageJob.Job != "" {
		if f = e.consent(packageJob, s.ID, false); f != nil {
			return f
		}
	}
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	defer e.discardWork(d.root)
	if packageJob.Job != "" {
		out := artifactFile(d.root, s.Kind)
		if _, err := copyImage(ctx, artifactFile(e.workDir(packageJob.Request), s.Kind), out, j.ArtifactSHA); err != nil {
			return stale
		}
		file, err := pinned(ctx, out, j.ArtifactSHA)
		if err != nil {
			return err
		}
		defer file.Close()
	}
	req := testRequest{Nonce: domain.CallID(), Suite: s.ID, Revision: h.Revision, ArtifactSHA: j.ArtifactSHA, Kind: s.Kind, Designer: e.c.Platform.Exe}
	data, err := json.Marshal(req)
	result := filepath.Join(d.root, "result.json")
	if _, re := os.Lstat(result); !os.IsNotExist(re) || err != nil || writeNew(filepath.Join(d.root, "request.json"), data) != nil {
		return incomplete
	}
	if f = e.advance(j, "test"); f != nil {
		return f
	}
	if packageJob.Job != "" {
		if f = e.consent(packageJob, s.ID, true); f != nil {
			return f
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(e.c.TimeoutSeconds)*time.Second)
	defer cancel()
	start := time.Now()
	rc, err := e.run(ctx, s.Exe, nil, d.root)
	step := Step{Kind: "test", Status: "blocked", Exit: rc, MS: time.Since(start).Milliseconds()}
	defer func() { j.Steps = append(j.Steps, step) }()
	if ctx.Err() != nil {
		return reason(ctx.Err())
	}
	if err != nil {
		return suiteFailed
	}
	switch rc {
	case 0:
	case 21, 22:
		code := "BSL_SYNTAX"
		if rc == 22 {
			code = "QUERY_SOURCE_MISSING"
		}
		step.Status = "failed"
		j.Verdict = "failed"
		j.Issues = []Issue{{Code: code, Source: "test", Context: s.Context}}
		return nil
	case 23:
		return &fault{Code: "CONFIRMATION_REQUIRED", Message: "Проверка остановлена на запросе подтверждения в 1С. Не отключайте защиту. Проверьте зарегистрированный способ запуска и журнал."}
	default:
		return suiteFailed
	}
	raw, err := readSmall(result, 64<<10)
	if err != nil {
		return badReport
	}
	values, f := parseMeasurements(req, raw)
	if f != nil {
		return f
	}
	if !e.current() {
		return denied
	}
	step.Status = "passed"
	for _, v := range values {
		if !v.Passed {
			j.FailedCount++
			step.Status = "failed"
			j.Verdict = "failed"
		}
	}
	j.TestCount = len(values)
	j.Measurements = values
	j.Results = []string{"tests"}
	return nil
}
