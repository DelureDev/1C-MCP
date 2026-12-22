package demo

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"onec-mcp/contracts"
	"onec-mcp/internal/domain"
	"onec-mcp/internal/query"
	"onec-mcp/internal/wire"
)

type queryRequest struct {
	Text       string            `json:"query"`
	Parameters []query.Parameter `json:"parameters"`
	Max        int               `json:"max_rows"`
}

func parseQuery(req queryRequest, info domain.Info, login string) (*query.Plan, *query.Issue) {
	schema := tables(catalog(info.Instance, login))
	for _, param := range req.Parameters {
		v := param.Value
		if v.Type == "reference" || v.Type == "empty_reference" {
			kind, _, _ := strings.Cut(v.Object, ".")
			if _, exists := schema[v.Object]; !exists || !slices.Contains(info.References, kind) {
				return nil, &query.Issue{Code: "UNKNOWN_OR_FORBIDDEN", Message: "Тип ссылки недоступен."}
			}
		}
	}
	p, issue := query.Compile(req.Text, req.Parameters, schema)
	if issue == nil && strings.Count(p.Source, ".") == 2 && !tableQuery(req, p) {
		return nil, &query.Issue{Code: "READ_POLICY", Message: "Табличная часть доступна только по ссылке и номеру строки."}
	}
	if issue == nil && len(p.Names) > info.Limits.Columns {
		return nil, &query.Issue{Code: "LIMIT", Message: "Превышено число колонок."}
	}
	return p, issue
}

func serveQuery(w http.ResponseWriter, r *http.Request, info domain.Info, login, id string, route domain.Route, slot chan struct{}) {
	var body map[string]any
	var req queryRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, domain.QueryBytes+1))
	if err != nil || len(raw) > domain.QueryBytes || !wire.Valid(raw) || json.Unmarshal(raw, &body) != nil || !contracts.Valid(route.Request, body) || !domain.WithinLimits(body, info.Limits) || json.Unmarshal(raw, &req) != nil {
		reject(w, id, 400, domain.Invalid)
		return
	}
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	default:
		reject(w, id, 429, domain.Busy)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	p, issue := parseQuery(req, info, login)
	if route == domain.Validate {
		data := map[string]any{"valid": issue == nil, "checked": []string{}, "deferred": []string{"row_access", "runtime_types", "runtime_limits"}, "sources": []string{}, "fields": []string{}, "issues": []query.Issue{}}
		if issue != nil {
			data["issues"] = []query.Issue{*issue}
		} else {
			data["checked"] = []string{"syntax", "read_policy", "sources", "fields", "parameters"}
			data["sources"] = []string{p.Source}
			data["fields"] = p.Fields
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "call_id": id, "data": data})
		return
	}
	if issue != nil {
		w.WriteHeader(422)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "call_id": id, "error": map[string]any{
			"code": domain.InvalidQuery.Code, "message": domain.InvalidQuery.Message, "execution": "not_started", "issues": []query.Issue{*issue},
		}})
		return
	}
	rows, issue := p.Execute(ctx, visibleRows(info.Instance, login, p.Source))
	if ctx.Err() != nil {
		w.WriteHeader(504)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "call_id": id, "error": map[string]any{"code": domain.ExecutionUnknown.Code, "message": domain.ExecutionUnknown.Message, "execution": "unknown", "issues": []query.Issue{}}})
		return
	}
	if issue != nil {
		w.WriteHeader(422)
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "call_id": id, "error": map[string]any{"code": domain.InvalidQuery.Code, "message": domain.InvalidQuery.Message, "execution": "failed", "issues": []query.Issue{*issue}}})
		return
	}
	reply := resultBytes(id, info, p, rows, req.Max)
	if reply == nil {
		reject(w, id, 413, domain.TooLarge)
		return
	}
	w.Write(reply)
}

// Bound the serialized HTTP envelope, including its columns and flags.
// Only a whole, nonempty prefix can constitute a truncated reply.
func resultBytes(id string, info domain.Info, p *query.Plan, rows [][]query.Value, max int) []byte {
	columns := []any{}
	for i, name := range p.Names {
		typ := p.Types[i]
		types := []string{typ}
		if typ == "reference" {
			types = append(types, "empty_reference")
		}
		columns = append(columns, map[string]any{"name": name, "type_info": domain.TypeInfo{Types: types, Complete: typ != "reference", Targets: []string{}}})
	}
	if rows == nil {
		rows = [][]query.Value{}
	}
	reason := "none"
	if len(rows) > max {
		rows = rows[:max]
		reason = "rows"
	}
	encode := func(n int, cut string) []byte {
		data := map[string]any{"columns": columns, "rows": rows[:n], "row_count": n, "truncated": cut != "none", "cut_reason": cut, "scope": info.Scope}
		b, _ := json.Marshal(map[string]any{"ok": true, "call_id": id, "data": data})
		return b
	}
	// Accumulate row sizes without first serializing a potentially huge result.
	size := len(encode(0, "bytes")) + 4
	for i, row := range rows {
		b, _ := json.Marshal(row)
		size += len(b) + 1
		if size > info.Limits.Bytes {
			if i == 0 {
				return nil
			}
			return encode(i, "bytes")
		}
	}
	b := encode(len(rows), reason)
	if len(b) > info.Limits.Bytes {
		return nil
	}
	return b
}

// tableQuery confines raw table-part access to the same bound keyset template.
func tableQuery(req queryRequest, p *query.Plan) bool {
	if len(req.Parameters) != 2 || len(p.Names) < 1 || len(p.Names) > 32 || !strings.EqualFold(p.Names[0], "НомерСтроки") {
		return false
	}
	parent := p.Source[:strings.LastIndex(p.Source, ".")]
	parts := strings.Split(parent, ".")
	if parts[0] != "Документ" && parts[0] != "Справочник" {
		return false
	}
	haveRef, haveAfter := false, false
	for _, param := range req.Parameters {
		switch param.Name {
		case "Ссылка":
			haveRef = param.Value.Type == "reference" && param.Value.Object == parent
		case "После":
			s, ok := param.Value.Value.(string)
			n, err := strconv.ParseInt(s, 10, 32)
			haveAfter = ok && err == nil && n >= 0 && strconv.FormatInt(n, 10) == s && param.Value.Type == "number"
		default:
			return false
		}
	}
	if !haveRef || !haveAfter {
		return false
	}
	projections := make([]string, len(p.Names))
	for i, name := range p.Names {
		if strings.Contains(name, ".") {
			return false
		}
		projections[i] = "Т." + name
	}
	expected := "ВЫБРАТЬ РАЗРЕШЕННЫЕ " + strings.Join(projections, ", ") + " ИЗ " + p.Source + " КАК Т ГДЕ Т.Ссылка = &Ссылка И Т.НомерСтроки > &После УПОРЯДОЧИТЬ ПО Т.НомерСтроки"
	return strings.EqualFold(strings.Join(strings.Fields(req.Text), " "), expected)
}
