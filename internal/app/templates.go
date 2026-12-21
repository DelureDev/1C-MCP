package app

import (
	"context"
	"encoding/json"
	"onec-mcp/internal/domain"
	"regexp"
	"strings"
)

var identifier = regexp.MustCompile(`^[A-Za-zА-Яа-яЁё_][A-Za-zА-Яа-яЁё0-9_]{0,127}$`)

// Only checked identifiers enter a template. All external values, including
// document IDs, remain bound parameters. Execute enforces the full policy again.
func readTemplate(ctx context.Context, r MetadataReader, id, tool, base string, info domain.Info, args map[string]any) (map[string]any, *domain.Fault) {
	var req struct {
		Object, Operation, Field, Register string
		Reference, Document                map[string]any
		Fields                             []string
		Max                                int `json:"max_rows"`
	}
	b, e := json.Marshal(args)
	if e != nil || json.Unmarshal(b, &req) != nil {
		return nil, domain.Invalid
	}
	var filter string
	params := []any{}
	var ref map[string]any
	switch tool {
	case ObjectData:
		req.Max = 1
		ref = req.Reference
		req.Object, _ = ref["object"].(string)
		filter = " ГДЕ Т.Ссылка = &Ссылка"
	case Movements:
		ref = req.Document
		req.Object = req.Register
		filter = " ГДЕ Т.Регистратор = &Ссылка"
	case Statistics:
		req.Max = 1
	}
	kind, name, _ := strings.Cut(req.Object, ".")
	if !identifier.MatchString(kind) || !identifier.MatchString(name) {
		return nil, domain.Invalid
	}
	if tool == Movements {
		if !enabled(Recorders, info, "") {
			return nil, domain.Denied
		}
		found := false
		cursor := ""
		for {
			data, fault := r.Read(ctx, base, id, info, domain.Relations, map[string]any{"object": req.Object, "relation": "recorders", "limit": info.Limits.PageSize, "cursor": cursor})
			if fault != nil {
				return nil, fault
			}
			for _, edge := range data["items"].([]any) {
				if edge.(map[string]any)["object"] == ref["object"] {
					found = true
					break
				}
			}
			cursor = data["next_cursor"].(string)
			if found || cursor == "" {
				break
			}
		}
		if !found {
			return nil, domain.InvalidQuery
		}
	}
	if ref != nil {
		params = append(params, map[string]any{"name": "Ссылка", "value": ref})
	}
	projections := []string{}
	if tool == Statistics {
		switch {
		case req.Operation == "count" && req.Field == "":
			projections = append(projections, "КОЛИЧЕСТВО(*) КАК Количество")
		case req.Operation == "sum" && identifier.MatchString(req.Field):
			projections = append(projections, "СУММА(Т."+req.Field+") КАК Сумма")
		default:
			return nil, domain.Invalid
		}
	} else {
		for _, field := range req.Fields {
			if !identifier.MatchString(field) {
				return nil, domain.Invalid
			}
			projections = append(projections, "Т."+field)
		}
	}
	text := "ВЫБРАТЬ РАЗРЕШЕННЫЕ " + strings.Join(projections, ", ") + " ИЗ " + req.Object + " КАК Т" + filter
	return r.Read(ctx, base, id, info, domain.Execute, map[string]any{"query": text, "parameters": params, "max_rows": req.Max})
}
