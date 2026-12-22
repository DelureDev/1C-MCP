package onec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"onec-mcp/internal/domain"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSnapshotWire(t *testing.T) {
	const col = `{"name":"Итого","type_info":{"types":["string"],"types_complete":true,"reference_targets":[]}}`
	const cell = `[{"type":"string","value":"x"}]`
	const scope = "accessible_to_current_user"
	result := func(column, rows string, n int) string {
		return fmt.Sprintf(`{"state":"completed","result":{"columns":[%s],"rows":[%s],"row_count":%d,"truncated":false,"cut_reason":"none","scope":"%s"}}`, column, rows, n, scope)
	}
	long := strings.TrimSuffix(strings.Repeat(strings.Replace(cell, `"x"`, `"`+strings.Repeat("x", 130)+`"`, 1)+",", 1200), ",")
	for _, test := range []struct {
		name, reply string
		want        *domain.Fault
	}{
		{"empty", result(col, "", 0), nil},
		{"large", result(col, long, 1200), nil},
		{"above snapshot bytes", result(col, long+strings.Repeat(" ", 1<<20), 1200), domain.ExecutionUnknown},
		{"row count", result(col, cell, 2), domain.ExecutionUnknown},
		{"above requested rows", result(col, long+","+cell, 1201), domain.ExecutionUnknown},
		{"wrong width", result(col, `[{"type":"string","value":"a"},{"type":"string","value":"b"}]`, 1), domain.ExecutionUnknown},
		{"wrong type", result(col, `[{"type":"number","value":"1"}]`, 1), domain.ExecutionUnknown},
		{"duplicate column", result(col+","+col, "", 0), domain.ExecutionUnknown},
		{"unknown", `{"state":"unknown"}`, domain.ExecutionUnknown},
		{"timeout", `{"state":"timeout"}`, nil},
		{"cancelled", `{"state":"cancelled"}`, nil},
		{"rejected", `{"state":"failed","code":"QUERY_EXECUTION"}`, nil},
		{"diagnostic leak", `{"state":"failed","code":"QUERY_EXECUTION","text":"private"}`, domain.ExecutionUnknown},
		{"mixed states", `{"state":"completed","result":null}`, domain.ExecutionUnknown},
		{"duplicate key", `{"state":"cancelled","state":"cancelled"}`, domain.ExecutionUnknown},
		{"foreign action", `{"state":"cancel_requested"}`, domain.ExecutionUnknown},
		{"scope", strings.Replace(result(col, cell, 1), scope, "all", 1), domain.ExecutionUnknown},
	} {
		t.Run(test.name, func(t *testing.T) {
			id, job := domain.CallID(), domain.CallID()
			info := sample(id).Data
			info.Operations = []string{"query.validate", "query.execute", "query.snapshot"}
			info.Limits.SnapshotRows = 2000
			info.Limits.SnapshotTimeout = 110
			info.Limits.SnapshotBytes = 1 << 20
			info.SnapshotEngine = "inline"
			calls := 0
			c, _ := New("https://test/ut", "test", "fake", roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Path != "/ut"+Root+"/query/execute" || r.Method != "POST" ||
					r.Header.Get("X-Call-Id") != id || r.Header.Get("X-Expected-Instance") != info.Instance ||
					r.Header.Get("X-Expected-User") != info.User || r.Header.Get("X-Expected-Schema") != info.Revision {
					t.Fatal("request binding")
				}
				if d, _ := r.Context().Deadline(); time.Until(d) < 118*time.Second || time.Until(d) > 120*time.Second {
					t.Fatal("deadline")
				}
				b, _ := io.ReadAll(r.Body)
				if !bytes.Contains(b, []byte(job)) || !bytes.Contains(b, []byte(`"work":"query"`)) {
					t.Fatal("request body")
				}
				payload := `{"ok":true,"call_id":"` + id + `","data":` + test.reply + `}`
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(payload))}, nil
			}))
			input := map[string]any{"work": "query", "job_id": job, "query": "ВЫБРАТЬ", "parameters": []any{}, "max_rows": 1200}
			d, f := c.Read(t.Context(), id, info, domain.Snapshot, input)
			if f != test.want || calls != 1 || (d == nil) != (test.want != nil) {
				t.Fatal(calls, f)
			}
			input["max_rows"] = 2001
			if _, f := c.Read(t.Context(), id, info, domain.Snapshot, input); f != domain.Invalid || calls != 1 {
				t.Fatal("limits", f)
			}
			if _, f := c.Read(t.Context(), id, info, domain.Execute, input); f != domain.Invalid || calls != 1 {
				t.Fatal("wrong wire", f)
			}
		})
	}
}

func TestReportColumnAndControlWire(t *testing.T) {
	id, job := domain.CallID(), domain.CallID()
	i := sample(id).Data
	i.Operations = []string{"query.validate", "query.execute", "query.snapshot", "reports.schema", "reports.execute"}
	i.Limits.SnapshotRows, i.Limits.SnapshotTimeout, i.Limits.SnapshotBytes = 100, 10, 1<<20
	i.SnapshotEngine = "background"
	var reply string
	c, _ := New("https://test/ut", "test", "fake", roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if (body["work"] == "options") != (r.URL.Path == "/ut"+Root+"/reports/schema") {
			t.Fatal("wrong endpoint")
		}
		payload := `{"ok":true,"call_id":"` + id + `","data":` + reply + `}`
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(payload))}, nil
	}))
	test := func(route domain.Route, body map[string]any, want *domain.Fault) {
		t.Helper()
		if _, f := c.Read(t.Context(), id, i, route, body); f != want {
			t.Fatal(f, want)
		}
	}
	test(domain.Snapshot, nil, domain.Invalid)
	test(domain.RunReport, nil, domain.Invalid)
	options := map[string]any{"work": "options", "object": "", "limit": 50, "cursor": ""}
	reply = `{"object":"","items":[{"kind":"report","name":"Отчет.Тест","description":""}],"next_cursor":""}`
	test(domain.ReportOptions, options, nil)
	options["object"] = "Отчет.Другой"
	test(domain.ReportOptions, options, domain.BadReply)
	options["object"] = ""
	reply = strings.Replace(reply, `"report"`, `"active_filter"`, 1)
	test(domain.ReportOptions, options, domain.BadReply)
	body := map[string]any{"work": "report", "object": "Отчет.Тест", "variant": "Тест", "job_id": job, "max_rows": 1, "filters": []any{}, "parameters": []any{}, "fields": []any{"Товар.Код"}, "group_by": []any{"Товар.Код"}}
	reply = `{"state":"completed","result":{"columns":[{"name":"ТоварКод","type_info":{"types":["string"],"types_complete":true,"reference_targets":[]}}],"rows":[],"row_count":0,"truncated":false,"cut_reason":"none","scope":"accessible_to_current_user"}}`
	test(domain.RunReport, body, nil)
	reply = strings.Replace(reply, "ТоварКод", "ЧужойКод", 1)
	test(domain.RunReport, body, domain.ExecutionUnknown)
	reply = `{"state":"cancel_requested"}`
	test(domain.CancelRead, map[string]any{"work": "cancel", "job_id": job}, nil)
	reply = `{"state":"cancelled"}`
	test(domain.CancelRead, map[string]any{"work": "cancel", "job_id": job}, domain.BadReply)
}
