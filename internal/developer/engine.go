package developer

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"onec-mcp/internal/domain"
)

const maxJobs = 256
const maxCopies = 8
const previewTTL = time.Hour

var (
	requestID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	conflict  = &fault{Code: "REQUEST_CONFLICT", Message: "Этот request_id уже использован для другого запроса."}
	busy      = &fault{Code: "DEV_BUSY", Message: "Профиль занят заданием. Проверьте его статус и дождитесь завершения."}
	quota     = &fault{Code: "DEV_LIMIT", Message: "Достигнут лимит профиля или объёма ответа. Уточните выборку или создайте новый профиль."}
)

type Engine struct {
	path   string
	c      config
	run    executor
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	wg     sync.WaitGroup
	launch *DebugOptions
	debug  debugManager
	proxy  debugProxy
}

func Init(ctx context.Context, o Options, designer string) *fault {
	if !validOptions(o) {
		return profileInvalid
	}
	p, f := Discover(designer)
	if f != nil {
		return f
	}
	if f := createProfile(ctx, o, p); f != nil {
		return f
	}
	exe, err := os.Executable()
	if err != nil {
		return profileInvalid
	}
	// TOML basic strings accept these JSON path escapes. Do not copy any
	// connection information into model-visible arguments.
	cmd, _ := json.Marshal(exe)
	args, _ := json.Marshal([]string{"serve", "--stdio", "--developer", "--config", filepath.Join(o.Dir, "developer.json")})
	body := "[mcp_servers.onec_dev]\ncommand = " + string(cmd) + "\nargs = " + string(args) + "\n"
	if writeNew(filepath.Join(o.Dir, "clients", "codex.toml"), []byte(body)) != nil {
		return profileInvalid
	}
	return nil
}

func Open(path string) (*Engine, *fault) {
	e, f := newEngine(path, runProcess)
	if f != nil {
		return nil, f
	}
	p, f := Discover(e.c.Platform.Exe)
	if f != nil || p != e.c.Platform {
		e.Close()
		return nil, platformMissing
	}
	return e, nil
}

func newEngine(path string, run executor) (*Engine, *fault) {
	c, f := loadProfile(path)
	if f != nil {
		return nil, f
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{path: path, c: c, run: run, ctx: ctx, cancel: cancel}, nil
}

func (e *Engine) Close() { _ = e.Shutdown() }

// Shutdown returns an explicit warning when an MCP disconnect could not
// complete the debugger rescue. No native payload is included.
func (e *Engine) Shutdown() *fault {
	e.mu.Lock()
	e.cancel()
	e.mu.Unlock()
	e.proxy.close()
	err := e.debug.close()
	e.wg.Wait()
	if err != nil {
		return debugReleaseFailed
	}
	return nil
}
func (e *Engine) current() bool {
	c, f := loadProfile(e.path)
	return f == nil && c.fingerprint == e.c.fingerprint && hashJSON(c.owner) == hashJSON(e.c.owner)
}
func (e *Engine) Tools() []string {
	names := []string{"dev_capabilities", "dev_snapshot", "dev_status", "dev_result", "dev_inspect", "dev_check"}
	if e.c.AllowDebug {
		names = append(names, debugTools...)
	}
	if e.c.Personal {
		names = append(names, "dev_workspace", "dev_refresh")
	}
	if e.c.AllowEdits && e.c.IncludeText {
		names = append(names, "dev_plan")
		if !e.c.Personal || e.c.AllowRestore {
			names = append(names, "dev_stage")
		}
	}
	if e.c.AllowExtensionUpdates && e.c.IncludeText {
		names = append(names, "dev_extension_snapshot")
	}
	if e.c.AllowBuild {
		names = append(names, "dev_project", "dev_build")
	}
	if len(e.c.Suites) > 0 {
		names = append(names, "dev_test", "dev_compare_tests")
	}
	if e.c.AllowExtensions || e.c.AllowDatabaseUpdate || e.c.AllowRestore {
		names = append(names, "dev_backup", "dev_prepare_apply")
	}
	if e.c.AllowExtensions || e.c.AllowDatabaseUpdate {
		names = append(names, "dev_apply")
	}
	if e.c.AllowRestore {
		names = append(names, "dev_restore")
	}
	return names
}

func (e *Engine) capabilities() any {
	mode, copies := "offline_copy", maxCopies
	if e.c.Personal {
		mode, copies = "personal", 1
	}
	return map[string]any{
		"profile": format, "target_id": e.c.Target, "platform": e.c.Platform.Version,
		"configuration": e.c.Configuration, "configuration_version": e.c.Version, "xml_version": "2.20",
		"modules": slices.Clone(e.c.Scopes), "include_text": e.c.IncludeText, "allow_edits": e.c.AllowEdits,
		"checks": map[string]string{"configuration": "HandlersExistence", "modules": "ThinClient, Server, ExternalConnection"},
		"limits": map[string]int{"jobs": e.jobLimit(), "retained_copies": copies, "edits": 12, "step_timeout_seconds": e.c.TimeoutSeconds, "plan_ttl_seconds": int(previewTTL / time.Second)},
		"mode":   mode, "debug": e.c.AllowDebug, "extension_updates": e.c.AllowExtensionUpdates, "pinned_extensions": slices.Clone(e.c.ExtensionUpdates), "database_update": e.c.AllowDatabaseUpdate, "extensions": e.c.AllowExtensions, "restore": e.c.AllowRestore, "runtime": len(e.c.Suites) > 0, "suites": e.publicSuites(), "allow_build": e.c.AllowBuild,
	}
}

func (e *Engine) Call(ctx context.Context, op string, in Input) (any, *domain.Fault) {
	if ctx.Err() != nil || e.ctx.Err() != nil || !e.current() || !slices.Contains(e.Tools(), op) {
		return nil, denied
	}
	if op == "dev_capabilities" {
		return e.capabilities(), nil
	}
	if in.Target != e.c.Target {
		return nil, denied
	}
	if in.Limit < 0 || in.Limit > 50 || in.Offset < 0 || in.Offset > 1000000 {
		return nil, invalid
	}
	if strings.HasPrefix(op, "dev_debug_") {
		return e.debugCall(ctx, op, in)
	}
	switch op {
	case "dev_compare_tests":
		return e.compareTests(in)
	case "dev_workspace":
		return e.workspaceStatus(ctx)
	case "dev_status", "dev_result":
		id := in.Request
		if in.Job != "" {
			if id != "" || !strings.HasPrefix(in.Job, "job_") {
				return nil, invalid
			}
			id = strings.TrimPrefix(in.Job, "job_")
		}
		if !requestID.MatchString(id) || op == "dev_result" && in.Job == "" {
			return nil, invalid
		}
		j, f := e.status(id)
		if f != nil {
			return nil, f
		}
		if op == "dev_status" {
			return j.Status, nil
		}
		return e.result(in, j)
	case "dev_inspect":
		return e.inspect(in)
	}
	if !requestID.MatchString(in.Request) {
		return nil, invalid
	}
	if op != "dev_snapshot" && (!idWithPrefix(in.Workspace, "ws_") || !digestKey.MatchString(in.Revision)) {
		return nil, invalid
	}
	switch op {
	case "dev_refresh":
		if !e.c.Personal || !digestKey.MatchString(in.SourceSHA) {
			return nil, invalid
		}
	case "dev_check":
		if len(in.Checks) < 1 || len(in.Checks) > 2 || len(in.Checks) == 2 && in.Checks[0] == in.Checks[1] {
			return nil, invalid
		}
		for _, v := range in.Checks {
			if v != "modules" && v != "configuration" {
				return nil, denied
			}
		}
	case "dev_plan":
		if len(in.Edits) < 1 || len(in.Edits) > 12 {
			return nil, invalid
		}
	case "dev_stage":
		if !idWithPrefix(in.Plan, "plan_") || !digestKey.MatchString(in.PlanHash) {
			return nil, invalid
		}
	case "dev_prepare_apply":
		if !idWithPrefix(in.Backup, "backup_") || in.Kind != "configuration" && in.Kind != "cfe" && in.Kind != "restore" {
			return nil, invalid
		}
	case "dev_apply", "dev_restore":
		if !idWithPrefix(in.Prepared, "prepared_") || !digestKey.MatchString(in.ApprovalSHA) {
			return nil, invalid
		}
	case "dev_test":
		if _, ok := e.suite(in.Suite); !ok {
			return nil, denied
		}
	case "dev_extension_snapshot":
		if _, ok := e.c.extensionUpdate(in.Extension); !ok {
			return nil, denied
		}
	case "dev_project":
		if !packageType(in.Kind) || len(in.Files) == 0 || len(in.Files) > maxSourceFiles {
			return nil, invalid
		}
	case "dev_build":
		if !idWithPrefix(in.Project, "project_") || !digestKey.MatchString(in.SourceSHA) {
			return nil, invalid
		}
	}
	// Avoid sharing mutable slices with an asynchronous worker.
	in.Edits = slices.Clone(in.Edits)
	in.Checks = slices.Clone(in.Checks)
	in.Files = slices.Clone(in.Files)
	return e.submit(op, in)
}

func idWithPrefix(id, prefix string) bool {
	return strings.HasPrefix(id, prefix) && requestID.MatchString(strings.TrimPrefix(id, prefix))
}
func hashJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return sum(b)
}
