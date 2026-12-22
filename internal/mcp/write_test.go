package mcp

import (
	"context"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"onec-mcp/internal/app"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/profile"
	"testing"
)

type writeReader struct{}

func (writeReader) WritesEnabled() bool { return true }
func (writeReader) Info(context.Context, string, string) (domain.Info, *domain.Fault) {
	return domain.Info{}, nil
}
func TestWriteAnnotations(t *testing.T) {
	server, e := New(app.New(profile.Profile{Format: profile.LiveFormat}, writeReader{}), nil)
	if e != nil {
		t.Fatal(e)
	}
	c, s := sdk.NewInMemoryTransports()
	ss, e := server.Connect(t.Context(), s, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer ss.Close()
	cs, e := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), c, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer cs.Close()
	tools, e := cs.ListTools(t.Context(), nil)
	if e != nil {
		t.Fatal(e)
	}
	seen := 0
	for _, tool := range tools.Tools {
		if !app.IsWriteTool(tool.Name) {
			continue
		}
		seen++
		a := tool.Annotations
		if tool.Name == app.ApplyChange {
			if a.ReadOnlyHint || a.DestructiveHint == nil || !*a.DestructiveHint {
				t.Fatal(tool)
			}
		} else if !a.ReadOnlyHint {
			t.Fatal(tool)
		}
	}
	if seen != 4 {
		t.Fatal(seen)
	}
}
