package source

import (
	"strings"

	"onec-mcp/internal/domain"
)

type handler struct {
	Object       string `json:"object"`
	Kind         string `json:"kind"`
	Event        string `json:"event"`
	BindingLine  int    `json:"binding_line,omitempty"`
	Control      string `json:"control,omitempty"`
	Subscription string `json:"subscription,omitempty"`
	SourceSet    string `json:"source_set,omitempty"`
	Module       string `json:"module"`
	Name         string `json:"procedure"`
	ID           string `json:"module_id,omitempty"`
	Line         int    `json:"start_line,omitempty"`
	End          int    `json:"end_line,omitempty"`
	State        string `json:"resolution"`
	owner        *module
}
type link struct {
	Module      string `json:"module_id"`
	Object      string `json:"object"`
	Source      string `json:"module"`
	From        string `json:"procedure"`
	FromStart   int    `json:"declaration_line"`
	Line        int    `json:"line"`
	Kind        string `json:"kind"`
	Receiver    string `json:"receiver,omitempty"`
	TargetName  string `json:"target_procedure"`
	TargetID    string `json:"target_module_id,omitempty"`
	TargetStart int    `json:"target_start_line,omitempty"`
	Resolution  string `json:"resolution"`
}

type moduleKey struct{ owner, module string }

func keyFor(obj, name string) moduleKey {
	return moduleKey{strings.ToLower(obj), strings.ToLower(name)}
}

func (c *catalog) lookup(obj, name string) *module {
	return c.byName[keyFor(obj, name)]
}

// These names are entry points by convention. A declaration is evidence of
// source availability, not evidence that the branch ran for a particular row.
var entryNames = map[string]string{
	"обработказаполнения": "Filling", "filling": "Filling",
	"обработкапроверкизаполнения": "FillCheckProcessing", "fillcheckprocessing": "FillCheckProcessing",
	"передзаписью": "BeforeWrite", "beforewrite": "BeforeWrite",
	"призаписи": "OnWrite", "onwrite": "OnWrite",
	"обработкапроведения": "Posting", "posting": "Posting",
	"обработкаудаленияпроведения": "UndoPosting", "undoposting": "UndoPosting",
	"передудалением": "BeforeDelete", "beforedelete": "BeforeDelete",
	"прикопировании": "OnCopy", "oncopy": "OnCopy",
	"приустановкеновогономера": "OnSetNewNumber", "onsetnewnumber": "OnSetNewNumber",
	"приустановкеновогокода": "OnSetNewCode", "onsetnewcode": "OnSetNewCode",
	"обработкаполученияформы": "FormGetProcessing", "formgetprocessing": "FormGetProcessing",
	"обработкаполученияпредставления": "PresentationGetProcessing", "presentationgetprocessing": "PresentationGetProcessing",
	"обработкаполученияполейпредставления": "PresentationFieldsGetProcessing", "presentationfieldsgetprocessing": "PresentationFieldsGetProcessing",
}

// A same-named helper in a manager or an ordinary form is not an object
// event. Form events and subscriptions come from their explicit XML bindings.
func entryPoint(m *module, d *definition) string {
	if d.Kind != "procedure" {
		return ""
	}
	event := entryNames[strings.ToLower(d.Name)]
	switch event {
	case "PresentationGetProcessing", "PresentationFieldsGetProcessing", "FormGetProcessing":
		if m.Name == "МодульМенеджера" {
			return event
		}
	case "Posting", "UndoPosting":
		if m.Name == "МодульОбъекта" && strings.HasPrefix(m.Object, "Документ.") {
			return event
		}
	case "BeforeWrite", "OnWrite", "FillCheckProcessing":
		if m.Name == "МодульОбъекта" || m.Name == "МодульНабораЗаписей" {
			return event
		}
	default:
		if m.Name == "МодульОбъекта" {
			return event
		}
	}
	return ""
}

var eventLabel = map[string]string{
	"Filling": "Заполнение", "FillCheckProcessing": "ПроверкаЗаполнения", "BeforeWrite": "ПередЗаписью",
	"OnWrite": "ПриЗаписи", "Posting": "Проведение", "UndoPosting": "ОтменаПроведения",
	"OnChange": "ПриИзменении", "BeforeDelete": "ПередУдалением", "OnCopy": "ПриКопировании",
}

func resolve(m *module, name string, export bool) (string, *definition) {
	if m == nil {
		return "outside_scope", nil
	}
	if m.State != "available" {
		return m.State, nil
	}
	matches := m.find(name)
	if len(matches) == 0 {
		return "not_found", nil
	}
	if len(matches) > 1 {
		return "ambiguous", nil
	}
	if export && !matches[0].Exported {
		return "not_exported", nil
	}
	return "candidate", matches[0]
}

func (c *catalog) connect() {
	c.byID = map[string]*module{}
	for _, m := range c.modules {
		if m.State != "available" {
			continue
		}
		m.ID = domain.CallID()
		c.byID[m.ID] = m
		c.connectReferences(m)
		for _, d := range m.defs {
			if event := entryPoint(m, d); event != "" {
				c.events = append(c.events, handler{Object: m.Object, Kind: "declaration", Event: event, Name: d.Name, Module: m.Name, owner: m})
			}
		}
	}
	for i := range c.events {
		h := &c.events[i]
		state, d := resolve(h.owner, h.Name, h.Kind == "subscription")
		h.State = state
		if h.owner != nil {
			h.ID = h.owner.ID
		}
		if d != nil {
			h.Line = d.Start
			h.End = d.End
		}
	}
	for _, m := range c.modules {
		for _, d := range m.defs {
			for _, call := range d.calls {
				dest := m
				kind := call.kind
				if call.receiver != "" {
					if ns, object, ok := strings.Cut(call.receiver, "."); ok {
						dest = nil
						for prefix, f := range families {
							if f.manager != "" && (strings.EqualFold(ns, f.manager) || strings.EqualFold(ns, f.dir)) {
								dest = c.lookup(prefix+"."+object, "МодульМенеджера")
								break
							}
						}
						kind = "manager"
					} else {
						dest = c.lookup("ОбщийМодуль."+call.receiver, "Модуль")
						kind = "common"
					}
					if dest == nil && (kind != "common" || !c.common[strings.ToLower(call.receiver)]) && (kind != "manager" || !c.knownManager(call.receiver)) {
						continue
					}
				}
				state, def := resolve(dest, call.name, call.receiver != "" || kind == "callback")
				// Unresolved unqualified names include built-ins, context methods and
				// global modules. They must not be joined to another same-named symbol.
				if (state == "not_found" && call.receiver == "" && kind == "call") || (kind == "callback" && def == nil && !c.spec.Full) {
					continue
				}
				row := link{Module: m.ID, Object: m.Object, Source: m.Name, From: d.Name, FromStart: d.Start, Line: call.line, Kind: kind,
					Receiver: call.receiver, TargetName: call.name, Resolution: state}
				if dest != nil {
					row.TargetID = dest.ID
				}
				if def != nil {
					row.TargetName = def.Name
					row.TargetStart = def.Start
				}
				c.links = append(c.links, row)
			}
			d.calls = nil
		}
	}
}

func (c *catalog) knownManager(receiver string) bool {
	ns, _, ok := strings.Cut(receiver, ".")
	if !ok {
		return false
	}
	for _, f := range families {
		if f.manager != "" && (strings.EqualFold(ns, f.manager) || strings.EqualFold(ns, f.dir)) {
			return true
		}
	}
	return false
}
