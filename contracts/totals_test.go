package contracts

import (
	"encoding/json"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func TestTotalsContractClosed(t *testing.T) {
	var b map[string]any
	_ = json.Unmarshal([]byte(`{"register":"РегистрНакопления.R","mode":"balance","end":"2026-01-01T00:00:00","dimensions":["D"],"resources":["R"],"filters":[],"max_rows":1}`), &b)
	if !Valid("TotalsRequest", b) || Valid("QueryRequest", b) {
		t.Fatal("request alternatives")
	}
	b["parameters"] = []any{}
	if Valid("TotalsRequest", b) {
		t.Fatal("unknown property accepted")
	}
}

func TestTotalsMCPAndHTTPAgree(t *testing.T) {
	var catalog struct {
		Tools []struct {
			Name  string            `json:"name"`
			Input jsonschema.Schema `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(Tools, &catalog); err != nil {
		t.Fatal(err)
	}
	var input *jsonschema.Resolved
	for _, tool := range catalog.Tools {
		if tool.Name == "get_register_totals" {
			if input != nil {
				t.Fatal("duplicate tool")
			}
			var err error
			input, err = tool.Input.Resolve(nil)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if input == nil {
		t.Fatal("missing tool")
	}
	for _, tc := range []struct {
		name, patch string
		want        bool
	}{
		{"balance", `{}`, true},
		{"turnover", `{"mode":"turnover","start":"2024-02-29T23:59:59"}`, true},
		{"no start", `{"mode":"turnover"}`, false},
		{"extra start", `{"start":"2024-02-29T23:59:59"}`, false},
		{"empty end", `{"end":"0001-01-01T00:00:00"}`, false},
		{"empty start", `{"mode":"turnover","start":"0001-01-01T00:00:00"}`, false},
		{"timezone", `{"end":"2024-03-01T00:00:00Z"}`, false},
		{"other kind", `{"register":"РегистрСведений.Срез"}`, false},
		{"field path", `{"dimensions":["Склад.Код"]}`, false},
		{"unknown key", `{"query":"query text"}`, false},
		{"valid filter", `{"filters":[{"name":"Склад","value":{"type":"reference","object":"Справочник.Склады","id":"11111111-1111-4111-8111-111111111111"}}]}`, true},
		{"typed decimal", `{"filters":[{"name":"N","value":{"type":"number","value":"-0.25"}}]}`, true},
		{"untyped decimal", `{"filters":[{"name":"N","value":{"type":"number","value":-0.25}}]}`, false},
		{"extra operator", `{"filters":[{"name":"N","op":"<>","value":{"type":"number","value":"1"}}]}`, false},
		{"row cap", `{"max_rows":101}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b map[string]any
			for _, raw := range []string{`{"register":"РегистрНакопления.Склад","mode":"balance","end":"2024-03-01T00:00:00","dimensions":["Склад"],"resources":["Количество"],"filters":[],"max_rows":100}`, tc.patch} {
				if err := json.Unmarshal([]byte(raw), &b); err != nil {
					t.Fatal(err)
				}
			}
			if Valid("TotalsRequest", b) != tc.want || input.Validate(b) == nil {
				t.Fatal("HTTP schema or missing base_id")
			}
			b["base_id"] = "ut"
			if (input.Validate(b) == nil) != tc.want || Valid("TotalsRequest", b) {
				t.Fatal("MCP schema or leaked base_id")
			}
		})
	}
}
