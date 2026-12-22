package developer

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

const example = "Документ.Тест.Форма.Основная"
const rootFile = "Documents/Тест/Forms/Основная"
const bslFile = rootFile + "/Ext/Form/Module.bsl"
const formFile = rootFile + "/Ext/Form.xml"
const entry = "Процедура Старое(Отказ)\r\n    Ответ = 2;\r\nКонецПроцедуры"
const xmlPrefix = "\ufeff" + `<?xml version="1.0" encoding="UTF-8"?><Form xmlns="http://v8.1c.ru/8.3/xcf/logform" xmlns:test="urn:other"><test:Keep value="x" /><!-- Нельзя потерять --><Events><Event name="OnOpen">`
const xmlSuffix = `</Event></Events><ChildItems><InputField name="Цена" id="1"><Events><Event name="OnChange">Второе</Event></Events></InputField></ChildItems></Form>`
const pre = "\ufeff// комментарий\r\n&НаКлиенте\r\n"
const post = "\r\n\r\nПроцедура Второе(Элемент)\r\n    Значение = \"// текст\";\r\nКонецПроцедуры\r\n"

func testSource(handler string) tree {
	return tree{bslFile: []byte(pre + entry + post), formFile: []byte(xmlPrefix + handler + xmlSuffix)}
}
func digestOf(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

func TestEditPreservesBytesAndFixesBinding(t *testing.T) {
	files := testSource("Нет")
	m, err := analyze(example, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Events) != 2 || m.Events[0].Name != "OnOpen" || m.Events[1].Control != "Цена" || m.Events[0].Handler != "Нет" || m.Events[0].Bound || !m.Events[1].Bound {
		t.Fatalf("bindings: %+v", m.Events)
	}
	if len(m.Symbols) != 2 || m.Symbols[0].Start != 3 || m.Symbols[0].End != 5 || m.Symbols[0].SHA != digestOf(entry) {
		t.Fatalf("symbols: %+v", m.Symbols)
	}
	text := "Процедура ПриОткрытии(Отказ)\n    Ответ = 3;\nКонецПроцедуры"
	edits := []Edit{
		{Kind: "set_event", Module: example, EventID: m.Events[0].ID, ExpectedHandler: "Нет", Handler: "ПриОткрытии"},
		{Kind: "replace_procedure", Module: example, Procedure: "Старое", SHA: digestOf(entry), NewText: text},
	}
	got, diff, e := prepare([]string{example}, files, edits)
	if e != nil {
		t.Fatal(e)
	}
	if string(got[formFile]) != xmlPrefix+"ПриОткрытии"+xmlSuffix || string(got[bslFile]) != pre+strings.ReplaceAll(text, "\n", "\r\n")+post {
		t.Fatal("unrelated BSL or XML changed")
	}
	if !bytes.Equal(files[formFile], []byte(xmlPrefix+"Нет"+xmlSuffix)) || !bytes.Equal(files[bslFile], []byte(pre+entry+post)) {
		t.Fatal("preview mutated input")
	}
	if len(diff) != 2 || diff[0].Before != "Нет" || diff[0].After != "ПриОткрытии" || !strings.Contains(diff[1].Before, "Ответ = 2;") || !strings.Contains(diff[1].After, "Ответ = 3;") {
		t.Fatalf("incomplete preview: %+v", diff)
	}
}

func TestEditRejectsWrongScopeStaleHashOrBrokenHandler(t *testing.T) {
	files := testSource("Старое")
	m, err := analyze(example, files)
	if err != nil {
		t.Fatal(err)
	}
	replace := Edit{Kind: "replace_procedure", Module: example, Procedure: "Старое", SHA: digestOf(entry), NewText: strings.Replace(entry, "= 2", "= 4", 1)}
	event := Edit{Kind: "set_event", Module: example, EventID: m.Events[0].ID, ExpectedHandler: "Старое", Handler: "Второе"}
	cases := []struct {
		name  string
		ed    Edit
		field func(*Edit)
		want  string
	}{
		{"stale", replace, func(e *Edit) { e.SHA = digestOf("different") }, "STALE_PLAN"},
		{"other", replace, func(e *Edit) { e.Module = "Документ.Чужой.МодульОбъекта" }, "DEV_DENIED"},
		{"path", event, func(e *Edit) { e.Module = "../Тест" }, "DEV_DENIED"},
		{"absent handler", event, func(e *Edit) { e.Handler = "НеОпределено" }, "HANDLER_MISSING"},
		{"stale event", event, func(e *Edit) { e.ExpectedHandler = "НеТак" }, "STALE_PLAN"},
		{"forged", event, func(e *Edit) { e.EventID = "ev_aaaaaaaaaaaaaaaaaaaaaaaa" }, "STALE_PLAN"},
		{"xml", event, func(e *Edit) { e.Handler = "<Other/>" }, "INVALID_REQUEST"},
		{"wrong type", replace, func(e *Edit) { e.NewText = "Функция Старое()\nКонецФункции" }, "UNSAFE_EDIT"},
		{"partial", replace, func(e *Edit) { e.NewText = "Процедура Старое()" }, "UNSAFE_EDIT"},
		{"outside", replace, func(e *Edit) { e.NewText = entry + "\nX = 1;" }, "UNSAFE_EDIT"},
		{"trailing", replace, func(e *Edit) { e.NewText = entry + "; X=1;" }, "UNSAFE_EDIT"},
		{"second", replace, func(e *Edit) { e.NewText = entry + "\nПроцедура Другая()\nКонецПроцедуры" }, "UNSAFE_EDIT"},
		{"duplicate", replace, func(e *Edit) { e.NewText = strings.Replace(entry, "Старое", "Второе", 1) }, "UNSAFE_EDIT"},
		{"orphan", replace, func(e *Edit) { e.NewText = strings.Replace(entry, "Старое", "Другое", 1) }, "HANDLER_MISSING"},
		{"mix", replace, func(e *Edit) { e.EventID = "secondary" }, "INVALID_REQUEST"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := tc.ed
			tc.field(&e)
			if _, _, f := prepare([]string{example}, files, []Edit{e}); f == nil || f.Code != tc.want {
				t.Fatalf("want %s, have %v", tc.want, f)
			}
		})
	}
	for _, edits := range [][]Edit{{replace, replace}, {event, event}, nil} {
		if _, _, f := prepare([]string{example}, files, edits); f == nil {
			t.Fatal("accepted conflicting changes")
		}
	}
}

func TestRejectAmbiguousFormAndDuplicateIDs(t *testing.T) {
	for _, s := range []string{
		xmlPrefix + "<b>X</b>" + xmlSuffix, xmlPrefix + "X" + xmlSuffix + "<Again/>",
		xmlPrefix + "Y</Event><Event name=\"OnOpen\">X" + xmlSuffix,
		strings.Replace(xmlPrefix, "<Form ", "<!DOCTYPE Node><Form ", 1) + "X" + xmlSuffix,
		xmlPrefix + "X</Event>", strings.Replace(xmlPrefix, "OnOpen", "OnOpen\" name=\"foo", 1) + "X" + xmlSuffix,
	} {
		fs := testSource("X")
		fs[formFile] = []byte(s)
		if _, e := analyze(example, fs); e == nil {
			t.Error("allowed ambiguous XML")
		}
	}
	x := []byte(`<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses"><Form uuid="ef042345-4322-4ba4-b531-09deb5308a2d"><Properties><Name>Основная</Name></Properties></Form></MetaDataObject>`)
	if e := uniqueMetadata(tree{"a.xml": x, "b.xml": x}); e == nil || e.Code != "DUPLICATE_UUID" {
		t.Fatalf("duplicate accepted: %v", e)
	}
	if e := uniqueMetadata(tree{"a.xml": x}); e != nil {
		t.Fatal(e)
	}
}

func TestScopePathsAreNotUserPaths(t *testing.T) {
	for _, bad := range []string{"", "Документ.X/../Z.Форма.Y", "Document.A.Form.B", "Документ.A.МодульОбъекта.b", "Справочник.CON.МодульОбъекта", "Документ.X.Форма.COM1", "Документ.X.Форма.X:stream", "Документ.A.Форма.X\n", "Документ.A.Форма.Два;"} {
		if _, ok := parseScope(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	cases := map[string][3]string{
		example: {"Document.Тест.Form.Основная", bslFile, formFile},
		"Обработка.Тест.МодульОбъекта":   {"DataProcessor.Тест", "DataProcessors/Тест/Ext/ObjectModule.bsl", ""},
		"ОбщийМодуль.Разное":             {"CommonModule.Разное", "CommonModules/Разное/Ext/Module.bsl", ""},
		"ОбщаяФорма.Новая":               {"CommonForm.Новая", "CommonForms/Новая/Ext/Form/Module.bsl", "CommonForms/Новая/Ext/Form.xml"},
		"Документ.Заказ.МодульМенеджера": {"Document.Заказ", "Documents/Заказ/Ext/ManagerModule.bsl", ""},
	}
	for raw, want := range cases {
		p, ok := parseScope(raw)
		if !ok || p.Export != want[0] || p.BSL != want[1] || p.XML != want[2] {
			t.Errorf("bad mapping %q: %+v", raw, p)
		}
	}
}
