package setup

import (
	"onec-mcp/internal/app"
	"testing"
)

func TestExplicitWriteClientPermissions(t *testing.T) {
	for _, allow := range []bool{false, true} {
		tools := app.LiveTools(false, allow)
		f := writeClientFragment(map[string]any{}, tools, allow)
		p := f["permissions"].(map[string]string)
		for _, tool := range []string{app.WritePolicy, app.PreviewChange, app.ApplyChange, app.ChangeStatus} {
			got, ok := p["onec."+tool]
			if allow && got != "allow" || !allow && ok {
				t.Fatal(allow, tool, got)
			}
		}
		if p["onec."+app.Info] != "ask" {
			t.Fatal("read permissions changed")
		}
	}
}
