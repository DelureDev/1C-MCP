package contracts

import (
	"encoding/json"
	"github.com/google/jsonschema-go/jsonschema"
	"testing"
)

func TestDiagnosticsOptIn(t *testing.T) {
	var catalog struct {
		Tools []struct {
			Name  string            `json:"name"`
			Input jsonschema.Schema `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(Tools, &catalog); err != nil {
		t.Fatal(err)
	}
	for _, tool := range catalog.Tools {
		if tool.Name != "apply_change" && tool.Name != "preview_change" && tool.Name != "get_change_status" && tool.Name != "get_write_policy" {
			continue
		}
		schema, err := tool.Input.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []any{true, false, "true", nil, float64(1)} {
			mode := map[string]string{"apply_change": "apply", "preview_change": "preview", "get_change_status": "status", "get_write_policy": "policy"}[tool.Name]
			body := map[string]any{"base_id": "ut", "diagnostics": value}
			if mode == "apply" || mode == "preview" {
				body["object"] = "Документ.А"
				body["action"] = "post"
				body["target_id"] = "00000000-0000-4000-8000-000000000001"
			}
			if mode == "apply" {
				body["expected_version"] = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			}
			if mode == "apply" || mode == "status" {
				body["request_id"] = "00000000-0000-4000-8000-000000000002"
			}
			want := mode == "apply" && value == true
			if got := schema.Validate(body) == nil; got != want {
				t.Fatalf("MCP %s %v got %v", mode, value, got)
			}
			delete(body, "base_id")
			body["mode"] = mode
			if got := Valid("WriteRequest", body); got != want {
				t.Fatalf("HTTP %s %v got %v", mode, value, got)
			}
		}
	}
}
