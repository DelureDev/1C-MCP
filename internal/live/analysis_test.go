package live

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"onec-mcp/internal/analysis"
	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/onec"
	"onec-mcp/internal/profile"
)

// Exercise the actual live stack through TLS, including the flag/role
// intersection, the cache recheck and an uncertain upstream outcome.
func TestAnalysisTLS(t *testing.T) {
	const instance = "00000000-0000-4000-8000-000000000001"
	const user = "00000000-0000-4000-8000-000000000002"
	const query = "ВЫБРАТЬ РАЗРЕШЕННЫЕ Т.Код КАК Код ИЗ Справочник.Товары КАК Т"
	var executions, checks atomic.Int32
	var grants atomic.Int32
	var unknown atomic.Bool
	info := domain.Info{
		Database: domain.Database{API: "1.0", CFE: "0.11.0-pilot", Revision: "r1", Config: "Тест", Version: "v1",
			Platform: "8.3", Timezone: "UTC", Extensions: []domain.Extension{}},
		Instance: instance, User: user, Scope: "accessible_to_current_user", References: []string{},
		Operations: []string{"query.validate", "query.execute", "reports.schema"},
		Limits:     domain.Limits{Rows: 10, Columns: 16, Bytes: onec.MaxResponse, QueryChars: 8192, Parameters: 16, PageSize: 50},
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Call-Id")
		if login, pass, ok := r.BasicAuth(); !ok || login != "test" || pass != "fake" || id == "" || r.TLS == nil {
			t.Error("wrong credentials or transport")
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/pub"+onec.InfoPath {
			i := info
			g := grants.Load()
			if g >= 1 {
				i.Operations = append(slices.Clone(i.Operations), "query.snapshot")
				i.Limits.SnapshotBytes, i.Limits.SnapshotRows, i.Limits.SnapshotTimeout = 1<<20, 500, 20
				i.SnapshotEngine = "inline"
			}
			if g >= 2 {
				i.Operations = append(i.Operations, "reports.execute")
			}
			_ = json.NewEncoder(w).Encode(domain.Response{OK: true, CallID: id, Data: i})
			return
		}
		if r.Method != "POST" || r.Header.Get("X-Expected-Instance") != instance || r.Header.Get("X-Expected-User") != user ||
			r.Header.Get("X-Expected-Schema") != "r1" {
			t.Error("unbound query")
		}
		var args map[string]any
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil || args["query"] != query {
			t.Error("wrong request")
		}
		switch r.URL.Path {
		case "/pub" + onec.Root + domain.Validate.Path:
			checks.Add(1)
			if args["max_rows"] != float64(10) || args["work"] != nil {
				t.Error("invalid preflight")
			}
			fmt.Fprintf(w, `{"ok":true,"call_id":"%s","data":{"valid":true,"checked":["syntax","read_policy","sources","fields","parameters"],"deferred":["row_access","runtime_types","runtime_limits"],"fields":["Т.Код"],"sources":["Справочник.Товары"],"issues":[]}}`, id)
		case "/pub" + onec.Root + domain.Execute.Path:
			executions.Add(1)
			if args["max_rows"] != float64(500) || args["work"] != "query" || args["job_id"] == nil || args["wait_ms"] != nil {
				t.Error("wrong snapshot")
			}
			if unknown.Load() {
				w.WriteHeader(http.StatusGatewayTimeout)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"call_id":"%s","data":{"state":"completed","result":{"columns":[{"name":"Код","type_info":{"types":["string"],"types_complete":true,"reference_targets":[]}}],"rows":[[{"type":"string","value":"demo-code"}]],"row_count":1,"truncated":false,"cut_reason":"none","scope":"accessible_to_current_user"}}}`, id)
		default:
			t.Error("unexpected route", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	b := profile.LiveBase{Binding: domain.Binding{Base: domain.Base{ID: "ut", Label: "УТ"}, Instance: instance, User: user}, Endpoint: server.URL + "/pub"}
	b.Credential = profile.CredentialTarget(b)
	p := profile.Profile{Format: profile.LiveFormat, LiveBases: []profile.LiveBase{b}}
	r := &Reader{Profile: p, Store: fakeStore{b.Credential: {Login: "test", Password: "fake"}}, Transport: server.Client().Transport, AllowQueries: true}
	grants.Store(2)
	i, f := r.Info(t.Context(), "ut", domain.CallID())
	if f != nil || i.SnapshotEngine != "" || i.Limits.SnapshotBytes != 0 || slices.Contains(i.Operations, domain.Snapshot.Operation) {
		t.Fatal("flag", i, f)
	}
	for _, route := range []domain.Route{domain.Snapshot, domain.RunReport, domain.CancelRead, domain.ReportOptions} {
		if _, fault := r.Read(t.Context(), "ut", domain.CallID(), i, route, nil); fault != domain.Denied {
			t.Fatal("ungranted", route, fault)
		}
	}
	r.AllowQueries, r.AllowAnalysis = false, true
	s := app.New(p, r)
	defer s.Close()
	export := t.TempDir()
	if slices.Contains(s.Tools(), analysis.Export) || s.EnableExport(export) != nil {
		t.Fatal("export must be opt-in")
	}
	for g := int32(0); g <= 2; g++ {
		grants.Store(g)
		result := s.Call(t.Context(), app.Capabilities, "ut")
		if !result.OK {
			t.Fatal(result.Error)
		}
		tools := result.Data.(map[string]any)["tools"].([]string)
		if slices.Contains(tools, analysis.Export) != (g > 0) || slices.Contains(tools, analysis.Start) != (g > 0) ||
			slices.Contains(tools, analysis.Options) != (g > 1) || slices.Contains(tools, analysis.Report) != (g > 1) || !slices.Contains(tools, app.Execute) {
			t.Fatal(g, tools)
		}
	}
	start := func() map[string]any {
		z := s.Invoke(t.Context(), analysis.Start, map[string]any{"base_id": "ut", "query": query, "max_rows": 500, "parameters": []any{}, "wait_ms": float64(5000)})
		if !z.OK {
			t.Fatal(z.Error)
		}
		return z.Data.(map[string]any)
	}
	job := start()
	if job["state"] != "completed" || executions.Load() != 1 || checks.Load() != 2 {
		t.Fatal(job, checks.Load(), executions.Load())
	}
	page := map[string]any{"base_id": "ut", "job_id": job["job_id"], "cursor": "", "limit": float64(50)}
	got := s.Invoke(t.Context(), analysis.Page, page)
	raw, _ := json.Marshal(got)
	if !got.OK || !strings.Contains(string(raw), "demo-code") || checks.Load() != 3 || executions.Load() != 1 {
		t.Fatal(got, checks.Load(), executions.Load())
	}
	grants.Store(0)
	z := s.Invoke(t.Context(), analysis.Export, map[string]any{"base_id": "ut", "job_id": job["job_id"], "format": "json"})
	raw, _ = json.Marshal(z)
	if z.Error != domain.Changed || z.Data != nil || strings.Contains(string(raw), `"data"`) {
		t.Fatal("revocation", string(raw))
	}
	if entries, err := os.ReadDir(export); err != nil || len(entries) != 0 {
		t.Fatal("unexpected export")
	}
	grants.Store(2)
	if z = s.Invoke(t.Context(), analysis.Page, page); z.OK || z.Error.Code != "READ_NOT_FOUND" {
		t.Fatal("revoked snapshot survived")
	}
	unknown.Store(true)
	job = start()
	if job["state"] != "unknown" || job["code"] != domain.ExecutionUnknown.Code || executions.Load() != 2 {
		t.Fatal(job)
	}
	after := start()
	if after["state"] != "failed" || after["code"] != domain.Busy.Code || after["execution"] != "not_started" ||
		executions.Load() != 2 || checks.Load() != 4 {
		t.Fatal("quarantine", after, checks.Load(), executions.Load())
	}
}
