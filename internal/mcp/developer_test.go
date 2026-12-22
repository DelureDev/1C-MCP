package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"onec-mcp/internal/developer"
	"onec-mcp/internal/domain"
)

type fakeDeveloper struct{ readOnly bool }

func (s fakeDeveloper) Tools() []string {
	names := []string{"dev_capabilities", "dev_snapshot", "dev_status", "dev_result", "dev_inspect", "dev_check", "dev_plan", "dev_stage"}
	if s.readOnly {
		return names[:6]
	}
	return names
}
func (s fakeDeveloper) Call(ctx context.Context, op string, in developer.Input) (any, *domain.Fault) {
	if in.Target == "other" {
		return nil, domain.Invalid
	}
	return map[string]any{"tool": op, "target": in.Target}, nil
}

func TestDeveloperRejectsAmbiguousAndOversizedInputBeforeDispatch(t *testing.T) {
	var schema jsonschema.Schema
	err := json.Unmarshal([]byte(`{"type":"object"}`), &schema)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`{"target_id":"x","target_id":"y"}`, `{"TARGET_ID":"x"}`, `{"target_id":"` + strings.Repeat("x", 65536) + `"}`, `{"edits":[{"kind":"x","kind":"y"}]}`} {
		r := developerCall(t.Context(), fakeDeveloper{}, "dev_plan", resolved, json.RawMessage(s))
		if r.OK || r.Error != domain.Invalid {
			t.Fatal("ambiguous request accepted")
		}
	}
}

func TestDeveloperContract(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		backend := fakeDeveloper{readOnly: readOnly}
		server, err := NewDeveloper(backend)
		if err != nil {
			t.Fatal(err)
		}
		c, s := sdk.NewInMemoryTransports()
		ss, err := server.Connect(t.Context(), s, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ss.Close()
		cs, err := sdk.NewClient(&sdk.Implementation{Name: "development-test", Version: "1"}, nil).Connect(t.Context(), c, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		tools, err := cs.ListTools(t.Context(), nil)
		if err != nil || len(tools.Tools) != len(backend.Tools()) {
			t.Fatal(err, "missing or extra developer tools")
		}
		for _, tool := range tools.Tools {
			if !strings.HasPrefix(tool.Name, "dev_") || tool.Name == "dev_stage" && (tool.Annotations.ReadOnlyHint || tool.Annotations.DestructiveHint == nil || !*tool.Annotations.DestructiveHint) {
				t.Fatalf("bad annotation for %s", tool.Name)
			}
		}
		id := domain.CallID()
		rev := strings.Repeat("a", 64)
		job := "job_" + id
		for _, tc := range []struct {
			name string
			args map[string]any
			ok   bool
		}{
			{"dev_capabilities", map[string]any{}, true},
			{"dev_capabilities", map[string]any{"path": "SECRET"}, false},
			{"dev_snapshot", map[string]any{"target_id": "ut", "request_id": id}, true},
			{"dev_snapshot", map[string]any{"target_id": "ut", "request_id": id, "password": "SECRET"}, false},
			{"dev_snapshot", map[string]any{"target_id": "../", "request_id": id}, false},
			{"dev_status", map[string]any{"target_id": "ut", "request_id": id, "job_id": job}, false},
			{"dev_status", map[string]any{"target_id": "ut", "request_id": id}, true},
			{"dev_status", map[string]any{"target_id": "ut", "job_id": job}, true},
			{"dev_status", map[string]any{"target_id": "ut"}, false},
			{"dev_result", map[string]any{"target_id": "ut", "job_id": job, "result_id": "issues", "limit": 10}, true},
			{"dev_inspect", map[string]any{"target_id": "ut", "workspace_id": "ws_" + id, "revision": rev, "view": "summary"}, true},
			{"dev_inspect", map[string]any{"target_id": "ut", "workspace_id": "ws_" + id, "revision": rev, "view": "procedure", "module_id": "Документ.Пример.Форма.Основная", "procedure": "Открытие"}, true},
			{"dev_inspect", map[string]any{"target_id": "ut", "workspace_id": "ws_" + id, "revision": rev, "view": "procedure"}, false},
			{"dev_check", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "checks": []string{"configuration", "modules"}}, true},
			{"dev_check", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "checks": []string{"configuration", "configuration"}}, false},
			{"dev_check", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "checks": []string{"UpdateDBCfg"}}, false},
			{"dev_stage", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "plan_id": "plan_" + id, "plan_hash": rev}, !readOnly},
			{"dev_stage", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "plan_id": "plan_" + id, "approved": true}, false},
			{"dev_plan", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "edits": []any{map[string]any{"kind": "replace_procedure", "module_id": "ОбщийМодуль.Код", "procedure": "Вход", "expected_sha256": rev, "new_text": "examples"}}}, !readOnly},
			{"dev_plan", map[string]any{"target_id": "ut", "request_id": id, "workspace_id": "ws_" + id, "revision": rev, "edits": []any{map[string]any{"kind": "replace_procedure", "module_id": "ОбщийМодуль.Код", "procedure": "Вход", "expected_sha256": rev, "new_text": "examples", "args": "SECRET"}}}, false},
		} {
			r, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: tc.name, Arguments: tc.args})
			if err != nil {
				if readOnly && (tc.name == "dev_plan" || tc.name == "dev_stage") {
					continue
				}
				t.Fatal(tc.name, err)
			}
			raw, _ := json.Marshal(r)
			if r.IsError == tc.ok || strings.Contains(string(raw), "SECRET") {
				t.Fatalf("%s expected success %v, got %s", tc.name, tc.ok, raw)
			}
		}
	}
}
