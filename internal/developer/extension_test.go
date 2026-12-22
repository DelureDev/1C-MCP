package developer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func extensionFiles() []SourceFile {
	return []SourceFile{
		{Path: "Configuration.xml", Text: `<MetaDataObject xmlns="http://v8.1c.ru/8.3/MDClasses" version="2.20"><Configuration uuid="878342fa-03cf-40b0-bab4-91c12dc58bf5"><Properties><Name>Approval</Name><ConfigurationExtensionPurpose>AddOn</ConfigurationExtensionPurpose></Properties></Configuration></MetaDataObject>`},
		{Path: "CommonModules/ApprovalCheck/Ext/Module.bsl", Text: "Процедура Проверить() Экспорт\r\nКонецПроцедуры"},
	}
}

type extensionProbe struct {
	compatible, exists, dropModule         bool
	imported, unpacked, preflight, updated int
}

func (x *extensionProbe) run(ctx context.Context, exe string, args []string, root string) (int, error) {
	if !slices.Contains(args, "-Extension") {
		return fileDesigner(ctx, exe, args, root)
	}
	if argAfter(args, "-Extension") != "Approval" || argAfter(args, "/F") != filepath.Join(root, "base") {
		return -1, denied
	}
	text := ""
	switch {
	case slices.Contains(args, "/DumpConfigToFiles"):
		path := argAfter(args, "/DumpConfigToFiles")
		if filepath.Base(path) == "free" && !x.exists {
			return 1, response(args, "1", "Операция не может быть выполнена, так как расширение конфигурации с указанным именем не найдено: Approval")
		}
		files := extensionFiles()
		if x.dropModule {
			files = files[:1]
		}
		if err := dumpFiles(path, sourceTree(files)); err != nil {
			return -1, err
		}
	case slices.Contains(args, "/LoadConfigFromFiles"):
		x.imported++
	case slices.Contains(args, "/CheckConfig"):
		text = "Ошибок не обнаружено"
	case slices.Contains(args, "/CheckCanApplyConfigurationExtensions"):
		x.preflight++
		if !x.compatible {
			return 1, response(args, "1", "Не найден объект Документ.Демо")
		}
	case slices.Contains(args, "/DumpCfg"):
		if err := writeNew(argAfter(args, "/DumpCfg"), []byte("synthetic built cfe")); err != nil {
			return -1, err
		}
		text = "Сохранение конфигурации успешно завершено"
	case slices.Contains(args, "/LoadCfg"):
		b, err := os.ReadFile(argAfter(args, "/LoadCfg"))
		if err != nil || string(b) != "synthetic built cfe" {
			return -1, stale
		}
		x.unpacked++
		text = "Загрузка конфигурации успешно завершена"
	case slices.Contains(args, "/UpdateDBCfg"):
		if x.preflight < 3 || x.unpacked < 2 {
			return -1, denied
		}
		x.updated++
		text = "Объект изменен: Документ.Демо"
	default:
		return -1, denied
	}
	return 0, response(args, "0", text)
}
func extensionRequest(t *testing.T, e *Engine, s Status) Input {
	t.Helper()
	in := fromJob(s)
	in.Kind = "cfe"
	in.Files = extensionFiles()
	p := task(t, e, "dev_project", in)
	r := fromJob(s)
	r.Project, r.SourceSHA = p.Project, p.SourceSHA
	return r
}
func TestExtensionOnlyAfterVerifiedBuildAndLocalApproval(t *testing.T) {
	probe := &extensionProbe{compatible: true}
	ran := 0
	e := packageEngine(t, runFixture(t, true, &ran, probe.run), func(o *Options) { o.AllowExtensions = true; o.AllowRestore = true; testSuite(t, o, "approval", "cfe") })
	s := task(t, e, "dev_snapshot", Input{})
	in := fromJob(s)
	in.Suite = "approval"
	expectRequestFault(t, e, "dev_test", in, "DEV_DENIED")
	b := backupFor(t, e, s)
	artifact := task(t, e, "dev_build", extensionRequest(t, e, s))
	if probe.imported != 1 || probe.unpacked != 1 || probe.preflight != 2 || probe.updated != 0 || artifact.Kind != "cfe" {
		t.Fatal(probe)
	}
	req := fromJob(s)
	req.Kind = "cfe"
	req.Artifact = artifact.Artifact
	req.ArtifactSHA = artifact.ArtifactSHA
	req.Backup = b.Backup
	prepared := task(t, e, "dev_prepare_apply", req)
	if probe.updated != 0 || prepared.ArtifactSHA != artifact.ArtifactSHA {
		t.Fatal("preparation installed extension")
	}
	approved := approvedInput(t, e, prepared)
	installed := task(t, e, "dev_apply", approved)
	if installed.Effect != "applied" || installed.ExportSHA != artifact.ExportSHA || probe.updated != 1 || probe.preflight != 3 || probe.unpacked != 2 {
		t.Fatal(probe, installed)
	}
	run := fromJob(installed)
	run.Suite = "approval"
	if res := task(t, e, "dev_test", run); res.ArtifactSHA != artifact.ArtifactSHA || res.Verdict != "passed" || ran != 1 {
		t.Fatal(res)
	}
	current := backupFor(t, e, installed)
	roll := fromJob(installed)
	roll.Kind = "restore"
	roll.Backup = current.Backup
	roll.Restore = b.Backup
	receipt := task(t, e, "dev_prepare_apply", roll)
	original := task(t, e, "dev_restore", approvedInput(t, e, receipt))
	noCFE := fromJob(original)
	noCFE.Suite = "approval"
	expectRequestFault(t, e, "dev_test", noCFE, "DEV_DENIED")
	if ran != 1 {
		t.Fatal("tested stale CFE")
	}
}
func TestExtensionRejectsConflictMissingContentAndIncompatibility(t *testing.T) {
	x := &extensionProbe{exists: true}
	e := packageEngine(t, x.run, nil)
	s := task(t, e, "dev_snapshot", Input{})
	in := extensionRequest(t, e, s)
	expectRequestFault(t, e, "dev_build", in, "EXTENSION_EXISTS")
	if x.imported != 0 {
		t.Fatal("overwriting extension")
	}
	x.exists = false
	expectRequestFault(t, e, "dev_build", in, "EXTENSION_INCOMPATIBLE")
	if x.unpacked != 0 || x.updated != 0 {
		t.Fatal("accepted incompatible extension")
	}
	x.compatible = true
	x.dropModule = true
	expectRequestFault(t, e, "dev_build", in, "ROUND_TRIP_MISMATCH")
	if x.updated != 0 {
		t.Fatal("silently dropped module")
	}
}
func TestExternalSourcesDoNotEscapeAndCannotBeRebound(t *testing.T) {
	e := packageEngine(t, packDesigner, nil)
	s := task(t, e, "dev_snapshot", Input{})
	req := fromJob(s)
	req.Files = processorFiles()
	req.Kind = "epf"
	p := task(t, e, "dev_project", req)
	f := filepath.Join(e.workDir(p.Request), "project", "Демо.xml")
	must(t, os.WriteFile(f, []byte(strings.Replace(sampleProcessor, "Основная", "Прочее", 1)), 0600))
	pack := fromJob(s)
	pack.Project = p.Project
	pack.SourceSHA = p.SourceSHA
	expectRequestFault(t, e, "dev_build", pack, "STALE_PLAN")
	original := task(t, e, "dev_project", req)
	other := task(t, e, "dev_snapshot", Input{})
	pack = fromJob(other)
	pack.Project = original.Project
	pack.SourceSHA = original.SourceSHA
	expectRequestFault(t, e, "dev_build", pack, "STALE_PLAN")
}
