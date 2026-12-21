package onec

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"onec-mcp/internal/domain"
)

func TestUnknownExecutionNeverReplayed(t *testing.T) {
	for _, tc := range []struct {
		name          string
		status        int
		content, body string
	}{
		{"server", 500, "application/json", "{}"},
		{"deadline", 504, "application/json", "{}"},
		{"proxy", 200, "text/html", "<body>secret</body>"},
		{"malformed", 200, "application/json", "{"},
		{"mismatch", 200, "application/json", `{"ok":true,"call_id":"00000000-0000-4000-8000-000000000001","data":{"columns":[{"name":"Итого","type_info":{"types":["number"],"types_complete":true,"reference_targets":[]}}],"rows":[],"row_count":0,"truncated":false,"cut_reason":"none","scope":"accessible_to_current_user"}}`},
		{"missing row", 200, "application/json", `{"ok":true,"call_id":"ID","data":{"columns":[{"name":"Итого","type_info":{"types":["number"],"types_complete":true,"reference_targets":[]}}],"rows":[],"row_count":1,"truncated":false,"cut_reason":"none","scope":"accessible_to_current_user"}}`},
		{"oversize", 200, "application/json", strings.Repeat("x", MaxResponse+1)},
		{"broken stream", 200, "application/json", "disconnect"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := domain.CallID()
			var posts atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "POST" || r.URL.Path != Root+domain.Execute.Path {
					t.Error(r.Method, r.URL.Path)
				}
				posts.Add(1)
				w.Header().Set("Content-Type", tc.content)
				if tc.body == "disconnect" {
					w.Header().Set("Content-Length", "1000")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, strings.ReplaceAll(tc.body, "ID", id))
			}))
			defer server.Close()
			c, fault := New(server.URL, "demo", "demo", server.Client().Transport)
			if fault != nil {
				t.Fatal(fault)
			}
			info := sample(id).Data
			info.Operations = []string{domain.Execute.Operation}
			got, fault := c.Read(t.Context(), id, info, domain.Execute, map[string]any{"query": "ВЫБРАТЬ РАЗРЕШЕННЫЕ Р.Поле ИЗ Регистр.Записи КАК Р", "parameters": []any{}, "max_rows": 5})
			if got != nil || fault != domain.ExecutionUnknown || posts.Load() != 1 {
				t.Fatal(got, fault, posts.Load())
			}
		})
	}
}
