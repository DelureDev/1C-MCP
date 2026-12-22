package source

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// BSL cross references are lexical candidates. No evaluation, macro expansion,
// execution of expressions or guessing a runtime type from a variable name.
type module struct {
	ID          string `json:"module_id,omitempty"`
	Object      string `json:"object"`
	Name        string `json:"module"`
	State       string `json:"availability"`
	LineCount   int    `json:"line_count,omitempty"`
	SymbolCount int    `json:"symbol_count,omitempty"`
	Scan        string `json:"scan,omitempty"`
	lines       []string
	defs        []*definition
	partial     bool
	references  []reference
	names       map[string][]*definition
}
type definition struct {
	Name      string `json:"procedure"`
	Kind      string `json:"kind"`
	Start     int    `json:"start_line"`
	End       int    `json:"end_line"`
	Exported  bool   `json:"exported"`
	Directive string `json:"directive,omitempty"`
	calls     []candidate
}
type candidate struct {
	line                 int
	receiver, name, kind string
}
type token struct {
	s       string
	line    int
	word    bool
	literal bool
}

var identifier = regexp.MustCompile(`^[\p{L}_][\p{L}\p{Nd}_]{0,127}$`)
var tooBig = errors.New("выгрузка превышает предел индекса. Сузьте выбор объектов")

func (m *module) find(name string) []*definition {
	return m.names[strings.ToLower(name)]
}
func (m *module) at(k int) *definition {
	i, _ := slices.BinarySearchFunc(m.defs, k, func(d *definition, line int) int { return d.End - line })
	if i < len(m.defs) && m.defs[i].Start <= k {
		return m.defs[i]
	}
	return nil
}

func (m *module) parse(text string, full bool) error {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return errors.New("модуль должен быть текстом UTF-8")
	}
	text = strings.TrimPrefix(text, "\ufeff")
	m.lines = strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	m.LineCount = len(m.lines)
	if len(m.lines) > 500000 {
		return tooBig
	}
	var t []token
	quoted := false
	for n, line := range m.lines {
		if len(line) > 1<<20 {
			return tooBig
		}
		// In BSL a standalone comment can separate two parts of a multiline
		// literal. Ignore even unpaired quotes in it. A leading | still marks
		// literal content, including |// and any following closing quote.
		if quoted && strings.HasPrefix(strings.TrimLeftFunc(line, unicode.IsSpace), "//") {
			if !full {
				m.lines[n] = ""
			}
			continue
		}
		safe := strings.Builder{}
		start := 0
		for i := 0; i < len(line); {
			if quoted || line[i] == '"' {
				// Strings continue across lines. An escaped quote never ends a literal.
				// Keep an identifier token only for a statically identifiable callback.
				opening := !quoted
				if opening {
					safe.WriteString(line[start:i])
					safe.WriteString(`"…"`)
					i++
					quoted = true
				}
				value := i
				for i < len(line) {
					if line[i] != '"' {
						i++
						continue
					}
					if i+1 < len(line) && line[i+1] == '"' {
						i += 2
						continue
					}
					quoted = false
					i++
					break
				}
				if full && i > value {
					m.literalRefs(line[value:i], n+1)
				}
				if opening {
					if len(t) >= 1<<20 {
						return tooBig
					}
					literal := ""
					if !quoted && i-value <= 514 && identifier.MatchString(line[value:i-1]) {
						literal = line[value : i-1]
					}
					t = append(t, token{s: literal, line: n + 1, literal: true})
				}
				start = i
				continue
			}
			if line[i] == '/' && i+1 < len(line) && line[i+1] == '/' {
				safe.WriteString(line[start:i])
				start = len(line)
				break
			}
			r, w := utf8.DecodeRuneInString(line[i:])
			if unicode.IsSpace(r) {
				i += w
				continue
			}
			j := i
			word := unicode.IsLetter(r) || r == '_'
			i += w
			if word {
				for i < len(line) {
					x, z := utf8.DecodeRuneInString(line[i:])
					if !unicode.IsLetter(x) && !unicode.IsDigit(x) && x != '_' {
						break
					}
					i += z
				}
			}
			if len(t) >= 1<<20 {
				return tooBig
			}
			t = append(t, token{s: line[j:i], line: n + 1, word: word})
		}
		if !full {
			safe.WriteString(line[start:])
			m.lines[n] = strings.TrimRight(safe.String(), " \t")
		}
	}
	if quoted {
		m.partial = true
	}
	m.parseDefinitions(t)
	m.codeRefs(t)
	m.names = map[string][]*definition{}
	for _, d := range m.defs {
		k := strings.ToLower(d.Name)
		m.names[k] = append(m.names[k], d)
	}
	m.SymbolCount = len(m.defs)
	m.Scan = "lexical"
	if m.partial {
		m.Scan = "partial"
	}
	return nil
}

func one(s, a, b string) bool { return strings.EqualFold(s, a) || strings.EqualFold(s, b) }
func (m *module) parseDefinitions(t []token) {
	var def *definition
	first := 0
	for i := 0; i < len(t); i++ {
		w := t[i]
		if !w.word {
			continue
		}
		fn := one(w.s, "Функция", "Function")
		if (fn || one(w.s, "Процедура", "Procedure")) && (i == 0 || t[i-1].s != ".") {
			if def != nil {
				m.partial = true
				def = nil
			}
			if i+2 >= len(t) || !t[i+1].word || t[i+2].s != "(" || !identifier.MatchString(t[i+1].s) {
				m.partial = true
				continue
			}
			def = &definition{Name: t[i+1].s, Kind: "procedure", Start: w.line}
			if fn {
				def.Kind = "function"
			}
			if w.line > 1 {
				prev := strings.TrimSpace(m.lines[w.line-2])
				if strings.HasPrefix(prev, "&") && identifier.MatchString(prev[1:]) {
					def.Directive = prev
				}
			}
			depth := 1
			i += 3
			for ; i < len(t); i++ {
				if t[i].s == "(" {
					depth++
				} else if t[i].s == ")" {
					depth--
				}
				if depth == 0 {
					break
				}
			}
			if i+1 < len(t) && t[i+1].word && one(t[i+1].s, "Экспорт", "Export") {
				def.Exported = true
				i++
			}
			first = i + 1
			continue
		}
		endFunc := one(w.s, "КонецФункции", "EndFunction")
		if !(endFunc || one(w.s, "КонецПроцедуры", "EndProcedure")) {
			continue
		}
		if def == nil || endFunc != (def.Kind == "function") {
			m.partial = true
			def = nil
			continue
		}
		def.End = w.line
		def.calls = callSites(t[first:i])
		m.defs = append(m.defs, def)
		def = nil
	}
	if def != nil {
		m.partial = true
	}
}

func callSites(t []token) []candidate {
	var out []candidate
	for i, w := range t {
		if !w.word || i+1 >= len(t) || t[i+1].s != "(" {
			continue
		}
		if one(w.s, "ОписаниеОповещения", "NotifyDescription") && i > 0 && one(t[i-1].s, "Новый", "New") {
			// Only a literal callback on the current form/object can be bound locally.
			if i+4 < len(t) && t[i+2].literal && t[i+2].s != "" && t[i+3].s == "," && t[i+4].word &&
				(one(t[i+4].s, "ЭтотОбъект", "ThisObject") || one(t[i+4].s, "ЭтаФорма", "ThisForm")) &&
				i+5 < len(t) && (t[i+5].s == "," || t[i+5].s == ")") {
				out = append(out, candidate{w.line, "", t[i+2].s, "callback"})
			}
			continue
		}
		c := candidate{line: w.line, name: w.s, kind: "call"}
		if i > 0 && t[i-1].s == "." {
			if i < 2 || !t[i-2].word {
				continue
			}
			c.receiver = t[i-2].s
			if i >= 3 && t[i-3].s == "." {
				if i < 4 || !t[i-4].word || (i >= 5 && t[i-5].s == ".") {
					continue
				}
				c.receiver = t[i-4].s + "." + c.receiver
			}
			if one(c.receiver, "ЭтотОбъект", "ThisObject") || one(c.receiver, "ЭтаФорма", "ThisForm") {
				c.receiver = ""
			}
		} else if i > 0 && t[i-1].word && one(t[i-1].s, "Новый", "New") {
			continue
		}
		out = append(out, c)
	}
	return out
}
