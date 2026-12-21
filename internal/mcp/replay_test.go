package mcp

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"onec-mcp/internal/app"
	"onec-mcp/internal/demo"
	"onec-mcp/internal/profile"
)

// Replay unmodified model-written arguments, with the independent Go SDK
// client. This includes the initial failed queries where Количество was
// mistaken for an aggregate instead of the projected sort alias.
func TestReplayModelQueries(t *testing.T) {
	for _, name := range []string{"1v-rejected", "1v-queries", "1v-repair"} {
		raw, err := os.ReadFile("testdata/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var queries []map[string]any
		if err := json.Unmarshal(raw, &queries); err != nil {
			t.Fatal(err)
		}
		p, _ := profile.New(profile.Analyst)
		reader := demo.New(p.Persona, nil)
		defer reader.Close()
		server, err := New(app.New(p, reader), nil)
		if err != nil {
			t.Fatal(err)
		}
		c, s := sdk.NewInMemoryTransports()
		ss, err := server.Connect(t.Context(), s, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ss.Close()
		cs, err := sdk.NewClient(&sdk.Implementation{Name: "replay", Version: "1"}, nil).Connect(t.Context(), c, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		want := map[string][]string{"demo_ut": {"Чайник 98", "Тостер 86", "Блендер 80", "Миксер 69", "Весы 63"}, "demo_bp": {"Фонарь 82", "Рюкзак 74", "Термос 68", "Палатка 62", "Коврик 58"}}
		if name == "1v-repair" {
			want = map[string][]string{"demo_ut": {"Тостер 86", "Миксер 69", "Весы 63", "Чайник 58", "Утюг -3"}, "demo_bp": {"Рюкзак 74", "Термос 68", "Палатка 62", "Коврик 58", "Компас 58"}}
		}
		seen := map[string]bool{}
		for _, args := range queries {
			base := args["base_id"].(string)
			for _, tool := range []string{app.Validate, app.Execute} {
				got, err := cs.CallTool(t.Context(), &sdk.CallToolParams{Name: tool, Arguments: args})
				if err != nil || got.IsError {
					t.Fatal(err, got)
				}
				var reply struct {
					Data struct {
						Valid     bool
						Truncated bool
						Rows      [][]struct{ Value string }
					}
				}
				if err := json.Unmarshal([]byte(got.Content[0].(*sdk.TextContent).Text), &reply); err != nil {
					t.Fatal(err)
				}
				if tool == app.Validate {
					if !reply.Data.Valid {
						t.Fatal(got.Content[0])
					}
					continue
				}
				var actual []string
				for _, row := range reply.Data.Rows {
					if len(row) != 2 {
						t.Fatal(row)
					}
					actual = append(actual, strings.Join([]string{row[0].Value, row[1].Value}, " "))
				}
				if reply.Data.Truncated || !reflect.DeepEqual(actual, want[base]) {
					t.Fatal(base, actual)
				}
				seen[base] = true
			}
		}
		if len(seen) != 2 {
			t.Fatal(seen)
		}
	}
}
