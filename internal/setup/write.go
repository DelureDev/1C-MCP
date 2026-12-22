package setup

import "onec-mcp/internal/app"

func writeClientFragment(server map[string]any, tools []string, writes bool) map[string]any {
	f := clientFragment(server, tools)
	if writes {
		p := f["permissions"].(map[string]string)
		for _, t := range tools {
			if app.IsWriteTool(t) {
				p["onec."+t] = "allow"
			}
		}
	}
	return f
}
