package source

import (
	"encoding/json"
	"strings"
	"testing"

	"onec-mcp/internal/domain"
)

func serial(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestSourceWorkflow(t *testing.T) {
	for _, full := range []bool{false, true} {
		f := newFixture(t)
		s := f.enable(t, full)
		_, summary := s.Status(t.Context(), f.r, "pilot", f.r.info)
		if summary["modules"] != 4 || summary["binary_only"] != 1 || summary["procedures"] != 7 || summary["extensions_indexed"] != false {
			t.Fatal(summary)
		}
		q := lookup(50)
		q.Object = receipt
		mods := f.read(t, s, Modules, q)
		if mods["total"] != 2 {
			t.Fatal(mods)
		}
		handlers := f.read(t, s, Handlers, q)
		if handlers["total"] != 3 || handlers["posting"] != "Allow" || handlers["coverage"].(map[string]string)["object_module"] != "available" {
			t.Fatal(handlers)
		}
		ids := map[string]string{}
		for _, raw := range handlers["items"].([]any) {
			h := raw.(handler)
			if h.State != "candidate" || h.ID == "" {
				t.Fatal(h)
			}
			ids[h.Kind] = h.ID
			switch h.Kind {
			case "form_event":
				if h.Event != "OnChange" || h.Control != "ТоварыКоличество" || h.Line != 2 || h.BindingLine != 2 {
					t.Fatal(h)
				}
			case "subscription":
				if h.Subscription != "НовоеЗаполнение" || h.Name != "ЗаполнитьСклад" || h.Line != 1 || h.BindingLine != 3 {
					t.Fatal(h)
				}
			case "declaration":
				if h.Event != "Posting" || h.Line != 2 || h.End != 10 {
					t.Fatal(h)
				}
			default:
				t.Fatal(h)
			}
		}
		q.Object = other
		coverage := f.read(t, s, Handlers, q)
		if coverage["coverage"].(map[string]string)["object_module"] != "binary_only" || coverage["posting"] != "Deny" {
			t.Fatal(coverage)
		}
		q = lookup(50)
		q.Text = "ПоСТАвк"
		q.Object = receipt
		refs := f.read(t, s, References, q)
		if (refs["total"] == 1) != full {
			t.Fatal(refs)
		}
		q.Text = ""
		for kind, n := range map[string]int{"fill_check": 2, "posting_setting": 2, "register": 1, "movement": 1, "manager": 1} {
			q.Kind = kind
			data := f.read(t, s, References, q)
			if data["total"] != n {
				t.Fatal(kind, data)
			}
			first := data["items"].([]any)[0].(reference)
			if kind == "movement" && (first.Line != 4 || first.Member != "Записывать" || first.Start != 2 || first.ID != ids["declaration"]) {
				t.Fatal(first)
			}
			if kind == "register" && (first.Line != 5 || first.Target != "РегистрНакопления.Запасы" || first.Module != "Метаданные") {
				t.Fatal(first)
			}
			if kind == "fill_check" && !strings.Contains(serial(data), "Товары.Количество") {
				t.Fatal(data)
			}
		}
		q = lookup(50)
		q.Text = "оБраБОТКА"
		data := f.read(t, s, Symbols, q)
		if data["total"] != 1 || !strings.Contains(serial(data), ids["declaration"]) {
			t.Fatal(data)
		}
		q.Text = "СЕКРЕТ"
		if n := f.read(t, s, Search, q)["total"]; (n == 2) != full || !full && n != 0 {
			t.Fatal(n)
		}
		q.Text = "проверить"
		q.Module = ids["declaration"]
		q.Procedure = "ОбработкаПроведения"
		matches := f.read(t, s, Search, q)
		if matches["total"] != 1 || matches["items"].([]any)[0].(map[string]any)["line"] != 3 {
			t.Fatal(matches)
		}
		q.Text = ""
		q.Direction = "outgoing"
		edges := f.read(t, s, Links, q)
		if edges["total"] != 4 {
			t.Fatal(edges)
		}
		expected := map[string]string{"Проверить": "call", "Распределить": "manager", "Подготовить": "common", "ЗаполнитьСклад": "common"}
		for _, raw := range edges["items"].([]any) {
			l := raw.(link)
			if l.Kind != expected[l.TargetName] || l.FromStart != 2 {
				t.Fatal(l)
			}
			if l.TargetName == "Подготовить" {
				if l.Resolution != "outside_scope" || l.TargetID != "" {
					t.Fatal(l)
				}
			} else if l.Resolution != "candidate" || l.TargetStart == 0 || l.TargetID == "" {
				t.Fatal(l)
			}
			delete(expected, l.TargetName)
		}
		if len(expected) != 0 {
			t.Fatal(expected)
		}
		q.Direction = "incoming"
		q.Module = ids["subscription"]
		q.Procedure = "заполнитьСКЛАД"
		edges = f.read(t, s, Links, q)
		if edges["total"] != 1 || edges["items"].([]any)[0].(link).Line != 6 {
			t.Fatal(edges)
		}
		q.Module = ids["form_event"]
		q.Direction = "outgoing"
		q.Procedure = "ИзменитьСтроку"
		callbacks := f.read(t, s, Links, q)
		if !strings.Contains(serial(callbacks), "callback") || strings.Contains(serial(callbacks), "СЕКРЕТ") != full {
			t.Fatal(callbacks)
		}
		q.Procedure = "Ответ"
		edges = f.read(t, s, Links, q)
		if edges["total"] != 1 || edges["items"].([]any)[0].(link).Resolution != "not_exported" {
			t.Fatal(edges)
		}
		q = lookup(2)
		q.Module = ids["declaration"]
		q.Procedure = "ОбработкаПроведения"
		q.Compact = true
		proc := f.read(t, s, GetProcedure, q)
		if proc["start_line"] != 2 || proc["end_line"] != 3 || !strings.HasPrefix(proc["text"].(string), "2 Процедура") || proc["next_cursor"] == "" {
			t.Fatal(proc)
		}
		q.Cursor = proc["next_cursor"].(string)
		q.Limit = 40
		rest := f.read(t, s, GetProcedure, q)
		if rest["start_line"] != 4 || rest["end_line"] != 10 || rest["next_cursor"] != "" || strings.Contains(rest["text"].(string), "СЕКРЕТ") != full {
			t.Fatal(rest)
		}
		q.Compact = false
		if _, fault := s.Read(t.Context(), f.r, "pilot", f.r.info, GetProcedure, q); fault != domain.Changed {
			t.Fatal(fault)
		}
		q = lookup(0)
		q.Module = ids["declaration"]
		q.Start, q.Count = 1, 3
		fragment := f.read(t, s, GetModule, q)
		if fragment["next_line"] != 4 || fragment["items"].([]any)[0].(map[string]any)["text"] != "" {
			t.Fatal(fragment)
		}
	}
}

func TestAmbiguousBSLAndLimits(t *testing.T) {
	f := newFixture(t)
	f.write(t, moduleBSL, `Процедура Один()
КонецПроцедуры
Процедура Один()
КонецПроцедуры
`)
	s := f.enable(t, true)
	c := s.entries["pilot"].data
	q := lookup(10)
	q.Module = c.lookup("ОбщийМодуль."+common, "Модуль").ID
	q.Procedure = "Один"
	for _, name := range []string{GetProcedure, Links, Search, References} {
		q.Text = "один"
		if _, fault := c.read(t.Context(), f.r.info, name, q); fault != ambiguous {
			t.Fatal(name, fault)
		}
	}
	q.Declaration = 3
	if data := f.read(t, s, GetProcedure, q); data["start_line"] != 3 || data["end_line"] != 4 {
		t.Fatal(data)
	}
	q.Declaration = 2
	if _, fault := c.read(t.Context(), f.r.info, GetProcedure, q); fault != domain.Missing {
		t.Fatal(fault)
	}
	q = lookup(1)
	q.Module = "../Неоткрытый.bsl"
	if _, fault := c.read(t.Context(), f.r.info, GetModule, q); fault != domain.Missing {
		t.Fatal(fault)
	}
	for _, name := range Tools() {
		if _, fault := c.read(t.Context(), f.r.info, name, lookup(100)); fault == nil {
			t.Fatal(name)
		}
	}
	f = newFixture(t)
	line := strings.Repeat("<", 8500)
	f.write(t, moduleBSL, "Процедура Имя()\n"+line+"\n"+line+"\n"+strings.Repeat("x", sourcePageBytes+1)+"\nКонецПроцедуры")
	s = f.enable(t, true)
	c = s.entries["pilot"].data
	for _, compact := range []bool{true, false} {
		q = lookup(50)
		q.Module = c.lookup("ОбщийМодуль."+common, "Модуль").ID
		q.Procedure = "Имя"
		q.Compact = compact
		first := f.read(t, s, GetProcedure, q)
		if first["end_line"] != 2 {
			t.Fatal(first["end_line"])
		}
		q.Cursor = first["next_cursor"].(string)
		second := f.read(t, s, GetProcedure, q)
		if second["start_line"] != 3 || second["end_line"] != 3 {
			t.Fatal(second["start_line"], second["end_line"])
		}
		q.Cursor = second["next_cursor"].(string)
		if _, fault := c.read(t.Context(), f.r.info, GetProcedure, q); fault != domain.TooLarge {
			t.Fatal(fault)
		}
		q.Start, q.Count = 4, 1
		if _, fault := c.read(t.Context(), f.r.info, GetModule, q); fault != domain.TooLarge {
			t.Fatal(fault)
		}
	}
}

func TestBoundedScanAndExternalLookup(t *testing.T) {
	f := newFixture(t)
	f.write(t, moduleBSL, strings.Repeat("x\n", 10000))
	s := f.enable(t, true)
	c := s.entries["pilot"].data
	q := lookup(3)
	q.Module = c.lookup("ОбщийМодуль."+common, "Модуль").ID
	q.Text = "x"
	for n := 0; n < 40; n++ {
		d, fault := c.read(t.Context(), f.r.info, Search, q)
		if fault != nil || d["total"] != 10000 || len(d["items"].([]any)) != 3 || cap(d["items"].([]any)) != 3 ||
			d["items"].([]any)[0].(map[string]any)["line"] != n*3+1 {
			t.Fatal(n, fault)
		}
		q.Cursor = d["next_cursor"].(string)
	}
	q = lookup(3)
	q.Object = "ОбщийМодуль.ВнеНабора"
	present := f.read(t, s, Modules, q)
	q.Object = "ОбщийМодуль.Чужой"
	missing := f.read(t, s, Modules, q)
	if serial(present) != serial(missing) || present["total"] != 0 || present["coverage"] != "outside_scope" {
		t.Fatal(present, missing)
	}
	q.Object = receipt
	q.Kind = "declaration"
	q.Text = "Проведение"
	if f.read(t, s, Handlers, q)["total"] != 1 {
		t.Fatal("Russian event label")
	}
	q.Kind = "subscription"
	if f.read(t, s, Handlers, q)["total"] != 0 {
		t.Fatal("event filter")
	}
}
