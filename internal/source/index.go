// Package source indexes explicitly authorized Designer dumps and a separate
// synthetic example in memory. MCP callers never choose paths or execute BSL.
package source

import (
	"regexp"
	"slices"
	"strings"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/page"
)

type Index struct {
	Context          domain.Context
	Object, Name, ID string
	lines            []string
	procedures       map[string][2]int
	cursors          page.Store
}

// Only the procedure syntax used by the embedded demo is supported.
var declaration = regexp.MustCompile(`(?i)^\s*Процедура\s+([\p{L}_][\p{L}0-9_]*)\s*\(`)

func New(binding domain.Context, object, module, code string) *Index {
	idx := &Index{Context: binding, Object: object, Name: module, ID: domain.CallID(), procedures: map[string][2]int{}}
	idx.lines = strings.Split(strings.TrimSpace(strings.ReplaceAll(code, "\r\n", "\n")), "\n")
	current := ""
	start := 0
	for n, line := range idx.lines {
		if m := declaration.FindStringSubmatch(line); m != nil {
			current = strings.ToLower(m[1])
			start = n
		}
		if current != "" && strings.EqualFold(strings.TrimSpace(line), "КонецПроцедуры") {
			idx.procedures[current] = [2]int{start, n + 1}
			current = ""
		}
	}
	return idx
}

func (idx *Index) Status(info domain.Info) string {
	if idx == nil || idx.Context.Instance != info.Instance {
		return "absent"
	}
	if idx.Context.User != info.User || !slices.Contains(info.Operations, domain.Describe.Operation) {
		return "denied"
	}
	if idx.Context.Revision != info.Revision {
		return "stale"
	}
	return "ready"
}

type Request struct {
	domain.Page
	Module    string `json:"module_id"`
	Text      string `json:"text"`
	Procedure string `json:"procedure"`
	Start     int    `json:"start_line"`
	Count     int    `json:"line_count"`
}

func (idx *Index) Read(info domain.Info, tool string, req Request) (map[string]any, *domain.Fault) {
	if idx.Status(info) != "ready" {
		return nil, domain.SourceUnavailable
	}
	if tool != "search_code" && req.Module != idx.ID {
		return nil, domain.Missing
	}
	line := func(n int) map[string]any {
		return map[string]any{"module_id": idx.ID, "object": idx.Object, "module": idx.Name,
			"line": n + 1, "text": idx.lines[n], "version": idx.Context.Revision}
	}
	if tool == "get_module" {
		start := req.Start - 1
		if start < 0 || start >= len(idx.lines) || req.Count < 1 || req.Count > 200 {
			return nil, domain.Invalid
		}
		end := min(start+req.Count, len(idx.lines))
		var items []map[string]any
		for i := start; i < end; i++ {
			items = append(items, line(i))
		}
		next := 0
		if end < len(idx.lines) {
			next = end + 1
		}
		return map[string]any{"items": items, "next_line": next}, nil
	}
	scope := page.Scope{Context: info.Context(), Operation: tool, Object: idx.ID, Text: req.Text, Kind: req.Procedure}
	var hits []int
	switch tool {
	case "search_code":
		for n, s := range idx.lines {
			if strings.Contains(strings.ToLower(s), strings.ToLower(req.Text)) {
				hits = append(hits, n)
			}
		}
	case "get_procedure":
		span, ok := idx.procedures[strings.ToLower(req.Procedure)]
		if !ok {
			return nil, domain.Missing
		}
		for i := span[0]; i < span[1]; i++ {
			hits = append(hits, i)
		}
	default:
		return nil, domain.Invalid
	}
	selection, next, err := page.Slice(&idx.cursors, scope, req.Page, hits)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(selection))
	for _, i := range selection {
		items = append(items, line(i))
	}
	return map[string]any{"items": items, "next_cursor": next}, nil
}
