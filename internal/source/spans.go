package source

import "errors"

// ProcedureSpan identifies whole declaration lines, excluding the previous
// compilation directive. Lines are one-based and inclusive.
type ProcedureSpan struct {
	Name, Kind, Directive string
	Start, End            int
}

// ProcedureSpans uses the same BSL lexer as the read-only index. A partial
// parse is unsuitable for edits, even if a likely procedure was found.
func ProcedureSpans(text string) ([]ProcedureSpan, error) {
	var m module
	if err := m.parse(text, false); err != nil {
		return nil, err
	}
	if m.partial {
		return nil, errors.New("incomplete BSL")
	}
	out := make([]ProcedureSpan, 0, len(m.defs))
	for _, d := range m.defs {
		out = append(out, ProcedureSpan{d.Name, d.Kind, d.Directive, d.Start, d.End})
	}
	return out, nil
}
