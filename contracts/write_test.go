package contracts

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestWriteContracts(t *testing.T) {
	if _, e := schemas(); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"mode":"policy"}`, true},
		{`{"mode":"policy","object":"Справочник.А"}`, false},
		{`{"mode":"status"}`, false},
		{`{"mode":"status","request_id":"00000000-0000-4000-8000-000000000001"}`, true},
		{`{"mode":"preview","object":"Справочник.А","action":"create","fields":[{"name":"Имя","type":"string","value":"А"}]}`, true},
		{`{"mode":"preview","object":"Справочник.А","action":"create","fields":[]}`, false},
		{`{"mode":"preview","object":"Справочник.А","action":"create","fields":[{"name":"А","type":"boolean","value":"True"}]}`, false},
		{`{"mode":"preview","object":"Справочник.А","action":"create","fields":[{"name":"А","type":"reference","value":"arbitrary"}]}`, false},
		{`{"mode":"apply","object":"Справочник.А","action":"create","fields":[{"name":"А","type":"string","value":"a"}]}`, false},
		{`{"mode":"preview","object":"Справочник.А","action":"update","target_id":"00000000-0000-4000-8000-000000000001","fields":[{"name":"А","type":"string","value":"a","object":"Справочник.А"}]}`, false},
		{`{"mode":"preview","object":"Справочник.А","action":"post","target_id":"00000000-0000-4000-8000-000000000001","fields":[{"name":"А","type":"string","value":"a"}]}`, false},
	} {
		var v any
		if e := json.Unmarshal([]byte(tc.body), &v); e != nil {
			t.Fatal(e)
		}
		if got := Valid("WriteRequest", v); got != tc.valid {
			t.Errorf("valid=%v for %s", got, tc.body)
		}
	}
}

func TestWriteFieldLimitsAgree(t *testing.T) {
	var catalog struct {
		Tools []struct {
			Name  string            `json:"name"`
			Input jsonschema.Schema `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(Tools, &catalog); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, tool := range catalog.Tools {
		if tool.Name != "preview_change" && tool.Name != "apply_change" {
			continue
		}
		count++
		schema, e := tool.Input.Resolve(nil)
		if e != nil {
			t.Fatal(e)
		}
		for _, n := range []int{4096, 4097, 16384, 16385} {
			for _, rows := range []bool{false, true} {
				fields := []any{map[string]any{"name": "Описание", "type": "string", "value": strings.Repeat("я", n)}}
				body := map[string]any{"base_id": "ut", "object": "Справочник.А", "action": "create"}
				if rows {
					body["rows"] = []any{map[string]any{"section": "Строки", "line": float64(0), "fields": fields}}
				} else {
					body["fields"] = fields
				}
				if tool.Name == "apply_change" {
					body["request_id"] = "11000000-0000-4000-8000-000000000001"
				}
				valid := schema.Validate(body) == nil
				delete(body, "base_id")
				body["mode"] = strings.TrimSuffix(tool.Name, "_change")
				if valid != (n <= 16384) || Valid("WriteRequest", body) != valid {
					t.Fatalf("tool=%s rows=%v length=%d", tool.Name, rows, n)
				}
			}
		}
	}
	if count != 2 {
		t.Fatal(count)
	}
}

func TestCreateBasedContracts(t *testing.T) {
	var catalog struct {
		Tools []struct {
			Name  string
			Input jsonschema.Schema `json:"inputSchema"`
		}
	}
	if err := json.Unmarshal(Tools, &catalog); err != nil {
		t.Fatal(err)
	}
	for _, tool := range catalog.Tools {
		if tool.Name != "preview_change" && tool.Name != "apply_change" {
			continue
		}
		schema, err := tool.Input.Resolve(nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, mutation := range []string{"", "fields", "missing_basis", "basis_extra", "basis_catalog", "basis_id", "target", "rows", "catalog", "old_action", "no_version"} {
			b := map[string]any{"base_id": "ut", "object": "Документ.А", "action": "create_based", "basis": map[string]any{"object": "Документ.Б", "id": "00000000-0000-4000-8000-000000000001"}}
			apply := tool.Name == "apply_change"
			if apply {
				b["request_id"] = "00000000-0000-4000-8000-000000000002"
				b["expected_version"] = strings.Repeat("a", 64)
			}
			switch mutation {
			case "fields":
				b["fields"] = []any{map[string]any{"name": "Имя", "type": "string", "value": "А"}}
			case "missing_basis":
				delete(b, "basis")
			case "basis_extra":
				b["basis"].(map[string]any)["extra"] = true
			case "basis_catalog":
				b["basis"].(map[string]any)["object"] = "Справочник.А"
			case "basis_id":
				b["basis"].(map[string]any)["id"] = "bad"
			case "target":
				b["target_id"] = "00000000-0000-4000-8000-000000000001"
			case "rows":
				b["rows"] = []any{map[string]any{"section": "Строки", "line": float64(0), "fields": []any{map[string]any{"name": "А", "type": "string", "value": "a"}}}}
			case "catalog":
				b["object"] = "Справочник.А"
			case "old_action":
				b["action"] = "create"
				b["fields"] = []any{map[string]any{"name": "А", "type": "string", "value": "a"}}
			case "no_version":
				delete(b, "expected_version")
			}
			want := mutation == "" || mutation == "fields" || mutation == "no_version" && !apply
			got := schema.Validate(b) == nil
			delete(b, "base_id")
			if apply {
				b["mode"] = "apply"
			} else {
				b["mode"] = "preview"
			}
			if got != want || Valid("WriteRequest", b) != want {
				t.Errorf("%s %s MCP=%v HTTP=%v want=%v", tool.Name, mutation, got, Valid("WriteRequest", b), want)
			}
		}
	}
}

func TestCreateBasedPolicy(t *testing.T) {
	for _, mutation := range []string{"", "missing", "empty", "catalog", "duplicate", "old", "target", "legacy"} {
		rule := map[string]any{"object": "Документ.А", "action": "create_based", "fields": []any{}, "basis_objects": []any{"Документ.Б"}}
		switch mutation {
		case "legacy":
			rule["action"] = "create"
			delete(rule, "basis_objects")
		case "missing":
			delete(rule, "basis_objects")
		case "empty":
			rule["basis_objects"] = []any{}
		case "catalog":
			rule["basis_objects"] = []any{"Справочник.А"}
		case "duplicate":
			rule["basis_objects"] = []any{"Документ.Б", "Документ.Б"}
		case "old":
			rule["action"] = "create"
		case "target":
			rule["object"] = "Справочник.А"
		}
		packet := map[string]any{"ok": true, "call_id": "00000000-0000-4000-8000-000000000001", "data": map[string]any{"rules": []any{rule}}}
		if Valid("WriteResponse", packet) != (mutation == "" || mutation == "legacy") {
			t.Error(mutation)
		}
	}
}
