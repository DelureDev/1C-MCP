package developer

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	extensionConflict = &fault{Code: "EXTENSION_EXISTS", Message: "В копии уже есть такое расширение. Автоматическая замена отключена."}
	incompatible      = &fault{Code: "EXTENSION_INCOMPATIBLE", Message: "Расширение не прошло проверку применимости в этой копии. База не обновлена."}
	changedObject     = regexp.MustCompile(`^Объект (изменен|добавлен): [\p{L}_][\p{L}_\p{Nd}]*(\.[\p{L}_][\p{L}_\p{Nd}]*)+$`)
)

func artifactFile(root, kind string) string { return filepath.Join(root, "artifact."+kind) }

func (d *driver) packageArgs(kind, id string) ([]string, *fault) {
	p := d.pkg
	if !d.c.AllowBuild || !safeName(p.Name) || !packageType(p.Kind) {
		return nil, denied
	}
	artifact := artifactFile(d.root, p.Kind)
	src := filepath.Join(d.root, "input")
	dest := filepath.Join(d.root, id)
	if kind == "external-pack" || kind == "extension-pack" {
		if _, err := os.Lstat(artifact); !os.IsNotExist(err) {
			return nil, incomplete
		}
	}
	if kind == "external-unpack" || kind == "extension-export" || kind == "extension-absent" {
		if os.Mkdir(dest, 0700) != nil || !validDir(dest) {
			return nil, incomplete
		}
	}
	if p.Kind != "cfe" {
		if p.Root != p.Name+".xml" {
			return nil, denied
		}
		switch kind {
		case "external-pack":
			return []string{"/LoadExternalDataProcessorOrReportFromFiles", filepath.Join(src, p.Root), artifact}, nil
		case "external-unpack":
			return []string{"/DumpExternalDataProcessorOrReportToFiles", filepath.Join(dest, p.Root), artifact, "-Format", "Hierarchical"}, nil
		}
		return nil, denied
	}
	if p.Root != "Configuration.xml" {
		return nil, denied
	}
	var args []string
	switch kind {
	case "extension-import":
		args = []string{"/LoadConfigFromFiles", src}
	case "extension-check":
		args = []string{"/CheckConfig", "-Server", "-ExternalConnection", "-ThinClient", "-ExtendedModulesCheck", "-IncorrectReferences"}
	case "extension-handlers":
		args = []string{"/CheckConfig", "-HandlersExistence"}
	case "extension-preflight":
		args = []string{"/CheckCanApplyConfigurationExtensions"}
	case "extension-pack":
		args = []string{"/DumpCfg", artifact}
	case "extension-load":
		args = []string{"/LoadCfg", artifact}
	case "extension-apply":
		if !d.authorized || !d.c.AllowExtensions {
			return nil, denied
		}
		args = []string{"/UpdateDBCfg"}
	case "extension-export", "extension-absent":
		args = []string{"/DumpConfigToFiles", dest, "-Format", "Hierarchical"}
	default:
		return nil, denied
	}
	return append(args, "-Extension", p.Name), nil
}

var externalElapsed = regexp.MustCompile(`^[0-9]{1,12} (миллисекунд[аы]?|мс)\.$`)

// Only the qualified Russian log with the exact generated input and output
// paths proves completion. Any extra native warnings fail the receipt.
func (d *driver) externalLog(kind, text string) bool {
	binary := artifactFile(d.root, d.pkg.Kind)
	src := filepath.Join(d.root, "input", d.pkg.Root)
	dest := filepath.Join(d.root, "round", d.pkg.Root)
	prefix := "Загрузка внешней обработки или отчета из XML.\nКорневой файл выгрузки: " + src + "\nЦелевой каталог или файл: " + binary + "\n\nЗагрузка завершена. Суммарное время выполнения операции: "
	if kind == "external-unpack" {
		prefix = "Выгрузка внешней обработки или отчета в XML.\nВходной бинарный файл: " + binary + "\nКаталог или корневой файл выгрузки: " + dest + "\nФормат: Иерархический\nВыгрузка завершена. Суммарное время выполнения операции: "
	}
	rest, ok := strings.CutPrefix(strings.ReplaceAll(text, "\r\n", "\n"), prefix)
	return ok && externalElapsed.MatchString(rest)
}

func (d *driver) packageOutcome(step Step, text string) (Step, []Issue, *fault) {
	// Absence is established by one explicit negative response. Login, license,
	// startup and other failures are never treated as proof the name is free.
	if step.Kind == "extension-handlers" && step.Exit == 101 {
		d.inherited = verifiedCommands(d.c, d.baseTree, d.pkg, text)
		if len(d.inherited) == 0 {
			return step, nil, handlerVerification
		}
		step.Status = "pending_parent_check"
		return step, nil, nil
	}
	if step.Kind == "extension-absent" {
		if step.Exit == 0 {
			return step, nil, extensionConflict
		}
		if step.Exit != 1 || text != "Операция не может быть выполнена, так как расширение конфигурации с указанным именем не найдено: "+d.pkg.Name {
			return step, nil, incomplete
		}
	} else {
		if step.Exit != 0 {
			if step.Kind == "extension-preflight" && step.Exit == 1 && text != "" {
				return step, nil, incompatible
			}
			return step, nil, platformFailure
		}
		good := text == ""
		switch step.Kind {
		case "external-pack", "external-unpack":
			good = d.externalLog(step.Kind, text)
		case "extension-check", "extension-handlers":
			good = text == "Ошибок не обнаружено" || text == "Ошибок не обнаружено."
		case "extension-pack":
			good = text == "Сохранение конфигурации успешно завершено"
		case "extension-load":
			good = text == "Загрузка конфигурации успешно завершена"
		case "extension-apply":
			good = d.extensionApplyLog(text)
		case "database-apply":
			lines := strings.Join(strings.Fields(text), " ")
			good = lines == "Принятие изменений... Обновление конфигурации успешно завершено" || lines == "Сбор служебной информации... Принятие изменений... Обновление конфигурации успешно завершено"
		}
		if !good {
			return step, nil, incomplete
		}
	}
	step.Status = "passed"
	return step, nil, nil
}

// The handle stays open without write or delete sharing during the command.
func pinned(ctx context.Context, path, sha string) (*os.File, *fault) {
	f, err := inputFile(path, true)
	if err != nil {
		return nil, stale
	}
	actual, err := transfer(ctx, f, nil)
	if err != nil || actual != sha {
		f.Close()
		if ctx.Err() != nil {
			return nil, reason(ctx.Err())
		}
		return nil, stale
	}
	return f, nil
}

func discardImage(root string) {
	if validDir(filepath.Join(root, "base")) {
		_ = os.Remove(image(root))
	}
}

func (e *Engine) steps(ctx context.Context, d *driver, j *record, pairs ...[2]string) *fault {
	for _, op := range pairs {
		if f := e.native(ctx, d, j, op[0], op[1], nil); f != nil {
			return f
		}
		if op[0] == "extension-check" {
			if f := e.checkExtensionHandlers(ctx, d, j); f != nil {
				return f
			}
		}
	}
	return nil
}

// Pack in a disposable copy. For a CFE, verify the binary in a second
// pristine copy so an import left in the first one cannot satisfy the check.
func (e *Engine) build(ctx context.Context, j *record, in Input, h head, t tree) *fault {
	p, f := e.loadProject(in.Project, in.SourceSHA, h)
	if f != nil {
		return f
	}
	j.Kind, j.Name, j.Project, j.SourceSHA = p.Kind, p.Name, in.Project, in.SourceSHA
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	defer e.discardWork(d.root)
	d.pkg, d.baseTree = p, t
	if f = writeProject(filepath.Join(d.root, "input"), p.Files); f != nil {
		return f
	}
	if p.Kind == "cfe" {
		if f = e.extensionTarget(ctx, d, j); f != nil {
			return f
		}
		if f = e.steps(ctx, d, j, [2]string{"extension-import", "import"}, [2]string{"extension-check", "syntax"}, [2]string{"extension-preflight", "compat"}, [2]string{"extension-pack", "pack"}); f != nil {
			return f
		}
	} else if f = e.native(ctx, d, j, "external-pack", "pack", nil); f != nil {
		return f
	}
	file := artifactFile(d.root, p.Kind)
	digest, err := fileDigest(ctx, file)
	if err != nil {
		return incomplete
	}
	d.artifactSHA = digest
	if p.Kind == "cfe" {
		// Discard the first copy and all of its platform-created sidecars.
		// Never reuse a directory containing files from the original import.
		e.discardWork(d.root)
		second := filepath.Join(d.root, "verify")
		if os.Mkdir(second, 0700) != nil || !validDir(second) || os.Mkdir(filepath.Join(second, "base"), 0700) != nil {
			return incomplete
		}
		defer e.discardWork(second)
		if f = e.freshVerification(ctx, d, second, h); f != nil {
			return f
		}
		if _, err = copyImage(ctx, file, artifactFile(second, p.Kind), digest); err != nil {
			return stale
		}
		d.root = second
		if _, update := d.c.extensionUpdate(p.Name); update {
			if f = e.extensionTarget(ctx, d, j); f != nil {
				return f
			}
		}
		if f = e.steps(ctx, d, j, [2]string{"extension-load", "unpack"}, [2]string{"extension-preflight", "compatible"}, [2]string{"extension-export", "round"}); f != nil {
			return f
		}
	} else if f = e.native(ctx, d, j, "external-unpack", "round", nil); f != nil {
		return f
	}
	if f = e.advance(j, "verify"); f != nil {
		return f
	}
	actual, f := packageFiles(filepath.Join(d.root, "round"), true)
	if f != nil {
		return f
	}
	if got, err := fileDigest(ctx, file); err != nil || got != digest {
		return stale
	}
	j.Manifest = projectManifest(p.Files, actual)
	j.ExportSHA = treeDigest(actual)
	j.Results = append(j.Results, "files", "project_file")
	if f = comparePackage(p, actual); f != nil {
		return f
	}
	if p.Kind == "cfe" {
		j.ExtensionUUID = extensionUUID(projectTree{Files: actual})
	}
	j.Artifact = "artifact_" + j.Request
	j.ArtifactSHA = digest
	j.Effect = "built"
	return nil
}
