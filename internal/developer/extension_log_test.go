package developer

import (
	"strings"
	"testing"
)

func TestNewDataObjectRequiresApprovedNativeReceipt(t *testing.T) {
	p, f := sourcePackage("cfe", updateSources())
	if f != nil {
		t.Fatal(f)
	}
	d := driver{authorized: true, c: config{AllowExtensions: true}, pkg: p, existing: sourceTree(extensionFiles())}
	const created = "Новый объект: Справочник.ApprovalItems"
	const tables = "\nСоздана таблица: DataHistoryVersionsExt\nСоздана таблица: DataHistoryLatestVerExt\nСоздана таблица: DataHistoryMetadataExt\nСоздана таблица: DataHistorySettingsExt"
	const changed = "\nОбъект изменен: РегистрСведений.Сведения"
	const registration = "\nРегистрация изменена: РегистрСведений.Сведения"
	valid := created + tables + changed + registration
	for _, log := range []string{"", changed, created, valid, strings.ReplaceAll(valid, "\n", "\r\n")} {
		if !d.extensionApplyLog(log) {
			t.Fatalf("valid %q", log)
		}
	}
	for _, log := range []string{created + "Other", created + ".other", created + "\n" + created, tables, created + registration, valid + registration, valid + "Other", valid + "\nУдалена таблица: Other", created + "\nСоздана таблица: Other", created + "\nСоздана таблица: DataHistoryLatestVerExt", valid + tables, valid + "\nПредупреждение", strings.Replace(valid, "Справочник.", "Документ.", 1)} {
		if d.extensionApplyLog(log) {
			t.Fatalf("invalid %q", log)
		}
	}
	d.authorized = false
	if d.extensionApplyLog(created) {
		t.Fatal("no approval")
	}
	d.authorized = true
	const name = "Catalogs/ApprovalItems.xml"
	d.existing[name] = p.Files[name]
	if d.extensionApplyLog(created) {
		t.Fatal("preexisting object")
	}
	delete(d.existing, name)
	p.Files[name] = []byte(strings.Replace(string(p.Files[name]), "<Properties>", "<Properties><ObjectBelonging>Adopted</ObjectBelonging>", 1))
	if d.extensionApplyLog(created) {
		t.Fatal("adopted object")
	}
}
