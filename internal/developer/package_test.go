package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"onec-mcp/internal/domain"
)

const sampleProcessor = `<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" version="2.20"><ExternalDataProcessor uuid="878342fa-03cf-40b0-bab4-91c12dc58bf5"><Properties><Name>Демо</Name><DefaultForm>ExternalDataProcessor.Демо.Form.Основная</DefaultForm></Properties><ChildObjects><Form>Основная</Form></ChildObjects></ExternalDataProcessor></MetaDataObject>`

func processorFiles() []SourceFile {
	return []SourceFile{
		{Path: "Демо.xml", Text: sampleProcessor},
		{Path: "Демо/Ext/ObjectModule.bsl", Text: "Функция Посчитать() Экспорт\n Возврат 7;\nКонецФункции"},
		{Path: "Демо/Forms/Основная.xml", Text: `<MetaDataObject><Form><Properties><Name>Основная</Name></Properties></Form></MetaDataObject>`},
		{Path: "Демо/Forms/Основная/Ext/Form.xml", Text: `<Form><Events><Event name="OnOpen">ПриОткрытии</Event></Events></Form>`},
		{Path: "Демо/Forms/Основная/Ext/Form/Module.bsl", Text: "Процедура ПриОткрытии(Отказ)\nКонецПроцедуры"},
	}
}
func TestProjectFilesConfinedAndRoundTrip(t *testing.T) {
	src := processorFiles()
	pkg, f := sourcePackage("epf", src)
	if f != nil || pkg.Name != "Демо" {
		t.Fatal(pkg.Name, f)
	}
	if _, f = sourcePackage("erf", src); f == nil {
		t.Fatal("mismatched type")
	}
	for _, path := range []string{"Демо/../file.xml", "./Демо.xml", `D:\tools\a.xml`, `Демо\Ext\Module.bsl`, "/bad.xml", "Демо//test.xml", "Демо/t.xml:stream", "Демо/../developer.json", "Демо/CON.bsl", "Демо/Bin.exe", "Демо/Ext/test.xml.", "Демо/Ext/TEST .xml", "foreign/Ext/Module.bsl", "ДЕМО.XML", "Демо.xml"} {
		extra := append(slices.Clone(src), SourceFile{Path: path, Text: "<x/>"})
		if _, f = sourcePackage("epf", extra); f == nil {
			t.Fatalf("accepted extra path %q", path)
		}
	}
	for _, bad := range []string{`<a/>`, "<!DOCTYPE x>" + sampleProcessor, strings.Replace(sampleProcessor, "<Name>Демо", "<Name>Иное", 1), sampleProcessor + "<x/>"} {
		invalidSrc := processorFiles()
		invalidSrc[0].Text = bad
		if _, f := sourcePackage("epf", invalidSrc); f == nil {
			t.Fatal("unsafe or malformed object")
		}
	}
	for _, i := range []int{0, 1, 3, 4} {
		other := processorFiles()
		if i == 0 {
			other[i].Text = strings.Replace(other[i].Text, ".Основная", ".Прочее", 1)
		} else if i == 3 {
			other[i].Text = strings.Replace(other[i].Text, "ПриОткрытии", "НеТо", 1)
		} else {
			other[i].Text += "\n// changed"
		}
		if comparePackage(pkg, sourceTree(other)) == nil {
			t.Fatalf("missed change %d", i)
		}
	}
	if f = comparePackage(pkg, sourceTree(src)); f != nil {
		t.Fatal(f)
	}
}

func TestCanonicalReexportKeepsQualifiedValuesAndText(t *testing.T) {
	const src = `<A xmlns:cfg="urn:original" other="value"><Type>cfg:Document</Type><Caption> </Caption><B xml:space="preserve"><C/>
</B></A>`
	pkg := projectTree{Files: tree{"X.xml": []byte(src)}}
	for _, change := range [][2]string{{"urn:original", "urn:changed"}, {"<Caption> </Caption>", "<Caption/>"}, {"<C/>\n", "<C/>"}, {"cfg:Document", "cfg:Different"}, {`other="value"`, `other="VALUE"`}, {"<Caption> </Caption>", "<Caption>  </Caption>"}} {
		altered := strings.Replace(src, change[0], change[1], 1)
		if comparePackage(pkg, tree{"X.xml": []byte(altered)}) == nil {
			t.Errorf("accepted changed %s", change[0])
		}
	}
	formatted := "\ufeff" + strings.NewReplacer(`xmlns:cfg="urn:original" other="value"`, `other="value" xmlns:cfg="urn:original"`, "<Type>", "\r\n\t<Type>", "<C/>\n", "<C></C>\r\n").Replace(src)
	if comparePackage(pkg, tree{"X.xml": []byte(formatted)}) != nil {
		t.Error("formatting rejected")
	}
}

func packageEngine(t *testing.T, run executor, set func(*Options)) *Engine {
	t.Helper()
	opt := testTemplate(t)
	opt.AllowBuild = true
	if set != nil {
		set(&opt)
	}
	must(t, writeRecord(opt.Source, testExport()))
	return reopen(t, createTestProfile(t, opt), run)
}

func TestExternalLogRequiresCorrectFilesDirectionAndCompletion(t *testing.T) {
	d := driver{root: fixtureDir(t), pkg: projectTree{Name: "Демо", Root: "Демо.xml", Kind: "epf"}}
	artifact := artifactFile(d.root, "epf")
	for _, kind := range []string{"external-pack", "external-unpack"} {
		ok := packLog(filepath.Join(d.root, "input", "Демо.xml"), artifact)
		if kind == "external-unpack" {
			ok = unpackLog(filepath.Join(d.root, "round", "Демо.xml"), artifact)
		}
		status, _, bad := d.packageOutcome(Step{Kind: kind}, ok)
		if bad != nil || status.Status != "passed" {
			t.Fatal(kind, bad)
		}
		for _, log := range []string{"", ok + "\nwarning", strings.ReplaceAll(ok, artifact, artifact+".old"), strings.Replace(ok, "завершена", "прервана", 1), strings.Replace(ok, "250", "unknown", 1)} {
			if _, _, f := d.packageOutcome(Step{Kind: kind}, log); f == nil {
				t.Fatal("unsafe packing receipt")
			}
		}
	}
}
func packLog(src, dest string) string {
	return "Загрузка внешней обработки или отчета из XML.\r\nКорневой файл выгрузки: " + src + "\r\nЦелевой каталог или файл: " + dest + "\r\n\r\nЗагрузка завершена. Суммарное время выполнения операции: 250 миллисекунд."
}
func unpackLog(dest, src string) string {
	return "Выгрузка внешней обработки или отчета в XML.\r\nВходной бинарный файл: " + src + "\r\nКаталог или корневой файл выгрузки: " + dest + "\r\nФормат: Иерархический\r\nВыгрузка завершена. Суммарное время выполнения операции: 250 миллисекунд."
}

func packDesigner(ctx context.Context, exe string, args []string, root string) (int, error) {
	if idx := slices.Index(args, "/LoadExternalDataProcessorOrReportFromFiles"); idx >= 0 {
		b, err := os.ReadFile(args[idx+1])
		if err != nil || !strings.Contains(string(b), "ExternalDataProcessor") {
			return 1, malformed
		}
		if err := os.WriteFile(args[idx+2], []byte("fixture EPF binary"), 0600); err != nil {
			return 1, err
		}
		return 0, response(args, "0", packLog(args[idx+1], args[idx+2]))
	}
	if idx := slices.Index(args, "/DumpExternalDataProcessorOrReportToFiles"); idx >= 0 {
		if _, err := os.Stat(args[idx+2]); err != nil {
			return 1, err
		}
		if err := dumpFiles(filepath.Dir(args[idx+1]), sourceTree(processorFiles())); err != nil {
			return 1, err
		}
		return 0, response(args, "0", unpackLog(args[idx+1], args[idx+2]))
	}
	return fileDesigner(ctx, exe, args, root)
}

func expectRequestFault(t *testing.T, e *Engine, name string, in Input, code string) {
	t.Helper()
	in.Target = e.c.Target
	if in.Request == "" && in.Job == "" {
		in.Request = domain.CallID()
	}
	v, f := e.Call(t.Context(), name, in)
	if f == nil {
		j := waitJob(t, e, v.(Status))
		f = j.Error
	}
	if f == nil || f.Code != code {
		t.Fatalf("%s expected %s got %v", name, code, f)
	}
}

func buildFixture(t *testing.T, e *Engine, s Status) Status {
	t.Helper()
	in := fromJob(s)
	in.Kind = "epf"
	in.Files = processorFiles()
	project := task(t, e, "dev_project", in)
	if project.Project == "" || !digestKey.MatchString(project.SourceSHA) || project.Revision != s.Revision {
		t.Fatalf("incomplete project %+v", project)
	}
	result := call[Page](t, e, "dev_result", Input{Job: project.Job, Result: "files"})
	if len(result.Files) != len(in.Files) {
		t.Fatal(result)
	}
	build := fromJob(s)
	build.Project = project.Project
	build.SourceSHA = project.SourceSHA
	b := task(t, e, "dev_build", build)
	if b.Artifact == "" || b.ArtifactSHA != digestOf("fixture EPF binary") || b.Kind != "epf" || b.Effect != "built" || b.Revision != s.Revision || b.Verdict != "passed" {
		t.Fatalf("bad package %+v", b)
	}
	return b
}

func TestProjectMCPFlowNoExecutionOnBuild(t *testing.T) {
	e := packageEngine(t, packDesigner, nil)
	s := task(t, e, "dev_snapshot", Input{})
	b := buildFixture(t, e, s)
	raw, _ := json.Marshal(b)
	if strings.Contains(string(raw), "Посчитать") || strings.Contains(string(raw), "Module.bsl") || strings.Contains(string(raw), "runtime_passed") {
		t.Fatal("unexpected code or runtime claim")
	}
	bad := fromJob(s)
	bad.Project = b.Project
	bad.SourceSHA = digestOf("stale")
	expectRequestFault(t, e, "dev_build", bad, "STALE_PLAN")
	old := testEngine(t, fileDesigner, false)
	if slices.Contains(old.Tools(), "dev_build") {
		t.Fatal("legacy privileges expanded")
	}
	expectRequestFault(t, old, "dev_build", bad, "DEV_DENIED")
	if _, err := os.Stat(image(e.workDir(b.Request))); !os.IsNotExist(err) {
		t.Fatal("left test database after packaging")
	}
}
