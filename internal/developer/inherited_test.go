package developer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const inheritedLog = `Approval Документ.Тест.Форма.Основная.Форма Отсутствует обработчик:  Первая "Старое"
Approval Документ.Тест.Форма.Основная.Форма Отсутствует обработчик:  Другая "Второе"`

func inheritedSource() tree {
	src := testExport()
	commands := `<Commands><Command name="Первая" id="1"><Action>Старое</Action></Command><Command name="Другая" id="2"><Action>Второе</Action></Command></Commands>`
	src[formFile] = []byte(strings.Replace(string(src[formFile]), "</Form>", commands+"</Form>", 1))
	return src
}
func adopted() tree {
	return tree{
		rootFile + ".xml": []byte(`<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" version="2.20"><Form uuid="13248fda-2611-43e4-8edb-ee832b31735a"><Properties><Name>Основная</Name><ObjectBelonging>Adopted</ObjectBelonging><ExtendedConfigurationObject>ef042345-4322-4ba4-b531-09deb5308a2e</ExtendedConfigurationObject></Properties></Form></MetaDataObject>`),
		formFile:          []byte(`<Form xmlns="http://v8.1c.ru/8.3/xcf/logform" version="2.20"><ChildItems/><BaseForm version="2.20"/></Form>`),
	}
}
func TestNativeParentCommandDiagnosisOnlyForExactMatch(t *testing.T) {
	c := config{Scopes: []string{example}}
	src, pkg := inheritedSource(), projectTree{Name: "Approval", Kind: "cfe", Files: adopted()}
	match := verifiedCommands(c, src, pkg, inheritedLog)
	if len(match) != 2 || match[0].Module != example || match[0].Name != "Первая" || match[0].Handler != "Старое" || match[0].Line != 3 {
		t.Fatal(match)
	}
	for _, bad := range []string{"", inheritedLog + "\nwarning", strings.Split(inheritedLog, "\n")[0], inheritedLog + "\n" + inheritedLog,
		strings.Replace(inheritedLog, "Старое", "Отсутствует", 1), strings.Replace(inheritedLog, "Первая", "Другая", 1),
		strings.Replace(inheritedLog, "Approval", "Foreign", 1), strings.Replace(inheritedLog, "Тест", "Другой", 1)} {
		if len(verifiedCommands(c, src, pkg, bad)) != 0 {
			t.Fatal("unconfirmed handler was ignored", bad)
		}
	}
	for _, part := range []string{"module", "command", "reference", "scope", "without_proc", "no_base", "event"} {
		src := inheritedSource()
		p := projectTree{Name: "Approval", Kind: "cfe", Files: adopted()}
		scope := c
		switch part {
		case "module":
			p.Files[bslFile] = []byte("Процедура Другая() КонецПроцедуры")
		case "command":
			p.Files[formFile] = []byte(strings.Replace(string(p.Files[formFile]), "<ChildItems/>", "<Commands><Command name=\"Первая\"/></Commands>", 1))
		case "reference":
			p.Files[rootFile+".xml"] = []byte(strings.Replace(string(p.Files[rootFile+".xml"]), "ef042", "ae042", 1))
		case "scope":
			scope.Scopes = nil
		case "without_proc":
			src[bslFile] = []byte(strings.Replace(string(src[bslFile]), "Старое", "Иное", 1))
		case "no_base":
			p.Files[formFile] = []byte(strings.Replace(string(p.Files[formFile]), "BaseForm", "Other", 1))
		case "event":
			p.Files[formFile] = []byte(strings.Replace(string(p.Files[formFile]), "<ChildItems/>", "<Events><Event name=\"OnOpen\">Прочее</Event></Events>", 1))
		}
		if len(verifiedCommands(scope, src, p, inheritedLog)) != 0 {
			t.Fatal("wrongly accepted", part)
		}
	}
}
func TestInheritedAllThirtyVerifiedOrNone(t *testing.T) {
	src := testExport()
	var commands, module strings.Builder
	var lines []string
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&commands, `<Command name="Команда%d" id="%d"><Action>Обработчик%d</Action></Command>`, i, i, i)
		fmt.Fprintf(&module, "\r\nПроцедура Обработчик%d(Команда)\r\nКонецПроцедуры\r\n", i)
		lines = append(lines, fmt.Sprintf(`Approval %s.Форма Отсутствует обработчик:  Команда%d "Обработчик%d"`, example, i, i))
	}
	src[formFile] = []byte(strings.Replace(string(src[formFile]), "</Form>", "<Commands>"+commands.String()+"</Commands></Form>", 1))
	src[bslFile] = append(src[bslFile], module.String()...)
	c := config{Scopes: []string{example}}
	p := projectTree{Name: "Approval", Kind: "cfe", Files: adopted()}
	if got := verifiedCommands(c, src, p, strings.Join(lines, "\r\n")); len(got) != 30 || got[29].Name != "Команда30" {
		t.Fatal(got)
	}
	for _, bad := range [][]string{lines[:29], lines[1:], append(slices.Clone(lines[:29]), lines[0]), append(slices.Clone(lines), "Ошибка в подписке")} {
		if got := verifiedCommands(c, src, p, strings.Join(bad, "\r\n")); len(got) != 0 {
			t.Fatal(got)
		}
	}
}

func TestInheritedCommandsRequireNativeBaseCheck(t *testing.T) {
	for _, failBase := range []bool{false, true} {
		checked := false
		x := &extensionProbe{compatible: true}
		run := func(ctx context.Context, exe string, args []string, root string) (int, error) {
			if slices.Contains(args, "-HandlersExistence") {
				if slices.Contains(args, "-Extension") {
					return 101, response(args, "101", inheritedLog)
				}
				checked = true
				if failBase {
					return 101, response(args, "101", `Документ.Тест.Форма.Основная.Форма Отсутствует обработчик: Кнопка "Старое"`)
				}
			}
			rc, err := x.run(ctx, exe, args, root)
			if slices.Contains(args, "-Extension") && slices.Contains(args, "/DumpConfigToFiles") && rc == 0 && err == nil {
				err = dumpFiles(argAfter(args, "/DumpConfigToFiles"), adopted())
			}
			return rc, err
		}
		opt := testTemplate(t)
		opt.AllowBuild = true
		must(t, writeRecord(opt.Source, inheritedSource()))
		e := reopen(t, createTestProfile(t, opt), run)
		snap := task(t, e, "dev_snapshot", Input{})
		req := fromJob(snap)
		req.Kind = "cfe"
		req.Files = extensionFiles()
		for k, v := range adopted() {
			req.Files = append(req.Files, SourceFile{k, string(v)})
		}
		p := task(t, e, "dev_project", req)
		build := fromJob(snap)
		build.Project = p.Project
		build.SourceSHA = p.SourceSHA
		if failBase {
			expectRequestFault(t, e, "dev_build", build, "HANDLER_VERIFICATION_FAILED")
		} else {
			j := task(t, e, "dev_build", build)
			page := call[Page](t, e, "dev_result", Input{Job: j.Job, Result: "inherited_commands"})
			if len(page.Commands) != 2 || !slices.ContainsFunc(j.Steps, func(s Step) bool {
				return s.Status == "inherited_verified" && s.Exit == 101 && s.Result == "101" && s.Inherited == 2
			}) {
				t.Fatal(j, page)
			}
			if _, err := os.Stat(filepath.Join(e.workDir(j.Request), "base-handlers.result")); err != nil {
				t.Fatal(err)
			}
		}
		if !checked {
			t.Fatal("missing parent check")
		}
	}
}
