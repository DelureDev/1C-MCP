package onec

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"onec-mcp/internal/domain"
	"strings"
	"testing"
)

func TestWriteDiagnostics(t *testing.T) {
	for _, mutation := range []string{"", "unsolicited", "rollback", "version", "text", "hint", "request", "object", "action", "target", "stage", "line", "fraction", "section", "field", "code", "empty", "many", "preview", "status", "policy"} {
		t.Run(mutation, func(t *testing.T) {
			id, request, target := domain.CallID(), domain.CallID(), domain.CallID()
			body := map[string]any{"mode": "apply", "diagnostics": true, "object": "Документ.А", "action": "post", "target_id": target, "expected_version": strings.Repeat("a", 64), "request_id": request}
			issue := map[string]any{"code": "REQUIRED", "section": "", "line": 0, "field": ""}
			d := map[string]any{"state": "rejected", "rolled_back": true, "request_id": request, "object": "Документ.А", "action": "post", "target_id": target, "stage": "post", "issues": []any{issue}}
			switch mutation {
			case "unsolicited":
				delete(body, "diagnostics")
			case "rollback":
				d["rolled_back"] = false
			case "version":
				d["version"] = ""
			case "text":
				issue["message"] = "unsafe"
			case "hint":
				issue["hint"] = "unsafe"
			case "request":
				d["request_id"] = domain.CallID()
			case "object":
				d["object"] = "Документ.Б"
			case "action":
				d["action"] = "update"
			case "target":
				d["target_id"] = ""
			case "stage":
				d["stage"] = "write"
			case "line":
				issue["line"] = 1
			case "fraction":
				issue["line"] = 0.5
			case "section":
				issue["section"] = "bad text"
			case "field":
				issue["field"] = "bad.text"
			case "code":
				issue["code"] = "OTHER"
			case "empty":
				d["issues"] = []any{}
			case "many":
				d["issues"] = []any{issue, issue, issue, issue, issue, issue, issue, issue, issue}
			case "preview":
				body["mode"] = "preview"
				delete(body, "diagnostics")
				delete(body, "request_id")
				delete(body, "expected_version")
			case "status":
				body = map[string]any{"mode": "status", "request_id": request}
			case "policy":
				body = map[string]any{"mode": "policy"}
			}
			hits := 0
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits++
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"ok": true, "call_id": id, "data": d})
			}))
			defer s.Close()
			c, _ := New(s.URL, "u", "p", s.Client().Transport)
			i := sample(id).Data
			i.Operations = []string{"write"}
			got, f := c.Write(t.Context(), id, i, body)
			if hits != 1 {
				t.Fatalf("hits %d fault %v", hits, f)
			}
			if mutation == "" {
				if f != nil || got["state"] != "rejected" {
					t.Fatal(got, f)
				}
				return
			}
			want := domain.WriteUnknown
			if mutation == "preview" || mutation == "status" || mutation == "policy" {
				want = domain.BadReply
			}
			if f != want {
				t.Fatalf("got %v want %v", f, want)
			}
		})
	}
}

func TestRejectionStageAndCreateCorrelation(t *testing.T) {
	for _, action := range []string{"create", "create_based", "update", "post", "unpost", "mark_delete", "unmark_delete"} {
		for _, stage := range []string{"validation", "write", "post"} {
			body := map[string]any{"action": action, "object": "Документ.А", "request_id": "r", "target_id": "t"}
			target := "t"
			if action == "create" || action == "create_based" {
				target = ""
			}
			d := map[string]any{"action": action, "object": "Документ.А", "request_id": "r", "target_id": target, "stage": stage, "issues": []any{map[string]any{"line": float64(1), "section": "Товары"}}}
			want := stage == "post" && action == "post" || stage == "write" && action != "post" || stage == "validation" && (action == "create" || action == "create_based" || action == "update" || action == "post")
			if validRejection(d, body) != want {
				t.Fatalf("%s %s", action, stage)
			}
			if target == "" {
				d["target_id"] = "t"
				if validRejection(d, body) {
					t.Fatal("create target accepted")
				}
			}
		}
	}
}
