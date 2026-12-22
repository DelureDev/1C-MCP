package source

import (
	"bytes"
	"encoding/xml"
	"io"
	"slices"
	"strconv"
	"strings"
)

type family struct{ kind, dir, manager, instance string }

var families = map[string]family{
	"Документ":           {"Document", "Documents", "Документы", "DocumentObject"},
	"Справочник":         {"Catalog", "Catalogs", "Справочники", "CatalogObject"},
	"Отчет":              {"Report", "Reports", "Отчеты", "ReportObject"},
	"РегистрСведений":    {"InformationRegister", "InformationRegisters", "РегистрыСведений", "InformationRegisterRecordSet"},
	"РегистрНакопления":  {"AccumulationRegister", "AccumulationRegisters", "РегистрыНакопления", "AccumulationRegisterRecordSet"},
	"РегистрБухгалтерии": {"AccountingRegister", "AccountingRegisters", "РегистрыБухгалтерии", "AccountingRegisterRecordSet"},
	"ПланСчетов":         {"ChartOfAccounts", "ChartsOfAccounts", "ПланыСчетов", "ChartOfAccountsObject"},
	"Перечисление":       {"Enum", "Enums", "Перечисления", ""},
	"БизнесПроцесс":      {"BusinessProcess", "BusinessProcesses", "БизнесПроцессы", "BusinessProcessObject"},
	"ОбщийМодуль":        {"CommonModule", "CommonModules", "", ""},
}

type metaRef struct {
	XMLName xml.Name
	ID      string `xml:"uuid,attr"`
	Value   string `xml:",chardata"`
	Name    string `xml:"Properties>Name"`
}
type metaNode struct {
	XMLName xml.Name
	ID      string `xml:"uuid,attr"`
	Props   struct {
		Name    string
		Version string
		Posting string
		Handler string
		Event   string
		Types   []string `xml:"Source>Type"`
		Sets    []string `xml:"Source>TypeSet"`
		Members []string `xml:"Type>Type"`
		Nested  []string `xml:"Type>TypeSet"`
	} `xml:"Properties"`
	Children struct {
		List []metaRef `xml:",any"`
	} `xml:"ChildObjects"`
}

func decodeNode(raw []byte, kind, expected string) (metaNode, error) {
	var root struct {
		XMLName xml.Name   `xml:"MetaDataObject"`
		Items   []metaNode `xml:",any"`
	}
	if xml.Unmarshal(raw, &root) != nil || len(root.Items) != 1 {
		return metaNode{}, badDump
	}
	n := root.Items[0]
	if n.XMLName.Local != kind || !identifier.MatchString(n.Props.Name) || n.ID == "" || expected != "" && n.Props.Name != expected {
		return metaNode{}, badDump
	}
	return n, nil
}

func (n metaNode) children(kind string) []string {
	var result []string
	for _, f := range n.Children.List {
		if f.XMLName.Local != kind {
			continue
		}
		name := strings.TrimSpace(f.Value)
		if f.Name != "" {
			name = f.Name
		}
		result = append(result, name)
	}
	return result
}

// The dump manifest must refer to the same configuration and XML owners.
// Module bytes are verified separately: Designer's configVersion is not a
// content checksum and cannot establish the state of a running database.
func dumpIDs(b []byte, expected map[string]string) error {
	dec := xml.NewDecoder(bytes.NewReader(b))
	seen := map[string]bool{}
	required := 0
	for _, id := range expected {
		if id != "" {
			required++
		}
	}
	depth := 0
	root := false
	for {
		token, e := dec.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return badDump
		}
		switch v := token.(type) {
		case xml.StartElement:
			depth++
			if depth == 1 {
				if root || v.Name.Local != "ConfigDumpInfo" || attr(v, "format") != "Hierarchical" {
					return badDump
				}
				root = true
			}
			if v.Name.Local != "Metadata" {
				continue
			}
			name := attr(v, "name")
			if id, ok := expected[name]; ok {
				// Empty means the selected file and binary marker were
				// both absent. A declared slot then proves an incomplete dump.
				if id == "" {
					return badDump
				}
				actual := attr(v, "id")
				matches := actual == id
				// A module is a property of its XML owner. The suffix is a
				// platform-specific slot number, not a hash of the source.
				if strings.HasSuffix(id, ".") {
					slot, err := strconv.ParseUint(strings.TrimPrefix(actual, id), 10, 32)
					matches = err == nil && actual == id+strconv.FormatUint(slot, 10)
				}
				if seen[name] || !matches || attr(v, "configVersion") == "" {
					return badDump
				}
				seen[name] = true
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(bytes.TrimPrefix(v, []byte("\ufeff")))) > 0 {
				return badDump
			}
		case xml.Directive:
			return badDump
		}
	}
	if !root || depth != 0 || len(seen) != required {
		return badDump
	}
	return nil
}
func attr(v xml.StartElement, name string) string {
	for _, a := range v.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (c *catalog) owner(f *fileset, root metaNode, obj string, ids map[string]string) error {
	prefix, name, ok := strings.Cut(obj, ".")
	typ, known := families[prefix]
	if !ok || !known || !identifier.MatchString(name) || !slices.Contains(root.children(typ.kind), name) {
		return badDump
	}
	base := typ.dir + "/" + name
	raw, e := f.read(base+".xml", maxXML, false)
	if e != nil {
		return e
	}
	meta, e := decodeNode(raw, typ.kind, name)
	if e != nil {
		return e
	}
	owner := typ.kind + "." + name
	ids[owner] = meta.ID
	if typ.kind == "CommonModule" {
		m, err := c.attach(f, obj, "Модуль", base+"/Ext/Module", "")
		ids[owner+".Module"] = ""
		if m != nil {
			ids[owner+".Module"] = meta.ID + "."
		}
		return err
	}
	if e = c.ownerFacts(obj, raw); e != nil {
		return e
	}
	if typ.kind == "Document" {
		if meta.Props.Posting != "" && !identifier.MatchString(meta.Props.Posting) {
			return badDump
		}
		c.posting[obj] = meta.Props.Posting
	}
	for _, part := range []struct{ file, name string }{
		{"ObjectModule", "МодульОбъекта"}, {"ManagerModule", "МодульМенеджера"},
		{"RecordSetModule", "МодульНабораЗаписей"}, {"ValueManagerModule", "МодульМенеджераЗначения"},
	} {
		m, e := c.attach(f, obj, part.name, base+"/Ext/"+part.file, "")
		if e != nil {
			return e
		}
		ids[owner+"."+part.file] = ""
		if m != nil {
			ids[owner+"."+part.file] = meta.ID + "."
		}
	}
	for _, form := range meta.children("Form") {
		if !identifier.MatchString(form) {
			return badDump
		}
		p := base + "/Forms/" + form
		raw, e := f.read(p+".xml", maxXML, false)
		if e != nil {
			return e
		}
		node, e := decodeNode(raw, "Form", form)
		if e != nil {
			return e
		}
		formID := owner + ".Form." + form
		ids[formID] = node.ID
		m, e := c.attach(f, obj, "Форма."+form, p+"/Ext/Form/Module", p+"/Ext/Form.bin")
		if e != nil {
			return e
		}
		events, e := f.read(p+"/Ext/Form.xml", maxXML, true)
		if e != nil {
			return e
		}
		// Designer keeps managed form XML and its code under one slot.
		// Either half can go missing while ConfigDumpInfo still looks valid.
		if m != nil && m.State == "available" && len(events) == 0 {
			return badDump
		}
		ids[formID+".Form"] = ""
		if m != nil || len(events) > 0 {
			ids[formID+".Form"] = node.ID + "."
		}
		if len(events) > 0 {
			if e = c.formEvents(obj, form, m, events); e != nil {
				return e
			}
		}
	}
	for _, item := range meta.Children.List {
		if item.XMLName.Local != "Command" {
			continue
		}
		command := item.Name
		if !identifier.MatchString(command) || item.ID == "" {
			return badDump
		}
		m, e := c.attach(f, obj, "Команда."+command, base+"/Commands/"+command+"/Ext/CommandModule", "")
		if e != nil {
			return e
		}
		slot := owner + ".Command." + command + ".CommandModule"
		ids[slot] = ""
		if m != nil {
			ids[slot] = item.ID + "."
		}
	}
	return nil
}

func (c *catalog) attach(f *fileset, obj, moduleName, path, alt string) (*module, error) {
	body, e := f.read(path+".bsl", maxBSL, true)
	if e != nil {
		return nil, e
	}
	bin, e := f.binary(path + ".bin")
	if e != nil {
		return nil, e
	}
	if alt != "" {
		other, e := f.binary(alt)
		if e != nil {
			return nil, e
		}
		bin = bin || other
	}
	if body == nil && !bin {
		return nil, nil
	}
	if bin && body != nil {
		return nil, badDump
	}
	m := &module{Name: moduleName, Object: obj, State: "binary_only"}
	if !bin {
		c.textBytes += len(body)
		m.State = "available"
		if e = m.parse(string(body), c.spec.Full); e != nil {
			return nil, e
		}
	}
	if c.lookup(obj, moduleName) != nil {
		return nil, badDump
	}
	if c.byName == nil {
		c.byName = map[moduleKey]*module{}
	}
	c.byName[keyFor(obj, moduleName)] = m
	c.modules = append(c.modules, m)
	return m, nil
}

func (c *catalog) formEvents(obj, form string, m *module, b []byte) error {
	// Managed forms store the control separately from its handler in Form.xml.
	dec := xml.NewDecoder(bytes.NewReader(b))
	var stack []string
	root := false
	for {
		line, _ := dec.InputPos()
		token, e := dec.Token()
		if e == io.EOF {
			if !root || len(stack) != 0 {
				return badDump
			}
			return nil
		}
		if e != nil {
			return badDump
		}
		switch v := token.(type) {
		case xml.StartElement:
			if len(stack) == 0 {
				if root || v.Name.Local != "Form" {
					return badDump
				}
				root = true
			}
			if v.Name.Local == "Event" {
				var proc string
				event := attr(v, "name")
				if dec.DecodeElement(&proc, &v) != nil {
					return badDump
				}
				if !identifier.MatchString(proc) || !identifier.MatchString(event) {
					continue
				}
				if m == nil {
					return badDump
				}
				control := ""
				for j := len(stack) - 1; j >= 0; j-- {
					if stack[j] != "" && identifier.MatchString(stack[j]) {
						control = stack[j]
						break
					}
				}
				c.events = append(c.events, handler{Object: obj, Kind: "form_event", BindingLine: line, Event: event, Name: proc, Module: "Форма." + form, Control: control, owner: m})
			} else {
				if len(stack) > 256 {
					return tooBig
				}
				stack = append(stack, attr(v, "name"))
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

func (c *catalog) subscriptions(f *fileset, root metaNode, ids map[string]string) error {
	groups := typeGroups{files: f, ids: ids, allowed: root.children("DefinedType"),
		objects: c.spec.Objects, cache: map[string]map[string]string{}}
	for _, name := range root.children("EventSubscription") {
		if !identifier.MatchString(name) {
			return badDump
		}
		path := "EventSubscriptions/" + name + ".xml"
		raw, e := f.read(path, maxXML, false)
		if e != nil {
			return e
		}
		n, e := decodeNode(raw, "EventSubscription", name)
		if e != nil {
			return e
		}
		ids["EventSubscription."+name] = n.ID
		pieces := strings.Split(n.Props.Handler, ".")
		if len(pieces) != 3 || pieces[0] != "CommonModule" || !identifier.MatchString(pieces[1]) ||
			!identifier.MatchString(pieces[2]) || !identifier.MatchString(n.Props.Event) {
			continue
		}
		matches, err := groups.match(n.Props.Types, n.Props.Sets, 0)
		if err != nil {
			return err
		}
		line := handlerLine(raw)
		for _, obj := range c.spec.Objects {
			if set, ok := matches[obj]; ok {
				mod := "ОбщийМодуль." + pieces[1]
				c.events = append(c.events, handler{Object: obj, Kind: "subscription", BindingLine: line, Event: n.Props.Event, Name: pieces[2], Module: mod, Subscription: name, SourceSet: set, owner: c.lookup(mod, "Модуль")})
			}
		}
	}
	return nil
}

func assemble(s grant) (*catalog, error) {
	r, e := openDump(s.Root)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	set := fileset{root: r, files: map[string]string{}}
	raw, e := set.read("Configuration.xml", maxXML, false)
	if e != nil {
		return nil, e
	}
	root, e := decodeNode(raw, "Configuration", s.Configuration)
	if e != nil || root.Props.Version != s.Version {
		return nil, badDump
	}
	ids := map[string]string{"Configuration." + root.Props.Name: root.ID}
	c := &catalog{spec: s, common: map[string]bool{}, posting: map[string]string{}, files: set.files}
	for _, name := range root.children("CommonModule") {
		c.common[strings.ToLower(name)] = true
	}
	for _, obj := range s.Objects {
		if e = c.owner(&set, root, obj, ids); e != nil {
			return nil, e
		}
	}
	for _, name := range s.Common {
		if e = c.owner(&set, root, "ОбщийМодуль."+name, ids); e != nil {
			return nil, e
		}
	}
	if e = c.subscriptions(&set, root, ids); e != nil {
		return nil, e
	}
	if e = c.functionalOptions(&set, root, ids); e != nil {
		return nil, e
	}
	dump, e := set.read("ConfigDumpInfo.xml", maxDumpInfo, false)
	if e != nil {
		return nil, e
	}
	if e = dumpIDs(dump, ids); e != nil {
		return nil, e
	}
	c.size = set.used
	c.connect()
	return c, nil
}

func handlerLine(raw []byte) int {
	d := xml.NewDecoder(bytes.NewReader(raw))
	for {
		line, _ := d.InputPos()
		token, e := d.Token()
		if e != nil {
			return 0
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == "Handler" {
			return line
		}
	}
}
