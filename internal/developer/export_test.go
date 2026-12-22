package developer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testExport() tree {
	t := testSource("Старое")
	t["Configuration.xml"] = []byte(`<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" version="2.20"><Configuration uuid="ef042345-4322-4ba4-b531-09deb5308a2d"><Properties><Name>Контур</Name><Version>1.2.3</Version></Properties></Configuration></MetaDataObject>`)
	t[rootFile+".xml"] = []byte(`<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" version="2.20"><Form uuid="ef042345-4322-4ba4-b531-09deb5308a2e"><Properties><Name>Основная</Name></Properties></Form></MetaDataObject>`)
	return t
}

func dumpFiles(dir string, files tree) error {
	for name, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			return err
		}
	}
	return nil
}

func TestExportScopeAndConfiguration(t *testing.T) {
	dir := fixtureDir(t)
	c := config{Scopes: []string{example}, Configuration: "Контур", Version: "1.2.3"}
	files := testExport()
	files["Ext/ExternalConnectionModule.bsl"] = []byte("not shared")
	must(t, dumpFiles(dir, files))
	got, e := readExport(c, dir)
	if e != nil || len(got) != 4 || got["Ext/ExternalConnectionModule.bsl"] != nil {
		t.Fatalf("bad grant: %v", e)
	}
	c.Version = "1.2.4"
	if _, e := readExport(c, dir); e != versionMismatch {
		t.Fatal("wrong version accepted")
	}
	c.Version = "1.2.3"
	files[rootFile+".xml"] = []byte(strings.Replace(string(files[rootFile+".xml"]), "Основная", "Подмена", 1))
	must(t, dumpFiles(dir, files))
	if _, e := readExport(c, dir); e != malformed {
		t.Fatal("name mismatch accepted")
	}
}

// Operator-provided Designer output is read only. Never include a real dump
// or proprietary module text in the repository or the test output.
func TestSelectedUTDump(t *testing.T) {
	dir := os.Getenv("ONECMCP_TEST_DEV_UT_DUMP")
	if dir == "" {
		t.Skip("requires a local UT 11.5.27.125 selection")
	}
	c := config{Configuration: "УправлениеТорговлей", Version: "11.5.27.125"}
	for _, name := range []string{"ЗаказПоставщику", "ПриобретениеТоваровУслуг", "ВозвратТоваровПоставщику"} {
		id := "Документ." + name + ".Форма.ФормаДокумента"
		c.Scopes = append(c.Scopes, id)
	}
	got, f := readExport(c, dir)
	if f != nil {
		t.Fatal(f)
	}
	if len(got) != 10 {
		t.Fatal("wrong number of files")
	}
	for _, id := range c.Scopes {
		m, e := analyze(id, got)
		if e != nil || len(m.Events) < 1 || len(m.Symbols) < 1 {
			t.Fatalf("cannot inspect %s: %v", id, e)
		}
		missing := 0
		for _, ev := range m.Events {
			if !ev.Bound {
				missing++
			}
		}
		t.Logf("%s: %d symbols, %d events, %d unbound", id, len(m.Symbols), len(m.Events), missing)
	}
}
