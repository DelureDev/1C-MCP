package source

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/page"
)

const (
	References      = "get_code_references"
	Modules         = "list_code_modules"
	Symbols         = "find_procedures"
	Handlers        = "get_object_handlers"
	Links           = "get_code_links"
	Search          = "search_code"
	GetModule       = "get_module"
	GetProcedure    = "get_procedure"
	sourcePageBytes = 72 << 10
)

func Tools() []string {
	return []string{Modules, Handlers, Symbols, Links, References, Search, GetModule, GetProcedure}
}
func IsTool(name string) bool { return slices.Contains(Tools(), name) }

type Lookup struct {
	Request
	Object      string `json:"object"`
	Kind        string `json:"kind"`
	Direction   string `json:"direction"`
	Declaration int    `json:"declaration_line"`
	Compact     bool   `json:"compact"`
}

var ambiguous = &domain.Fault{Code: "AMBIGUOUS_PROCEDURE", Message: "Найдено несколько объявлений. Уточните declaration_line по start_line из find_procedures."}

func (m *module) selectDef(r Lookup) (*definition, *domain.Fault) {
	if m == nil {
		return nil, domain.Missing
	}
	defs := m.find(r.Procedure)
	if r.Declaration != 0 {
		for _, d := range defs {
			if d.Start == r.Declaration {
				return d, nil
			}
		}
		return nil, domain.Missing
	}
	if len(defs) == 0 {
		return nil, domain.Missing
	}
	if len(defs) > 1 {
		return nil, ambiguous
	}
	return defs[0], nil
}
func (m *module) line(k int, version string) map[string]any {
	result := map[string]any{"object": m.Object, "module": m.Name, "module_id": m.ID,
		"line": k, "version": version, "text": m.lines[k-1]}
	if d := m.at(k); d != nil {
		result["procedure"] = d.Name
		result["declaration_line"] = d.Start
	}
	return result
}
func (c *catalog) read(ctx context.Context, i domain.Info, tool string, r Lookup) (map[string]any, *domain.Fault) {
	if !IsTool(tool) {
		return nil, domain.Invalid
	}
	if tool != GetModule && (r.Limit < 1 || r.Limit > i.Limits.PageSize || r.Limit > 50) {
		return nil, domain.Invalid
	}
	if r.Object != "" && !slices.Contains(c.spec.Objects, r.Object) && !(strings.HasPrefix(r.Object, "ОбщийМодуль.") && slices.Contains(c.spec.Common, strings.TrimPrefix(r.Object, "ОбщийМодуль."))) {
		// A lookup by name can concern an external call. Reveal nothing about
		// the existence or availability of objects outside the local grant.
		if (tool == Modules || tool == Symbols || tool == Search || tool == References) && r.Module == "" && r.Cursor == "" {
			return map[string]any{"items": []any{}, "total": 0, "next_cursor": "", "coverage": "outside_scope",
				"version": c.spec.Digest, "scope": "granted_primary_dump", "view": c.mode()}, nil
		}
		return nil, domain.Missing
	}
	if (r.Declaration != 0 && r.Procedure == "") || r.Procedure != "" && r.Module == "" {
		return nil, domain.Invalid
	}
	m := c.byID[r.Module]
	if (r.Module != "" || tool == GetModule || tool == GetProcedure || tool == Links) && (m == nil || r.Object != "" && r.Object != m.Object) {
		return nil, domain.Missing
	}
	key := r
	key.Page = domain.Page{}
	signature, _ := json.Marshal(key)
	scope := page.Scope{Context: i.Context(), Object: c.spec.Digest, Operation: tool, Text: string(signature)}
	res := map[string]any{"version": c.spec.Digest, "scope": "granted_primary_dump", "view": c.mode()}
	if m != nil {
		res["object"] = m.Object
		res["module"] = m.Name
		res["module_id"] = m.ID
		res["scan"] = m.Scan
	}
	if tool == GetModule || tool == GetProcedure {
		return c.fragment(scope, tool, r, m, res)
	}

	offset, fault := c.pages.Offset(scope, r.Page)
	if fault != nil {
		return nil, fault
	}
	// Count all hits without retaining every line or edge of a broad match.
	// Box and encode only the at most 50 requested results.
	items := make([]any, 0, r.Limit)
	count := 0
	keep := func() bool {
		count++
		return count > offset && len(items) < r.Limit
	}
	query := strings.ToLower(r.Text)
	hit := func(fields ...string) bool {
		if query == "" {
			return true
		}
		for _, v := range fields {
			if strings.Contains(strings.ToLower(v), query) {
				return true
			}
		}
		return false
	}
	switch tool {
	case Modules, Symbols, Search:
		if (tool == Search || tool == Symbols) && strings.TrimSpace(r.Text) == "" {
			return nil, domain.Invalid
		}
		for _, mod := range c.modules {
			if ctx.Err() != nil {
				return nil, domain.Timeout
			}
			if m != nil && mod != m || r.Object != "" && mod.Object != r.Object {
				continue
			}
			switch tool {
			case Modules:
				if hit(mod.Name, mod.Object) && keep() {
					items = append(items, mod)
				}
			case Symbols:
				for _, def := range mod.defs {
					if hit(def.Name) && keep() {
						items = append(items, struct {
							*definition
							Object string `json:"object"`
							Module string `json:"module"`
							ID     string `json:"module_id"`
						}{def, mod.Object, mod.Name, mod.ID})
					}
				}
			case Search:
				start, end := 1, len(mod.lines)
				if r.Procedure != "" {
					if m == nil {
						return nil, domain.Invalid
					}
					def, e := m.selectDef(r)
					if e != nil {
						return nil, e
					}
					start, end = def.Start, def.End
				}
				for k := start; k <= end; k++ {
					if k%1024 == 0 && ctx.Err() != nil {
						return nil, domain.Timeout
					}
					if hit(mod.lines[k-1]) && keep() {
						items = append(items, mod.line(k, c.spec.Digest))
					}
				}
			}
		}
	case References:
		res["resolution"] = "static_candidates"
		var def *definition
		if r.Procedure != "" {
			if m == nil {
				return nil, domain.Invalid
			}
			var f *domain.Fault
			def, f = m.selectDef(r)
			if f != nil {
				return nil, f
			}
		}
		for _, ref := range c.references {
			if r.Object != "" && ref.Object != r.Object || m != nil && ref.ID != m.ID || def != nil && ref.Start != def.Start || r.Kind != "" && ref.Kind != r.Kind {
				continue
			}
			if hit(ref.Target, ref.Member, ref.Value, ref.Procedure) && keep() {
				items = append(items, ref)
			}
		}
	case Handlers:
		if r.Object == "" || !slices.Contains(c.spec.Objects, r.Object) {
			return nil, domain.Missing
		}
		res["object"] = r.Object
		if posting := c.posting[r.Object]; posting != "" {
			res["posting"] = posting
		}
		states := map[string]string{"object_module": "absent", "manager_module": "absent"}
		for k, n := range map[string]string{"object_module": "МодульОбъекта", "manager_module": "МодульМенеджера"} {
			if mod := c.lookup(r.Object, n); mod != nil {
				states[k] = mod.State
			}
		}
		res["coverage"] = states
		for _, h := range c.events {
			if h.Object == r.Object && (r.Kind == "" || h.Kind == r.Kind) && hit(h.Event, h.Name, h.Control, h.Subscription, h.SourceSet, h.Module, eventLabel[h.Event]) && keep() {
				items = append(items, h)
			}
		}
	case Links:
		def, f := m.selectDef(r)
		if f != nil {
			return nil, f
		}
		if r.Direction != "incoming" && r.Direction != "outgoing" {
			return nil, domain.Invalid
		}
		res["direction"] = r.Direction
		res["procedure"] = def.Name
		res["declaration_line"] = def.Start
		res["resolution"] = "static_candidates"
		for _, l := range c.links {
			if r.Direction == "incoming" && l.TargetID == m.ID && l.TargetStart == def.Start ||
				r.Direction == "outgoing" && l.Module == m.ID && l.FromStart == def.Start {
				if hit(l.Receiver, l.TargetName, l.From, l.Source, l.Object) && keep() {
					items = append(items, l)
				}
			}
		}
	}
	if ctx.Err() != nil {
		return nil, domain.Timeout
	}
	used := 0
	_, end, next, fault := page.Window(&c.pages, scope, r.Page, count, func(index int) bool {
		item := items[index-offset]
		b, e := json.Marshal(item)
		used += len(b) + 1
		if e != nil || used > sourcePageBytes {
			return false
		}
		return true
	})
	if fault != nil {
		return nil, fault
	}
	res["items"] = items[:end-offset]
	res["next_cursor"] = next
	res["total"] = count
	return res, nil
}

func (c *catalog) fragment(scope page.Scope, tool string, r Lookup, m *module, res map[string]any) (map[string]any, *domain.Fault) {
	var numbered strings.Builder
	var items []any
	used := 0
	emit := func(k int) bool {
		if r.Compact {
			line := fmt.Sprintf("%d %s\n", k, m.lines[k-1])
			b, e := json.Marshal(line)
			used += len(b)
			if e != nil || used > sourcePageBytes {
				return false
			}
			numbered.WriteString(line)
		} else {
			item := m.line(k, c.spec.Digest)
			b, e := json.Marshal(item)
			used += len(b) + 1
			if e != nil || used > sourcePageBytes {
				return false
			}
			items = append(items, item)
		}
		return true
	}
	if tool == GetModule {
		if r.Start < 1 || r.Start > len(m.lines) || r.Count < 1 || r.Count > 200 {
			return nil, domain.Invalid
		}
		k := r.Start
		for ; k <= len(m.lines) && k < r.Start+r.Count; k++ {
			if !emit(k) {
				break
			}
		}
		if k == r.Start {
			return nil, domain.TooLarge
		}
		res["start_line"], res["end_line"] = r.Start, k-1
		if k > len(m.lines) {
			k = 0
		}
		res["next_line"] = k
	} else {
		def, f := m.selectDef(r)
		if f != nil {
			return nil, f
		}
		a, b, next, f := page.Window(&c.pages, scope, r.Page, def.End-def.Start+1, func(index int) bool { return emit(def.Start + index) })
		if f != nil {
			return nil, f
		}
		res["definition"] = def
		res["start_line"], res["end_line"] = def.Start+a, def.Start+b-1
		res["next_cursor"] = next
	}
	if r.Compact {
		res["text"] = numbered.String()
	} else {
		res["items"] = items
	}
	return res, nil
}
