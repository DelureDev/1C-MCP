package developer

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"onec-mcp/internal/domain"
	"onec-mcp/internal/onedebug"
)

var debugTools = []string{"dev_debug_open", "dev_debug_targets", "dev_debug_attach", "dev_debug_breakpoints", "dev_debug_exceptions", "dev_debug_wait", "dev_debug_stack", "dev_debug_locals", "dev_debug_step", "dev_debug_continue", "dev_debug_detach"}

type DebugInput struct {
	Session     string              `json:"session_id,omitempty"`
	Target      *onedebug.Selection `json:"selection,omitempty"`
	Breakpoints []LineBreakpoint    `json:"breakpoints"`
	Enabled     *bool               `json:"enabled,omitempty"`
	Timeout     int                 `json:"timeout_ms,omitempty"`
	Stop        string              `json:"stop_id,omitempty"`
	Frame       *int                `json:"frame,omitempty"`
	Names       []string            `json:"names,omitempty"`
	Action      string              `json:"action,omitempty"`
}
type LineBreakpoint struct {
	Module string `json:"module_id"`
	SHA    string `json:"source_sha256"`
	Line   int    `json:"line"`
}

type debugManager struct {
	mu      sync.Mutex
	user    *onedebug.Client
	ticket  debugTicket
	session string
	stop    string
	event   onedebug.Event
}

func (d *debugManager) close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.finish()
}
func (d *debugManager) finish() error {
	if d.user == nil {
		return nil
	}
	err := d.user.Close(context.Background())
	d.user = nil
	d.ticket = debugTicket{}
	d.session = ""
	d.stop = ""
	d.event = onedebug.Event{}
	return err
}
func (e *Engine) ticket() (debugTicket, *fault) {
	var t debugTicket
	b, err := readSmall(e.debugPath(), 64<<10)
	if err != nil || json.Unmarshal(b, &t) != nil || t.Profile != e.c.fingerprint || !requestID.MatchString(t.Secret) || !requestID.MatchString(t.Request) || !digestKey.MatchString(t.Revision) || len(t.Sources) == 0 || len(t.Sources) > 33 || t.Lease < 1 || t.Lease > 120 {
		return debugTicket{}, debugUnavailable
	}
	// Reject stale tickets even after a hard crash with a reused port.
	if lock, err := tryLock(e.c.Root); err == nil {
		lock.Close()
		return debugTicket{}, debugUnavailable
	}
	l, f := e.readLoan()
	if f != nil || l.Request != t.Request {
		return debugTicket{}, debugUnavailable
	}
	pending, err := readSmall(filepath.Join(e.c.Root, "pending.json"), 256)
	var id string
	if err != nil || json.Unmarshal(pending, &id) != nil || id != t.Request {
		return debugTicket{}, debugUnavailable
	}
	j, f := e.read(t.Request)
	if f != nil || j.Operation != "dev_debug_host" || j.Phase != "debug_client" || j.State != "running" || j.Revision != t.Revision || j.Workspace != t.Workspace {
		return debugTicket{}, debugUnavailable
	}
	host, port, err := net.SplitHostPort(t.Address)
	n, conv := strconv.Atoi(port)
	if err != nil || conv != nil || host != "127.0.0.1" || n < 49600 || n > 59870 {
		return debugTicket{}, debugUnavailable
	}
	return t, nil
}

func (d *debugManager) release(f *fault) *fault {
	if err := d.finish(); err != nil {
		return debugReleaseFailed
	}
	return f
}
func (d *debugManager) problem(err error) *fault {
	if errors.Is(err, onedebug.ErrNotStopped) {
		return debugNotStopped
	}
	if errors.Is(err, onedebug.ErrClosed) {
		return d.release(debugGone)
	}
	if err != nil {
		if d.user != nil && d.user.Closed() {
			return d.release(debugFailed)
		}
		return debugFailed
	}
	return nil
}
func (d *debugManager) present(frames []onedebug.Frame) ([]map[string]any, *fault) {
	out := make([]map[string]any, 0, len(frames))
	for _, fr := range frames {
		id := ""
		for _, s := range d.ticket.Sources {
			if s.Mapping.Type == fr.Module.Type && strings.EqualFold(s.Mapping.ObjectID, fr.Module.ObjectID) && strings.EqualFold(s.Mapping.PropertyID, fr.Module.PropertyID) {
				id = s.ID
				break
			}
		}
		if id == "" || fr.Line < 1 {
			return nil, debugFailed
		}
		out = append(out, map[string]any{"frame": fr.Index, "line": fr.Line, "module_id": id, "procedure": fr.Presentation})
	}
	return out, nil
}
func (e *Engine) nativeDebugCall(ctx context.Context, op string, in Input) (any, *fault) {
	if !e.c.AllowDebug || !e.c.Personal {
		return nil, denied
	}
	d := &e.debug
	d.mu.Lock()
	defer d.mu.Unlock()
	if e.ctx.Err() != nil {
		return nil, debugGone
	}
	arg := in.Debug
	if op != "dev_debug_open" {
		if arg == nil || d.user == nil || arg.Session != d.session {
			return nil, debugGone
		}
		if op == "dev_debug_detach" {
			if err := d.finish(); err != nil {
				return nil, debugReleaseFailed
			}
			return map[string]any{"detached": true}, nil
		}
	}
	t, f := e.ticket()
	if f != nil {
		return nil, d.release(f)
	}
	if op == "dev_debug_open" {
		if d.user != nil {
			if d.user.Closed() {
				if d.finish() != nil {
					return nil, debugReleaseFailed
				}
			} else {
				return nil, debugBusy
			}
		}
		cfg := onedebug.Config{Endpoint: "http://" + t.Address, InfoBaseAlias: "DefAlias", Lease: time.Duration(t.Lease) * time.Second}
		var sources []map[string]any
		for _, s := range t.Sources {
			if !digestKey.MatchString(s.SHA) || s.Lines < 1 {
				return nil, debugUnavailable
			}
			cfg.Modules = append(cfg.Modules, s.Mapping)
			sources = append(sources, map[string]any{"module_id": s.ID, "source_sha256": s.SHA, "lines": s.Lines})
		}
		c, err := onedebug.New(cfg)
		if err != nil {
			return nil, debugUnavailable
		}
		if err = c.Connect(ctx); err != nil {
			_ = c.Close(context.Background())
			return nil, debugFailed
		}
		signal := filepath.Join(e.workDir(t.Request), "ui-ready")
		if err := writeNew(signal, []byte(t.Request)); err != nil {
			if b, err := readSmall(signal, 128); err != nil || string(b) != t.Request {
				_ = c.Close(context.Background())
				return nil, debugUnavailable
			}
		}
		d.session, d.ticket, d.user = domain.CallID(), t, c
		return map[string]any{"session_id": d.session, "workspace_id": t.Workspace, "revision": t.Revision, "lease_seconds": t.Lease, "modules": sources}, nil
	}
	if t.Request != d.ticket.Request || hashJSON(t) != hashJSON(d.ticket) || d.user.Closed() {
		return nil, d.release(debugGone)
	}
	if slices.Contains([]string{"dev_debug_stack", "dev_debug_locals", "dev_debug_step", "dev_debug_continue"}, op) && (arg.Stop == "" || d.stop != arg.Stop) {
		return nil, debugNotStopped
	}
	ok := map[string]any{"session_id": d.session, "accepted": true}
	switch op {
	case "dev_debug_targets":
		targets, err := d.user.Targets(ctx)
		if err != nil {
			return nil, d.problem(err)
		}
		return map[string]any{"targets": targets, "count": len(targets)}, nil
	case "dev_debug_attach":
		if arg.Target == nil {
			return nil, invalid
		}
		target, err := d.user.Attach(ctx, *arg.Target)
		if err != nil {
			return nil, d.problem(err)
		}
		return target, nil
	case "dev_debug_breakpoints":
		if arg.Breakpoints == nil || len(arg.Breakpoints) > 128 {
			return nil, invalid
		}
		var points []onedebug.Breakpoint
		for _, bp := range arg.Breakpoints {
			idx := slices.IndexFunc(t.Sources, func(s debugSource) bool { return s.ID == bp.Module && s.SHA == bp.SHA })
			if idx < 0 || bp.Line < 1 || bp.Line > t.Sources[idx].Lines {
				return nil, denied
			}
			points = append(points, onedebug.Breakpoint{Module: t.Sources[idx].Mapping, Line: bp.Line})
		}
		if err := d.user.SetBreakpoints(ctx, points); err != nil {
			return nil, d.problem(err)
		}
		ok["count"] = len(points)
	case "dev_debug_exceptions":
		if arg.Enabled == nil {
			return nil, invalid
		}
		if err := d.user.SetExceptions(ctx, *arg.Enabled); err != nil {
			return nil, d.problem(err)
		}
		ok["enabled"] = *arg.Enabled
	case "dev_debug_wait":
		ms := arg.Timeout
		if ms == 0 {
			ms = 1000
		}
		if ms < 1 || ms > 10000 {
			return nil, invalid
		}
		// Repeat a lost wait response without minting a second stop ID.
		if d.stop != "" && d.user.Held() {
			return d.stopped(ok, d.event)
		}
		d.stop = ""
		d.event = onedebug.Event{}
		wait, cancel := context.WithTimeout(ctx, time.Duration(ms)*time.Millisecond)
		defer cancel()
		ev, err := d.user.Poll(wait)
		if errors.Is(err, context.DeadlineExceeded) {
			return map[string]any{"event": "timeout"}, nil
		}
		if err != nil {
			return nil, d.problem(err)
		}
		return d.stopped(ok, ev)
	case "dev_debug_stack":
		frames, err := d.user.Stack(ctx)
		if err != nil {
			return nil, d.problem(err)
		}
		if f := d.frameResult(ok, frames); f != nil {
			return nil, d.release(f)
		}
	case "dev_debug_locals":
		if arg.Frame == nil || *arg.Frame < 0 || *arg.Frame >= 256 || len(arg.Names) > 32 {
			return nil, invalid
		}
		for _, name := range arg.Names {
			if !ident.MatchString(name) {
				return nil, invalid
			}
		}
		values, err := d.user.Locals(ctx, *arg.Frame)
		if err != nil {
			return nil, d.problem(err)
		}
		shown := make([]onedebug.Variable, 0, len(values))
		for _, v := range values {
			if len(arg.Names) == 0 {
				v.Value = ""
				v.Readable = false
			} else if !slices.Contains(arg.Names, v.Name) {
				continue
			}
			shown = append(shown, v)
		}
		ok["variables"] = shown
		data, err := json.Marshal(ok)
		if err != nil || len(data) > 96<<10 {
			return nil, quota
		}
	case "dev_debug_step", "dev_debug_continue":
		action := onedebug.Continue
		if op == "dev_debug_step" {
			action = map[string]onedebug.Action{"into": onedebug.StepIn, "over": onedebug.StepOver, "out": onedebug.StepOut}[arg.Action]
			if action == "" {
				return nil, invalid
			}
		}
		if err := d.user.Step(ctx, action); err != nil {
			return nil, d.problem(err)
		}
		d.stop = ""
		d.event = onedebug.Event{}
	default:
		return nil, denied
	}
	return ok, nil
}

func (d *debugManager) stopped(out map[string]any, ev onedebug.Event) (any, *fault) {
	out["event"], out["target_id"] = ev.Kind, ev.TargetID
	if len(ev.Frames) > 0 {
		if f := d.frameResult(out, ev.Frames); f != nil {
			return nil, d.release(f)
		}
		if d.stop == "" {
			d.stop = domain.CallID()
		}
		d.event = ev
		out["stop_id"] = d.stop
	}
	return out, nil
}

// MCP serializes results both as structured content and text. Preserve
// every line and frame even when optional native presentations are huge.
// Extremely long module names are replaced by indices in the module list
// already delivered by dev_debug_open.
func (d *debugManager) frameResult(out map[string]any, frames []onedebug.Frame) *fault {
	shown, f := d.present(frames)
	if f != nil {
		return f
	}
	fits := func() bool {
		b, err := json.Marshal(shown)
		if err != nil {
			return false
		}
		asText, err := json.Marshal(string(b))
		return err == nil && len(b)+len(asText) <= 224<<10
	}
	if !fits() {
		for _, fr := range shown {
			delete(fr, "procedure")
		}
		out["procedures_omitted"] = true
		if !fits() {
			for _, fr := range shown {
				idx := slices.IndexFunc(d.ticket.Sources, func(s debugSource) bool { return s.ID == fr["module_id"] })
				if idx < 0 {
					return debugFailed
				}
				fr["module_index"] = idx
				delete(fr, "module_id")
			}
			out["indexed_modules"] = true
			if !fits() {
				return quota
			}
		}
	}
	out["frames"] = shown
	return nil
}
