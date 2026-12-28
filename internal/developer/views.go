package developer

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

func summaries(c config, t tree) ([]Summary, []Issue, *fault) {
	var rows []Summary
	var issues []Issue
	for _, id := range c.Scopes {
		m, f := analyze(id, t)
		if f != nil {
			return nil, nil, f
		}
		r := Summary{Module: id, Symbols: len(m.Symbols), Events: len(m.Events)}
		for _, ev := range m.Events {
			if !ev.Bound {
				r.Missing++
				issues = append(issues, Issue{Code: "HANDLER_MISSING", Source: "form", Module: id, Line: ev.Line, Event: ev.Name, Handler: ev.Handler, Control: ev.Control})
			}
		}
		rows = append(rows, r)
	}
	if len(issues) > 4096 {
		return nil, nil, quota
	}
	return rows, issues, nil
}
func portion[T any](p *Page, in Input, items []T) []T {
	limit := in.Limit
	if limit == 0 {
		limit = 20
	}
	p.Total = len(items)
	a := min(in.Offset, len(items))
	b := min(a+limit, len(items))
	if b < len(items) {
		p.Next = b
	}
	return items[a:b]
}
func bounded(p Page) (Page, *fault) {
	b, err := json.Marshal(p)
	if err != nil || len(b) > 96<<10 {
		return Page{}, quota
	}
	return p, nil
}
func (e *Engine) inspect(in Input) (Page, *fault) {
	if in.View != "summary" && !slices.Contains(e.c.Scopes, in.Module) {
		return Page{}, denied
	}
	if in.View == "procedure" && !e.c.IncludeText {
		return Page{}, denied
	}
	head, t, f := e.snapshot(in)
	if f != nil {
		return Page{}, f
	}
	if f = e.ensureImage(context.Background(), head); f != nil {
		return Page{}, f
	}
	p := Page{Workspace: in.Workspace, Revision: in.Revision}
	if in.View == "metadata" {
		return e.metadata(in, t, p)
	}
	if in.View == "summary" {
		rows, _, f := summaries(e.c, t)
		if f != nil {
			return Page{}, f
		}
		p.Modules = portion(&p, in, rows)
		return bounded(p)
	}
	m, f := analyze(in.Module, t)
	if f != nil {
		return Page{}, f
	}
	filter := strings.ToLower(in.Filter)
	switch in.View {
	case "events":
		var rows []Event
		for _, ev := range m.Events {
			if (!ev.Bound || !in.OnlyUnbound) && strings.Contains(strings.ToLower(ev.Control+"."+ev.Name+" "+ev.Handler), filter) {
				rows = append(rows, ev)
			}
		}
		p.Events = portion(&p, in, rows)
	case "symbols":
		var rows []Symbol
		for _, sym := range m.Symbols {
			if strings.Contains(strings.ToLower(sym.Name), filter) {
				rows = append(rows, sym)
			}
		}
		p.Symbols = portion(&p, in, rows)
	case "procedure":
		sym, ok := m.symbol(in.Procedure)
		if !ok {
			return Page{}, denied
		}
		if sym.end-sym.start > 32<<10 {
			return Page{}, quota
		}
		p.Procedure = &sym
		p.Text = string(m.source[sym.start:sym.end])
		p.Total = 1
	default:
		return Page{}, invalid
	}
	return bounded(p)
}
func (e *Engine) result(in Input, j record) (Page, *fault) {
	if !slices.Contains(j.Results, in.Result) {
		return Page{}, denied
	}
	p := Page{Workspace: j.Workspace, Revision: j.Revision}
	switch in.Result {
	case "issues":
		p.Issues = portion(&p, in, j.Issues)
	case "tests":
		if j.Operation != "dev_test" || j.State != "completed" {
			return Page{}, denied
		}
		p.Tests = portion(&p, in, j.Measurements)
	case "inherited_commands":
		if !e.c.AllowBuild || !e.c.IncludeText {
			return Page{}, denied
		}
		for _, cmd := range j.Commands {
			if !slices.Contains(e.c.Scopes, cmd.Module) && !slices.Contains(e.c.owner.Parents, cmd.Module) {
				return Page{}, denied
			}
		}
		p.Commands = portion(&p, in, j.Commands)
	case "project_file":
		return e.projectFile(in, j, p)
	case "files":
		if !showFiles(e.c, j) {
			return Page{}, denied
		}
		p.Files = portion(&p, in, j.Manifest)
	case "diff":
		if j.Operation == "dev_build" && j.Kind == "cfe" && j.State == "completed" && e.c.AllowBuild && e.c.IncludeText && e.c.AllowExtensionUpdates {
			g, ok := e.c.extensionUpdate(j.Name)
			if !ok || g.UUID != j.ExtensionUUID || g.SourceSHA != j.ExtensionBaseline {
				return Page{}, denied
			}
			p.Diff = portion(&p, in, j.Changes)
			for len(p.Diff) > 1 {
				if _, f := bounded(p); f == nil {
					break
				}
				p.Diff = p.Diff[:len(p.Diff)-1]
				p.Next = min(in.Offset, len(j.Changes)) + len(p.Diff)
			}
			return bounded(p)
		}
		// A plan is deliberately small enough for a single preview. The token
		// is never returned separately or on a truncated preview.
		if !e.c.AllowEdits || j.Operation != "dev_plan" || j.State != "completed" || in.Offset != 0 || in.Limit != 0 {
			return Page{}, denied
		}
		p.Diff = j.Changes
		p.PlanHash = j.Preview
		p.Total = len(j.Changes)
		p.Candidate = j.Candidate
	default:
		return Page{}, invalid
	}
	return bounded(p)
}
