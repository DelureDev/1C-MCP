package source

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"onec-mcp/internal/domain"
)

func TestGrantVersionRightsRevocationAndIsolation(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	s := f.enable(t, true)
	info := f.r.info
	bindings := []domain.Binding{{Base: domain.Base{ID: "pilot"}, Instance: info.Instance, User: info.User}}
	if s.ValidateBindings(bindings) != nil || s.ValidateBindings(nil) == nil || Open(nil) != nil {
		t.Fatal("bindings")
	}
	if Open([]string{f.path, f.path}).ValidateBindings(bindings) == nil {
		t.Fatal("ambiguous base")
	}
	for _, test := range []struct {
		state  string
		modify func(*fakeReader)
	}{
		{"denied", func(r *fakeReader) { r.info.Instance = "wrong" }},
		{"denied", func(r *fakeReader) { r.info.User = "wrong" }},
		{"denied", func(r *fakeReader) { r.info.Operations = nil }},
		{"denied", func(r *fakeReader) { r.denied = other }},
		{"denied", func(r *fakeReader) { r.spoof = true }},
		{"stale", func(r *fakeReader) { r.info.API = "other" }},
		{"stale", func(r *fakeReader) { r.info.Config = "other" }},
		{"stale", func(r *fakeReader) { r.info.Version = "2.0" }},
		{"stale", func(r *fakeReader) { r.info.CFE = "other" }},
		{"stale", func(r *fakeReader) { r.info.Revision = "other" }},
		{"stale", func(r *fakeReader) { r.info.Complete = true }},
		{"stale", func(r *fakeReader) { r.info.Extensions = nil }},
		{"stale", func(r *fakeReader) { r.info.Platform = "other" }},
	} {
		reader := f.r
		test.modify(&reader)
		if state, details := s.Status(ctx, reader, "pilot", reader.info); state != test.state || details != nil {
			t.Fatal(state, details)
		}
		for _, tool := range Tools() {
			if data, fault := s.Read(ctx, reader, "pilot", reader.info, tool, lookup(10)); data != nil || fault != domain.SourceUnavailable {
				t.Fatal(tool, fault)
			}
		}
	}
	if status, _ := s.Status(ctx, f.r, "ungranted", info); status != "absent" {
		t.Fatal(status)
	}
	if status, _ := s.Status(ctx, nil, "pilot", info); status != "denied" {
		t.Fatal(status)
	}
	c := s.entries["pilot"].data
	token := c.lookup(receipt, "МодульОбъекта").ID
	second := Open([]string{f.path})
	l := lookup(5)
	l.Module, l.Start, l.Count = token, 1, 1
	if _, fault := second.Read(ctx, f.r, "pilot", info, GetModule, l); fault != domain.Missing {
		t.Fatal("reused old module ID")
	}
	// Same size and modification time, different contents. Never serve a
	// previously authorised page against a now-stale dump.
	src := filepath.Join(f.dir, filepath.FromSlash(objectBSL))
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(src)
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, objectBSL, strings.Replace(string(b), "СЕКРЕТ", "НЕЧТОХ", 1))
	if err = os.Chtimes(src, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	for _, set := range []*Set{s, Open([]string{f.path})} {
		if status, _ := set.Status(ctx, f.r, "pilot", info); status != "stale" {
			t.Fatal(status)
		}
		if _, fault := set.Read(ctx, f.r, "pilot", info, GetModule, l); fault != domain.SourceUnavailable {
			t.Fatal(fault)
		}
	}
	f.write(t, objectBSL, string(b))
	if _, fault := s.Read(ctx, f.r, "pilot", info, GetModule, l); fault != nil {
		t.Fatal(fault)
	}
	// The local grant itself must still exist, byte for byte.
	raw, err := os.ReadFile(f.path)
	if err != nil || strings.Contains(string(raw), "СЕКРЕТ") || strings.Contains(string(raw), "ОбработкаПроведения") {
		t.Fatal("grant contains source")
	}
	if err = os.WriteFile(f.path, append(raw, ' '), 0600); err != nil {
		t.Fatal(err)
	}
	if status, _ := s.Status(ctx, f.r, "pilot", info); status != "stale" {
		t.Fatal(status)
	}
	if err = os.Remove(f.path); err != nil {
		t.Fatal(err)
	}
	if _, fault := s.Read(ctx, f.r, "pilot", info, GetModule, l); fault != domain.SourceUnavailable {
		t.Fatal(fault)
	}
	if status, _ := Open([]string{f.path}).Status(ctx, f.r, "pilot", info); status != "failed" {
		t.Fatal(status)
	}
}

func TestRefuseInvalidSelectionOrDump(t *testing.T) {
	f := newFixture(t)
	fail := func(x fixture, sel Selection) {
		t.Helper()
		if err := Prepare(t.Context(), x.r, sel, io.Discard); err == nil {
			t.Fatal("unexpected success", sel)
		}
		if _, e := os.Stat(x.path); !os.IsNotExist(e) {
			t.Fatal("grant written on failure")
		}
	}
	for _, modify := range []func(*Selection){
		func(s *Selection) { s.Root = "." },
		func(s *Selection) { s.Out = "relative.json" },
		func(s *Selection) { s.Out = f.path + ".bsl" },
		func(s *Selection) { s.Base = "another" },
		func(s *Selection) { s.Objects = nil },
		func(s *Selection) { s.Objects = []string{"ОбщийМодуль.Снабжение"} },
		func(s *Selection) { s.Objects = []string{"Документ.*"} },
		func(s *Selection) { s.Objects = []string{"Документ.путь/к"} },
		func(s *Selection) { s.Objects = []string{receipt, receipt} },
		func(s *Selection) { s.Common = []string{common, common} },
		func(s *Selection) { s.Common = []string{"../xxx"} },
		func(s *Selection) { s.Common = []string{"Чужой"} },
	} {
		sel := f.selection(false)
		modify(&sel)
		fail(f, sel)
	}
	denied := f
	denied.r.denied = other
	fail(denied, denied.selection(false))
	denied = f
	denied.r.info.Version = "2.0"
	fail(denied, denied.selection(false))
	for _, broken := range []struct{ path, value string }{
		{"Configuration.xml", "<invalid"},
		{"ConfigDumpInfo.xml", `<ConfigDumpInfo format="Hierarchical"/>`},
		{"EventSubscriptions/НовоеЗаполнение.xml", "<doc/>"},
		{"Documents/Поставка.xml", "<MetaDataObject/>"},
		{objectBSL, "\xff\x00"},
		{"Documents/Заявка/Ext/ObjectModule.bsl", "Процедура Новая()"},
		{"Documents/Поставка/Forms/Ввод/Ext/Form.xml", "<!DOCTYPE FORM><Form/>"},
	} {
		bad := newFixture(t)
		bad.write(t, broken.path, broken.value)
		fail(bad, bad.selection(false))
	}
	f.enable(t, false)
	if Prepare(t.Context(), f.r, f.selection(true), io.Discard) == nil {
		t.Fatal("silently upgraded grant")
	}
	raw, err := os.ReadFile(f.path)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(raw) {
		t.Fatal("JSON")
	}
	for _, value := range []string{`{"base_id":"pilot",` + string(raw[1:]), `{"other":true,` + string(raw[1:]),
		strings.Replace(string(raw), `"include_text": false`, `"include_text": true`, 1), string(raw) + "{}"} {
		if err = os.WriteFile(f.path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if state, _ := Open([]string{f.path}).Status(t.Context(), f.r, "pilot", f.r.info); state != "failed" && state != "stale" {
			t.Fatal(state)
		}
	}
}

func TestNewAndLinkedFilesRejected(t *testing.T) {
	f := newFixture(t)
	s := f.enable(t, false)
	f.write(t, "Documents/Поставка/Ext/ManagerModule.bsl", "")
	if state, _ := s.Status(t.Context(), f.r, "pilot", f.r.info); state != "stale" {
		t.Fatal(state)
	}
	target := filepath.Join(t.TempDir(), "elsewhere.bsl")
	if e := os.WriteFile(target, []byte("Процедура НеОдобрено()"), 0600); e != nil {
		t.Fatal(e)
	}
	f = newFixture(t)
	bsl := filepath.Join(f.dir, filepath.FromSlash(objectBSL))
	if e := os.Remove(bsl); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(target, bsl); e != nil {
		t.Skip("No OS privilege for symlink")
	}
	if e := Prepare(t.Context(), f.r, f.selection(true), io.Discard); e == nil {
		t.Fatal("symbolic link followed")
	}
	if e := Inspect(t.Context(), f.dir, "", io.Discard); e == nil {
		t.Fatal("inventory followed symbolic link")
	}
}

func TestConcurrentReadAndCursorScope(t *testing.T) {
	f := newFixture(t)
	s := f.enable(t, false)
	req := lookup(1)
	first := f.read(t, s, Modules, req)
	req.Cursor = first["next_cursor"].(string)
	req.Object = receipt
	if _, fault := s.Read(t.Context(), f.r, "pilot", f.r.info, Modules, req); fault != domain.Changed {
		t.Fatal(fault)
	}
	req.Object = ""
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, fault := s.Read(ctx, f.r, "pilot", f.r.info, Modules, req); fault != domain.SourceUnavailable {
		t.Fatal(fault)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, fault := s.Read(t.Context(), f.r, "pilot", f.r.info, Modules, req)
			if fault != nil || got["next_cursor"] == "" || serial(got["items"]) == serial(first["items"]) {
				t.Errorf("cursor %v", fault)
			}
		})
	}
	wg.Wait()
}

func TestLazyIndexLoadsOnceAfterLiveAuthorization(t *testing.T) {
	f := newFixture(t)
	info := f.r.info
	if err := Prepare(t.Context(), f.r, f.selection(true), io.Discard); err != nil {
		t.Fatal(err)
	}
	s := Open([]string{f.path})
	e := s.entries["pilot"]
	if e == nil || e.data != nil || s.bytes != 0 {
		t.Fatal("eagerly loaded source")
	}
	denied := f.r
	denied.denied = receipt
	if state, _ := s.Status(t.Context(), denied, "pilot", info); state != "denied" || e.data != nil {
		t.Fatal("opened before authorization")
	}
	changed := f.r
	changed.info.Revision = "new"
	if state, _ := s.Status(t.Context(), changed, "pilot", changed.info); state != "stale" || e.data != nil {
		t.Fatal("opened stale dump")
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			if state, _ := s.Status(t.Context(), f.r, "pilot", info); state != "ready" {
				t.Error(state)
			}
		})
	}
	close(start)
	wg.Wait()
	if e.data == nil || s.bytes == 0 || s.bytes != e.data.size {
		t.Fatal("more than one index")
	}
}

func TestRefuseMismatchedOwnerProperty(t *testing.T) {
	f := newFixture(t)
	path := "ConfigDumpInfo.xml"
	raw, err := os.ReadFile(filepath.Join(f.dir, path))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"Document.Заявка.0", "Document.Поставка.X", "Document.Поставка.0.5", "Document.Поставка"} {
		f.write(t, path, strings.Replace(string(raw), `id="Document.Поставка.0"`, `id="`+bad+`"`, 1))
		if err := Prepare(t.Context(), f.r, f.selection(false), io.Discard); err == nil {
			t.Fatal("wrong owner", bad)
		}
	}
}

func TestNoRawXMLInSettingsOrExtraManifestRoot(t *testing.T) {
	for _, path := range []string{"Documents/Поставка.xml", "ConfigDumpInfo.xml"} {
		f := newFixture(t)
		raw, err := os.ReadFile(filepath.Join(f.dir, path))
		if err != nil {
			t.Fatal(err)
		}
		edited := string(raw)
		if path == "ConfigDumpInfo.xml" {
			edited += `<ConfigDumpInfo format="Hierarchical"/>`
		} else {
			edited = strings.Replace(edited, "<Posting>Allow", "<Posting>СЕКРЕТ @", 1)
		}
		f.write(t, path, edited)
		if err := Prepare(t.Context(), f.r, f.selection(false), io.Discard); err == nil || strings.Contains(err.Error(), "СЕКРЕТ") {
			t.Fatal("unexpected manifest acceptance or disclosure", err)
		}
	}
}

func TestMultiBaseSourceIsolation(t *testing.T) {
	one := newFixture(t)
	two := newFixture(t)
	two.r.info.User = "user-two"
	two.r.info.Instance = "second-instance"
	two.write(t, moduleBSL, "Процедура Другая()\nКонецПроцедуры")
	a, b := one.enable(t, false), two.enable(t, false)
	q := lookup(1)
	mods := one.read(t, a, Modules, q)
	q.Cursor = mods["next_cursor"].(string)
	if _, fault := b.Read(t.Context(), two.r, "pilot", two.r.info, Modules, q); fault != domain.Changed {
		t.Fatal("different base cursor", fault)
	}
	first := a.entries["pilot"].data
	if first.lookup("документ.поставка", "модульобъекта") == nil {
		t.Fatal("case-insensitive lookup")
	}
	q = lookup(0)
	q.Module = first.lookup(receipt, "МодульОбъекта").ID
	q.Start, q.Count = 1, 1
	if _, fault := b.Read(t.Context(), two.r, "pilot", two.r.info, GetModule, q); fault != domain.Missing {
		t.Fatal("different grant module", fault)
	}
	if data, fault := a.Read(t.Context(), two.r, "pilot", two.r.info, GetModule, q); fault != domain.SourceUnavailable || data != nil {
		t.Fatal("different account", fault)
	}
}

func TestRejectModuleAdvertisedButMissingAtGrant(t *testing.T) {
	for _, path := range []string{objectBSL, moduleBSL, formBSL, "Documents/Поставка/Forms/Ввод/Ext/Form.xml", "Documents/Заявка/Ext/ObjectModule.bin", "Documents/Заявка/Ext/ManagerModule.bsl"} {
		f := newFixture(t)
		if err := os.Remove(filepath.Join(f.dir, filepath.FromSlash(path))); err != nil {
			t.Fatal(err)
		}
		if err := Prepare(t.Context(), f.r, f.selection(false), io.Discard); err == nil {
			t.Errorf("missing file %s was declared by ConfigDumpInfo", path)
		}
	}
}

func TestManagedFormWithoutCodeMayHaveNoLocalBindings(t *testing.T) {
	for _, state := range []string{"no_events", "binary", "wrong_root"} {
		f := newFixture(t)
		if err := os.Remove(filepath.Join(f.dir, filepath.FromSlash(formBSL))); err != nil {
			t.Fatal(err)
		}
		xml := "Documents/Поставка/Forms/Ввод/Ext/Form.xml"
		switch state {
		case "no_events":
			f.write(t, xml, "<Form><ChildItems/></Form>")
			f.enable(t, false)
		case "binary":
			f.write(t, strings.TrimSuffix(formBSL, ".bsl")+".bin", "not text")
			s := f.enable(t, false)
			q := lookup(10)
			q.Object, q.Kind = receipt, "form_event"
			events := f.read(t, s, Handlers, q)["items"].([]any)
			if len(events) != 1 || events[0].(handler).State != "binary_only" || events[0].(handler).ID != "" {
				t.Fatal(events)
			}
		case "wrong_root":
			f.write(t, xml, "<Unrelated/>")
			if Prepare(t.Context(), f.r, f.selection(true), io.Discard) == nil {
				t.Fatal("wrong root")
			}
		}
	}
}
