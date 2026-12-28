package onedebug

import (
	"context"
	"encoding/base64"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

const targetID = "11111111-1111-4111-8111-111111111111"
const sessionID = "22222222-2222-4222-8222-222222222222"
const instanceID = "33333333-3333-4333-8333-333333333333"
const objectID = "44444444-4444-4444-8444-444444444444"
const propertyID = "d5963243-262e-4398-b4d7-fb16d06484f6"

func approvedModule() Module {
	return Module{Type: "ConfigModule", ObjectID: objectID, PropertyID: propertyID}
}
func selected() Selection {
	return Selection{TargetID: targetID, SessionID: sessionID, InfoBaseInstanceID: instanceID}
}
func response(body string) string { return `<response xmlns="` + baseNS + `">` + body + `</response>` }
func targetXML() string {
	return `<id>` + targetID + `</id><seanceId>` + sessionID + `</seanceId><seanceNo>7</seanceNo><infoBaseInstanceID>` + instanceID + `</infoBaseInstanceID><infoBaseAlias>DefAlias</infoBaseAlias><targetType>ManagedClient</targetType>`
}
func frameXML(obj string) string {
	return `<callStack><moduleID><type>ConfigModule</type><URL/><extensionName/><objectID>` + obj + `</objectID><propertyID>` + propertyID + `</propertyID><extId>0</extId></moduleID><lineNo>12</lineNo><presentation>` + base64.StdEncoding.EncodeToString([]byte("Тест.Метод")) + `</presentation></callStack>`
}
func stopXML(obj string) string {
	return `<result><cmdID>CallStackFormed</cmdID><targetID>` + targetXML() + `</targetID><stopByBP>true</stopByBP>` + frameXML(obj) + `</result>`
}

type broker struct {
	mu           sync.Mutex
	commands     []string
	bodies       []string
	events       []string
	fail         string
	localsAsync  bool
	emptyAttach  bool
	refuseAttach bool
	server       *httptest.Server
}

func newBroker(t *testing.T) *broker {
	t.Helper()
	b := &broker{}
	b.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		defer b.mu.Unlock()
		cmd := r.URL.Query().Get("cmd")
		body, _ := io.ReadAll(r.Body)
		b.commands = append(b.commands, cmd)
		b.bodies = append(b.bodies, string(body))
		if r.URL.Path != "/e1crdbg/rdbg" || r.Method != "POST" || r.UserAgent() != "1CV8" {
			t.Errorf("unexpected native request: %s %s", r.Method, r.URL)
		}
		if cmd == b.fail {
			http.Error(w, "sensitive server diagnostic", 500)
			return
		}
		out := ""
		switch cmd {
		case "attachDebugUI":
			out = `<result>registered</result>`
		case "attachDetachDbgTargets":
			if b.emptyAttach {
				w.WriteHeader(http.StatusOK)
				return
			}
			if b.refuseAttach {
				out = `<result>false</result>`
				break
			}
			out = `<result>true</result>`
		case "getDbgTargets":
			out = `<id>` + targetXML() + `</id>`
		case "pingDebugUIParams":
			if len(b.events) > 0 {
				out = b.events[0]
				b.events = b.events[1:]
			}
		case "getCallStack":
			out = frameXML(objectID)
		case "evalLocalVariables":
			var n node
			if e := xml.Unmarshal(body, &n); e != nil {
				t.Error(e)
			}
			id := n.child("expr").child("srcCalcInfo").value("expressionResultID")
			result := `<evalResultState>correctly</evalResultState><expressionResultID>` + id + `</expressionResultID><errorOccurred>false</errorOccurred><calculationResult><viewInterface>Context</viewInterface><valueOfContextPropInfo><propInfo><propName>Число</propName><isReaded>true</isReaded></propInfo><valueInfo><typeName>Number</typeName><pres>NDI=</pres></valueInfo></valueOfContextPropInfo></calculationResult>`
			if b.localsAsync {
				b.events = append(b.events, `<result><cmdID>ExprEvaluated</cmdID><targetID>`+targetXML()+`</targetID><evalExprResBaseData>`+result+`</evalExprResBaseData></result>`)
			} else {
				out = `<result>` + result + `</result>`
			}
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, response(out))
	}))
	t.Cleanup(b.server.Close)
	return b
}
func (b *broker) queue(s string) { b.mu.Lock(); defer b.mu.Unlock(); b.events = append(b.events, s) }
func (b *broker) snapshot() ([]string, []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.commands...), append([]string(nil), b.bodies...)
}
func connected(t *testing.T, b *broker) *Client {
	t.Helper()
	c, e := New(Config{Endpoint: b.server.URL, InfoBaseAlias: "DefAlias", Modules: []Module{approvedModule()}})
	if e != nil {
		t.Fatal(e)
	}
	if e = c.Connect(context.Background()); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}
func attach(t *testing.T, c *Client) {
	t.Helper()
	if _, e := c.Attach(context.Background(), selected()); e != nil {
		t.Fatal(e)
	}
}
func stopped(t *testing.T, c *Client, b *broker) {
	t.Helper()
	b.queue(stopXML(objectID))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ev, e := c.Poll(ctx)
	if e != nil || ev.Kind != "stopped" {
		t.Fatalf("stop: %+v %v", ev, e)
	}
}

func TestEndpointAndModuleScope(t *testing.T) {
	for _, endpoint := range []string{"http://example.com:1550", "http://192.168.1.1:1550", "https://127.0.0.1:1550", "http://127.0.0.1", "http://127.0.0.1:1550/path", "http://u:p@127.0.0.1:1550", "http://127.0.0.1:1550?cmd=x"} {
		if _, e := New(Config{Endpoint: endpoint, InfoBaseAlias: "DefAlias", Modules: []Module{approvedModule()}}); e == nil {
			t.Errorf("accepted %s", endpoint)
		}
	}
	c, e := New(Config{Endpoint: "http://localhost:1550", InfoBaseAlias: "DefAlias", Modules: []Module{approvedModule()}})
	if e != nil {
		t.Fatal(e)
	}
	if c.endpoint != "http://127.0.0.1:1550" {
		t.Fatal("localhost was not pinned")
	}
	_ = c.Close(context.Background())
	if _, e = New(Config{Endpoint: "http://127.0.0.1:1550", InfoBaseAlias: "DefAlias"}); e == nil {
		t.Fatal("accepted empty module scope")
	}
}
func TestExplicitSelectionAndNoEval(t *testing.T) {
	b := newBroker(t)
	c := connected(t, b)
	ctx := context.Background()
	wrong := selected()
	wrong.SessionID = instanceID
	if _, e := c.Attach(ctx, wrong); e == nil {
		t.Fatal("wrong session accepted")
	}
	if _, e := c.Attach(ctx, selected()); e != nil {
		t.Fatal(e)
	}
	bad := approvedModule()
	bad.ObjectID = targetID
	if e := c.SetBreakpoints(ctx, []Breakpoint{{Module: bad, Line: 12}}); e == nil {
		t.Fatal("unapproved module accepted")
	}
	if e := c.SetBreakpoints(ctx, []Breakpoint{{Module: approvedModule(), Line: 12}}); e != nil {
		t.Fatal(e)
	}
	if e := c.SetExceptions(ctx, true); e != nil {
		t.Fatal(e)
	}
	if e := c.Step(ctx, Continue); e != ErrNotStopped {
		t.Fatalf("step while running: %v", e)
	}
	stopped(t, c, b)
	frames, e := c.Stack(ctx)
	if e != nil || len(frames) != 1 || frames[0].Line != 12 || frames[0].Presentation != "Тест.Метод" {
		t.Fatalf("stack %+v %v", frames, e)
	}
	for _, async := range []bool{false, true} {
		b.mu.Lock()
		b.localsAsync = async
		b.mu.Unlock()
		vars, e := c.Locals(ctx, 0)
		if e != nil || len(vars) != 1 || vars[0].Name != "Число" || vars[0].Value != "42" {
			t.Fatalf("locals async=%v: %+v %v", async, vars, e)
		}
	}
	if e = c.Step(ctx, StepOver); e != nil {
		t.Fatal(e)
	}
	if _, e = c.Locals(ctx, 0); e != ErrNotStopped {
		t.Fatalf("stale frame: %v", e)
	}
	if e = c.Close(ctx); e != nil {
		t.Fatal(e)
	}
	commands, bodies := b.snapshot()
	for i, cmd := range commands {
		if cmd == "evalExpr" {
			t.Fatal("expression evaluation emitted")
		}
		if cmd == "evalLocalVariables" && (strings.Contains(bodies[i], "calcItem") || strings.Contains(bodies[i], "<expression>")) {
			t.Fatal("locals request contains expression")
		}
	}
	want := []string{"setBreakpoints", "setBreakOnRTE", "step", "attachDetachDbgTargets", "detachDebugUI"}
	if strings.Join(commands[len(commands)-5:], ",") != strings.Join(want, ",") {
		t.Fatalf("rescue order %v", commands)
	}
}
func TestOutOfScopeStopResumesWithoutData(t *testing.T) {
	b := newBroker(t)
	c := connected(t, b)
	attach(t, c)
	b.queue(stopXML(targetID))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	ev, e := c.Poll(ctx)
	if e != nil || ev.Kind != "out_of_scope_resumed" || len(ev.Frames) != 0 {
		t.Fatalf("scope: %+v %v", ev, e)
	}
	if _, e = c.Stack(ctx); e != ErrNotStopped {
		t.Fatalf("out of scope stack: %v", e)
	}
}
func TestIdleLeaseDetaches(t *testing.T) {
	b := newBroker(t)
	c, e := New(Config{Endpoint: b.server.URL, InfoBaseAlias: "DefAlias", Modules: []Module{approvedModule()}, Lease: time.Second})
	if e != nil {
		t.Fatal(e)
	}
	if e = c.Connect(context.Background()); e != nil {
		t.Fatal(e)
	}
	attach(t, c)
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		t.Fatal("idle watchdog did not close")
	}
	if e = c.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	cmds, _ := b.snapshot()
	if cmds[len(cmds)-1] != "detachDebugUI" {
		t.Fatalf("idle rescue incomplete: %v", cmds)
	}
}
func TestHeartbeatFailureRescues(t *testing.T) {
	b := newBroker(t)
	c := connected(t, b)
	attach(t, c)
	b.mu.Lock()
	b.fail = "pingDebugUIParams"
	b.mu.Unlock()
	select {
	case <-c.done:
	case <-time.After(2 * time.Second):
		t.Fatal("heartbeat failure did not close")
	}
	if e := c.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	cmds, _ := b.snapshot()
	if cmds[len(cmds)-1] != "detachDebugUI" {
		t.Fatal(cmds)
	}
}
func TestExternalMapping(t *testing.T) {
	m, e := ExternalModule(`D:\test copy\Проверка.epf`, objectID, propertyID)
	if e != nil {
		t.Fatal(e)
	}
	if m.Type != "ExtMDModule" || m.URL != "file://D:/test copy/Проверка.epf" {
		t.Fatalf("mapping %+v", m)
	}
	for _, p := range []string{`\\server\share\x.epf`, `D:\..\x.epf`, `x.epf`, `D:\x.txt`, `D:\x.epf?x`, `D:\x%2eepf`} {
		if _, e = ExternalModule(p, objectID, propertyID); e == nil {
			t.Errorf("accepted external %q", p)
		}
	}
}

// TestNativeBroker is opt-in. It never starts processes or attaches any target.
// Run ONLY against a dedicated operator-started empty loopback dbgs broker.
func TestNativeBroker(t *testing.T) {
	endpoint := os.Getenv("ONEDEBUG_TEST_BROKER")
	if endpoint == "" {
		t.Skip("ONEDEBUG_TEST_BROKER is unset; native broker check not run")
	}
	c, e := New(Config{Endpoint: endpoint, InfoBaseAlias: "DefAlias", Modules: []Module{approvedModule()}})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if e = c.Connect(ctx); e != nil {
		t.Fatal(e)
	}
	defer c.Close(context.Background())
	ts, e := c.Targets(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if len(ts) != 0 {
		t.Fatalf("expected dedicated empty broker; found %d targets; none were attached", len(ts))
	}
	if e = c.Close(ctx); e != nil {
		t.Fatal(e)
	}
	t.Log("native attachDebugUI / empty targets / detachDebugUI passed; interactive operations NOT tested")
}

func TestNative827SparseEventsAndAttach(t *testing.T) {
	b := newBroker(t)
	b.mu.Lock()
	b.emptyAttach = true
	b.mu.Unlock()
	c := connected(t, b)
	attach(t, c)
	native := strings.NewReplacer("<type>ConfigModule</type>", "", "<URL/>", "", "<extensionName/>", "", "<extId>0</extId>", "", "CallStackFormed", "callStackFormed").Replace(stopXML(objectID))
	b.queue(native)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ev, err := c.Poll(ctx)
	if err != nil || ev.Kind != "stopped" || len(ev.Frames) != 1 || ev.Frames[0].Module != approvedModule() {
		t.Fatalf("sparse frame: %#v %v", ev, err)
	}
	if err = c.Step(ctx, Continue); err != nil {
		t.Fatal(err)
	}
	b.queue(strings.Replace(native, "callStackFormed", "rteProcessing", 1))
	ev, err = c.Poll(ctx)
	if err != nil || ev.Kind != "exception" {
		t.Fatalf("exception: %#v %v", ev, err)
	}
	if err = c.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
func TestExplicitRefusalOfTarget(t *testing.T) {
	b := newBroker(t)
	b.mu.Lock()
	b.refuseAttach = true
	b.mu.Unlock()
	c := connected(t, b)
	if _, err := c.Attach(context.Background(), selected()); err == nil {
		t.Fatal("refusal accepted")
	}
}

func TestNativeStoppedStackAndExceptionAreOneStop(t *testing.T) {
	b := newBroker(t)
	c := connected(t, b)
	attach(t, c)
	caller := frameXML(objectID)
	active := strings.Replace(caller, "<lineNo>12", "<lineNo>26", 1)
	stack := strings.Replace(strings.Replace(stopXML(objectID), "CallStackFormed", "callStackFormed", 1), caller, caller+active, 1)
	exception := strings.Replace(stack, "callStackFormed", "rteProcessing", 1)
	b.queue(stack + exception)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got, err := c.Poll(ctx)
	if err != nil || got.Kind != "exception" || len(got.Frames) != 2 || got.Frames[0].Index != 0 || got.Frames[0].Line != 26 || got.Frames[1].Line != 12 {
		t.Fatalf("unexpected stop: %+v %v", got, err)
	}
	got.Frames[0].Line = 99
	frames, err := c.Stack(ctx)
	if err != nil || frames[0].Line != 26 {
		t.Fatal("stack was mutated")
	}
	if err = c.Step(ctx, StepIn); err != nil {
		t.Fatal(err)
	}
	b.queue(stopXML(objectID))
	next, err := c.Poll(ctx)
	if err != nil || next.Kind != "stopped" || len(next.Frames) != 1 || next.Frames[0].Line != 12 {
		t.Fatalf("left a duplicate stop: %+v %v", next, err)
	}
	commands, bodies := b.snapshot()
	stepped := false
	for i, name := range commands {
		if name == "getCallStack" {
			t.Fatal("stack should be bound to the current native stop")
		}
		if name == "step" {
			stepped = strings.Contains(bodies[i], ">StepIn</action>") && strings.Contains(bodies[i], ">false</simple>")
		}
	}
	if !stepped {
		t.Fatal("native step needs simple=false")
	}
}

func TestExceptionCoalescingBoundToTargetAndPosition(t *testing.T) {
	decode := func(x string) node {
		var n node
		if err := xml.Unmarshal([]byte(x), &n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	first := decode(stopXML(objectID))
	rte := strings.Replace(stopXML(objectID), "CallStackFormed", "rteProcessing", 1)
	if !sameException(first, decode(rte)) {
		t.Fatal("matched events not recognized")
	}
	for _, other := range []string{
		strings.Replace(rte, "<lineNo>12", "<lineNo>99", 1),
		strings.Replace(rte, objectID, propertyID, 1),
		strings.Replace(rte, targetID, instanceID, 1),
		strings.Replace(rte, sessionID, instanceID, 1),
		strings.Replace(rte, instanceID, sessionID, 1),
		stopXML(objectID),
	} {
		if sameException(first, decode(other)) {
			t.Fatal("unrelated stops merged")
		}
	}
}
