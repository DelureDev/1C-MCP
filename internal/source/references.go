package source

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
)

// XML settings describe declarations. BSL paths are lexical observations and
// can refer to an unexecuted branch. Neither is evidence of a physical row.
type reference struct {
	Object    string `json:"object"`
	Module    string `json:"module"`
	ID        string `json:"module_id,omitempty"`
	Line      int    `json:"line"`
	Procedure string `json:"procedure,omitempty"`
	Start     int    `json:"declaration_line,omitempty"`
	Kind      string `json:"kind"`
	Target    string `json:"target"`
	Member    string `json:"member,omitempty"`
	Value     string `json:"setting,omitempty"`
}

// ownerFacts projects a small set of explicit, line-addressable settings,
// never an arbitrary XML subtree, synonym, path or string value.
func (c *catalog) ownerFacts(obj string, b []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(b))
	type frame struct{ tag, name string }
	var stack []frame
	for {
		line, _ := dec.InputPos()
		token, err := dec.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return badDump
		}
		switch v := token.(type) {
		case xml.StartElement:
			n := len(stack)
			if n > 128 {
				return tooBig
			}
			tag := v.Name.Local
			prop := n > 2 && stack[n-1].tag == "Properties"
			setting := prop && n == 3 && (tag == "Posting" || tag == "RegisterRecordsWritingOnPost" || tag == "RegisterRecordsDeletion")
			register := n == 4 && stack[2].tag == "Properties" && stack[3].tag == "RegisterRecords" && tag == "Item"
			field := prop && (stack[n-2].tag == "Attribute" || stack[n-2].tag == "TabularSection") && (tag == "Name" || tag == "FillChecking")
			if !setting && !register && !field {
				stack = append(stack, frame{tag: tag})
				continue
			}
			var value string
			if dec.DecodeElement(&value, &v) != nil {
				return badDump
			}
			value = strings.TrimSpace(value)
			ref := reference{Object: obj, Module: "Метаданные", Line: line}
			switch {
			case register:
				kind, name, ok := strings.Cut(value, ".")
				if !ok || !identifier.MatchString(name) {
					continue
				}
				for prefix, f := range families {
					if kind == f.kind && strings.HasPrefix(prefix, "Регистр") {
						ref.Kind, ref.Target = "register", prefix+"."+name
					}
				}
			case !identifier.MatchString(value):
				continue
			case setting:
				ref.Kind, ref.Target, ref.Value = "posting_setting", tag, value
			case tag == "Name":
				stack[n-2].name = value
				continue
			case tag == "FillChecking" && stack[n-2].name != "":
				ref.Kind, ref.Target, ref.Value = "fill_check", stack[n-2].name, value
				for _, p := range stack[:n-2] {
					if p.tag == "TabularSection" && p.name != "" {
						ref.Target = p.name + "." + ref.Target
					}
				}
			}
			if ref.Kind != "" {
				c.references = append(c.references, ref)
			}
		case xml.EndElement:
			if len(stack) == 0 {
				return badDump
			}
			stack = stack[:len(stack)-1]
		case xml.Directive:
			return badDump
		}
	}
}

var qualifiedSource = regexp.MustCompile(`(?i)(?:^|[^\p{L}\d_.])(Документ|Справочник|РегистрСведений|РегистрНакопления|РегистрБухгалтерии|ПланСчетов|Перечисление|БизнесПроцесс)\.([\p{L}_][\p{L}\p{Nd}_]{0,127})(?:\.([\p{L}_][\p{L}\p{Nd}_]{0,127}))?`)

// SQL-looking names in literals are hints only. Strings in structure mode
// never contribute links, except locally declared notification callbacks.
func (m *module) literalRefs(line string, n int) {
	for _, match := range qualifiedSource.FindAllStringSubmatch(line, -1) {
		m.references = append(m.references, reference{Kind: "literal_path", Line: n, Target: match[1] + "." + match[2], Member: match[3]})
	}
}
func (m *module) codeRefs(t []token) {
	for k, w := range t {
		if !w.word || k+2 >= len(t) || t[k+1].s != "." || !t[k+2].word || !identifier.MatchString(t[k+2].s) {
			continue
		}
		if k > 0 && t[k-1].s == "." && (k < 2 || !one(t[k-2].s, "Метаданные", "Metadata")) {
			continue
		}
		ref := reference{Line: w.line, Target: t[k+2].s}
		switch {
		case one(w.s, "Движения", "RegisterRecords"):
			ref.Kind = "movement"
		default:
			for prefix, f := range families {
				if f.manager != "" && (strings.EqualFold(w.s, f.manager) || strings.EqualFold(w.s, f.dir)) {
					ref.Kind = "manager"
					ref.Target = prefix + "." + ref.Target
					break
				}
			}
		}
		if ref.Kind == "" {
			continue
		}
		if k+4 < len(t) && t[k+3].s == "." && t[k+4].word && identifier.MatchString(t[k+4].s) {
			ref.Member = t[k+4].s
		}
		m.references = append(m.references, ref)
	}
}

func (c *catalog) connectReferences(m *module) {
	for _, r := range m.references {
		r.Object, r.Module, r.ID = m.Object, m.Name, m.ID
		if d := m.at(r.Line); d != nil {
			r.Procedure, r.Start = d.Name, d.Start
		}
		c.references = append(c.references, r)
	}
	m.references = nil
}
