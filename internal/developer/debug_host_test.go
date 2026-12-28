package developer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"time"

	"encoding/binary"
	"onec-mcp/internal/onedebug"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNativeDebugAddressEncoding(t *testing.T) {
	const addr = "127.0.0.1:49600"
	wide := []byte{0xff, 0xfe}
	for _, r := range addr + "\r\n" {
		wide = binary.LittleEndian.AppendUint16(wide, uint16(r))
	}
	for _, raw := range [][]byte{wide, []byte(addr), []byte("\ufeff" + addr + "\r\n")} {
		if brokerAddress(raw) != addr {
			t.Fatal("unreadable native broker address")
		}
	}
	for _, raw := range [][]byte{wide[:len(wide)-1], append(slices.Clone(wide), 0, 0), append(slices.Clone(wide), 1, 1)} {
		if brokerAddress(raw) != "" {
			t.Fatal("malformed wide address accepted")
		}
	}
}
func TestManagedModuleBoundToRevisionAndExplicitOptIn(t *testing.T) {
	e := &Engine{c: config{Root: fixtureDir(t)}}
	h := head{Request: "case"}
	path := filepath.Join(e.workDir(h.Request), "src", filepath.FromSlash(managedPath))
	must(t, os.MkdirAll(filepath.Dir(path), 0700))
	src := []byte("Процедура Начало()\r\nКонецПроцедуры\r\n")
	must(t, os.WriteFile(path, src, 0600))
	sel := tree{"Configuration.xml": []byte(`<MetaDataObject><Configuration uuid="12345678-1234-4321-9123-123456789012"/></MetaDataObject>`)}
	if out, f := e.debugSources(h, sel, false); f != nil || len(out) != 0 {
		t.Fatal("implicitly exposed")
	}
	if _, f := e.debugSources(h, sel, true); f != unavailable {
		t.Fatal("unbound source", f)
	}
	rev := e.revision(h)
	h.ManagedSHA = sum(src)
	if rev == e.revision(h) {
		t.Fatal("source omitted from revision")
	}
	out, f := e.debugSources(h, sel, true)
	if f != nil || len(out) != 1 || out[0].SHA != h.ManagedSHA || out[0].Lines != 3 || out[0].Mapping.Type != "ConfigModule" {
		t.Fatal(out, f)
	}
	must(t, os.WriteFile(path, []byte("changed"), 0600))
	if _, f = e.debugSources(h, sel, true); f != stale {
		t.Fatal("changed export accepted", f)
	}
}

func TestDebuggerOptInIsSeparate(t *testing.T) {
	e := personalFixture(t, nil)
	for _, tool := range debugTools {
		if slices.Contains(e.Tools(), tool) {
			t.Fatal("default debug tool", tool)
		}
		if _, f := e.Call(t.Context(), tool, Input{Target: e.c.Target}); f != denied {
			t.Fatal(tool, f)
		}
	}
	if f := DebugHost(t.Context(), e.path, DebugOptions{Lease: 5, Startup: "/F other"}, nil); f != invalid {
		t.Fatal(f)
	}
}

func TestDebugStopFitsDoubleEncodedMCPAndKeepsToken(t *testing.T) {
	m := onedebug.Module{Type: "ConfigModule", ObjectID: "02487e81-8033-4f2e-91f9-52314585c009", PropertyID: "d5963243-262e-4398-b4d7-fb16d06484f6"}
	for _, n := range []int{64, 256} {
		id := "ОбщийМодуль.Демо"
		if n > 64 {
			id = "Документ." + strings.Repeat("К", 128) + ".Форма." + strings.Repeat("Т", 128)
		}
		d := debugManager{ticket: debugTicket{Sources: []debugSource{{ID: id, Lines: 1000, Mapping: m}}}}
		ev := onedebug.Event{Kind: "stopped", TargetID: m.ObjectID}
		for i := 0; i < n; i++ {
			ev.Frames = append(ev.Frames, onedebug.Frame{Index: i, Line: i + 1, Module: m, Presentation: strings.Repeat("x\\\"<", 1024)})
		}
		token := ""
		for range 2 {
			got, f := d.stopped(map[string]any{"accepted": true}, ev)
			if f != nil {
				t.Fatal(f)
			}
			res := got.(map[string]any)
			if token == "" {
				token = res["stop_id"].(string)
			}
			if token == "" || res["stop_id"] != token || res["procedures_omitted"] != true {
				t.Fatal("missing or changed token")
			}
			fr := res["frames"].([]map[string]any)
			if len(fr) != n {
				t.Fatal("missing frames")
			}
			for i, b := range fr {
				if b["line"] != i+1 || b["frame"] != i || (b["module_id"] != id && b["module_index"] != 0) {
					t.Fatal(i)
				}
			}
			raw, err := json.Marshal(got)
			must(t, err)
			both, err := json.Marshal(map[string]any{"structuredContent": got, "content": []map[string]string{{"text": string(raw)}}})
			must(t, err)
			if len(both) > 225<<10 {
				t.Fatal("stop cannot be delivered", len(both))
			}
		}
	}
}

func TestDebugExpiryReleaseFailureIsVisible(t *testing.T) {
	const target = "11111111-1111-4111-8111-111111111111"
	const session = "22222222-2222-4222-8222-222222222222"
	const base = "33333333-3333-4333-8333-333333333333"
	const obj = "44444444-4444-4444-8444-444444444444"
	const prop = "d5963243-262e-4398-b4d7-fb16d06484f6"
	const id = `<id>` + target + `</id><seanceId>` + session + `</seanceId><seanceNo>1</seanceNo><infoBaseInstanceID>` + base + `</infoBaseInstanceID><infoBaseAlias>DefAlias</infoBaseAlias><targetType>ManagedClient</targetType>`
	var started, emitted, failed, detached atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		part := ""
		switch r.URL.Query().Get("cmd") {
		case "attachDebugUI":
			part = "<result>registered</result>"
		case "getDbgTargets":
			part = "<id>" + id + "</id>"
		case "attachDetachDbgTargets":
			started.Store(true)
			part = "<result>true</result>"
		case "pingDebugUIParams":
			if started.Load() && emitted.CompareAndSwap(false, true) {
				part = `<result><cmdID>CallStackFormed</cmdID><targetID>` + id + `</targetID><callStack><moduleID><type>ConfigModule</type><objectID>` + obj + `</objectID><propertyID>` + prop + `</propertyID></moduleID><lineNo>5</lineNo></callStack></result>`
			}
		case "step":
			failed.Store(true)
			w.WriteHeader(500)
			return
		case "detachDebugUI":
			detached.Store(true)
		}
		fmt.Fprint(w, `<response xmlns="http://v8.1c.ru/8.3/debugger/debugBaseData">`+part+"</response>")
	}))
	defer server.Close()
	client, err := onedebug.New(onedebug.Config{Endpoint: server.URL, InfoBaseAlias: "DefAlias", Modules: []onedebug.Module{{Type: "ConfigModule", ObjectID: obj, PropertyID: prop}}, Lease: time.Second})
	must(t, err)
	defer client.Close(t.Context())
	must(t, client.Connect(t.Context()))
	_, err = client.Attach(t.Context(), onedebug.Selection{TargetID: target, SessionID: session, InfoBaseInstanceID: base})
	must(t, err)
	wait, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	ev, err := client.Poll(wait)
	if err != nil || ev.Kind != "stopped" || !client.Held() {
		t.Fatal("missing initial stop", err, ev)
	}
	_, err = client.Poll(wait)
	d := debugManager{user: client}
	if err != onedebug.ErrClosed || d.problem(err) != debugReleaseFailed || !failed.Load() || !detached.Load() {
		t.Fatal("rescue failure hidden", err)
	}
}
