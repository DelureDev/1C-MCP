package source

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func editXML(t *testing.T, f fixture, path, before, after string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(path)))
	if err != nil || !strings.Contains(string(raw), before) {
		t.Fatal("bad fixture", path, err)
	}
	f.write(t, path, strings.Replace(string(raw), before, after, 1))
}

func newGroups(t *testing.T) fixture {
	t.Helper()
	f := newFixture(t)
	files := []struct{ tag, name, props string }{
		{"DefinedType", "Данные", `<Type><Type>cfg:DocumentObject.Заявка</Type><Type>cfg:CatalogObject.Поставка</Type></Type>`},
		{"DefinedType", "Группа", `<Type><TypeSet>cfg:DefinedType.Данные</TypeSet></Type>`},
		{"EventSubscription", "ПередОтражением", `<Source><TypeSet>cfg:DefinedType.Группа</TypeSet></Source>
<Event>Posting</Event>
<Handler>CommonModule.Снабжение.ЗаполнитьСклад</Handler>`},
		{"EventSubscription", "ДляДокументов", `<Source><TypeSet>cfg:DocumentObject</TypeSet><Type>cfg:DocumentObject.Поставка</Type></Source>
<Event>FillCheckProcessing</Event>
<Handler>CommonModule.ВнеНабора.Проверка</Handler>`},
		{"FunctionalOption", "ИспользоватьЗаявки", `<Location>Constant.СЕКРЕТ</Location>
<Content>
<Object>Document.Заявка</Object>
<Object>Document.Поставка.TabularSection.Товары.Attribute.Количество</Object>
<Object>Document.Другая.Attribute.СЕКРЕТ</Object>
<Object>Document.Поставка.Attribute.сырые данные</Object>
</Content>`},
	}
	const cfgEnd = "</ChildObjects>"
	const manifestEnd = "</ConfigVersions>"
	for _, v := range files {
		key := v.tag + "." + v.name
		editXML(t, f, "Configuration.xml", cfgEnd, "<"+v.tag+">"+v.name+"</"+v.tag+">"+cfgEnd)
		editXML(t, f, "ConfigDumpInfo.xml", manifestEnd, `<Metadata name="`+key+`" id="`+key+`" configVersion="2"/>`+manifestEnd)
		f.write(t, v.tag+"s/"+v.name+".xml", `<MetaDataObject><`+v.tag+` uuid="`+key+`"><Properties><Name>`+v.name+"</Name>"+v.props+"</Properties></"+v.tag+"></MetaDataObject>")
	}
	return f
}

func TestFamilySubscriptionDefinedGroupsAndOptions(t *testing.T) {
	f := newGroups(t)
	s := f.enable(t, false)
	for _, obj := range []string{receipt, other} {
		q := lookup(50)
		q.Object = obj
		q.Kind = "subscription"
		handlers := f.read(t, s, Handlers, q)
		if handlers["total"] != 2 {
			t.Fatal(handlers)
		}
		states := map[string]handler{}
		for _, raw := range handlers["items"].([]any) {
			h := raw.(handler)
			states[h.Subscription] = h
		}
		family := states["ДляДокументов"]
		if family.Event != "FillCheckProcessing" || family.State != "outside_scope" || family.BindingLine != 3 {
			t.Fatal(family)
		}
		if obj == other {
			group := states["ПередОтражением"]
			if family.SourceSet != "DocumentObject" || group.SourceSet != "DefinedType.Группа" || group.State != "candidate" || group.Line != 1 || group.BindingLine != 3 {
				t.Fatal(states)
			}
		} else if family.SourceSet != "" || states["НовоеЗаполнение"].Name != "ЗаполнитьСклад" {
			t.Fatal(states)
		}
		q.Kind = "functional_option"
		data := f.read(t, s, References, q)
		if data["total"] != 1 || strings.Contains(serial(data), "СЕКРЕТ") || strings.Contains(serial(data), "сырые данные") {
			t.Fatal(data)
		}
		r := data["items"].([]any)[0].(reference)
		if r.Target != "ИспользоватьЗаявки" || r.Module != "ФункциональнаяОпция.ИспользоватьЗаявки" || r.Value != "" {
			t.Fatal(r)
		}
		if obj == receipt && (r.Member != "Товары.Количество" || r.Line != 4) || obj == other && (r.Member != "" || r.Line != 3) {
			t.Fatal(r)
		}
	}
	editXML(t, f, "DefinedTypes/Данные.xml", "DocumentObject.Заявка", "DocumentObject.Поставка")
	if state, _ := s.Status(t.Context(), f.r, "pilot", f.r.info); state != "stale" {
		t.Fatal(state)
	}
}

func TestRejectCircularOrMissingBinding(t *testing.T) {
	for _, target := range []string{"DefinedType.Группа", "DefinedType.Пропуск", "DefinedType../bad"} {
		f := newGroups(t)
		editXML(t, f, "DefinedTypes/Данные.xml", "DocumentObject.Заявка", target)
		if err := Prepare(t.Context(), f.r, f.selection(true), io.Discard); err == nil {
			t.Fatal("accepted", target)
		}
	}
	f := newGroups(t)
	s := f.enable(t, true)
	editXML(t, f, "FunctionalOptions/ИспользоватьЗаявки.xml", "Document.Заявка", "Document.Поставка")
	if state, _ := s.Status(t.Context(), f.r, "pilot", f.r.info); state != "stale" {
		t.Fatal(state)
	}
}

func TestNoImplicitObjectPostingOnManager(t *testing.T) {
	f := newFixture(t)
	f.write(t, "Documents/Заявка/Ext/ManagerModule.bsl", `Процедура ОбработкаПроведения()
КонецПроцедуры
Процедура ОбработкаПолученияПредставления()
КонецПроцедуры
Процедура ОбработкаПолученияПолейПредставления()
КонецПроцедуры
Процедура ПриЗаписи()
КонецПроцедуры`)
	s := f.enable(t, true)
	q := lookup(50)
	q.Object = other
	q.Kind = "declaration"
	h := f.read(t, s, Handlers, q)
	if h["total"] != 2 || strings.Contains(serial(h), "Posting") || !strings.Contains(serial(h), "PresentationGetProcessing") || !strings.Contains(serial(h), "PresentationFieldsGetProcessing") {
		t.Fatal(h)
	}
}
