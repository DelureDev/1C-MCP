package contracts

import (
	"encoding/json"
	"maps"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// CLI flags control visibility. When visible, an MCP tool must accept the same
// payload as its HTTP alternative after the process-local keys are translated.
func TestAnalysisContracts(t *testing.T) {
	var catalog struct {
		Tools []struct {
			Name  string
			Input jsonschema.Schema `json:"inputSchema"`
		}
	}
	if err := json.Unmarshal(Tools, &catalog); err != nil {
		t.Fatal(err)
	}
	inputs := map[string]*jsonschema.Resolved{}
	for _, tool := range catalog.Tools {
		v, err := tool.Input.Resolve(nil)
		if err != nil || inputs[tool.Name] != nil {
			t.Fatalf("invalid or duplicate tool %q: %v", tool.Name, err)
		}
		inputs[tool.Name] = v
	}
	const id = "11111111-1111-4111-8111-111111111111"
	const options = `{"object":"Отчет.Склад","cursor":"","limit":50}`
	const query = `{"query":"ВЫБРАТЬ 1 КАК Номер","parameters":[],"max_rows":50000}`
	const report = `{"object":"Отчет.Склад","variant":"Ведомость","parameters":[{"name":"Период","value":{"type":"period","start":"2024-02-29T00:00:00","end":"2024-02-29T23:59:59"}}],"filters":[{"field":"Приход","op":"gt","value":{"type":"number","value":"0"}}],"fields":["Товар.Код","Приход"],"group_by":["Товар.Код"],"max_rows":50000}`
	const job = `{"job_id":"` + id + `"}`
	for _, tc := range []struct {
		tool, http, work, sample string
		wait                     bool
		invalid                  []string
	}{
		{"get_report_options", "ReportOptionsRequest", "options", options, false, []string{`{"limit":51}`, `{"object":"Документ.Приход"}`}},
		{"start_query", "SnapshotRequest", "query", query, true, []string{`{"max_rows":50001}`, `{"parameters":[{"name":"П","value":{"type":"period"}}]}`}},
		{"run_report", "RunReportRequest", "report", report, true, []string{`{"fields":["Сумма(Приход)"]}`, `{"group_by":["Товар.Код","Товар.Код"]}`, `{"filters":[{"field":"Ф","op":"like","value":{"type":"string","value":"%"}}]}`, `{"parameters":[{"name":"Д","value":{"type":"period","end":"2024-02-29T23:59:59"}}]}`}},
		{"cancel_read", "CancelReadRequest", "cancel", job, false, []string{`{"job_id":"1"}`}},
		{"get_read_status", "", "", job, true, []string{`{"job_id":null}`}},
		{"close_read", "", "", job, false, []string{`{"work":"cancel"}`}},
		{"get_read_page", "", "", `{"job_id":"` + id + `","limit":50,"cursor":""}`, false, []string{`{"limit":0}`, `{"limit":51}`, `{"cursor":null}`}},
		{"export_read", "", "", `{"job_id":"` + id + `","format":"csv"}`, false, []string{`{"format":"xlsx"}`, `{"path":"file.csv"}`}},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			input := inputs[tc.tool]
			if input == nil {
				t.Fatal("missing tool")
			}
			for n, patch := range append([]string{`{}`, `{"expression":"Код"}`}, tc.invalid...) {
				var a map[string]any
				for _, raw := range []string{tc.sample, patch} {
					if err := json.Unmarshal([]byte(raw), &a); err != nil {
						t.Fatal(err)
					}
				}
				if input.Validate(a) == nil {
					t.Fatal("missing base_id accepted")
				}
				a["base_id"] = "ut"
				want := n == 0
				if (input.Validate(a) == nil) != want {
					t.Fatalf("MCP accepted mismatch for %s", patch)
				}
				wire := maps.Clone(a)
				if n == 0 {
					for _, ms := range []float64{-1, 0, 5000, 5001, 1.5} {
						a["wait_ms"] = ms
						if (input.Validate(a) == nil) != (tc.wait && (ms == 0 || ms == 5000)) {
							t.Fatalf("wait_ms %g", ms)
						}
					}
				}
				if tc.http == "" {
					continue
				}
				delete(wire, "base_id")
				wire["work"] = tc.work
				if tc.work == "report" || tc.work == "query" {
					wire["job_id"] = id
				}
				for _, name := range []string{"ReportOptionsRequest", "SnapshotRequest", "RunReportRequest", "CancelReadRequest", "QueryRequest", "ReportRequest", "TotalsRequest", "WriteRequest"} {
					if Valid(name, wire) != (want && name == tc.http) {
						t.Fatalf("HTTP %s mismatch for %s", name, patch)
					}
				}
				for _, key := range []string{"wait_ms", "base_id", "file"} {
					wire[key] = a[key]
					if Valid(tc.http, wire) {
						t.Fatalf("HTTP accepted %q", key)
					}
					delete(wire, key)
				}
			}
		})
	}
}
