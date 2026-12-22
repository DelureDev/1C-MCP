package onec

import (
	"context"
	"encoding/json"
	"onec-mcp/contracts"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/wire"
	"slices"
	"time"
)

func (c *Client) Write(ctx context.Context, id string, i domain.Info, body map[string]any) (map[string]any, *domain.Fault) {
	if !slices.Contains(i.Operations, "write") {
		return nil, domain.Denied
	}
	raw, e := json.Marshal(body)
	var input any
	if e != nil || len(raw) > 65536 || json.Unmarshal(raw, &input) != nil || !contracts.Valid("WriteRequest", input) {
		return nil, domain.Invalid
	}
	// Calendar validation supplements the structural date pattern.
	for _, k := range []string{"fields", "rows"} {
		if values, ok := input.(map[string]any)[k].([]any); ok {
			for _, v := range values {
				fs := []any{v}
				if k == "rows" {
					fs = v.(map[string]any)["fields"].([]any)
				}
				for _, f := range fs {
					m := f.(map[string]any)
					if m["type"] == "date" {
						if _, err := time.Parse("2006-01-02T15:04:05", m["value"].(string)); err != nil {
							return nil, domain.Invalid
						}
					}
				}
			}
		}
	}
	apply := body["mode"] == "apply"
	bad := domain.BadReply
	if apply {
		bad = domain.WriteUnknown
	}
	b, f := c.exchange(ctx, id, "/write", i.Context(), raw)
	if f != nil {
		if f == domain.Changed {
			return nil, domain.WriteConflict
		}
		if apply && (f == domain.BadReply || f == domain.Transport || f == domain.Timeout || f == domain.TooLarge || f == domain.WriteUnknown || f == domain.Busy || f == domain.InvalidQuery) {
			return nil, domain.WriteUnknown
		}
		return nil, f
	}
	var packet map[string]any
	if !wire.Valid(b) || json.Unmarshal(b, &packet) != nil || !contracts.Valid("WriteResponse", packet) || packet["call_id"] != id {
		return nil, bad
	}
	d := packet["data"].(map[string]any)
	mode := body["mode"]
	if d["state"] == "rejected" {
		if !apply || body["diagnostics"] != true || !validRejection(d, body) {
			return nil, bad
		}
		return d, nil
	}
	if mode == "policy" {
		if _, ok := d["rules"]; !ok {
			return nil, bad
		}
		return d, nil
	}
	state := "applied"
	if mode == "preview" {
		state = "preview"
	}
	if d["state"] != state {
		return nil, bad
	}
	if mode != "preview" && d["request_id"] != body["request_id"] {
		return nil, bad
	}
	if mode != "status" {
		if d["object"] != body["object"] || d["action"] != body["action"] {
			return nil, bad
		}
		if body["action"] != "create" && body["action"] != "create_based" && d["target_id"] != body["target_id"] {
			return nil, bad
		}
	}
	createPreview := mode == "preview" && body["action"] == "create"
	if createPreview {
		if d["target_id"] != "" || d["version"] != "" {
			return nil, bad
		}
	} else if mode == "preview" && body["action"] == "create_based" {
		if d["target_id"] != "" || d["version"] == "" {
			return nil, bad
		}
	} else if d["target_id"] == "" || d["version"] == "" {
		return nil, bad
	}
	return d, nil
}

// Schema validation has already bounded and closed every diagnostic field.
func validRejection(d, body map[string]any) bool {
	for _, key := range []string{"request_id", "object", "action"} {
		if d[key] != body[key] {
			return false
		}
	}
	target := body["target_id"]
	if body["action"] == "create" || body["action"] == "create_based" {
		target = ""
	}
	if d["target_id"] != target {
		return false
	}
	switch d["stage"] {
	case "post":
		if body["action"] != "post" {
			return false
		}
	case "validation":
		if !slices.Contains([]any{"create", "create_based", "update", "post"}, body["action"]) {
			return false
		}
	case "write":
		if body["action"] == "post" {
			return false
		}
	}
	for _, issue := range d["issues"].([]any) {
		m := issue.(map[string]any)
		if m["line"].(float64) > 0 && m["section"] == "" {
			return false
		}
	}
	return true
}
