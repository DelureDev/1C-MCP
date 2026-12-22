package developer

import (
	"bytes"
	"cmp"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"onec-mcp/internal/source"
)

func analyze(id string, t tree) (*module, *fault) {
	s, ok := parseScope(id)
	if !ok {
		return nil, denied
	}
	raw, ok := t[s.BSL]
	if !ok || len(raw) > 16<<20 {
		return nil, malformed
	}
	m := &module{source: raw, newline: "\n"}
	spans, err := source.ProcedureSpans(string(raw))
	if err != nil {
		return nil, malformed
	}
	base := len(raw) - len(bytes.TrimPrefix(raw, []byte("\ufeff")))
	offsets := []int{base}
	if bytes.Contains(raw, []byte("\r\n")) {
		m.newline = "\r\n"
	}
	for i, c := range raw {
		if c == '\r' && (i+1 == len(raw) || raw[i+1] != '\n') {
			return nil, malformed
		}
		if c == '\n' {
			offsets = append(offsets, i+1)
		}
	}
	counts := map[string]int{}
	for _, d := range spans {
		if d.Start < 1 || d.End < d.Start || d.End > len(offsets) {
			return nil, malformed
		}
		a, b := offsets[d.Start-1], len(raw)
		if d.End < len(offsets) {
			b = offsets[d.End] - 1
			if b > a && raw[b-1] == '\r' {
				b--
			}
		}
		if b < a {
			return nil, malformed
		}
		m.Symbols = append(m.Symbols, Symbol{Name: d.Name, Kind: d.Kind, Start: d.Start, End: d.End, Directive: d.Directive, SHA: sum(raw[a:b]), start: a, end: b})
		if d.Kind == "procedure" {
			counts[strings.ToLower(d.Name)]++
		}
	}
	if s.XML != "" {
		events, e := formEvents(t[s.XML])
		if e != nil {
			return nil, e
		}
		for i := range events {
			events[i].Bound = counts[strings.ToLower(events[i].Handler)] == 1
		}
		m.Events = events
	}
	return m, nil
}

func (m *module) symbol(name string) (Symbol, bool) {
	var found Symbol
	for _, s := range m.Symbols {
		if strings.EqualFold(s.Name, name) {
			if found.Start != 0 {
				return Symbol{}, false
			}
			found = s
		}
	}
	return found, found.Start != 0
}

type splice struct {
	file       string
	start, end int
	body       string
}

var (
	header = regexp.MustCompile(`(?i)^[\t ]*(процедура|функция|procedure|function)[\t ]+`)
	footer = regexp.MustCompile(`(?i)^[\t ]*(конецпроцедуры|конецфункции|endprocedure|endfunction)[\t ]*;?[\t ]*(//.*)?$`)
)

func singleRoutine(text string, kind string) bool {
	if !header.MatchString(text) || !utf8.ValidString(text) || strings.ContainsAny(text, "\x00\ufeff") {
		return false
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 2 || !footer.MatchString(strings.TrimSuffix(lines[len(lines)-1], "\r")) {
		return false
	}
	spans, err := source.ProcedureSpans(text)
	return err == nil && len(spans) == 1 && spans[0].Start == 1 && spans[0].End == len(lines) && spans[0].Kind == kind
}

func (m *module) edit(s scope, e Edit) (splice, Change, *fault) {
	diff := Change{Module: e.Module, Kind: e.Kind}
	switch e.Kind {
	case "set_event":
		if s.XML == "" || e.NewText != "" || e.Procedure != "" || e.SHA != "" || !ident.MatchString(e.Handler) || !ident.MatchString(e.ExpectedHandler) || e.EventID == "" {
			return splice{}, diff, invalid
		}
		for _, event := range m.Events {
			if event.ID != e.EventID {
				continue
			}
			if event.Handler != e.ExpectedHandler {
				return splice{}, diff, stale
			}
			diff.Member = event.Control + "." + event.Name
			diff.Line = event.Line
			diff.Before, diff.After = event.Handler, e.Handler
			return splice{s.XML, event.start, event.end, e.Handler}, diff, nil
		}
		return splice{}, diff, stale
	case "replace_procedure":
		if e.EventID != "" || e.Handler != "" || e.ExpectedHandler != "" || !ident.MatchString(e.Procedure) || len(e.NewText) > 32<<10 {
			return splice{}, diff, invalid
		}
		symbol, found := m.symbol(e.Procedure)
		if !found || symbol.SHA != e.SHA {
			return splice{}, diff, stale
		}
		old := string(m.source[symbol.start:symbol.end])
		next := strings.ReplaceAll(e.NewText, "\r\n", "\n")
		if strings.ContainsRune(next, '\r') || !singleRoutine(old, symbol.Kind) || !singleRoutine(next, symbol.Kind) {
			return splice{}, diff, unsafeEdit
		}
		// Avoid normalizing unrelated bytes in a procedure with mixed endings.
		if strings.ReplaceAll(strings.ReplaceAll(old, "\r\n", "\n"), "\n", m.newline) != old {
			return splice{}, diff, unsafeEdit
		}
		body := strings.ReplaceAll(next, "\n", m.newline)
		if len(old) > 32<<10 {
			return splice{}, diff, invalid
		}
		diff.Member = symbol.Name
		diff.Line = symbol.Start
		before, after := strings.Split(strings.ReplaceAll(old, "\r\n", "\n"), "\n"), strings.Split(next, "\n")
		// The range covers exactly the changed lines. No surrounding literals or
		// unrelated routines are exposed by the preview.
		for len(before) > 0 && len(after) > 0 && before[0] == after[0] {
			before, after = before[1:], after[1:]
			diff.Line++
		}
		for len(before) > 0 && len(after) > 0 && before[len(before)-1] == after[len(after)-1] {
			before, after = before[:len(before)-1], after[:len(after)-1]
		}
		diff.Before, diff.After = strings.Join(before, "\n"), strings.Join(after, "\n")
		// An inserted or removed empty line is still an edit.
		if len(after) == 0 && len(before) > 0 {
			diff.Before += "\n"
		}
		if len(before) == 0 && len(after) > 0 {
			diff.After += "\n"
		}
		return splice{s.BSL, symbol.start, symbol.end, body}, diff, nil
	}
	return splice{}, diff, invalid
}

// Compute a preview on a detached tree. All positions are relative to the
// original bytes, so two edits cannot shift one another's targets.
func prepare(scopes []string, t tree, edits []Edit) (tree, []Change, *fault) {
	if len(edits) == 0 || len(edits) > 12 {
		return nil, nil, invalid
	}
	if f := uniqueMetadata(t); f != nil {
		return nil, nil, f
	}
	touched := map[string]*module{}
	patches := map[string][]splice{}
	changes := make([]Change, 0, len(edits))
	for _, e := range edits {
		if !slices.Contains(scopes, e.Module) {
			return nil, nil, denied
		}
		m, ok := touched[e.Module]
		if !ok {
			var f *fault
			m, f = analyze(e.Module, t)
			if f != nil {
				return nil, nil, f
			}
			touched[e.Module] = m
		}
		s, _ := parseScope(e.Module)
		p, d, f := m.edit(s, e)
		if f != nil {
			return nil, nil, f
		}
		if string(t[p.file][p.start:p.end]) == p.body {
			return nil, nil, unsafeEdit
		}
		patches[p.file] = append(patches[p.file], p)
		changes = append(changes, d)
	}
	out := maps.Clone(t)
	for name, list := range patches {
		slices.SortFunc(list, func(a, b splice) int { return cmp.Compare(a.start, b.start) })
		var buf bytes.Buffer
		last := 0
		for _, p := range list {
			if p.start < last {
				return nil, nil, unsafeEdit
			}
			buf.Write(t[name][last:p.start])
			buf.WriteString(p.body)
			last = p.end
		}
		buf.Write(t[name][last:])
		out[name] = buf.Bytes()
	}
	for id, old := range touched {
		m, f := analyze(id, out)
		if f != nil || len(m.Symbols) != len(old.Symbols) || len(m.Events) != len(old.Events) {
			return nil, nil, unsafeEdit
		}
		seen := map[string]bool{}
		for _, s := range m.Symbols {
			key := strings.ToLower(s.Name)
			if seen[key] {
				return nil, nil, unsafeEdit
			}
			seen[key] = true
		}
		for _, ev := range m.Events {
			if !ev.Bound {
				return nil, nil, missingHandler
			}
		}
	}
	return out, changes, nil
}
