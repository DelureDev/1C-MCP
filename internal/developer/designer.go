package developer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type executor func(context.Context, string, []string, string) (int, error)
type driver struct {
	c           config
	root        string
	run         executor
	delta       tree
	pkg         projectTree
	baseTree    tree
	existing    tree
	inherited   []InheritedCommand
	artifactSHA string
	authorized  bool
}
type Step struct {
	Kind      string `json:"kind"`
	Status    string `json:"status"`
	Exit      int    `json:"exit"`
	Result    string `json:"dump_result,omitempty"`
	Outside   int    `json:"outside_scope,omitempty"`
	Inherited int    `json:"inherited_count,omitempty"`
	MS        int64  `json:"elapsed_ms"`
}
type Issue struct {
	Code    string `json:"code"`
	Source  string `json:"source"`
	Module  string `json:"module_id,omitempty"`
	Handler string `json:"handler,omitempty"`
	Event   string `json:"event,omitempty"`
	Control string `json:"control,omitempty"`
	Context string `json:"context,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

var (
	incomplete      = &fault{Code: "INCOMPLETE_EVIDENCE", Message: "Нет однозначного результата свежего запуска 1С. Проверьте локальный журнал."}
	platformFailure = &fault{Code: "PLATFORM_FAILURE", Message: "Конфигуратор не выполнил операцию. Проверьте локальные условия запуска, лицензию и журнал."}
	baseBusy        = &fault{Code: "BASE_BUSY", Message: "Копия занята. Не закрывайте чужие сеансы."}
	timedOut        = &fault{Code: "DEV_TIMEOUT", Message: "Превышено время операции. Сверьте результат задания. Автоматического повтора нет."}
	interrupted     = &fault{Code: "EFFECT_UNKNOWN", Message: "Задание было прервано. Не повторяйте применение. Проверьте состояние по исходному request_id."}
	stepName        = regexp.MustCompile(`^[a-z0-9-]{1,28}$`)
)

func (d *driver) arguments(kind, id string, files []string) ([]string, *fault) {
	if !stepName.MatchString(id) || len(files) != 0 && kind != "load" {
		return nil, denied
	}
	base := filepath.Join(d.root, "base")
	if !validDir(base) {
		return nil, denied
	}
	f, e := inputFile(filepath.Join(base, imageName), true)
	if e != nil {
		return nil, baseBusy
	}
	f.Close()
	args := []string{"DESIGNER", "/F", base}
	if d.c.User != "" {
		args = append(args, "/N", d.c.User)
	}
	args = append(args, "/DisableStartupDialogs", "/DisableStartupMessages", "/Lru", "/VLru_RU")
	switch kind {
	case "compare-db":
		report := filepath.Join(d.root, id+".report.txt")
		if !d.c.needsParity() {
			return nil, denied
		}
		if _, err := os.Lstat(report); !os.IsNotExist(err) {
			return nil, incomplete
		}
		args = append(args, "/CompareCfg", "-FirstConfigurationType", "MainConfiguration",
			"-SecondConfigurationType", "DBConfiguration", "-ReportFile", report,
			"-ReportType", "Brief", "-ReportFormat", "txt",
			"-IncludeChangedObjects", "-IncludeAddedObjects", "-IncludeDeletedObjects")
	case "export":
		dest := filepath.Join(d.root, id)
		list := filepath.Join(d.root, id+".txt")
		names := []string{"Configuration." + d.c.Configuration}
		for _, key := range d.c.Scopes {
			s, ok := parseScope(key)
			if !ok {
				return nil, denied
			}
			if !slices.Contains(names, s.Export) {
				names = append(names, s.Export)
			}
		}
		if os.Mkdir(dest, 0700) != nil || writeNew(list, []byte("\ufeff"+strings.Join(names, "\r\n")+"\r\n")) != nil {
			return nil, incomplete
		}
		args = append(args, "/DumpConfigToFiles", dest, "-Format", "Hierarchical", "-listFile", list)
	case "load":
		if !d.c.AllowEdits || len(files) == 0 || len(files) > 24 {
			return nil, denied
		}
		allowed := map[string]bool{}
		for _, key := range d.c.Scopes {
			p, ok := parseScope(key)
			if !ok || p.XML != "" && slices.Contains(files, p.XML) != slices.Contains(files, p.BSL) {
				return nil, denied
			}
			allowed[p.BSL] = true
			if p.XML != "" {
				allowed[p.XML] = true
			}
		}
		var paths []string
		for _, p := range files {
			if !allowed[p] {
				return nil, denied
			}
			delete(allowed, p)
			paths = append(paths, filepath.FromSlash(p))
		}
		args = append(args, "/LoadConfigFromFiles", filepath.Join(d.root, "delta"), "-files", strings.Join(paths, ","))
	case "modules":
		args = append(args, "/CheckModules", "-ThinClient", "-Server", "-ExternalConnection")
	case "database-apply":
		if !d.authorized || !d.c.AllowDatabaseUpdate {
			return nil, denied
		}
		args = append(args, "/UpdateDBCfg")
	case "configuration":
		args = append(args, "/CheckConfig", "-HandlersExistence")
	default:
		extra, fault := d.packageArgs(kind, id)
		if fault != nil {
			return nil, fault
		}
		args = append(args, extra...)
	}
	return args, nil
}

func reason(err error) *fault {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return timedOut
	case errors.Is(err, context.Canceled):
		return interrupted
	default:
		return platformFailure
	}
}

func (d *driver) command(ctx context.Context, kind, id string, files []string) (Step, []Issue, *fault) {
	step := Step{Kind: kind, Status: "blocked", Exit: -1}
	args, f := d.arguments(kind, id, files)
	if f != nil {
		return step, nil, f
	}
	out := filepath.Join(d.root, id+".log")
	result := filepath.Join(d.root, id+".result")
	for _, p := range []string{out, result} {
		if _, e := os.Lstat(p); !os.IsNotExist(e) {
			return step, nil, incomplete
		}
	}
	// Keep the pinned binary open without sharing writes or deletion until exit.
	exe, e := inputFile(d.c.Platform.Exe, true)
	if e != nil {
		return step, nil, platformMissing
	}
	defer exe.Close()
	hash, e := transfer(ctx, exe, nil)
	if ctx.Err() != nil {
		return step, nil, reason(ctx.Err())
	}
	if e != nil || hash != d.c.Platform.SHA {
		return step, nil, platformMissing
	}
	if kind == "load" {
		for _, p := range files {
			// Bind the reviewed content to the bytes Designer will read,
			// keeping each file protected against writes and deletion.
			file, err := inputFile(filepath.Join(d.root, "delta", filepath.FromSlash(p)), true)
			if err != nil {
				return step, nil, stale
			}
			defer file.Close()
			digest, err := transfer(ctx, file, nil)
			if err != nil || len(d.delta[p]) == 0 || digest != sum(d.delta[p]) {
				return step, nil, stale
			}
		}
	}
	if kind == "external-pack" || kind == "extension-import" {
		if len(d.pkg.Files) == 0 {
			return step, nil, denied
		}
		for name, content := range d.pkg.Files {
			if !packagePath(name) {
				return step, nil, denied
			}
			file, bad := pinned(ctx, filepath.Join(d.root, "input", filepath.FromSlash(name)), sum(content))
			if bad != nil {
				return step, nil, bad
			}
			defer file.Close()
		}
	}
	if kind == "external-unpack" || kind == "extension-load" {
		file, bad := pinned(ctx, artifactFile(d.root, d.pkg.Kind), d.artifactSHA)
		if bad != nil {
			return step, nil, bad
		}
		defer file.Close()
	}
	args = append(args, "/Out", out, "/DumpResult", result)
	start := time.Now()
	rc, e := d.run(ctx, d.c.Platform.Exe, args, d.root)
	step.Exit = rc
	step.MS = time.Since(start).Milliseconds()
	if ctx.Err() != nil {
		return step, nil, reason(ctx.Err())
	}
	if e != nil {
		return step, nil, reason(e)
	}
	r, e := readSmall(result, 64)
	if e != nil || rc < 0 || strings.TrimSpace(strings.TrimPrefix(string(r), "\ufeff")) != strconv.Itoa(rc) {
		return step, nil, incomplete
	}
	step.Result = strconv.Itoa(rc)
	raw, e := readSmall(out, 16<<20)
	if e != nil || !utf8.Valid(raw) {
		return step, nil, incomplete
	}
	text := strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
	if rc == 1 {
		switch s := strings.ToLower(text); {
		case strings.Contains(s, "блокировки информационной базы") || strings.Contains(s, "установлена блокировка"):
			return step, nil, baseBusy
		case strings.Contains(s, "аутентификац") || strings.Contains(s, "пользователь не найден"):
			return step, nil, &fault{Code: "AUTH_FAILED", Message: "Проверьте пользователя тестовой копии. Ввод пароля через MCP отключён."}
		}
	}
	if kind == "modules" || kind == "configuration" {
		return checkOutcome(d.c, step, text)
	}
	if strings.HasPrefix(kind, "extension-") || strings.HasPrefix(kind, "external-") || kind == "database-apply" {
		return d.packageOutcome(step, text)
	}
	if rc != 0 {
		return step, nil, platformFailure
	}
	// On the qualified build, successful scoped imports and exports leave
	// only the UTF-8 BOM. Do not silently downgrade new warnings to success.
	if text != "" {
		return step, nil, incomplete
	}
	if kind == "compare-db" {
		if f := checkParity(filepath.Join(d.root, id+".report.txt")); f != nil {
			return step, nil, f
		}
	}
	step.Status = "passed"
	return step, nil, nil
}
