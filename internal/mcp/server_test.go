package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
)

type oversized struct {
	binding domain.Binding
	hits    atomic.Int32
}

func (r *oversized) Info(context.Context, string, string) (domain.Info, *domain.Fault) {
	r.hits.Add(1)
	info := domain.Info{
		Database: domain.Database{API: "1.0", Config: "Демо", Version: "1", Platform: "8.3", CFE: "0.1", Revision: "v1", Timezone: "UTC"},
		Instance: r.binding.Instance, User: r.binding.User, Scope: "accessible_to_current_user",
		References: []string{}, Operations: []string{},
		Limits: domain.Limits{Rows: 1, Columns: 1, Parameters: 1, QueryChars: 1, Bytes: 131072, PageSize: 1},
	}
	for range 100 {
		info.Extensions = append(info.Extensions, domain.Extension{Name: strings.Repeat("<", 128), Version: strings.Repeat("<", 96)})
	}
	return info, nil
}

func TestIndependentClientValidationAndSize(t *testing.T) {
	p, _ := profile.New(profile.Analyst)
	r := &oversized{binding: p.Bases[0]}
	server, err := New(app.New(p, r), nil)
	if err != nil {
		t.Fatal(err)
	}
	c, s := sdk.NewInMemoryTransports()
	ss, err := server.Connect(t.Context(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), c, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil || len(tools.Tools) != 22 {
		t.Fatal(tools, err)
	}
	for _, tool := range tools.Tools {
		if !tool.Annotations.ReadOnlyHint {
			t.Fatal(tool.Name)
		}
	}
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{app.List, map[string]any{}, ""},
		{app.List, map[string]any{"base_id": "demo_ut"}, "INVALID_REQUEST"},
		{app.Info, map[string]any{}, "INVALID_REQUEST"},
		{app.Info, map[string]any{"base_id": "demo_ut", "url": "forbidden"}, "INVALID_REQUEST"},
		{app.Info, map[string]any{"base_id": "demo_ut", "requestedUser": "admin"}, "INVALID_REQUEST"},
		{app.Info, map[string]any{"base_id": "https://invalid.invalid"}, "INVALID_REQUEST"},
		{app.Info, map[string]any{"base_id": "unknown"}, "BASE_UNAVAILABLE"},
		{app.Info, map[string]any{"base_id": "demo_ut"}, "LIMIT_EXCEEDED"},
	} {
		got, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: tc.name, Arguments: tc.args})
		if err != nil {
			t.Fatal(err)
		}
		wire, _ := json.Marshal(got)
		if len(wire) > maxResultBytes || got.IsError != (tc.want != "") {
			t.Fatalf("bad envelope for %v, len=%d", tc, len(wire))
		}
		var body app.Result
		if err = json.Unmarshal([]byte(got.Content[0].(*sdk.TextContent).Text), &body); err != nil {
			t.Fatal(err)
		}
		if body.CallID == "" || body.OK == got.IsError || (got.IsError && (body.Error.Code != tc.want || body.Data != nil)) {
			t.Fatal(tc, body)
		}
	}
	if r.hits.Load() != 1 {
		t.Fatal("expected a single /info request", r.hits.Load())
	}
}

func TestBoundResultAfterTextEscaping(t *testing.T) {
	rows := make([]any, 20)
	for i := range rows {
		rows[i] = []any{map[string]any{"type": "string", "value": strings.Repeat("\"", 3000)}}
	}
	data := map[string]any{"rows": rows, "row_count": len(rows), "cut_reason": "none", "truncated": false}
	got, err := encode(app.Result{CallID: domain.CallID(), Base: "demo_ut", OK: true, Data: data}, app.Execute, nil, time.Now())
	if err != nil || got.IsError {
		t.Fatal(got, err)
	}
	raw, _ := json.Marshal(got)
	var duplicate map[string]any
	if len(raw) > maxResultBytes || json.Unmarshal([]byte(got.Content[0].(*sdk.TextContent).Text), &duplicate) != nil {
		t.Fatal(len(raw))
	}
	d := duplicate["data"].(map[string]any)
	n := len(d["rows"].([]any))
	if n < 1 || n >= len(rows) || d["row_count"] != float64(n) || d["cut_reason"] != "bytes" || d["truncated"] != true {
		t.Fatal(n)
	}
}

func TestLargestPrefixOfWideSelection(t *testing.T) {
	rows := make([]any, 1000)
	for i := range rows {
		rows[i] = []any{i, strings.Repeat("ж", 800+i%200)}
	}
	data := map[string]any{"rows": rows, "row_count": len(rows), "cut_reason": "none", "truncated": false}
	result := app.Result{CallID: domain.CallID(), Base: "demo_ut", OK: true, Data: data}
	got, err := encode(result, app.Execute, nil, time.Now())
	if err != nil || got.IsError {
		t.Fatal(err)
	}
	size := func(n int) int {
		data["rows"], data["row_count"] = rows[:n], n
		inner, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(&sdk.CallToolResult{
			StructuredContent: result,
			Content:           []sdk.Content{&sdk.TextContent{Text: string(inner)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	prefix := data["rows"].([]any)
	n := len(prefix)
	if n < 1 || n >= len(rows) || data["row_count"] != n || data["cut_reason"] != "bytes" || data["truncated"] != true {
		t.Fatal(n)
	}
	for i, row := range prefix {
		if row.([]any)[0] != i {
			t.Fatal("prefix order", i)
		}
	}
	inner, _ := json.Marshal(result)
	if string(inner) != got.Content[0].(*sdk.TextContent).Text || size(n) > maxResultBytes || size(n+1) <= maxResultBytes {
		t.Fatal("incorrect prefix", n)
	}
}
