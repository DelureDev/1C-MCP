package developer

import (
	"bytes"
	"encoding/xml"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	ident    = regexp.MustCompile(`^[\p{L}_][\p{L}\p{Nd}_]{0,127}$`)
	device   = regexp.MustCompile(`(?i)^(con|nul|prn|aux|com[0-9]|lpt[0-9])$`)
	uuid     = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
	families = map[string]string{
		"Документ": "Document", "Справочник": "Catalog", "Обработка": "DataProcessor", "Отчет": "Report",
		"БизнесПроцесс": "BusinessProcess", "Задача": "Task", "ПланСчетов": "ChartOfAccounts",
		"РегистрСведений": "InformationRegister", "РегистрНакопления": "AccumulationRegister",
		"РегистрБухгалтерии": "AccountingRegister", "РегистрРасчета": "CalculationRegister",
		"ОбщаяФорма": "CommonForm", "ОбщийМодуль": "CommonModule",
	}
)

func safeName(s string) bool { return ident.MatchString(s) && !device.MatchString(s) }

// Paths are derived from a closed set of metadata families and identifiers.
// They are never supplied as paths by the caller.
func parseScope(id string) (scope, bool) {
	p := strings.Split(id, ".")
	if len(p) < 2 || len(p) > 4 {
		return scope{}, false
	}
	for _, part := range p {
		if !safeName(part) {
			return scope{}, false
		}
	}
	fam := families[p[0]]
	if fam == "" {
		return scope{}, false
	}
	base := fam + "s/" + p[1]
	out := scope{Export: fam + "." + p[1]}
	form := false
	switch {
	case fam == "CommonForm" || fam == "CommonModule":
		if len(p) != 2 {
			return scope{}, false
		}
		form = fam == "CommonForm"
		if !form {
			out.BSL = base + "/Ext/Module.bsl"
		}
	case len(p) == 4 && p[2] == "Форма":
		base += "/Forms/" + p[3]
		out.Export += ".Form." + p[3]
		form = true
	case len(p) == 3 && p[2] == "МодульМенеджера":
		out.BSL = base + "/Ext/ManagerModule.bsl"
	case len(p) == 3 && p[2] == "МодульОбъекта" && !strings.HasSuffix(fam, "Register"):
		out.BSL = base + "/Ext/ObjectModule.bsl"
	case len(p) == 3 && p[2] == "МодульНабораЗаписей" && strings.HasSuffix(fam, "Register"):
		out.BSL = base + "/Ext/RecordSetModule.bsl"
	default:
		return scope{}, false
	}
	if form {
		out.XML = base + "/Ext/Form.xml"
		out.BSL = base + "/Ext/Form/Module.bsl"
	}
	out.Meta = base + ".xml"
	return out, true
}

const (
	mdNamespace   = "http://v8.1c.ru/8.3/MDClasses"
	formNamespace = "http://v8.1c.ru/8.3/xcf/logform"
)

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// Byte offsets come from the original reader, including the optional UTF-8 BOM.
// Only the exact handler token may be changed. Unknown nodes remain opaque.
func walkXML(raw []byte, root xml.Name, visit func([]xml.StartElement, int, int) *fault) *fault {
	if len(raw) == 0 || len(raw) > 32<<20 || !utf8.Valid(raw) {
		return malformed
	}
	bom := len(raw) - len(bytes.TrimPrefix(raw, []byte("\ufeff")))
	d := xml.NewDecoder(bytes.NewReader(raw[bom:]))
	var stack []xml.StartElement
	seen := false
	for {
		start := int(d.InputOffset()) + bom
		tok, e := d.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return malformed
		}
		switch v := tok.(type) {
		case xml.StartElement:
			if len(stack) >= 96 || len(v.Attr) > 256 {
				return malformed
			}
			if len(stack) == 0 {
				if seen || v.Name != root {
					return malformed
				}
				seen = true
			}
			attrs := map[xml.Name]bool{}
			for _, a := range v.Attr {
				if attrs[a.Name] {
					return malformed
				}
				attrs[a.Name] = true
			}
			stack = append(stack, v)
			if f := visit(stack, start, int(d.InputOffset())+bom); f != nil {
				return f
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.Directive:
			return malformed
		case xml.ProcInst:
			if seen || v.Target != "xml" {
				return malformed
			}
		case xml.CharData:
			if len(stack) == 0 && len(bytes.TrimSpace(v)) != 0 {
				return malformed
			}
		}
	}
	if !seen || len(stack) != 0 {
		return malformed
	}
	return nil
}

// Validate definitions in the selected metadata files, not UUID references in
// form contents, templates, translations or arbitrary text.
func uniqueMetadata(t tree) *fault {
	seen := map[string]bool{}
	for name, data := range t {
		if !strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, "/Ext/Form.xml") {
			continue
		}
		roots := 0
		err := walkXML(data, xml.Name{Space: mdNamespace, Local: "MetaDataObject"}, func(stack []xml.StartElement, _, _ int) *fault {
			node := stack[len(stack)-1]
			if node.Name.Space != mdNamespace {
				return nil
			}
			id := strings.ToLower(attr(node, "uuid"))
			if len(stack) == 2 {
				roots++
				if id == "" {
					return malformed
				}
			}
			if id != "" {
				if !uuid.MatchString(id) {
					return malformed
				}
				if seen[id] {
					return duplicateID
				}
				seen[id] = true
			}
			return nil
		})
		if err != nil {
			return err
		}
		if roots != 1 {
			return malformed
		}
	}
	return nil
}

func formEvents(raw []byte) ([]Event, *fault) {
	var events []Event
	seen := map[string]bool{}
	last, line := 0, 1
	err := walkXML(raw, xml.Name{Space: formNamespace, Local: "Form"}, func(stack []xml.StartElement, _, end int) *fault {
		n := len(stack)
		event := stack[n-1]
		if event.Name.Space != formNamespace || event.Name.Local != "Event" {
			return nil
		}
		if n < 3 || stack[n-2].Name != (xml.Name{Space: formNamespace, Local: "Events"}) || len(events) >= 8192 {
			return malformed
		}
		owner := stack[n-3]
		control := attr(owner, "name")
		if n == 3 {
			control = "Форма"
		}
		name := attr(event, "name")
		if !ident.MatchString(name) || !ident.MatchString(control) {
			return malformed
		}
		key := strings.ToLower(owner.Name.Local + "." + control + "." + name)
		if seen[key] {
			return malformed
		}
		seen[key] = true
		i := bytes.IndexByte(raw[end:], '<')
		if i <= 0 || i > 512 || !bytes.HasPrefix(raw[end+i:], []byte("</")) {
			return malformed
		}
		text := string(raw[end : end+i])
		handler := strings.TrimSpace(text)
		if !ident.MatchString(handler) {
			return malformed
		}
		pos := end + strings.Index(text, handler)
		line += bytes.Count(raw[last:pos], []byte("\n"))
		last = pos
		events = append(events, Event{ID: "ev_" + sum([]byte(key))[:24], Name: name, Control: control, Handler: handler, Line: line, start: pos, end: pos + len(handler)})
		return nil
	})
	return events, err
}
