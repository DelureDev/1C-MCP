package demo

import (
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"onec-mcp/contracts"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/page"
	"onec-mcp/internal/wire"
)

func permitted(login string) []string {
	ops := []string{domain.Search.Operation, domain.Describe.Operation, domain.Relations.Operation, domain.Validate.Operation, domain.Execute.Operation}
	if login == "analyst" {
		ops = append(ops, domain.Report.Operation)
	}
	return ops
}

func (d *Reader) Read(ctx context.Context, base, id string, info domain.Info, route domain.Route, body map[string]any) (map[string]any, *domain.Fault) {
	c, err := d.client(base)
	if err != nil {
		return nil, err
	}
	return c.Read(ctx, id, info, route, body)
}

func reject(w http.ResponseWriter, id string, status int, fault *domain.Fault) {
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]any{"ok": false, "call_id": id, "error": map[string]any{
		"code": fault.Code, "message": fault.Message, "issues": []any{}, "execution": "not_started",
	}})
}

func serveRead(w http.ResponseWriter, r *http.Request, info domain.Info, login, id string, route domain.Route, cursors *page.Store, slot chan struct{}) {
	if r.Header.Get("X-Expected-Instance") != info.Instance || r.Header.Get("X-Expected-User") != info.User || r.Header.Get("X-Expected-Schema") != info.Revision {
		reject(w, id, 409, domain.Changed)
		return
	}
	if !slices.Contains(info.Operations, route.Operation) {
		reject(w, id, 403, domain.Denied)
		return
	}
	if route == domain.Validate || route == domain.Execute {
		serveQuery(w, r, info, login, id, route, slot)
		return
	}
	var raw any
	var req domain.Request
	body, err := io.ReadAll(io.LimitReader(r.Body, 16385))
	if err != nil || len(body) > 16384 || !wire.Valid(body) || json.Unmarshal(body, &raw) != nil || !contracts.Valid(route.Request, raw) || json.Unmarshal(body, &req) != nil || req.Limit > info.Limits.PageSize {
		reject(w, id, 400, domain.Invalid)
		return
	}
	data, fault := lookup(catalog(info.Instance, login), route, req, info.Context(), cursors)
	if fault != nil {
		switch fault {
		case domain.Changed:
			reject(w, id, 409, fault)
		case domain.Missing:
			reject(w, id, 404, fault)
		default:
			reject(w, id, 400, fault)
		}
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "call_id": id, "data": data})
}

func lookup(objects []object, route domain.Route, req domain.Request, ctx domain.Context, cursors *page.Store) (map[string]any, *domain.Fault) {
	scope := page.Scope{Context: ctx, Operation: route.Operation, Text: req.Text, Kind: req.Kind, Object: req.Object, Relation: req.Relation}
	if route == domain.Search {
		var matches []domain.MetadataItem
		for _, o := range objects {
			if req.Kind != "" && !strings.EqualFold(o.item.Kind, req.Kind) {
				continue
			}
			text := strings.ToLower(req.Text)
			if strings.Contains(strings.ToLower(o.item.Object), text) || strings.Contains(strings.ToLower(o.item.Synonym), text) {
				matches = append(matches, o.item)
			}
		}
		slices.SortFunc(matches, func(a, b domain.MetadataItem) int { return cmp.Compare(a.Object, b.Object) })
		items, next, err := page.Slice(cursors, scope, req.Page, matches)
		return map[string]any{"items": items, "next_cursor": next}, err
	}
	i := slices.IndexFunc(objects, func(o object) bool { return o.item.Object == req.Object })
	if i < 0 {
		return nil, domain.Missing
	}
	o := objects[i]
	switch route {
	case domain.Describe:
		slices.SortFunc(o.members, func(a, b domain.Member) int { return cmp.Compare(a.Path, b.Path) })
		items, next, err := page.Slice(cursors, scope, req.Page, o.members)
		return map[string]any{"item": o.item, "members": items, "next_cursor": next}, err
	case domain.Report:
		if o.item.Kind != "Отчет" || o.schema == nil {
			return nil, domain.Missing
		}
		parts, next, err := page.Slice(cursors, scope, req.Page, o.schema)
		return map[string]any{"object": req.Object, "items": parts, "next_cursor": next}, err
	case domain.Relations:
		edges := links(objects, o, req.Relation)
		items, next, err := page.Slice(cursors, scope, req.Page, edges)
		return map[string]any{"object": req.Object, "relation": req.Relation, "items": items, "next_cursor": next}, err
	default:
		return nil, domain.Invalid
	}
}

func links(objects []object, target object, relation string) []domain.Edge {
	var edges []domain.Edge
	if relation == "recorders" {
		for _, name := range target.recorders {
			edges = append(edges, domain.Edge{Object: name})
		}
	} else {
		for _, o := range objects {
			for _, m := range o.members {
				for _, dest := range m.Type.Targets {
					if relation == "incoming" && dest == target.item.Object {
						edges = append(edges, domain.Edge{Object: o.item.Object, Path: m.Path})
					}
					if relation == "outgoing" && o.item.Object == target.item.Object {
						edges = append(edges, domain.Edge{Object: dest, Path: m.Path})
					}
				}
			}
		}
	}
	slices.SortFunc(edges, func(a, b domain.Edge) int {
		return cmp.Or(cmp.Compare(a.Object, b.Object), cmp.Compare(a.Path, b.Path))
	})
	return edges
}
