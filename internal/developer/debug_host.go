package developer

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/onedebug"
)

// DebugOptions can be provided only by the owner at the CLI. The startup
// parameter is never accepted from an MCP caller or persisted in a receipt.
type DebugOptions struct {
	Managed bool
	Hidden  bool
	Startup string
	Lease   int
}

const managedPath = "Ext/ManagedApplicationModule.bsl"

type debugSource struct {
	ID      string          `json:"module_id"`
	SHA     string          `json:"sha256"`
	Lines   int             `json:"lines"`
	Mapping onedebug.Module `json:"mapping"`
}
type debugTicket struct {
	Secret    string
	Profile   string
	Request   string
	Revision  string
	Workspace string
	Address   string
	Lease     int
	Sources   []debugSource
}

var (
	debugUnavailable   = &fault{Code: "DEBUG_HOST_UNAVAILABLE", Message: "Запустите локальный dev-debug для этой личной базы. Требуются разрешение на отладку, совместимый dbgs и активная ревизия без отложенных изменений."}
	debugFailed        = &fault{Code: "DEBUG_TRANSPORT_ERROR", Message: "Сервер отладки не подтвердил операцию. Проверьте состояние тестового клиента и поддержку протокола."}
	debugGone          = &fault{Code: "DEBUG_SESSION_CLOSED", Message: "Время отладки истекло или клиент завершил сеанс. Обновите список доступных целей."}
	debugReleaseFailed = &fault{Code: "DEBUG_RELEASE_FAILED", Message: "Не удалось подтвердить продолжение или отключение отладчика. Проверьте запущенный тестовый клиент 1С и освободите его вручную. Перед новым запуском проверьте состояние личной базы."}
	debugBusy          = &fault{Code: "DEBUG_SESSION_BUSY", Message: "Для профиля уже подключён клиент отладки. Отсоедините предыдущий сеанс."}
	debugNotStopped    = &fault{Code: "DEBUG_NOT_STOPPED", Message: "Нет подтверждённой остановки с таким кадром. Дождитесь события через dev_debug_wait."}
)

// DebugHost starts only the matching signed local broker and the profile's
// pinned test client. It never uses a shared cluster, IIS, or a user's running
// session. Exiting Enterprise ends the checkout and reverts its data writes.
func DebugHost(ctx context.Context, path string, opts DebugOptions, out io.Writer) *fault {
	if opts.Lease < 1 || opts.Lease > 120 || opts.Startup != "" && (!safeName(opts.Startup) || len(opts.Startup) > 128) {
		return invalid
	}
	e, f := Open(path)
	if f != nil {
		return f
	}
	defer e.Close()
	if !e.c.AllowDebug || !e.c.Personal {
		return denied
	}
	h, f := e.personalHead()
	if f != nil {
		return f
	}
	if h.Request == "" || h.Staged || !h.Aligned {
		return debugUnavailable
	}
	e.launch = &opts
	job, f := e.submit("dev_debug_host", Input{Target: e.c.Target, Workspace: h.Workspace, Revision: h.Revision, Request: domain.CallID()})
	if f != nil {
		return f
	}
	fmt.Fprintln(out, job.Job)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return interrupted
		case <-ticker.C:
			r, f := e.read(job.Request)
			if f != nil {
				return f
			}
			if r.State == "running" {
				continue
			}
			if r.Error != nil {
				return r.Error
			}
			if r.State != "completed" || r.Verdict != "passed" {
				return debugFailed
			}
			fmt.Fprintln(out, "completed")
			return nil
		}
	}
}

func configuredModule(id, objectPath, bsl string, t tree) (debugSource, *fault) {
	var m struct {
		Object struct {
			UUID string `xml:"uuid,attr"`
		} `xml:",any"`
	}
	if xml.Unmarshal(t[objectPath], &m) != nil || !uuid.MatchString(m.Object.UUID) || len(t[bsl]) == 0 {
		return debugSource{}, unavailable
	}
	// XML property identifiers are platform metadata constants. The actual
	// object UUID always comes from the approved, re-exported configuration.
	prop := map[string]string{
		"ObjectModule.bsl":             "a637f77f-3840-441d-a1c3-699c8c5cb7e0",
		"ManagerModule.bsl":            "d1b64a2c-8078-4982-8190-8f81aefda192",
		"Module.bsl":                   "32e087ab-1491-49b6-aba7-43571b41ac2b",
		"RecordSetModule.bsl":          "9f36fd70-4bf4-47f6-b235-935f73aab43f",
		"ManagedApplicationModule.bsl": "d22e852a-cf8a-4f77-8ccb-3548e7792bea",
	}[filepath.Base(bsl)]
	if strings.HasPrefix(bsl, "CommonModules/") {
		prop = "d5963243-262e-4398-b4d7-fb16d06484f6"
	}
	if prop == "" {
		return debugSource{}, denied
	}
	return debugSource{ID: id, SHA: sum(t[bsl]), Lines: strings.Count(string(t[bsl]), "\n") + 1, Mapping: onedebug.Module{Type: "ConfigModule", ObjectID: m.Object.UUID, PropertyID: prop}}, nil
}

func (e *Engine) debugSources(h head, t tree, managed bool) ([]debugSource, *fault) {
	var out []debugSource
	for _, scopeID := range e.c.Scopes {
		s, ok := parseScope(scopeID)
		if !ok {
			return nil, denied
		}
		entry, f := configuredModule(scopeID, s.Meta, s.BSL, t)
		if f != nil {
			return nil, f
		}
		out = append(out, entry)
	}
	if managed {
		// The managed application is a separate, explicit grant at host start.
		raw, err := readSmall(filepath.Join(e.workDir(h.Request), "src", filepath.FromSlash(managedPath)), 32<<20)
		if err != nil || len(raw) == 0 || h.ManagedSHA == "" {
			return nil, unavailable
		}
		if sum(raw) != h.ManagedSHA {
			return nil, stale
		}
		selected := tree{managedPath: raw, "Configuration.xml": t["Configuration.xml"]}
		entry, f := configuredModule("Конфигурация.МодульУправляемогоПриложения", "Configuration.xml", managedPath, selected)
		if f != nil {
			return nil, f
		}
		out = append(out, entry)
	}
	return out, nil
}

// Windows 8.3.27 writes --notify as UTF-16LE with BOM. Endpoints
// are restricted to ASCII even when represented as UTF-16.
func brokerAddress(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe {
		if len(raw)%2 != 0 {
			return ""
		}
		b := make([]byte, 0, len(raw)/2)
		for i := 2; i < len(raw); i += 2 {
			if raw[i+1] != 0 || raw[i] > 127 || raw[i] == 0 {
				return ""
			}
			b = append(b, raw[i])
		}
		raw = b
	}
	return strings.TrimSpace(strings.TrimPrefix(string(raw), "\ufeff"))
}

func (e *Engine) debugPath() string { return filepath.Join(e.c.Root, "debug-host.json") }
func (e *Engine) startHost(ctx context.Context, j *record, h head, t tree) (result *fault) {
	opt := e.launch
	if !e.c.Personal || !e.c.AllowDebug || opt == nil || h.Staged || !h.Aligned {
		return denied
	}
	if _, err := os.Lstat(e.debugPath()); !os.IsNotExist(err) {
		return debugBusy
	}
	sources, f := e.debugSources(h, t, opt.Managed)
	if f != nil {
		return f
	}
	broker, f := identifyBinary(filepath.Join(filepath.Dir(e.c.Platform.Exe), "dbgs.exe"), "dbgs.exe")
	if f != nil || broker.Version != e.c.Platform.Version {
		return debugUnavailable
	}
	pinnedBroker, f := pinned(ctx, broker.Exe, broker.SHA)
	if f != nil {
		return f
	}
	defer pinnedBroker.Close()
	client, f := identifyBinary(filepath.Join(filepath.Dir(e.c.Platform.Exe), "1cv8c.exe"), "1cv8c.exe")
	if f != nil || client.Version != e.c.Platform.Version {
		return debugUnavailable
	}
	exe, f := pinned(ctx, client.Exe, client.SHA)
	if f != nil {
		return f
	}
	defer exe.Close()
	d, f := e.clone(ctx, j, h)
	if f != nil {
		return f
	}
	if f = e.advance(j, "broker"); f != nil {
		return f
	}
	runner, stop := context.WithCancel(ctx)
	closed := make(chan struct{})
	addr := filepath.Join(d.root, "broker.txt")
	go func() {
		defer close(closed)
		_, _ = e.run(runner, broker.Exe, []string{"--addr=127.0.0.1", "--portRange=49600:59870", "--notify=" + addr}, d.root)
	}()
	defer func() { stop(); <-closed }()
	deadline := time.Now().Add(10 * time.Second)
	var address string
	for address == "" {
		if time.Now().After(deadline) {
			return debugUnavailable
		}
		select {
		case <-closed:
			return debugUnavailable
		case <-ctx.Done():
			return reason(ctx.Err())
		case <-time.After(100 * time.Millisecond):
			if raw, err := readSmall(addr, 128); err == nil {
				address = brokerAddress(raw)
			}
		}
	}
	host, port, err := net.SplitHostPort(address)
	n, conv := strconv.Atoi(port)
	if err != nil || host != "127.0.0.1" || conv != nil || n < 49600 || n > 59870 {
		return debugUnavailable
	}
	if f = e.advance(j, "debug_client"); f != nil {
		return f
	}
	ticket := debugTicket{domain.CallID(), e.c.fingerprint, j.Request, h.Revision, h.Workspace, address, opt.Lease, sources}
	bridge, err := e.startDebugBridge(ticket)
	if err != nil {
		return debugUnavailable
	}
	defer func() {
		if !bridge.stop() {
			result = debugReleaseFailed
		}
	}()
	raw, err := json.Marshal(ticket)
	if err != nil || writeNew(e.debugPath(), raw) != nil {
		return debugFailed
	}
	defer os.Remove(e.debugPath())
	// Do not launch a test client until the first debugger has registered.
	deadline = time.Now().Add(90 * time.Second)
	for {
		if raw, err := readSmall(filepath.Join(d.root, "ui-ready"), 128); err == nil && string(raw) == j.Request {
			break
		}
		if time.Now().After(deadline) {
			return debugUnavailable
		}
		select {
		case <-ctx.Done():
			return reason(ctx.Err())
		case <-closed:
			return debugUnavailable
		case <-time.After(100 * time.Millisecond):
		}
	}
	args := []string{"/F", filepath.Dir(image(d.root)), "/DEBUG", "-http", "-attach", "/DEBUGGERURL", "http://" + address, "/DisableStartupDialogs", "/DisableStartupMessages", "/Lru", "/VLru_RU", "/Out", filepath.Join(d.root, "client.log")}
	if e.c.User != "" {
		args = append(args, "/N", e.c.User)
	}
	if opt.Startup != "" {
		args = append(args, "/C", opt.Startup)
	}
	began := time.Now()
	code, err := runLocalProcess(ctx, client.Exe, args, d.root, !opt.Hidden)
	step := Step{Kind: "debug_client", Status: "blocked", Exit: code, MS: time.Since(began).Milliseconds()}
	if ctx.Err() != nil {
		return reason(ctx.Err())
	}
	if err == nil && code == 0 {
		step.Status = "passed"
	}
	j.Steps = append(j.Steps, step)
	if step.Status != "passed" {
		return platformFailure
	}
	// Allow the debugger to process the final TargetQuit and detach cleanly.
	select {
	case <-ctx.Done():
		return reason(ctx.Err())
	case <-time.After(2 * time.Second):
	}
	return nil
}
