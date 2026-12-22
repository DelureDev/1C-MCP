package onec

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"onec-mcp/internal/domain"
	"testing"
)

func TestTotalsWireAndResponse(t *testing.T) {
	for _, variant := range []string{"ok", "incomplete", "renamed", "text resource", "text cell", "malformed"} {
		t.Run(variant, func(t *testing.T) {
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "POST" || r.URL.Path != Root+domain.Execute.Path {
					t.Error(r.Method, r.URL.Path)
				}
				var body map[string]any
				if json.NewDecoder(r.Body).Decode(&body) != nil || body["query"] != nil || len(body) != 7 {
					t.Error("unexpected body", body)
				}
				w.Header().Set("Content-Type", "application/json")
				if variant == "malformed" {
					fmt.Fprint(w, "{")
					return
				}
				resource := "R"
				typ := "number"
				if variant == "renamed" {
					resource = "RBalance"
				}
				if variant == "text resource" {
					typ = "string"
				}
				cell := typ
				if variant == "text cell" {
					cell = "string"
				}
				complete := variant != "incomplete" && variant != "text cell"
				fmt.Fprintf(w, `{"ok":true,"call_id":%q,"data":{"columns":[{"name":"D","type_info":{"types":["string"],"types_complete":true,"reference_targets":[]}},{"name":%q,"type_info":{"types":[%q],"types_complete":%t,"reference_targets":[]}}],"rows":[[{"type":"string","value":"x"},{"type":%q,"value":"1"}]],"row_count":1,"truncated":false,"cut_reason":"none","scope":"accessible_to_current_user"}}`, r.Header.Get("X-Call-Id"), resource, typ, complete, cell)
			}))
			defer server.Close()
			c, f := New(server.URL, "demo", "demo", server.Client().Transport)
			if f != nil {
				t.Fatal(f)
			}
			info := sample(domain.CallID()).Data
			info.CFE = "0.8.0"
			info.Scope = "accessible_to_current_user"
			info.Operations = []string{domain.Execute.Operation}
			b := map[string]any{}
			_ = json.Unmarshal([]byte(`{"register":"РегистрНакопления.R","mode":"balance","end":"2026-01-01T00:00:00","dimensions":["D"],"resources":["R"],"filters":[],"max_rows":1}`), &b)
			_, fault := c.Read(t.Context(), domain.CallID(), info, domain.Totals, b)
			valid := variant == "ok" || variant == "incomplete"
			if calls != 1 || (valid && fault != nil) || (!valid && fault != domain.ExecutionUnknown) {
				t.Fatal(calls, fault)
			}
		})
	}
}
