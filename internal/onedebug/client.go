package onedebug

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var hashPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
var ErrClosed = errors.New("debugger is closed; reconnect requires a new client")
var ErrNotStopped = errors.New("selected target is not stopped in an approved module")

// Client serializes native operations. Connect starts a heartbeat and idle
// watchdog. Always Close it, including when its owner transport disconnects.
type Client struct {
	mu                                    sync.Mutex
	cfg                                   Config
	endpoint, ui                          string
	http                                  *http.Client
	registered, attached, closed, stopped bool
	selection                             Selection
	frames                                []Frame
	lastUse                               time.Time
	events                                chan Event
	done                                  chan struct{}
	closeErr                              error
	stopPolling                           context.CancelFunc
	results                               map[string]chan node
}

func New(cfg Config) (*Client, error) {
	u, e := url.Parse(cfg.Endpoint)
	if e != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("endpoint must be a plain loopback HTTP origin with an explicit port")
	}
	ip := net.ParseIP(u.Hostname())
	if u.Hostname() == "localhost" {
		// Pin the reserved hostname, without consulting DNS or hosts files.
		ip = net.ParseIP("127.0.0.1")
		u.Host = net.JoinHostPort("127.0.0.1", u.Port())
		cfg.Endpoint = u.String()
	}
	port, e := strconv.Atoi(u.Port())
	if ip == nil || !ip.IsLoopback() || e != nil || port < 1 || port > 65535 {
		return nil, errors.New("endpoint requires a literal loopback address and valid explicit port")
	}
	if strings.TrimSpace(cfg.InfoBaseAlias) == "" || len(cfg.InfoBaseAlias) > 256 {
		return nil, errors.New("explicit infobase alias required")
	}
	if len(cfg.Modules) == 0 || len(cfg.Modules) > 128 {
		return nil, errors.New("one to 128 approved modules required")
	}
	cfg.Modules = append([]Module(nil), cfg.Modules...)
	for _, m := range cfg.Modules {
		if err := validateModule(m); err != nil {
			return nil, err
		}
	}
	if cfg.Lease == 0 {
		cfg.Lease = time.Minute
	}
	if cfg.Lease < time.Second || cfg.Lease > 2*time.Minute {
		return nil, errors.New("lease must be between one second and two minutes")
	}
	tr := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 2 * time.Second}).DialContext, DisableKeepAlives: false, MaxConnsPerHost: 2, ResponseHeaderTimeout: 35 * time.Second}
	h := &http.Client{Transport: tr, Timeout: 36 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("debugger redirects prohibited") }}
	return &Client{cfg: cfg, endpoint: strings.TrimRight(cfg.Endpoint, "/"), ui: newID(), http: h, events: make(chan Event, 64), done: make(chan struct{}), results: make(map[string]chan node)}, nil
}
func validateModule(m Module) error {
	if m.Type != "ConfigModule" && m.Type != "ExtensionModule" && m.Type != "ExtMDModule" {
		return errors.New("only configuration, extension and explicitly mapped external modules are supported")
	}
	if !uuidPattern.MatchString(m.ObjectID) || !uuidPattern.MatchString(m.PropertyID) || m.ExtID < 0 || len(m.ExtensionName) > 256 || (m.Version != "" && !hashPattern.MatchString(m.Version)) {
		return errors.New("invalid approved native module identity")
	}
	if m.Type == "ExtMDModule" {
		if !validExternalURL(m.URL) || m.ExtensionName != "" {
			return errors.New("external module requires an explicit local Windows EPF/ERF file URL")
		}
	} else if m.URL != "" {
		return errors.New("only external modules may specify a file URL")
	}
	if m.Type == "ExtensionModule" && m.ExtensionName == "" {
		return errors.New("extension module requires its exact extension name")
	}
	return nil
}
func newID() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	b[6] = (b[6] & 15) | 64
	b[8] = (b[8] & 63) | 128
	s := hex.EncodeToString(b[:])
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}
func (c *Client) ready(requireTarget bool) error {
	if c.closed {
		return ErrClosed
	}
	if !c.registered {
		return errors.New("Connect must succeed first")
	}
	if requireTarget && !c.attached {
		return errors.New("explicit target attachment required")
	}
	c.lastUse = time.Now()
	return nil
}

func (c *Client) Connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if c.registered {
		return errors.New("already connected")
	}
	c.registered = true // The request may succeed even if its response is lost.
	r, e := c.call(ctx, "attachDebugUI", el(reqNS, "options", "", el(reqNS, "foregroundAbility", "false")))
	if e != nil {
		c.rescueLocked()
		return e
	}
	if r.value("result") != "registered" {
		// Known refusals did not register us; an unknown/missing result leaves
		// ownership uncertain and must be cleaned up using our unique UI ID.
		if safeRegistration(r.value("result")) == "unexpected result" {
			c.rescueLocked()
		} else {
			c.registered = false
		}
		return fmt.Errorf("debug UI registration refused: %s", safeRegistration(r.value("result")))
	}
	c.registered = true
	c.lastUse = time.Now()
	// An empty set explicitly disables server-side automatic attachment.
	if _, e = c.call(ctx, "setAutoAttachSettings", el(reqNS, "autoAttachSettings", "")); e != nil {
		c.rescueLocked()
		return e
	}
	pollCtx, stop := context.WithCancel(context.Background())
	c.stopPolling = stop
	go c.heartbeat(pollCtx)
	go c.watchLease()
	return nil
}
func safeRegistration(s string) string {
	switch s {
	case "credentialsRequired", "fullCredentialsRequired", "ibInDebug", "notRegistered", "unknown":
		return s
	}
	return "unexpected result"
}
func (c *Client) Targets(ctx context.Context) ([]Target, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(false); e != nil {
		return nil, e
	}
	return c.targetsLocked(ctx)
}
func (c *Client) targetsLocked(ctx context.Context) ([]Target, error) {
	r, e := c.call(ctx, "getDbgTargets")
	if e != nil {
		c.rescueLocked()
		return nil, e
	}
	if len(r.all("id")) > 256 {
		c.rescueLocked()
		return nil, errors.New("target discovery exceeds limit")
	}
	var out []Target
	for _, n := range r.all("id") {
		t := parseTarget(n)
		if t.InfoBaseAlias == c.cfg.InfoBaseAlias && validSelection(t.Selection) {
			out = append(out, t)
		}
	}
	return out, nil
}
func validSelection(s Selection) bool {
	return uuidPattern.MatchString(s.TargetID) && uuidPattern.MatchString(s.SessionID) && uuidPattern.MatchString(s.InfoBaseInstanceID)
}
func (c *Client) Attach(ctx context.Context, s Selection) (Target, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(false); e != nil {
		return Target{}, e
	}
	if c.selection.TargetID != "" {
		return Target{}, errors.New("a target was already selected; create a new client to select another")
	}
	if !validSelection(s) {
		return Target{}, errors.New("target, session and infobase instance UUIDs required")
	}
	ts, e := c.targetsLocked(ctx)
	if e != nil {
		return Target{}, e
	}
	var chosen Target
	found := false
	for _, t := range ts {
		if t.Selection == s {
			chosen = t
			found = true
			break
		}
	}
	if !found {
		return Target{}, errors.New("selected target/session/instance is not available in the configured infobase")
	}
	c.selection = s
	c.attached = true // Rescue this exact target if attachment's response is lost.
	r, e := c.call(ctx, "attachDetachDbgTargets", el(reqNS, "attach", "true"), targetNode("id", s.TargetID))
	if e != nil {
		c.rescueLocked()
		return Target{}, e
	}
	// On dbgs 8.3.27 a successful attach/detach returns HTTP 200
	// without an XML document. An explicit negative response is an error.
	if r.XMLName.Local != "" && r.value("result") != "true" {
		c.rescueLocked()
		return Target{}, errors.New("target attachment refused")
	}
	c.selection = s
	c.attached = true
	return chosen, nil
}
func (c *Client) allowed(m Module) bool {
	for _, a := range c.cfg.Modules {
		if a.Type == m.Type && a.URL == m.URL && a.ExtensionName == m.ExtensionName && strings.EqualFold(a.ObjectID, m.ObjectID) && strings.EqualFold(a.PropertyID, m.PropertyID) && a.ExtID == m.ExtID && (a.Version == "" || strings.EqualFold(a.Version, m.Version)) {
			return true
		}
	}
	return false
}

// SetBreakpoints replaces the complete workspace. Conditions and logpoints
// cannot be represented, so no expression reaches the native protocol.
func (c *Client) SetBreakpoints(ctx context.Context, bps []Breakpoint) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(true); e != nil {
		return e
	}
	if len(bps) > 512 {
		return errors.New("too many breakpoints")
	}
	group := map[Module][]node{}
	order := []Module{}
	for _, bp := range bps {
		if !c.allowed(bp.Module) || bp.Line < 1 || bp.Line > 10000000 {
			return errors.New("breakpoint is outside approved module/line scope")
		}
		if _, ok := group[bp.Module]; !ok {
			order = append(order, bp.Module)
		}
		group[bp.Module] = append(group[bp.Module], el(bpNS, "bpInfo", "", el(bpNS, "line", strconv.Itoa(bp.Line)), el(bpNS, "isActive", "true"), el(bpNS, "breakOnCondition", "false"), el(bpNS, "breakOnParentMethod", "false"), el(bpNS, "breakOnHitCount", "false"), el(bpNS, "hitCountVariant", "0"), el(bpNS, "hitCount", "0"), el(bpNS, "showOutputMessage", "false"), el(bpNS, "putStackTrace", "false"), el(bpNS, "putHitCount", "false"), el(bpNS, "continueExecution", "false"), el(bpNS, "temp", "false"), el(bpNS, "user", "true")))
	}
	var workspace []node
	for _, m := range order {
		ch := append([]node{moduleNode("id", m, bpNS)}, group[m]...)
		workspace = append(workspace, el(bpNS, "moduleBPInfo", "", ch...))
	}
	_, e := c.call(ctx, "setBreakpoints", el(reqNS, "bpWorkspace", "", workspace...))
	if e != nil {
		c.rescueLocked()
	}
	return e
}
func (c *Client) SetExceptions(ctx context.Context, enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(true); e != nil {
		return e
	}
	_, e := c.call(ctx, "setBreakOnRTE", el(reqNS, "state", "", el(rteNS, "stopOnErrors", strconv.FormatBool(enabled)), el(rteNS, "analyzeErrorStr", "false")))
	if e != nil {
		c.rescueLocked()
	}
	return e
}
func (c *Client) Step(ctx context.Context, a Action) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(true); e != nil {
		return e
	}
	if !c.stopped {
		return ErrNotStopped
	}
	switch a {
	case Continue, StepIn, StepOut, StepOver:
	default:
		return errors.New("unsupported step action")
	}
	e := c.stepLocked(ctx, a)
	if e != nil {
		c.rescueLocked()
	}
	return e
}
func (c *Client) stepLocked(ctx context.Context, a Action) error {
	_, e := c.call(ctx, "step", targetNode("targetID", c.selection.TargetID), el(reqNS, "action", string(a)), el(reqNS, "simple", "false"))
	if e == nil {
		c.stopped = false
		c.frames = nil
		clear(c.results)
	}
	return e
}

// Poll waits for the next scoped event. Cancellation does not itself close the
// debugger; the owner must call Close when its MCP/session transport closes.
func (c *Client) Poll(ctx context.Context) (Event, error) {
	c.mu.Lock()
	e := c.ready(false)
	c.mu.Unlock()
	if e != nil {
		return Event{}, e
	}
	select {
	case ev := <-c.events:
		return ev, nil
	case <-c.done:
		return Event{}, ErrClosed
	case <-ctx.Done():
		return Event{}, ctx.Err()
	}
}
func (c *Client) emit(ev Event) {
	select {
	case c.events <- ev:
	default:
		c.rescueLocked()
	}
}

// The native broker holds pingDebugUIParams open when no event is
// available. It must not occupy the command lock or block lease expiry.
func (c *Client) heartbeat(ctx context.Context) {
	tick := time.NewTicker(120 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		r, err := c.call(ctx, "pingDebugUIParams")
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return
		}
		if err == nil {
			events := r.all("result")
			for i, n := range events {
				// dbgs emits a stack and its RTE together. Emit just the
				// exception for the matching stop, never a stale extra stop.
				if i+1 < len(events) && sameException(n, events[i+1]) {
					continue
				}
				if err = c.eventLocked(n); err != nil {
					break
				}
			}
		}
		if err != nil {
			c.rescueLocked()
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()
	}
}
func (c *Client) watchLease() {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-tick.C:
		}
		c.mu.Lock()
		if !c.closed && time.Since(c.lastUse) > c.cfg.Lease {
			c.rescueLocked()
		}
		c.mu.Unlock()
	}
}
func sameException(stack, exception node) bool {
	if !strings.EqualFold(stack.value("cmdID"), "callStackFormed") || !strings.EqualFold(exception.value("cmdID"), "rteProcessing") {
		return false
	}
	if parseTarget(stack.child("targetID")).Selection != parseTarget(exception.child("targetID")).Selection {
		return false
	}
	a, b := stack.all("callStack"), exception.all("callStack")
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	for i, fr := range a {
		if fr.value("lineNo") != b[i].value("lineNo") || parseModule(fr.child("moduleID")) != parseModule(b[i].child("moduleID")) {
			return false
		}
	}
	return true
}

func (c *Client) eventLocked(n node) error {
	if c.closed {
		return ErrClosed
	}
	t := parseTarget(n.child("targetID"))
	if t.TargetID == "" {
		return nil
	}
	if !c.attached || t.TargetID != c.selection.TargetID {
		return nil
	}
	if t.SessionID != "" && t.SessionID != c.selection.SessionID {
		return errors.New("selected session identity changed")
	}
	if t.InfoBaseInstanceID != "" && t.InfoBaseInstanceID != c.selection.InfoBaseInstanceID {
		return errors.New("selected infobase identity changed")
	}
	// Native 8.3.27 command IDs begin in lower case. Some protocol
	// serializers use the enum's upper-camel spelling instead.
	cmd := strings.ToLower(n.value("cmdID"))
	switch cmd {
	case "callstackformed", "rteprocessing":
		if n.value("sendMessageOnly") == "true" || n.value("sendHitCounterOnly") == "true" {
			return nil
		}
		frames, e := c.parseFrames(n.all("callStack"))
		if e != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			e = c.stepLocked(ctx, Continue)
			cancel()
			if e != nil {
				return e
			}
			c.emit(Event{Kind: "out_of_scope_resumed", TargetID: t.TargetID})
			return nil
		}
		if len(frames) == 0 {
			return errors.New("stop event has no verifiable module")
		}
		c.stopped = true
		c.frames = frames
		kind := "stopped"
		if cmd == "rteprocessing" {
			kind = "exception"
		}
		c.emit(Event{Kind: kind, TargetID: t.TargetID, Frames: append([]Frame(nil), frames...)})
	case "exprevaluated":
		r := n.child("evalExprResBaseData")
		id := r.value("expressionResultID")
		if ready, ok := c.results[id]; ok {
			select {
			case ready <- r:
			default:
			}
		}
	case "targetquit":
		c.attached = false
		c.stopped = false
		c.frames = nil
		c.emit(Event{Kind: "target_exited", TargetID: t.TargetID})
	}
	return nil
}
func (c *Client) parseFrames(ns []node) ([]Frame, error) {
	if len(ns) > 256 {
		return nil, errors.New("stack exceeds limit")
	}
	frames := make([]Frame, 0, len(ns))
	// dbgs serializes the oldest caller first. The debugger and native
	// stackLevel both present the active frame at index zero.
	for i := range ns {
		n := ns[len(ns)-1-i]
		m := parseModule(n.child("moduleID"))
		if !c.allowed(m) {
			return nil, errors.New("stack contains an unapproved module")
		}
		frames = append(frames, Frame{Index: i, Module: m, Line: num(n.value("lineNo")), Presentation: decoded(n.value("presentation"))})
	}
	return frames, nil
}
func (c *Client) Stack(ctx context.Context) ([]Frame, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.ready(true); e != nil {
		return nil, e
	}
	if !c.stopped {
		return nil, ErrNotStopped
	}
	// The platform delivers the complete, identity-checked call stack in
	// the stop event. Until the next step its frame indices are immutable.
	// Re-requesting it can also emit a second stop for the same location.
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return append([]Frame(nil), c.frames...), nil
}

// Close is idempotent and attempts every rescue operation even if one fails.
// A returned error means manual inspection/resume in Designer/EDT is required.
func (c *Client) Close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return c.closeErr
	}
	// Transport cancellation must not cancel the attempt to release the target.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 6*time.Second)
	defer cancel()
	return c.closeLocked(cleanup)
}
func (c *Client) rescueLocked() {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	_ = c.closeLocked(ctx)
}
func (c *Client) closeLocked(ctx context.Context) error {
	if c.closed {
		return c.closeErr
	}
	c.closed = true
	close(c.done)
	if c.stopPolling != nil {
		c.stopPolling()
	}
	var errs []error
	// Reserve a bounded opportunity for EVERY operation. A black-holed first
	// request must not consume the whole rescue budget before resume/detach.
	cleanupCall := func(cmd string, fields ...node) {
		attempt, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if _, e := c.call(attempt, cmd, fields...); e != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cmd, e))
		}
	}
	if c.registered {
		cleanupCall("setBreakpoints", el(reqNS, "bpWorkspace", ""))
		cleanupCall("setBreakOnRTE", el(reqNS, "state", "", el(rteNS, "stopOnErrors", "false"), el(rteNS, "analyzeErrorStr", "false")))
		if c.attached {
			// Continue is intentional even if no stop notification was received:
			// a disconnect may race a breakpoint already reached on the server.
			cleanupCall("step", targetNode("targetID", c.selection.TargetID), el(reqNS, "action", string(Continue)), el(reqNS, "simple", "false"))
			cleanupCall("attachDetachDbgTargets", el(reqNS, "attach", "false"), targetNode("id", c.selection.TargetID))
		}
		cleanupCall("detachDebugUI")
	}
	c.registered = false
	c.attached = false
	c.stopped = false
	c.frames = nil
	clear(c.results)
	c.http.CloseIdleConnections()
	c.closeErr = errors.Join(errs...)
	return c.closeErr
}

// Closed reports whether the lease expired or the transport shut down
// without extending the lease.
func (c *Client) Closed() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.closed }

// Held checks whether the selected target still has an outstanding stop.
// A client polling to recover a lost event is an active user of the lease.
func (c *Client) Held() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ready(true) == nil && c.stopped
}
