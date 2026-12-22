package source

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"onec-mcp/internal/domain"
)

const (
	receipt   = "Документ.Поставка"
	other     = "Документ.Заявка"
	common    = "Снабжение"
	objectBSL = "Documents/Поставка/Ext/ObjectModule.bsl"
	formBSL   = "Documents/Поставка/Forms/Ввод/Ext/Form/Module.bsl"
	moduleBSL = "CommonModules/Снабжение/Ext/Module.bsl"
)

type fakeReader struct {
	info   domain.Info
	fault  *domain.Fault
	denied string
	spoof  bool
}

func (r fakeReader) Info(ctx context.Context, base, id string) (domain.Info, *domain.Fault) {
	if base != "pilot" || id == "" {
		return domain.Info{}, domain.Unavailable
	}
	return r.info, r.fault
}
func (r fakeReader) Read(ctx context.Context, base, id string, i domain.Info, route domain.Route, args map[string]any) (map[string]any, *domain.Fault) {
	obj, _ := args["object"].(string)
	if base != "pilot" || id == "" || i.Context() != r.info.Context() || route != domain.Describe || args["cursor"] != "" || args["limit"] != 1 ||
		obj == r.denied || !slices.Contains([]string{receipt, other}, obj) {
		return nil, domain.Denied
	}
	if r.spoof {
		obj = "Документ.Чужой"
	}
	return map[string]any{"item": map[string]any{"object": obj}}, nil
}

type fixture struct {
	r         fakeReader
	dir, path string
}

func (f fixture) write(t *testing.T, name, text string) {
	t.Helper()
	dst := filepath.Join(f.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func (f fixture) selection(full bool) Selection {
	return Selection{Root: f.dir, Out: f.path, Base: "pilot", Objects: []string{receipt, other}, Common: []string{common}, IncludeText: full}
}
func (f fixture) enable(t *testing.T, full bool) *Set {
	t.Helper()
	var buf bytes.Buffer
	if err := Prepare(t.Context(), f.r, f.selection(full), &buf); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"СЕКРЕТ", f.dir, f.r.info.User, f.r.info.Instance, "ОбработкаПроведения"} {
		if strings.Contains(buf.String(), v) {
			t.Fatal("sensitive CLI output")
		}
	}
	set := Open([]string{f.path})
	if s, _ := set.Status(t.Context(), f.r, "pilot", f.r.info); s != "ready" {
		t.Fatalf("status %q", s)
	}
	return set
}
func newFixture(t *testing.T) fixture {
	t.Helper()
	dir := t.TempDir()
	f := fixture{dir: filepath.Join(dir, "dump"), path: filepath.Join(dir, "grant.json"), r: fakeReader{info: domain.Info{
		Database: domain.Database{Config: "Демонстрация", Version: "1.2", API: "1.0", Revision: "schema-one", CFE: "0.11.0-pilot", Platform: "8.3.27",
			Extensions: []domain.Extension{{Name: "Связь", Version: "1.1"}}}, Instance: "test-instance", User: "test-user",
		Limits: domain.Limits{PageSize: 50}, Operations: []string{domain.Describe.Operation}}}}
	manifest := strings.Builder{}
	manifest.WriteString(`<ConfigDumpInfo format="Hierarchical"><ConfigVersions>`)
	metadata := func(path, tag, id, name, props, children string) {
		fmt.Fprintf(&manifest, `<Metadata name="%s" id="%s" configVersion="1"/>`, id, id)
		f.write(t, path+".xml", fmt.Sprintf(`<MetaDataObject xmlns="urn:md" xmlns:xr="urn:xr"><%s uuid="%s"><Properties><Name>%s</Name>%s</Properties><ChildObjects>%s</ChildObjects></%s></MetaDataObject>`, tag, id, name, props, children, tag))
	}
	metadata("Configuration", "Configuration", "Configuration.Демонстрация", "Демонстрация", "<Version>1.2</Version>",
		`<Document>Поставка</Document><Document>Заявка</Document><CommonModule>Снабжение</CommonModule><CommonModule>ВнеНабора</CommonModule><EventSubscription>НовоеЗаполнение</EventSubscription>`)
	metadata("Documents/Поставка", "Document", "Document.Поставка", "Поставка", `
<Posting>Allow</Posting>
<RegisterRecordsWritingOnPost>WriteSelected</RegisterRecordsWritingOnPost>
<RegisterRecords>
<xr:Item>AccumulationRegister.Запасы</xr:Item>
</RegisterRecords>`, `<Form>Ввод</Form>
<Attribute><Properties><Name>Склад</Name>
<FillChecking>ShowError</FillChecking></Properties></Attribute>
<TabularSection><Properties><Name>Товары</Name></Properties><ChildObjects>
<Attribute><Properties><Name>Количество</Name><FillChecking>ShowError</FillChecking></Properties></Attribute></ChildObjects></TabularSection>`)
	metadata("Documents/Заявка", "Document", "Document.Заявка", "Заявка", "<Posting>Deny</Posting>", "")
	metadata("Documents/Поставка/Forms/Ввод", "Form", "Document.Поставка.Form.Ввод", "Ввод", "", "")
	metadata("CommonModules/Снабжение", "CommonModule", "CommonModule.Снабжение", "Снабжение", "", "")
	metadata("EventSubscriptions/НовоеЗаполнение", "EventSubscription", "EventSubscription.НовоеЗаполнение", "НовоеЗаполнение", `<Source>
<xr:Type>cfg:DocumentObject.Поставка</xr:Type></Source><Event>Filling</Event>
<Handler>CommonModule.Снабжение.ЗаполнитьСклад</Handler>`, "")
	for _, pair := range [][2]string{{"Document.Поставка", "ObjectModule"}, {"Document.Заявка", "ObjectModule"}, {"Document.Заявка", "ManagerModule"}, {"Document.Поставка.Form.Ввод", "Form"}, {"CommonModule.Снабжение", "Module"}} {
		fmt.Fprintf(&manifest, `<Metadata name="%s.%s" id="%s.0" configVersion="2"/>`, pair[0], pair[1], pair[0])
	}
	f.write(t, "ConfigDumpInfo.xml", manifest.String()+"</ConfigVersions></ConfigDumpInfo>")
	f.write(t, objectBSL, "\ufeff"+strings.ReplaceAll(`
Процедура ОбработкаПроведения(Отказ, Режим)
    Проверить();
    Движения.Запасы.Записывать = Истина;
    ВнеНабора.Подготовить();
    Снабжение.ЗаполнитьСклад(ЭтотОбъект);
    Документы.Заявка.Распределить();
    Запрос.Текст = "ВЫБРАТЬ П.Ссылка
        |ИЗ Документ.Поставка КАК П"; // СЕКРЕТ
КонецПроцедуры
Процедура Проверить()
    Отказ = Ложь;
КонецПроцедуры
`, "\n", "\r\n"))
	f.write(t, "Documents/Заявка/Ext/ObjectModule.bin", "\x00СЕКРЕТ")
	f.write(t, "Documents/Заявка/Ext/ManagerModule.bsl", "Процедура Распределить() Экспорт\nКонецПроцедуры")
	f.write(t, formBSL, `&НаКлиенте
Процедура ИзменитьСтроку()
    Оповещение = Новый ОписаниеОповещения("Ответ", ЭтотОбъект);
    Иное = Новый ОписаниеОповещения("СЕКРЕТ", ЭтаФорма);
КонецПроцедуры
Процедура Ответ() Экспорт
    Снабжение.Внутри();
КонецПроцедуры`)
	f.write(t, "Documents/Поставка/Forms/Ввод/Ext/Form.xml", `<Form><ChildItems><InputField name="ТоварыКоличество"><Events>
<Event name="OnChange">ИзменитьСтроку</Event>
</Events></InputField></ChildItems></Form>`)
	f.write(t, moduleBSL, `Процедура ЗаполнитьСклад(Документ) Экспорт
    Внутри();
КонецПроцедуры
Процедура Внутри()
КонецПроцедуры
`)
	return f
}

func lookup(limit int) Lookup { return Lookup{Request: Request{Page: domain.Page{Limit: limit}}} }
func (f fixture) read(t *testing.T, set *Set, tool string, req Lookup) map[string]any {
	t.Helper()
	data, fault := set.Read(t.Context(), f.r, "pilot", f.r.info, tool, req)
	if fault != nil {
		t.Fatalf("%s: %s", tool, fault.Code)
	}
	return data
}

func TestInspectIsLocalOnly(t *testing.T) {
	f := newFixture(t)
	for _, obj := range []string{"", receipt} {
		var b bytes.Buffer
		if err := Inspect(t.Context(), f.dir, obj, &b); err != nil {
			t.Fatal(err)
		}
		raw := b.String()
		for _, marker := range []string{"СЕКРЕТ", f.dir, "Процедура", f.r.info.Instance, "ЗаполнитьСклад"} {
			if strings.Contains(raw, marker) {
				t.Fatal("leaky inventory")
			}
		}
		if obj == "" {
			if !strings.Contains(raw, `"bsl_files": 4`) || !strings.Contains(raw, `"document_object_binary_only": 1`) {
				t.Fatal(raw)
			}
		} else if !strings.Contains(raw, `"bsl_files": 2`) || !strings.Contains(raw, `"name": "Снабжение"`) || !strings.Contains(raw, `"call_sites": 2`) {
			t.Fatal(raw)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if Inspect(ctx, f.dir, "", io.Discard) == nil || Inspect(t.Context(), f.dir, "../bad", io.Discard) == nil {
		t.Fatal("invalid inspection")
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Fatal("inspection must not grant access")
	}
}
